package shell

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The prompt of a password is at the end of the output, not in the middle of
// a large one.
func TestLastPart(t *testing.T) {
	re := regexp.MustCompile(DefaultParams().PasswordPattern)
	text := strings.Repeat("some output\n", 300)
	for _, c := range []struct {
		out  string
		want bool
	}{
		{"[sudo] password for me: ", true},
		{"Enter password:\r\n", true},
		{text + "Enter password: ", true},
		{text + "Enter password:\r\n> ", true},
		{strings.Repeat("x", 5000) + "Enter password: ", true},
		{text + "Enter password: \n" + text, false},
		{text, false},
	} {
		p := lastPart(c.out)
		if len(p) > maxPrompt || !strings.HasSuffix(c.out, p) || re.MatchString(p) != c.want {
			t.Errorf("lastPart(%q...%q) = %q", c.out[:10], c.out[len(c.out)-10:], p)
		}
	}
}

func TestPace(t *testing.T) {
	const ms = time.Millisecond
	now := time.Now()
	p := pace{interval: 100 * ms}
	check := func(name string, got, want time.Duration) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
	check("first", p.wait(now, false), firstWait)
	check("first, much", p.wait(now, true), 0)
	p.flushed(now.Add(-20*ms), now)
	check("next", p.wait(now.Add(30*ms), false), 70*ms)
	check("much", p.wait(now.Add(5*ms), true), 15*ms)
	check("much, later", p.wait(now.Add(50*ms), true), 0)
	check("later", p.wait(now.Add(time.Second), false), firstWait)
	// A slow editor.
	p.flushed(now.Add(-300*ms), now)
	check("slow", p.wait(now, false), 300*ms)
	check("slow, much", p.wait(now, true), 300*ms)
}

// The ranges of the highlights by their name, those of no group left out.
func TestTexts(t *testing.T) {
	r := newRenderer()
	r.write("\x1b[31mred\x1b[32mgreen\x1b[0m\n\x1b[1;31mred\n")
	_, ls := r.take()
	texts, hls := ANSIColorHighlights{Fgs: []string{"", "Red"}, Bold: "Bold"}.texts(ls, 11)
	if got := strings.Join(texts, "|"); got != "redgreen|red" || len(hls) != 2 {
		t.Fatalf("%q %v", got, hls)
	}
	for i, want := range []struct {
		group, name string
		prio        int
		ranges      [][4]int
	}{
		{"Red", "ANSIColorFG1", 30, [][4]int{{11, 1, 11, 4}, {12, 1, 12, 4}}},
		{"Bold", "ANSIColorBold", 10, [][4]int{{12, 1, 12, 4}}},
	} {
		h := hls[i]
		rs, _ := h[3].([][4]int)
		if h[0] != want.group || h[1] != want.name || h[2] != want.prio || len(rs) != len(want.ranges) {
			t.Errorf("%v, want %v", h, want)
			continue
		}
		for k := range rs {
			if rs[k] != want.ranges[k] {
				t.Errorf("%v, want %v", h, want)
			}
		}
	}
}

// scrollbackHost is a buffer that keeps its last lines only.
type scrollbackHost struct {
	imageHost
	lines []string
}

func (h *scrollbackHost) Call(_ context.Context, fn string, args ...any) (any, error) {
	if fn != "goda_term#ui#shell#_flush" {
		return nil, fmt.Errorf("%s", fn)
	}
	lnum, texts, keep := args[1].(int), args[2].([]string), args[5].(int)
	if lnum < 1 || lnum > len(h.lines)+1 {
		return nil, fmt.Errorf("line %d of %d", lnum, len(h.lines))
	}
	h.lines = append(h.lines[:lnum-1], texts...)
	deleted := max(len(h.lines)-keep, 0)
	h.lines = h.lines[deleted:]
	return float64(deleted), nil
}

// The output goes on where it is after the first lines of the buffer are
// deleted; a line over one deleted is the first one.
func TestFlushScrollback(t *testing.T) {
	h := &scrollbackHost{lines: []string{"% cmd"}}
	p := DefaultParams()
	p.Scrollback = 3
	o := &outputWriter{t: &instance{}, h: h, p: p, bufnr: 1, promptLine: 1, r: newRenderer()}
	for _, c := range []struct{ out, want string }{
		{"a\n", "% cmd|a"},
		{"b\nc\nd\ne", "c|d|e"},
		{"2\n", "c|d|e2"},
		{"\x1b[Af\ng\n", "d|f|g"},
		{"\x1b[5Ah\ni\nj\nk\n", "j|k"},
	} {
		o.r.write(c.out)
		o.flush(t.Context())
		if got := strings.Join(h.lines, "|"); got != c.want {
			t.Errorf("after %q: %s, want %s", c.out, got, c.want)
		}
	}
}
