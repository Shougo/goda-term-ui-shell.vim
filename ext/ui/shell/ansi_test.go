package shell

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Shougo/goda-term.vim/kitty"
)

func lines(r *renderer) []string {
	r.show()
	var out []string
	for _, l := range r.lines {
		out = append(out, l.text)
	}
	return out
}

func TestRenderer(t *testing.T) {
	r := newRenderer()
	r.write("plain\r\n\x1b[31mred\x1b[0m \x1b[1;4mbold\x1b[22m under\x1b[m\r\n\r\nlast")
	if got := lines(r); !reflect.DeepEqual(got, []string{"plain", "red bold under", "", "last"}) {
		t.Fatalf("lines %q", got)
	}
	want := []span{{1, 3, "fg", 1}, {5, 4, "bold", 0}, {5, 4, "underline", 0}, {9, 6, "underline", 0}}
	if got := r.lines[1].spans; !reflect.DeepEqual(got, want) {
		t.Errorf("spans %+v", got)
	}
	first, ls := r.take()
	if first != 0 || len(ls) != 4 {
		t.Errorf("take %d %d", first, len(ls))
	}
	// The line not ended yet goes on.
	r.write(" line\n")
	if first, ls := r.take(); first != 3 || len(ls) != 1 || ls[0].text != "last line" {
		t.Errorf("partial: %d %+v", first, ls)
	}
	// Overwritten: \r, CSI G, CSI 2K, CSI A.
	r = newRenderer()
	r.write("10%\r20%\r\n\x1b[0Gx\x1b[0Gy\nab\x1b[2Kcd\nline\n\x1b[Aover\n")
	if got := lines(r); !reflect.DeepEqual(got, []string{"20%", "y", "cd", "over"}) {
		t.Errorf("overwrite %q", got)
	}
	// \r or CSI G with no text after it: the line stays (git diff of a
	// line of CRLF: "^M" in a color); erased by CSI K after it.
	r = newRenderer()
	r.write("\x1b[32m+foo\x1b[m\x1b[41m\r\x1b[m\nbar\x1b[G\nbaz\r\x1b[K\nqux\r\x1b[2Kq\nab\r\bc\n")
	if got := lines(r); !reflect.DeepEqual(got, []string{"+foo", "bar", "", "q", "c"}) {
		t.Errorf("carriage return %q", got)
	}
	if got := r.lines[0].spans; !reflect.DeepEqual(got, []span{{1, 4, "fg", 2}}) {
		t.Errorf("carriage return spans %+v", got)
	}
	// Progress lines.
	r = newRenderer()
	r.write("Downloading file.tar.gz 10/100\nDownloading file.tar.gz 20/100\ndone\n")
	if got := lines(r); !reflect.DeepEqual(got, []string{"Downloading file.tar.gz 20/100", "done"}) {
		t.Errorf("progress %q", got)
	}
	// Other sequences are dropped; 256 colors under 16 are colors.
	r = newRenderer()
	r.write("\x1b]0;title\x07a\x1b[?25lb\x1b[38;5;9mc\x1b[38;2;1;2;3md\x1b[39me\bf\n")
	if got := lines(r); !reflect.DeepEqual(got, []string{"abcdf"}) {
		t.Errorf("dropped %q", got)
	}
	if got := r.lines[0].spans; !reflect.DeepEqual(got, []span{{3, 1, "fg", 9}}) {
		t.Errorf("256 %+v", got)
	}
	// CSI C: spaces, without the colors (kitten icat centers with it).
	r = newRenderer()
	r.write("a\x1b[3Cb\x1b[Cc\nold\r\x1b[41m\x1b[2Cx\n")
	if got := lines(r); !reflect.DeepEqual(got, []string{"a   b c", "  x"}) {
		t.Errorf("forward %q", got)
	}
	if got := r.lines[1].spans; !reflect.DeepEqual(got, []span{{3, 1, "bg", 1}}) {
		t.Errorf("forward spans %+v", got)
	}
}

