package shell

import (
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
