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