// The images at their markers (kitty.Filter): their lines are kept, a
// line written in pieces too.
func TestRendererImages(t *testing.T) {
	r := newRenderer()
	r.write("before\r\nab" + kitty.Marker(0) + "\n\nnext ")
	if r.complete() != 3 {
		t.Errorf("complete %d", r.complete())
	}
	r.write("line " + kitty.Marker(1))
	r.write(" more\n")
	if got := lines(r); !reflect.DeepEqual(got, []string{"before", "ab", "", "next line  more"}) {
		t.Fatalf("lines %q", got)
	}
	if r.complete() != 4 || !reflect.DeepEqual(r.anchors, map[int]int{0: 1, 1: 3}) {
		t.Errorf("complete %d, anchors %v", r.complete(), r.anchors)
	}
	if got := r.lines[1].images; !reflect.DeepEqual(got, []imageAt{{0, 3}}) {
		t.Errorf("images %+v", got)
	}
	if got := r.lines[3].images; !reflect.DeepEqual(got, []imageAt{{1, 11}}) {
		t.Errorf("images %+v", got)
	}
}

// A backspace after an image takes its column back with the character.
func TestRendererImageBackspace(t *testing.T) {
	r := newRenderer()
	r.write("ab" + kitty.Marker(0) + "\b\bc\n")
	if got := lines(r); !reflect.DeepEqual(got, []string{"c"}) {
		t.Fatalf("lines %q", got)
	}
	if got := r.lines[0].images; !reflect.DeepEqual(got, []imageAt{{0, 1}}) {
		t.Errorf("images %+v", got)
	}
}

// The Unicode placeholders that a command writes (kitten icat in tmux):
// spaces, and the image (renderer.virtual) at their first cell; the id in
// the true color of the text (38:2:r:g:b), its high byte in the third
// diacritic.
func TestRendererPlaceholders(t *testing.T) {
	r := newRenderer()
	var asked []uint32
	r.virtual = func(id uint32) (int, bool) {
		asked = append(asked, id)
		return 7, id == 0x03dd2752
	}
	ph := func(row, col int) string {
		return string(kitty.PlaceholderRune) + string(kitty.Placeholders(1, 297)[row][len(string(kitty.PlaceholderRune)):]) +
			string(kitty.Placeholders(1, 297)[col][len(string(kitty.PlaceholderRune)):]) + "̐"
	}
	row0 := "  \x1b[38:2:221:39:82m" + ph(0, 0) + ph(0, 1) + "\U0010EEEE"
	row1 := "\r  " + ph(1, 0) + ph(1, 1) + "\U0010EEEE\x1b[39m"
	// A line written in pieces is rendered again: the image is asked once.
	r.write(row0[:20])
	r.write(row0[20:] + "\r\n" + row1 + "\r\nx\x1b[38;5;9m\U0010EEEE̅\n")
	if got := lines(r); !reflect.DeepEqual(got, []string{"     ", "     ", "x "}) {
		t.Fatalf("lines %q", got)
	}
	if got := r.lines[0].images; !reflect.DeepEqual(got, []imageAt{{7, 3}}) {
		t.Errorf("images %+v", got)
	}
	if len(r.lines[1].images) != 0 || len(r.lines[2].images) != 0 {
		t.Errorf("images of rows %+v %+v", r.lines[1].images, r.lines[2].images)
	}
	// The 256 colors: the id 9 (not one of the images).
	if !reflect.DeepEqual(asked, []uint32{0x03dd2752, 9}) {
		t.Errorf("asked %x", asked)
	}
	// Without images (no virtual), they are text.
	r = newRenderer()
	r.write(row0 + "\n")
	if got := lines(r)[0]; got != "  "+ph(0, 0)+ph(0, 1)+"\U0010EEEE" {
		t.Errorf("no images %q", got)
	}
}

// CSI C of a large count moves forward up to maxForward columns.
func TestRendererForward(t *testing.T) {
	r := newRenderer()
	r.write("a\x1b[3Cb\n\x1b[1000000000Cc\n\x1b[99999999999999999999Cd\n")
	want := []string{"a   b", strings.Repeat(" ", maxForward) + "c", strings.Repeat(" ", maxForward) + "d"}
	if got := lines(r); !reflect.DeepEqual(got, want) {
		t.Errorf("lines %q", got)
	}
}

