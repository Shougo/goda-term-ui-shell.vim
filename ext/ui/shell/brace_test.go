package shell

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// The braces of a word: the words are those of bash 5.2 (but
// "$x{a,b}", that of zsh).
func TestBraces(t *testing.T) {
	env := map[string]string{"x": "X", "HOME": "/home/me"}
	getenv := func(name string) (string, bool) { v, ok := env[name]; return v, ok }
	subst := func(s string) (string, error) { return s, nil }
	for in, want := range map[string]string{
		"{a,b,c} x{1..3}y":                        "a|b|c|x1y|x2y|x3y",
		"a.txt{,.bak} {,}":                        "a.txt|a.txt.bak",
		"{a,b}{1,2} {a,b{c,d}}e":                  "a1|a2|b1|b2|ae|bce|bde",
		"{} {a} {a,b a,b} @{u} a@{0} HEAD^{} {,a": "{}|{a}|{a,b|a,b}|@{u}|a@{0}|HEAD^{}|{,a",
		"{a{b,c}} {a},b} {a}{b,c}":                "{ab}|{ac}|a}|b|{a}b|{a}c",
		`"{a,b}" '{a,b}' \{a,b} {a\,b} {"a,b",c}`: "{a,b}|{a,b}|{a,b}|{a,b}|a,b|c",
		"{01..3} {9..11} {-1..1} {3..1} {1..1}":   "01|02|03|9|10|11|-1|0|1|3|2|1|1",
		"{1..9..4} {9..1..4} {1..3..0} {a..e..2}": "1|5|9|9|5|1|1|2|3|a|c|e",
		"{1..a} {1.5..2} {1..} {a..bc}":           "{1..a}|{1.5..2}|{1..}|{a..bc}",
		"{$x,${x}y,$(cmd),${x:-a,b}} $x{a,b}":     "X|Xy|cmd|X|Xa|Xb",
		"{~/a,~/b} --p={a,b} {a,b}=c":             "/home/me/a|/home/me/b|--p=a|--p=b|a=c|b=c",
	} {
		p, err := parseCommandLine(t.TempDir(), "p "+in, getenv, subst)
		if got := strings.Join(p.args[min(1, len(p.args)):], "|"); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, err, want)
		}
	}
	// Not the value of an assignment, and one file.
	p, err := parseCommandLine(t.TempDir(), "A={a,b} {p,q}", getenv, subst)
	if err != nil || p.env["A"] != "{a,b}" || !slices.Equal(p.args, []string{"p", "q"}) {
		t.Errorf("%q %q %v", p.env, p.args, err)
	}
	if _, err := parseCommandLine(t.TempDir(), "p > {a,b}", getenv, subst); !errors.Is(err, errAmbiguous) {
		t.Errorf("> {a,b}: %v, want errAmbiguous", err)
	}
	for _, in := range []string{"{1..100000}", "{1..99999999999999999999}", "{1..1000}{1..1000}"} {
		if _, err := parseCommandLine(t.TempDir(), "p "+in, getenv, subst); !errors.Is(err, errBraces) {
			t.Errorf("%s: %v, want errBraces", in, err)
		}
	}
}
