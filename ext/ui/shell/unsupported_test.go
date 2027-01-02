package shell

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// What is not supported is refused, and is not a command line that goes on
// in the next line.
func TestUnsupported(t *testing.T) {
	for _, in := range []string{
		"if(a; b); then c; fi", "a (b)", "a (b; c)", "(a (b))",
		"a &", "a & b", "a& b", "a&", "a&; b", "a &b", "2>&1 a&", "a 2>&1& b", "for i in a; do b & done",
		"(a &)", "(a & b)", "a 3<<E\nE", "a 0<<E\nE",
		"a <(b c)", "a <(b)", "a > >(b c)", "a 2>(b)",
		"[[ a ]]", "[[ a && b ]]", "a && [[ b ]]", "if [[ a ]]; then b; fi", "a | [[ b ]]", "time [[ a || b ]]",
		"((a))", "((a = 1))", "if ((1 < 2)); then a; fi", "for ((i=0;i<3;i++)); do a; done",
		"case a in b) c;; esac", "case a in", "select a in b; do c; done", "coproc a",
		"function f { a; }", "f() { a; }", "f()\n{\na\n}", "f () { a; }",
		"a=(b c)", "a=(b)", "a+=(b c)", "declare -a a=(b c)", "a=(\nb\n)",
		"a ${b[1]}", "a ${@}", "a ${#@}", "a ${!b}", "a ${b@Q}", "a ${b:=c}", "a ${b=c}", "a ${b^^c}", "a ${1}", "a ${",
		`a "${b[1]}"`, `a "${c:-${b[1]}}"`, "a=${b[1]}", "for i in ${b[@]}; do a; done", "a > ${b[1]}",
		`a $'b\'s'`, `a $'b'`, `a $"b"`,
		// In a substitution.
		"a $((b &) | d)", `a "$(b ${c[1]})"`, "a `b & c`", `a "$(b "$(c &)")"`, "a $((${b[1]} + 1))", "a ${b:-$(c &)}",
	} {
		if _, err := parseScript(in); !errors.Is(err, errUnsupported) {
			t.Errorf("parseScript(%q): %v, want errUnsupported", in, err)
		}
		if incomplete(in) {
			t.Errorf("incomplete(%q): true", in)
		}
	}
	for _, in := range []string{
		"a '(b; c) & <<E ${d:-e}'", `a "(b; c) & <<E [[ ((" '$'`, `a \(b\) \& \<\<E \${d:-e} "\${d:-e}"`,
		"(cd d; a)", "a; (b; c)", "if (a; b); then c; fi", "time (a; b)", "! (a; b)", "{ (a; b); }",
		"a &> f", "a &>> f", "a&>f", "a |& b", "a|&b", "a <<< b", "a<<<b", "a $((b; c) | d)",
		"a <<E\n(b &) [[ ${c[1]}\nE",
		"a # (b; c) & <<E", "a http://h/?a=1&b=2", "a b(1).txt", `a b\ (1)`, "a && b", "a 2>&1", "a >&2",
		"a 2>&1 | b", "a $(b | c) $((1 << 2)) $(((1 + 2) * 3)) $((1 & 2)) `b`", "a ${b} $b $ $? \"$?\"",
		"a [[ case function b", "a '[['", "[ a ]", "a {} {b,c} HEAD^{} @{u}", "a 'b'$", `a "b$"`, "a < b > c",
		"awk '{ print $1 }' b", "a ${b:-c d; (e) & <<E}", `a "${b%.txt}" ${#b} ${b//x/y}`, "a ${b:-'}'}", `a "${b:-it's}"`,
	} {
		if _, err := parseScript(in); err != nil {
			t.Errorf("parseScript(%q): %v", in, err)
		}
	}
}

// An alias that is not supported is refused as a command line is.
func TestUnsupportedAlias(t *testing.T) {
	p := Params{Aliases: map[string]string{"x": "a & b"}}
	_, err := (&instance{}).parse(t.TempDir(), p, "x", nil, noSubst)
	if !errors.Is(err, errUnsupported) {
		t.Errorf("%v, want errUnsupported", err)
	}
}

// A directory alone is "cd" to it, whatever its name has.
func TestIsDirectoryLine(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "a b (x86)"), 0o777); err != nil {
		t.Fatal(err)
	}
	inst := &instance{shellState: shellState{cwd: dir}}
	for line, want := range map[string]bool{
		"./a b (x86)": true, "a b (x86)/": true, filepath.Join(dir, "a b (x86)"): true,
		"a b (x86)": false, "./(a; b)": false, "(a; b)": false,
	} {
		if got := inst.isDirectoryLine(line); got != want {
			t.Errorf("isDirectoryLine(%q) = %v", line, got)
		}
	}
}