func TestParseParams(t *testing.T) {
	for in, want := range map[string][]int{
		"38:2:1:2:3":   {38, 2, 1, 2, 3},
		"38:2::1:2:3":  {38, 2, 1, 2, 3},
		"38:2:0:1:2:3": {38, 2, 1, 2, 3},
		"1;38:5:9;4:3": {1, 38, 5, 9, 4},
		"58:2::1:2:3":  {58, 2, 1, 2, 3},
		"38:2:1":       {38},
	} {
		if got := parseParams(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v", in, got)
		}
	}
	// The color of underlines (58) is not taken as attributes.
	r := newRenderer()
	r.write("\x1b[58:2::1:2:3;1mx\n")
	if got := r.lines[0].spans; !reflect.DeepEqual(got, []span{{1, 1, "bold", 0}}) {
		t.Errorf("58: %+v", got)
	}
}

func TestIsProgressOverwriteLine(t *testing.T) {
	for _, c := range []struct {
		prev, next string
		want       bool
	}{
		{"Downloading the archive 10%", "Downloading the archive 20%", true},
		{"Downloading file 1 of 9", "Downloading file 2 of 9", true},
		// The same start, but no progress.
		{"version number 10 found", "version number 11 found", false},
		// A progress of something else.
		{"Downloading file 1 of 9", "Downloading font 1 of 9", false},
		// The start they share is too short.
		{"step 1/10", "step 2/10", false},
		{"10% of the files are done", "20% of the files are done", false},
		{"", "", false},
	} {
		if got := isProgressOverwriteLine(c.prev, c.next); got != c.want {
			t.Errorf("isProgressOverwriteLine(%q, %q) = %v", c.prev, c.next, got)
		}
	}
}

// An output without end: the last lines only are kept, and their indexes go
// on.
func TestRendererKeep(t *testing.T) {
	r := newRenderer()
	total := 0
	for i := range 20 {
		r.write(strings.Repeat("line\n", maxLines))
		if !r.full() {
			t.Fatal("not full")
		}
		first, ls := r.take()
		if first != total || len(ls) != maxLines || r.full() {
			t.Fatalf("take %d: %d lines from %d", i, len(ls), first)
		}
		total += maxLines
		if len(r.lines) > 2*keepLines || r.complete() != total {
			t.Fatalf("%d lines kept, %d complete of %d", len(r.lines), r.complete(), total)
		}
	}
	r.write("\x1b[3Aup" + kitty.Marker(0) + "\n")
	if first, ls := r.take(); first != total-3 || len(ls) != 1 || ls[0].text != "up" || r.anchors[0] != first ||
		imageColumn(r, first, 0) != 3 || imageColumn(r, 0, 0) != 0 {
		t.Errorf("up: %d %+v %v", first, ls, r.anchors)
	}
}

// A long line not ended: taken again less often as it grows.
func TestRendererLongLine(t *testing.T) {
	r := newRenderer()
	takes := 0
	for range 2000 {
		r.write(strings.Repeat("x", 4096))
		if r.full() {
			r.take()
			takes++
		}
	}
	if _, ls := r.take(); len(ls) != 1 || len(ls[0].text) != 2000*4096 || takes > 10 {
		t.Errorf("%d lines, %d takes", len(ls), takes)
	}
}

// BenchmarkRenderer is the output of a command of 10000 lines with colors
// and numbers, read by chunks.
func BenchmarkRenderer(b *testing.B) {
	var sb strings.Builder
	for i := range 10000 {
		fmt.Fprintf(&sb, "\x1b[32mline %d\x1b[0m: some output text of a build\n", i)
	}
	out := sb.String()
	b.ReportAllocs()
	for b.Loop() {
		r := newRenderer()
		for d := out; d != ""; {
			n := min(len(d), 4096)
			r.write(d[:n])
			r.take()
			d = d[n:]
		}
	}
}

// BenchmarkRendererProgress is a progress bar that overwrites its line, with
// no new line.
func BenchmarkRendererProgress(b *testing.B) {
	var sb strings.Builder
	for i := range 10000 {
		fmt.Fprintf(&sb, "\rDownloading %d/10000 [%50s] %d%%", i, "", i/100)
	}
	out := sb.String()
	b.ReportAllocs()
	for b.Loop() {
		r := newRenderer()
		for d := out; d != ""; {
			n := min(len(d), 4096)
			r.write(d[:n])
			d = d[n:]
		}
		r.take()
	}
}
