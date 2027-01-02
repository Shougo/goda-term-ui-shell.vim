package shell

import (
	"errors"
	"fmt"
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
			if pn.neg {
				b.WriteString("! ")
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
	case *groupNode:
		return "{" + dumpScript(n.body) + "}"
	case *forNode:
		return fmt.Sprintf("for %s in %q {%s}", n.name, n.words, dumpScript(n.body))
	case *whileNode:
		kw := "while"
		if n.until {
			kw = "until"
		}
		return fmt.Sprintf("%s {%s} {%s}", kw, dumpScript(n.cond), dumpScript(n.body))
	case *ifNode:
		var b strings.Builder
		for i := range n.conds {
			fmt.Fprintf(&b, "if {%s} {%s} ", dumpScript(n.conds[i]), dumpScript(n.bodies[i]))
		}
		if n.els != nil {
			fmt.Fprintf(&b, "else {%s}", dumpScript(n.els))
		}
		return strings.TrimSpace(b.String())
	case *subshellNode:
		return "({" + dumpScript(n.body) + "})"
	case *pipelineNode:
		parts := make([]string, len(n.parts))
		for i, p := range n.parts {
			parts[i] = dumpNode(p)
		}
		return strings.Join(parts, " | ")
	case *redirectNode:
		return "<" + dumpNode(n.cmd) + " " + n.redirs + ">"
	case *timeNode:
		return "time " + dumpNode(n.cmd)
	}
	return "?"
}

func TestParseScript(t *testing.T) {
	for in, want := range map[string]string{
		"a":                               "[a]",
		"a b | c  'd  e'":                 "[a b | c 'd  e']",
		"a && b || c; d":                  "[a] && [b] || [c]; [d]",
		"a &&\n b\n\n c # x\n":            "[a] && [b]; [c]",
		"a |\n b":                         "[a | b]",
		"a&&b;c":                          "[a] && [b]; [c]",
		"a x&b 2>&1":                      "[a x&b 2>&1]",
		`echo "a;b" $(c; d) x\;y`:         `[echo "a;b" $(c; d) x\;y]`,
		"# only a comment":                "",
		"! a":                             "! [a]",
		"echo done fi } {":                "[echo done fi } {]",
		"{ a; b; }":                       "{[a]; [b]}",
		"for i in a 'b c'; do x $i; done": `for i in ["a" "'b c'"] {[x $i]}`,
		"for i in\ndo\n x\ndone":          `for i in [] {[x]}`,
		"while a; do b; done && c":        "while {[a]} {[b]} && [c]",
		"until a\ndo b\ndone":             "until {[a]} {[b]}",
		"if a; then b; elif c; then d; else e; fi":            "if {[a]} {[b]} if {[c]} {[d]} else {[e]}",
		"if ! a; then :; fi":                                  "if {! [a]} {[:]}",
		"for i in 1 2; do for j in 3; do break 2; done; done": `for i in ["1" "2"] {for j in ["3"] {[break 2]}}`,
		"(a; b) && c":                       "({[a]; [b]}) && [c]",
		"(a|b)|c":                           "({[a | b]}) | [c]",
		"( (a) )":                           "({({[a]})})",
		"a | { b; } | c | d":                "[a] | {[b]} | [c | d]",
		"a |& b; { a; } |& b":               "[a 2>&1 | b]; <{[a]} 2>&1> | [b]",
		"a |& while b; do c; done":          "[a 2>&1] | while {[b]} {[c]}",
		"for i in a; do b; done >f 2> g |c": `<for i in ["a"] {[b]} >f 2> g> | [c]`,
		"{ a; } &> f; if b; then c; fi<d":   "<{[a]} &> f>; <if {[b]} {[c]} <d>",
		"{ (a) }":                           "{({[a]})}",
		"time (a) | b; time a":              "time ({[a]}) | [b]; [time a]",
		"(echo f(1).txt)":                   "({[echo f(1).txt]})",
		"echo :) f(1)":                      "[echo :) f(1)]",
		"a <<E | b\n$x \"q\" \\d \\$y `e \"f\"`\nE\nc": "[a <<=\"$x \\\"q\\\" \\\\d \\$y `e \"f\"`\n\" | b]; [c]",
		"a <<'E'\nit's $x\nE":                          `[a <<='it'\''s $x` + "\n']",
		"a <<-E <<F\n\tb\n\tE\n\tc\nF":                 "[a <<=\"b\n\" <<=\"\tc\n\"]",
		"a<<E\nE":                                      `[a <<=""]`,
		"(a <<E)\nb\nE\nc":                             "({[a <<=\"b\n\"]}); [c]",
		"while a; do b; done <<E\nc\nE":                "<while {[a]} {[b]} <<=\"c\n\">",
		// The example of the issue.
		"s=.bak\nfor n in emacs fish; do\n  d=~/.config/$n\n  [ -L \"$d\" ] && rm \"$d\" && mv \"$d$s\" \"$d\" && echo \"restored: $d\"\ndone": `[s=.bak]; for n in ["emacs" "fish"] {[d=~/.config/$n]; [[ -L "$d" ]] && [rm "$d"] && [mv "$d$s" "$d"] && [echo "restored: $d"]}`,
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
	for _, in := range []string{
		"a &&", "a ||", "a |", "a &&\n", "for", "for i", "for i in a", "for i in a;", "for i in a; do",
		"for i in a; do b", "while a", "while a; do", "if a", "if a; then", "if a; then b; else", "{ a",
		"if a; then b; elif c", "(a", "(a;", "(a) |", "a | (b", "{ a; } |", "a <<E", "a <<E\nb", "a <<E | c\nb\n E", "a <<E <<F\nE\n",
		"(a <<E\nE",
	} {
		if _, err := parseScript(in); !errors.Is(err, errIncomplete) {
			t.Errorf("parseScript(%q): %v, want errIncomplete", in, err)
		}
		if !incomplete(in) {
			t.Errorf("incomplete(%q): false", in)
		}
	}
	for _, in := range []string{"a $(b <<E\n)", "a $(b <<E\n')\nE\n"} {
		if !incomplete(in) {
			t.Errorf("incomplete(%q): false", in)
		}
	}
	// Syntax errors.
	for _, in := range []string{
		"done", "a; fi", "then", "for 1 in a; do b; done", "for i; do b; done", "for i in a b do c; done",
		"while a; b; done", "if a; fi", "{ a; } b", "()", "( )", "(a) b", "(a) (b)", "{ a; } > f b", "{ a; } >", "a | done",
		"(a; done)", "if (a) then b; fi )", "a <<", "a << | b",
	} {
		if _, err := parseScript(in); err == nil || errors.Is(err, errIncomplete) {
			t.Errorf("parseScript(%q): %v, want an error", in, err)
		}
		if incomplete(in) {
			t.Errorf("incomplete(%q): true", in)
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
