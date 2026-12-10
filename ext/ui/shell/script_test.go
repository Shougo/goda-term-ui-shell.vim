package shell

import (
	"errors"
	"strings"
	"testing"
)

// dumpScript is the script l as a string, to compare.
func dumpScript(l *listNode) string {
	var items []string
	for _, ao := range l.items {
		var b strings.Builder
		for i, pn := range ao.pipes {
			if i > 0 {
				b.WriteString(" " + ao.ops[i-1] + " ")
			}
			b.WriteString(dumpNode(pn.cmd))
		}
		items = append(items, b.String())
	}
	return strings.Join(items, "; ")
}

func dumpNode(n scriptNode) string {
	switch n := n.(type) {
	case *simpleNode:
		return "[" + n.line + "]"
	}
	return "?"
}

func TestParseScript(t *testing.T) {
	for in, want := range map[string]string{
		"a":                       "[a]",
		"a b | c  'd  e'":         "[a b | c 'd  e']",
		"a && b || c; d":          "[a] && [b] || [c]; [d]",
		"a &&\n b\n\n c # x\n":    "[a] && [b]; [c]",
		"a |\n b":                 "[a | b]",
		"a&&b;c":                  "[a] && [b]; [c]",
		"a & b 2>&1":              "[a & b 2>&1]",
		`echo "a;b" $(c; d) x\;y`: `[echo "a;b" $(c; d) x\;y]`,
		"# only a comment":        "",
	} {
		l, err := parseScript(in)
		if err != nil {
			t.Errorf("parseScript(%q): %v", in, err)
			continue
		}
		if got := dumpScript(l); got != want {
			t.Errorf("parseScript(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestParseScriptErrors(t *testing.T) {
	for _, in := range []string{"a &&", "a ||", "a |", "a &&\n"} {
		if _, err := parseScript(in); !errors.Is(err, errIncomplete) {
			t.Errorf("parseScript(%q): %v, want errIncomplete", in, err)
		}
	}
	for in, want := range map[string]error{
		"; a":       errEmptyCommand,
		"a && && b": errEmptyCommand,
		"a && ; b":  errEmptyCommand,
		"a | | b":   errEmptyStage,
		"a 'b":      errUnclosedQuote,
		"a $(b":     errUnclosedSubst,
	} {
		if _, err := parseScript(in); !errors.Is(err, want) {
			t.Errorf("parseScript(%q): %v, want %v", in, err, want)
		}
	}
	if _, err := parseScript("a ;; b"); err == nil {
		t.Errorf(`parseScript("a ;; b"): no error`)
	}
}
