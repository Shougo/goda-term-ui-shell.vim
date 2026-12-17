package kitty

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.NRGBA{uint8(x * 10), uint8(y * 10), 200, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func seq(control, payload string) string {
	s := "\x1b_G" + control
	if payload != "" {
		s += ";" + payload
	}
	return s + "\x1b\\"
}

// chunks of data in base64 of chunk bytes each, the first with control,
// as kitten icat writes them.
func chunks(control string, data []byte, chunk int) string {
	enc := base64.StdEncoding.EncodeToString(data)
	var b strings.Builder
	for pos := 0; pos < len(enc); pos += chunk {
		end := min(pos+chunk, len(enc))
		m := "m=1"
		if end >= len(enc) {
			m = "m=0"
		}
		c := m
		if pos == 0 {
			c = control + "," + m
		}
		b.WriteString(seq(c, enc[pos:end]))
	}
	return b.String()
}

// write is the output of f for data written in pieces of n bytes.
func write(f *Filter, data string, n int) string {
	var out []byte
	for i := 0; i < len(data); i += n {
		out = append(out, f.Write([]byte(data[i:min(i+n, len(data))]))...)
	}
	return string(append(out, f.Flush()...))
}

func TestTransmitAndPlace(t *testing.T) {
	data := pngBytes(t, 25, 50)
	in := "before\r\n" + chunks("a=T,f=100,q=2", data, 64) + "\r\nafter\x1b[31m red\x1b[m\r\n"
	for _, n := range []int{1, 7, 4096} {
		f := New(10, 20, 24, 80)
		f.BlankLines = true
		// 3x3 cells: the cursor goes down 2 lines.
		want := "before\r\n" + Marker(0) + "\n\n" + "\r\nafter\x1b[31m red\x1b[m\r\n"
		if got := write(f, in, n); got != want {
			t.Errorf("pieces of %d: %q", n, got)
		}
		p, ok := f.Placed(0)
		if !ok || p.Cols != 3 || p.Rows != 3 || p.Width != 25 || p.Height != 50 ||
			p.Image.Bounds().Dx() != 25 {
			t.Errorf("placed %+v", p)
		}
		if r := f.TakeResponses(); len(r) != 0 {
			t.Errorf("q=2 answered %q", r)
		}
	}
	// Without the blank lines, the marker alone (Neovim).
	f := New(10, 20, 24, 80)
	if got := write(f, in, 4096); got != "before\r\n"+Marker(0)+"\r\nafter\x1b[31m red\x1b[m\r\n" {
		t.Errorf("no blank lines: %q", got)
	}
}

func TestQueryAndReplies(t *testing.T) {
	f := New(9, 18, 30, 100)
	// kitten icat: a query, then DA1 (not ours).
	in := seq("i=31,s=1,v=1,a=q,t=d,f=24", "AAAA") + "\x1b[c" + "\x1b[16t\x1b[14t\x1b[18t\x1b[22t"
	if got := write(f, in, 3); got != "\x1b[c\x1b[22t" {
		t.Errorf("output %q", got)
	}
	want := []string{"\x1b_Gi=31;OK\x1b\\", "\x1b[6;18;9t", "\x1b[4;540;900t", "\x1b[8;30;100t"}
	if got := f.TakeResponses(); !reflect.DeepEqual(got, want) {
		t.Errorf("responses %q", got)
	}
	// An error is told, but with q=2; nothing without an id.
	write(f, seq("i=5,a=T,f=100", "AAAA")+seq("i=6,a=T,f=100,q=2", "AAAA")+seq("a=T,f=100", "AAAA"), 100)
	r := f.TakeResponses()
	if len(r) != 1 || !strings.HasPrefix(r[0], "\x1b_Gi=5;EINVAL:") {
		t.Errorf("errors %q", r)
	}
	// Without the size of a cell, CSI 16t is not answered.
	f = New(0, 0, 24, 80)
	if got := write(f, "\x1b[16t", 10); got != "\x1b[16t" || len(f.TakeResponses()) != 0 {
		t.Errorf("no cell size: %q", got)
	}
}

func TestRawCompressedAndPlace(t *testing.T) {
	// 2x1 RGB, zlib compressed; a=t then a=p with a size in cells.
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	zw.Write([]byte{255, 0, 0, 0, 255, 0})
	zw.Close()
	f := New(10, 20, 24, 80)
	f.BlankLines = true
	in := chunks("a=t,f=24,s=2,v=1,o=z,i=7", z.Bytes(), 8) + "x" + seq("a=p,i=7,c=4,r=2", "") + "y" +
		seq("a=p,i=8", "")
	if got := write(f, in, 5); got != "x"+Marker(0)+"\ny" {
		t.Errorf("output %q", got)
	}
	p, _ := f.Placed(0)
	if p.Width != 40 || p.Height != 40 || p.Cols != 4 || p.Rows != 2 {
		t.Errorf("placed %+v", p)
	}
	if c := p.Image.(*image.NRGBA).Pix; !bytes.Equal(c, []byte{255, 0, 0, 255, 0, 255, 0, 255}) {
		t.Errorf("pixels %v", c)
	}
	want := []string{"\x1b_Gi=7;OK\x1b\\", "\x1b_Gi=8;ENOENT:image not found\x1b\\"}
	if got := f.TakeResponses(); !reflect.DeepEqual(got, want) {
		t.Errorf("responses %q", got)
	}
}

func TestSize(t *testing.T) {
	f := New(10, 20, 24, 80)
	img := image.NewNRGBA(image.Rect(0, 0, 100, 50))
	for _, tc := range []struct{ cols, rows, w, h, c, r int }{
		{0, 0, 100, 50, 10, 3},
		{5, 0, 50, 25, 5, 2},
		{0, 1, 40, 20, 4, 1},
		{3, 4, 30, 80, 3, 4},
	} {
		p := f.size(img, tc.cols, tc.rows)
		if p.Width != tc.w || p.Height != tc.h || p.Cols != tc.c || p.Rows != tc.r {
			t.Errorf("%d x %d: %+v", tc.cols, tc.rows, p)
		}
	}
	// A part of it (x, y, w, h); no cursor movement (C=1).
	f.BlankLines = true
	in := chunks("a=T,f=100,x=5,y=10,w=10,h=30,C=1", pngBytes(t, 25, 50), 4096)
	if got := write(f, in, 4096); got != Marker(0) {
		t.Errorf("C=1: %q", got)
	}
	if p, _ := f.Placed(0); p.Image.Bounds() != image.Rect(5, 10, 15, 40) || p.Rows != 2 {
		t.Errorf("part %+v", p)
	}
}

func TestFiles(t *testing.T) {
	data := pngBytes(t, 4, 4)
	dir := t.TempDir()
	path := filepath.Join(dir, "img.png")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	f := New(10, 20, 24, 80)
	write(f, seq("a=T,t=f,f=100,i=1", enc(path)), 4096)
	if _, ok := f.Placed(0); !ok {
		t.Fatalf("t=f: %q", f.TakeResponses())
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("t=f removed the file")
	}
	// t=t: removed only in a directory of temporary files, with
	// "tty-graphics-protocol" in its name.
	tmp, err := os.CreateTemp("", "tty-graphics-protocol-*.png")
	if err != nil {
		t.Fatal(err)
	}
	tmp.Write(data)
	tmp.Close()
	defer os.Remove(tmp.Name())
	write(f, seq("a=T,t=t,f=100,i=2", enc(tmp.Name())), 4096)
	if _, ok := f.Placed(1); !ok {
		t.Fatalf("t=t: %q", f.TakeResponses())
	}
	if _, err := os.Stat(tmp.Name()); !os.IsNotExist(err) {
		t.Error("t=t kept the temporary file")
	}
	write(f, seq("a=T,t=t,f=100,i=3", enc(path)), 4096)
	if _, err := os.Stat(path); err != nil {
		t.Error("t=t removed a file not temporary")
	}
	// Not there: an error.
	write(f, seq("a=T,t=f,f=100,i=4", enc(filepath.Join(dir, "none"))), 4096)
	if r := f.TakeResponses(); len(r) != 4 || !strings.HasPrefix(r[3], "\x1b_Gi=4;EINVAL:") {
		t.Errorf("responses %q", r)
	}
}

func TestPassThrough(t *testing.T) {
	f := New(10, 20, 24, 80)
	// Other sequences, an OSC, an APC not of the graphics, unicode
	// placeholders (U=1: not placed here), and an ESC at the end.
	ph := chunks("a=T,f=100,U=1,i=9,c=2,r=1", pngBytes(t, 2, 2), 4096)
	in := "a\x1b]0;title\x07b\x1b_Xother\x1b\\c\x1b[1;2Hd" + ph + "e\x1b"
	if got := write(f, in, 2); got != strings.Replace(in, ph, "", 1) {
		t.Errorf("output %q", got)
	}
	if _, ok := f.Placed(0); ok {
		t.Error("U=1 placed")
	}
	for _, s := range []string{Marker(12), fmt.Sprintf("\x1b_goda-term-image=%d\x1b\\", 3)} {
		n, ok := ParseMarker(s[2 : len(s)-2])
		if !ok || s != Marker(n) {
			t.Errorf("marker %q: %d %v", s, n, ok)
		}
	}
	if _, ok := ParseMarker("Gi=1"); ok {
		t.Error("not a marker")
	}
}

func TestPlaceholders(t *testing.T) {
	got := Placeholders(3, 2)
	want := []string{"\U0010EEEE̅\U0010EEEE\U0010EEEE", "\U0010EEEE̍\U0010EEEE\U0010EEEE"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
	if MaxPlaceholderRows != 297 || len(Placeholders(1, 1000)) != 297 {
		t.Errorf("rows %d", MaxPlaceholderRows)
	}
}

// kitten icat: its queries, the payload of the files without the padding
// of base64 (the decoding of ng's internal/kitty needed more room for it,
// and panicked).
func TestUnpadded(t *testing.T) {
	for _, n := range []int{1, 2, 4, 5, 47} {
		data := bytes.Repeat([]byte{'x'}, n)
		enc := strings.TrimRight(base64.StdEncoding.EncodeToString(data), "=")
		raw, err := base64Decode([]byte(enc))
		if err != nil || !bytes.Equal(raw, data) {
			t.Errorf("%d: %q %v", n, raw, err)
		}
	}
	f := New(8, 16, 24, 80)
	write(f, seq("a=q,f=24,t=t,s=1,v=1,S=47,i=2",
		"L2Rldi9zaG0va2l0dHktdHR5LWdyYXBoaWNzLXByb3RvY29sLTI5MDI3NjQzMzQ"), 4096)
	if r := f.TakeResponses(); len(r) != 1 || !strings.HasPrefix(r[0], "\x1b_Gi=2;EINVAL:") {
		t.Errorf("responses %q", r)
	}
}

// kitten icat in tmux: the commands in the passthrough of tmux, a virtual
// placement whose placeholders it writes (Virtual).
func TestTmuxVirtual(t *testing.T) {
	tmux := func(s string) string {
		return "\x1bPtmux;" + strings.ReplaceAll(s, "\x1b", "\x1b\x1b") + "\x1b\\"
	}
	data := pngBytes(t, 30, 20)
	in := "a" + tmux(chunks("a=T,q=2,f=100,U=1,i=64825170,c=8,r=3", data, 64)) + "b" +
		tmux(seq("a=q,i=5,f=24,s=1,v=1", "AAAA")) + "\x1bPother\x1b\\c"
	for _, n := range []int{1, 5, 4096} {
		f := New(10, 20, 24, 80)
		if got := write(f, in, n); got != "ab\x1bPother\x1b\\c" {
			t.Errorf("pieces of %d: %q", n, got)
		}
		if r := f.TakeResponses(); !reflect.DeepEqual(r, []string{"\x1b_Gi=5;OK\x1b\\"}) {
			t.Errorf("responses %q", r)
		}
		if _, ok := f.Placed(0); ok {
			t.Error("placed before its placeholders")
		}
		if _, ok := f.Virtual(1); ok {
			t.Error("virtual of another image")
		}
		m, ok := f.Virtual(64825170)
		p, _ := f.Placed(m)
		if !ok || m != 0 || !p.Lines || p.Cols != 8 || p.Rows != 3 || p.Image.Bounds().Dx() != 30 {
			t.Errorf("virtual %d %v %+v", m, ok, p)
		}
	}
	if n, ok := Diacritic(0x0310); !ok || n != 3 {
		t.Errorf("diacritic %d %v", n, ok)
	}
}

// mpv --vo=kitty --vo-kitty-use-shm=yes: each frame raw RGB in a shared
// memory object, with m=1 and no chunk after it, placed where CSI H put
// the cursor, without an id.
func TestSharedMemoryFrames(t *testing.T) {
	if _, err := os.Stat("/dev/shm"); runtime.GOOS != "linux" || err != nil {
		t.Skip("no /dev/shm")
	}
	name := fmt.Sprintf("/goda-term-test-%d", os.Getpid())
	path := "/dev/shm" + name
	defer os.Remove(path)
	frame := func(rgb byte) string {
		if err := os.WriteFile(path, bytes.Repeat([]byte{rgb}, 2*2*3), 0o600); err != nil {
			t.Fatal(err)
		}
		return "\x1b[0;0H" + seq("a=T,t=s,f=24,s=2,v=2,C=1,q=2,m=1",
			base64.StdEncoding.EncodeToString([]byte(name)))
	}
	f := New(10, 20, 24, 80)
	for n, rgb := range []byte{0x10, 0x20} {
		if got, want := write(f, frame(rgb), 4096), "\x1b[0;0H"+Marker(n); got != want {
			t.Fatalf("frame %d: %q", n, got)
		}
		p, ok := f.Placed(n)
		if !ok || p.At != "0;0" || p.Cols != 1 || p.Rows != 1 {
			t.Fatalf("frame %d: %+v %v", n, p, ok)
		}
		if c := p.Image.(*image.NRGBA).Pix[:4]; !reflect.DeepEqual(c, []byte{rgb, rgb, rgb, 0xff}) {
			t.Errorf("frame %d: pixel %v", n, c)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("frame %d: the shared memory is still there", n)
		}
	}
	if r := f.TakeResponses(); len(r) != 0 {
		t.Errorf("responses %q", r)
	}

	// In the passthrough of tmux, as mpv writes it in tmux.
	tmux := func(s string) string {
		return "\x1bPtmux;" + strings.ReplaceAll(s, "\x1b", "\x1b\x1b") + "\x1b\\"
	}
	in := frame(0x30)
	cup, apc, _ := strings.Cut(in, "\x1b_G")
	if got := write(f, tmux(cup)+tmux("\x1b_G"+apc), 3); got != "\x1b[0;0H"+Marker(2) {
		t.Errorf("tmux: %q", got)
	}
	if p, _ := f.Placed(2); p.At != "0;0" {
		t.Errorf("tmux: at %q", p.At)
	}

	// Not at a place: text after CSI H, or an id.
	write(f, "\x1b[0;0Hx"+strings.TrimPrefix(frame(0x40), "\x1b[0;0H"), 4096)
	write(f, strings.Replace(frame(0x50), "a=T,", "a=T,i=7,", 1), 4096)
	for n := 3; n <= 4; n++ {
		if p, ok := f.Placed(n); !ok || p.At != "" {
			t.Errorf("image %d: %+v %v", n, p, ok)
		}
	}
}

// The place of an image in chunks is that before its first chunk.
func TestChunksAt(t *testing.T) {
	f := New(10, 20, 24, 80)
	write(f, "\x1b[3;4H"+chunks("a=T,f=100,C=1", pngBytes(t, 4, 4), 8), 5)
	if p, ok := f.Placed(0); !ok || p.At != "3;4" {
		t.Errorf("%+v %v", p, ok)
	}
}

// mpv 0.41 ends its a=d with the next sequence, not ST: that sequence is
// not part of it.
func TestUnterminated(t *testing.T) {
	in := "\x1b_Ga=d;\x1b[?25h\x1b[?1003l\x1b[?1049l\x1b>\r\nprompt"
	for _, n := range []int{1, 3, 4096} {
		f := New(10, 20, 24, 80)
		if got, want := write(f, in, n), in[len("\x1b_Ga=d;"):]; got != want {
			t.Errorf("pieces of %d: %q", n, got)
		}
	}
}

// A marker that the command writes, in pieces or in the passthrough of
// tmux, is left out: it is no image of the Filter.
func TestOwnMarker(t *testing.T) {
	in := "a" + Marker(0) + "b" + tmux(Marker(1)) + "c\x1b_goda-term-imagex\x1b\\"
	for _, n := range []int{1, 3, 4096} {
		f := New(10, 20, 24, 80)
		if got, want := write(f, in, n), "abc\x1b_goda-term-imagex\x1b\\"; got != want {
			t.Errorf("pieces of %d: %q", n, got)
		}
	}
	for _, body := range []string{"goda-term-image=00", "goda-term-image=+1", "goda-term-image= 1", "goda-term-image="} {
		if n, ok := ParseMarker(body); ok {
			t.Errorf("ParseMarker(%q) = %d", body, n)
		}
	}
}
