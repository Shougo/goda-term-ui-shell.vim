package shell

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Shougo/goda-term.vim/term"
	"go.ymotongpoo.com/pbt"
)

// The command lines and the words are those of bash: what differs on purpose
// is said (known, and the comments of bashWord).

// findBash is the path of a bash of version 5 or later ("" without one: that
// of macOS is 3.2, and that of MS-Windows has other paths).
func findBash() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	path, err := exec.LookPath("bash")
	if err != nil {
		return ""
	}
	if exec.Command(path, "-c", "((BASH_VERSINFO[0] >= 5))").Run() != nil {
		return ""
	}
	return path
}

// bashLines are command lines with the output of bash, in a directory with
// the files a.txt ("A"), b.txt ("B") and d/x.go. known: the output here, when
// it is not that of bash ("" too: refused, with an error).
var bashLines = []struct {
	line, want string
	known      *string
}{
	// Words.
	{`printf '[%s]' "a\"b" 'c"d' a\'b "\$x" "a\qb" '' "" x""y`, `[a"b][c"d][a'b][$x][a\qb][][][xy]`, nil},
	{"printf '[%s]' a#b # c", "[a#b]", nil},
	{"printf '[%s]' *.txt d/* */ .n* [!a].txt '*.txt' [[:lower:]].go", "[a.txt][b.txt][d/x.go][d/][.n*][b.txt][*.txt][[[:lower:]].go]", nil},
	{"printf '[%s]' http://h/?a=1 HEAD^ @{u} a@{0} {} 100%", "[http://h/?a=1][HEAD^][@{u}][a@{0}][{}][100%]", nil},
	{"printf '[%s]' x{1..3} {a,b}.c", "[x1][x2][x3][a.c][b.c]", nil},
	{"x=a; printf '[%s]' $x{1,2} {$x,b}c ${x}{1,2}", "[bc][a1][a2]", new("[a1][a2][ac][bc][a1][a2]")},
	{"cp a.txt{,.bak}; cat a.txt.bak", "A", nil},
	{`echo "a\tb"`, `a\tb`, new("a\tb")},
	// Variables.
	{"x=1 y=$x; echo $x$y ${x}b $x-b", "11 1b 1-b", nil},
	{"x=; printf '[%s]' a $x b \"$x\" c", "[a][b][][c]", nil},
	{"x='a b'; printf '[%s]' $x", "[a][b]", new("[a b]")},
	{"x='a b'; printf '[%s]' \"$x\"", "[a b]", nil},
	{"x='*.txt'; printf '[%s]' $x ${y:-$x}", "[a.txt][b.txt][a.txt][b.txt]", new("[*.txt][*.txt]")},
	{"x='a*'; y=ab; echo ${y#$x} ${y#\"$x\"} ${y#a*}", "b ab b", new("ab ab b")},
	{"x=a; printf '[%s]' $x* ${y:-*.txt} \"$x*\"", "[a.txt][a.txt][b.txt][a*]", nil},
	{"x=1; x=2 sh -c 'echo $x'; echo $x", "2\n1", nil},
	{"x=1; x=2 echo $x", "1", new("2")},
	{"for f in *.txt; do mv $f ${f%.txt}.md; done; cat a.md b.md", "A\nB", nil},
	{"x=/a/b.tar.gz; echo ${x##*/} ${x%%.*} ${x/b/c} ${#x} ${y:-d} ${x:1:1}", "b.tar.gz /a/b /a/c.tar.gz 11 d a", nil},
	{"x=a; echo ${y:?no y}; echo after", "", nil},
	{"a=(1 2); echo ${a[1]}", "2", new("")},
	// Exit codes.
	{"false; echo $?; true; echo $?; sh -c 'exit 3'; echo $?", "1\n0\n3", nil},
	{"x=$(false); echo $?; x=$(true) || echo no; x=$(false) || echo no", "1\nno", nil},
	{"if x=$(grep z a.txt); then echo yes; else echo no$?; fi", "no1", nil},
	{"false | true && echo yes; true | false || echo $?", "yes\n1", nil},
	{"! false; echo $?; ! true; echo $?", "0\n1", nil},
	{"echo $(false) $?", "1", new("0")},
	{"cd d; echo ${PWD##*/}; cd ..; echo ${OLDPWD##*/}", "d\nd", nil},
	// Substitutions and arithmetic.
	{"printf '[%s]' $(echo a  b) \"$(echo 'a  b')\" x`echo c`", "[a][b][a  b][xc]", nil},
	{"printf '[%s]' $(echo '*.txt')", "[a.txt][b.txt]", new("[*.txt]")},
	{"i=3; echo $((i * 2 + 1)) $(($(echo 4) / 2)) $((010)) $((2 ** 10))", "7 2 8 1024", nil},
	{"echo $(echo a; echo b)", "a b", nil},
	{"echo $(cat < a.txt)", "A", nil},
	// Redirections and pipes.
	{"echo a > o; echo b >> o; cat < o; cat nosuch > o 2>&1; grep -c nosuch o", "a\nb\n1", nil},
	{"sh -c 'echo a >&2' 2>&1 | tr a b; sh -c 'echo a >&2; echo b' 2>&1 >/dev/null | tr a c", "b\nc", nil},
	{"printf 'b\\na\\n' | sort | tr a-z A-Z", "A\nB", nil},
	{"cat <<< a", "a", nil},
	{"echo a &> o; cat o", "a", nil},
	{"{ echo a; echo b; } | wc -c", "4", nil},
	// Compound commands.
	{"for i in 1 2 3; do [ $i = 2 ] && continue; echo $i; done", "1\n3", nil},
	{"i=0; while [ $i -lt 3 ]; do i=$((i + 1)); done; echo $i", "3", nil},
	{"if [ a = b ] || [ a = a ]; then echo yes; fi", "yes", nil},
	{"false && echo a || echo b; true || echo c", "b", nil},
	{"cd d && cat x.go; cd ..; cat a.txt", "X\nA", nil},
	{"echo before; (cd d; cat x.go)", "before\nX", nil},
	{"sleep 0 & echo a", "a", new("")},
	// Redirections and pipes of builtins.
	{"type nosuch 2> /dev/null || echo no; command -v cat > o; grep -c cat o", "no\n1", nil},
	{"cd nosuch 2> /dev/null; echo $?; test a = a > o; echo $?; cat o", "1\n0", nil},
	{"> o; [ -f o ] && echo made; x=1 > o2; echo $x; ls o2", "made\n1\no2", nil},
	{"type cd | tr a-z A-Z", "CD IS A SHELL BUILTIN", nil},
	{"echo a | cd d; cat x.go", "", new("X")},
	{"echo a &> o; cat o; sh -c 'echo b; echo c >&2' &>> o; cat o", "a\na\nb\nc", nil},
	{"sh -c 'echo b; echo c >&2' |& sort -r", "c\nb", nil},
	{"sh -c 'echo b; echo c >&2' > o |& cat; cat o", "b\nc", nil},
	// Variables.
	{"export a=1 b='x y' c; sh -c 'echo $a $b $c'; c=2; sh -c 'echo $c'", "1 x y\n2", nil},
	{"d=1; sh -c 'echo \"[$d]\"'; export d; sh -c 'echo \"[$d]\"'", "[]\n[1]", nil},
	{"export p=~/b:~/c q=$(echo a  b) r='*'; echo $p; echo \"$q\" \"$r\"", "//b://c\na b *", nil},
	{"a=1; unset a; echo \"[$a]\"; export b=2; unset b; sh -c 'echo \"[$b]\"'; unset HOME; sh -c 'echo \"[$HOME]\"'", "[]\n[]\n[]", nil},
	{"unset HOME; HOME=/x; sh -c 'echo \"[$HOME]\"'; export HOME; sh -c 'echo \"[$HOME]\"'", "[]\n[/x]", nil},
	{"export 1a=2 b=3 2> /dev/null; echo $? $b", "1 3", nil},
	{"printf '#!/bin/sh\\necho tool $1\\n' > d/tool; chmod +x d/tool; export PATH=$PWD/d:$PATH; tool a; ./d/tool b; (cd d; ./tool c)", "tool a\ntool b\ntool c", nil},
	{"printf '#!/bin/sh\\necho tool $1\\n' > d/tool; chmod +x d/tool; PATH=$PWD/d:$PATH tool a; command -v tool || echo no", "tool a\nno", nil},
	// Subshells.
	{"echo before; (cd d; cat x.go); cat a.txt", "before\nX\nA", nil},
	{"x=1; (x=2; echo $x; export y=3; sh -c 'echo $y'); echo $x \"[$y]\"", "2\n3\n1 []", nil},
	{"(exit 3); echo $?; (exit 3; echo no) || echo $?; (false); echo $?", "3\n3\n1", nil},
	{"(cd nosuch 2> /dev/null || exit 1; echo no); echo $?", "1", nil},
	{"(echo a; (echo b; echo c) | tr a-z A-Z) | sort -r", "a\nC\nB", nil},
	{"( (echo a) ); (echo b) > o; cat o; (cat; echo c) < a.txt", "a\nb\nA\nc", nil},
	{"for i in 1 2; do (echo $i; exit 1); done; echo $?", "1\n2\n1", nil},
	{"if (cd d && [ -f x.go ]); then echo yes; fi", "yes", nil},
	{"! (exit 1); echo $?", "0", nil},
	{"(echo ${y:?no y} 2> /dev/null; echo no); echo after", "after", nil},
	{"if exit 3; then echo a; fi", "", nil},
	{"(if exit 3; then echo a; fi); echo $?; (! exit 3); echo $?; x=$(! exit 3); echo $?", "3\n3\n3", nil},
	{"(while exit 3; do echo a; done); echo $?; (false || { exit 3; } && echo a) | cat; echo $?", "3\n0", nil},
	// Substitutions.
	{"echo $(echo a; echo b) \"$(echo a; false)\" $?", "a b a 1", new("a b a 0")},
	{"echo $(cd d && ls) $(ls d | wc -l); cat a.txt", "x.go 1\nA", nil},
	{"x=$(echo a; exit 3); echo $x $?; x=$(false; true); echo $?", "a 3\n0", nil},
	{"echo $(for i in a b; do echo $i; done | tr a-z A-Z)", "A B", nil},
	{"echo $(x=5; echo $x)[$x] $(echo $(echo a; echo b) c)", "5[] a b c", nil},
	{"echo $(type -t cd; [ a = b ] || echo no) $( (echo a; echo b) | wc -l)", "builtin no 2", nil},
	{"echo \"$(if true; then echo \"a  b\"; fi)\" `echo a; echo b`", "a  b a b", nil},
	{"echo $(nosuch 2> /dev/null || echo b)", "b", nil},
	{"echo $((1 + $(echo 1; echo 2 > /dev/null)))", "2", nil},
	{"echo $(<a.txt)b \"$(< b.txt)\" $(echo c; < a.txt)", "Ab B c", nil},
	{"echo $({ echo a; } < nosuch; echo b) 2> /dev/null", "b", nil},
	// Compound commands with redirections and pipes.
	{"for i in b a; do echo $i; done | sort; echo $?", "a\nb\n0", nil},
	{"for i in b a; do echo $i; done > o; cat o; for i in c; do echo $i; done >> o; wc -l < o", "b\na\n3", nil},
	{"{ echo a; sh -c 'echo b >&2'; } 2>&1 | tr a-z A-Z", "A\nB", nil},
	{"{ echo a; sh -c 'echo b >&2'; } |& sort -r", "b\na", nil},
	{"{ echo a; sh -c 'echo b >&2'; } &> o; cat o", "a\nb", nil},
	{"{ echo a; echo b >&2; } 2> /dev/null; { echo a >&2; } 2>&1 | tr a b", "a\nb", nil},
	{"if true; then echo a; fi | while read x; do echo \"[$x]\"; done | tr a b", "[b]", nil},
	{"while read x y; do echo \"$y,$x\"; done < a.txt; printf 'a b c\\n\\\\x\\n' | while read x y; do echo \"$y,$x\"; done", ",A\nb c,a\n,x", nil},
	{"printf ' a  b \\\\\\\\ \\nc' | while IFS= read -r l || [ -n \"$l\" ]; do echo \"[$l]\"; done", "[ a  b \\\\ ]\n[c]", nil},
	{"printf 'a:b::c:\\n' | while IFS=: read a b c; do echo \"$a|$b|$c\"; done; printf 'a:b::\\n' | { IFS=: read a b c; echo \"$a|$b|$c\"; }", "a|b|:c:\na|b|", nil},
	{"printf 'a\\0b c\\0' | while IFS= read -r -d '' f; do echo \"<$f>\"; done", "<a>\n<b c>", nil},
	{"printf 'x\\ny\\n' | { read a; read b; echo $b$a; read c; echo $?; cat; }", "yx\n1", nil},
	{"printf '1\\n2\\n3\\n' | { read a; cat; }", "2\n3", nil},
	{"ls *.txt | while read f; do [ $f = a.txt ] && continue; echo $f; done | cat | cat", "b.txt", nil},
	{"echo a | { cat; echo b; } | { cat; echo c; } | (cat; echo d)", "a\nb\nc\nd", nil},
	{"echo a | for i in 1 2; do cat; echo $i; done", "a\n1\n2", nil},
	{"{ echo a; exit 2; echo b; } | cat; echo $?", "a\n0", nil},
	{"echo a | (cat; exit 3); echo $?; (exit 3) | true; echo $?", "a\n3\n0", nil},
	{"for i in 1 2 3; do echo $i; [ $i = 2 ] && break; done | tail -1", "2", nil},
	{"i=0; while [ $i -lt 2000 ]; do i=$((i + 1)); type -t cd; done | wc -l", "2000", nil},
	{"{ { echo a; } | cat; } > o; cat o", "a", nil},
	{"find . -name '*.txt' | sort | while read f; do basename $f; done", "a.txt\nb.txt", nil},
	{"true | while read x; do echo no; done; echo $?", "0", nil},
	{"x=$(printf 'a\\nb\\n' | while read l; do echo \"<$l>\"; done); echo \"$x\"", "<a>\n<b>", nil},
	// Here-documents.
	{"cat <<E\na $((1 + 1))\n  b\nE\necho c", "a 2\n  b\nc", nil},
	{"x=1; cat <<E | tr a b\na \"$x\" 'y' \\ \\$x \n ${x:-z} $(echo \"q  r\") `echo s`\nE", "b \"1\" 'y' \\ $x \n 1 q  r s", nil},
	{"cat <<'E'\nit's $x \\ `a`\nE", "it's $x \\ `a`", nil},
	{"cat <<-E\n\ta\n\t\tb\n\tE", "a\nb", nil},
	{"cat <<E\nE\ncat <<E; echo b\na\nE", "a\nb", nil},
	{"cat <<A - <<B\na\nA\nb\nB", "b", nil},
	{"while read x; do echo \"[$x]\"; done <<E\na\nb\nE", "[a]\n[b]", nil},
	{"(cat; echo c) <<E | sort -r\na\nE", "c\na", nil},
	{"echo \"$(cat <<'E'\nit's (a\nE\n)\" b", "it's (a b", nil},
	{"cat <<E > o && cat o\nx\\\ny\nE", "xy", nil},
	{"cat <<E\n\"a\" '$(echo 'b)')'\nE", "\"a\" 'b)'", nil},
	{"if true; then cat <<E\na\nE\nfi; cat <<\"F G\"\nb\nF G", "a\nb", nil},
	{"cat <<< a; cat <<<\"a  b\"; x='c  d'; tr a-z A-Z <<< $x; cat <<< 'it'\"'s\"", "a\na  b\nC  D\nit's", nil},
	{"for i in 1 2; do cat; done <<< a; read a b <<< \"1 2 3\"; echo \"$b,$a\"", "a\n2 3,1", nil},
	// Refused.
	{"case a in a) echo a;; esac", "a", new("")},
}

// bashHost is the editor of a shell whose commands run: it keeps their
// output.
type bashHost struct {
	fakeHost
	mu    sync.Mutex
	lines []string
}

func (h *bashHost) Call(ctx context.Context, fn string, args ...any) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch fn {
	case "exepath":
		path, _ := exec.LookPath(args[0].(string))
		return path, nil
	case "goda_term#ui#shell#_running":
		if n := len(h.lines); n == 0 || h.lines[n-1] != "" {
			h.lines = append(h.lines, "")
		}
		return float64(len(h.lines)), nil
	case "goda_term#ui#shell#_append":
		if n := len(h.lines); n > 0 && h.lines[n-1] == "" {
			h.lines = h.lines[:n-1]
		}
		h.lines = append(h.lines, args[1].([]string)...)
		return nil, nil
	case "goda_term#ui#shell#_flush":
		h.lines = append(h.lines[:args[1].(int)-1], args[2].([]string)...)
		return float64(0), nil
	}
	return h.fakeHost.Call(ctx, fn, args...)
}

// bashFiles makes the directory of bashLines.
func bashFiles(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"a.txt": "A\n", "b.txt": "B\n", "d/x.go": "X\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The output of a command line is that of bash, as the table says it, and as
// the bash there (if any) writes it.
func TestLinesAsBash(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the commands of Linux")
	}
	bash := findBash()
	environ := map[string]string{"PATH": os.Getenv("PATH"), "LC_ALL": "C.UTF-8", "HOME": "/"}
	for _, c := range bashLines {
		t.Run(c.line, func(t *testing.T) {
			t.Parallel()
			if bash != "" {
				cmd := exec.Command(bash, "-c", c.line)
				cmd.Dir, cmd.Env = bashFiles(t), commandEnv(environ, nil)
				out, _ := cmd.Output()
				if got := strings.TrimSuffix(string(out), "\n"); got != c.want {
					t.Errorf("bash: %q, the table: %q", got, c.want)
				}
			}
			want := c.want
			if c.known != nil {
				want = *c.known
			}
			h := &bashHost{}
			script, err := parseScript(c.line)
			if err == nil {
				inst := &instance{bufnr: 1, shellState: shellState{cwd: bashFiles(t)}}
				in := newInterp(inst, h, term.Args{}, DefaultParams(), environ)
				inst.interp = in
				in.run(script)
			}
			lines := slices.DeleteFunc(h.lines, func(l string) bool { return l == "" })
			if got := strings.Join(lines, "\n"); got != want {
				t.Errorf("%q, want %q (%v %q)", got, want, err, h.messages)
			}
		})
	}
}

// bashVars are the variables of TestPBTWordsAsBash.
var bashVars = map[string]string{
	"x": "a/b.c/a.b", "e": "", "s": "a b", "p": "*", "w": "aあbB", "q": "[a-b]?",
}

// bashWord is a word of the expansions that both have: of variables (but
// "$NAME" with blanks out of quotes, that bash alone splits), and of braces.
func bashWord() pbt.Gen[string] {
	// Text, out of the quotes and in them.
	text := pbt.SampledFrom([]string{"a", "b", ".", "/", "*", "?", "[ab]", "[!a]", "あ", "B", "-", ":", "1", "#", "%"})
	// ("$x{a,b}" is "$xa" and "$xb" in bash alone.)
	value := pbt.SampledFrom([]string{"${x}", "${e}", "${w}", "${p}", "${nosuch}", "$((1 + 1))"})
	name := pbt.SampledFrom([]string{"x", "x", "e", "w", "p", "q", "nosuch"})
	join := func(g pbt.Gen[string], n int) pbt.Gen[string] {
		return pbt.Map(pbt.SliceOfN(g, 0, n), func(s []string) string { return strings.Join(s, "") })
	}
	// (Not empty: bash takes the "#" of "${NAME/''#a}" as that of "/#".)
	single := pbt.Map(pbt.SliceOfN(pbt.Frequency(pbt.W(3, text), pbt.W(1, pbt.SampledFrom([]string{"}", "{", "$x", "\""}))), 1, 3),
		func(s []string) string { return "'" + strings.Join(s, "") + "'" })
	escaped := pbt.SampledFrom([]string{`\}`, `\*`, `\/`, `\$`, `\"`, `\\`})
	param := func(word, pattern pbt.Gen[string]) pbt.Gen[string] {
		op := pbt.SampledFrom([]string{":-", "-", ":+", "+"})
		trim := pbt.SampledFrom([]string{"#", "##", "%", "%%"})
		change := pbt.SampledFrom([]string{"/", "//", "/#", "/%"})
		return pbt.OneOf(
			pbt.Bind(name, func(n string) pbt.Gen[string] {
				return pbt.OneOf(
					pbt.SampledFrom([]string{"${#" + n + "}", "${" + n + "^^}", "${" + n + "^}", "${" + n + ",,}", "${" + n + ",}",
						"${" + n + ":1}", "${" + n + ":1:2}", "${" + n + ": -2}", "${" + n + ": -3:-1}", "${" + n + "::1}"}),
					pbt.Bind(op, func(o string) pbt.Gen[string] {
						return pbt.Map(word, func(w string) string { return "${" + n + o + w + "}" })
					}),
					pbt.Bind(trim, func(o string) pbt.Gen[string] {
						return pbt.Map(pattern, func(w string) string { return "${" + n + o + w + "}" })
					}),
					pbt.Bind(change, func(o string) pbt.Gen[string] {
						return pbt.Bind(pattern, func(w string) pbt.Gen[string] {
							if w == "" || o == "/" && w[0] == '/' {
								// (What is after it would be in it.)
								w = "a" + w
							}
							return pbt.Map(word, func(r string) string { return "${" + n + o + w + "/" + r + "}" })
						})
					}))
			}))
	}
	quoted := pbt.Map(join(pbt.OneOf(text, value), 2), func(s string) string { return `"` + s + `"` })
	// (In a pattern, the globs of a value out of quotes are those of bash alone.)
	pattern := func(more ...pbt.Gen[string]) pbt.Gen[string] {
		return join(pbt.OneOf(append(more, text, text, escaped, quoted, pbt.SampledFrom([]string{"${x}", "${w}", "${e}", "${nosuch}"}))...), 3)
	}
	inner := func(part pbt.Gen[string]) pbt.Gen[string] {
		return join(pbt.Frequency(pbt.W(4, part), pbt.W(1, param(join(part, 3), pattern())), pbt.W(1, quoted)), 3)
	}
	// (In double quotes, bash pairs the "'" of "${NAME:-it's}": here, they are
	// characters, as in zsh.)
	part := pbt.Frequency(pbt.W(5, text), pbt.W(2, value), pbt.W(1, escaped))
	quotedPart := pbt.Frequency(pbt.W(7, part), pbt.W(1, single))
	double := pbt.Map(join(pbt.Frequency(pbt.W(3, text), pbt.W(2, value), pbt.W(3, param(inner(part), pattern())),
		pbt.W(1, pbt.SampledFrom([]string{" ", "'", "$s", "${s#a}", `\$`, `\"`}))), 4),
		func(s string) string { return `"` + s + `"` })
	sequence := pbt.Map(pbt.SliceOfN(pbt.SampledFrom([]string{"1", "3", "-2", "007", "-01", "10", "a", "e", "0"}), 2, 3),
		func(s []string) string { return "{" + strings.Join(s, "..") + "}" })
	return join(pbt.Frequency(pbt.W(3, pbt.SampledFrom([]string{"{", "}", ","})), pbt.W(1, sequence), pbt.W(2, text), pbt.W(1, value), pbt.W(3, param(inner(quotedPart), pattern(single))), pbt.W(2, double), pbt.W(1, single)), 7)
}

// emptyAnchor is a pattern with an empty word before a "#" or a "%": bash
// takes it as that of "/#" and "/%".
var emptyAnchor = regexp.MustCompile(`/["$][^#%]*[#%]`)

// fileGlob: w is a glob that matches files out of the directory.
func fileGlob(w string) bool {
	return strings.ContainsAny(w, "*?[") && (strings.HasPrefix(w, "/") || strings.Contains(w, ".."))
}

// The words of any expansion are those of bash (in an empty directory). Its
// words are the same each time, not to fail now and then for an oddity of
// bash: "-pbt.seed=2 -pbt.checks=10000" looks for others.
func TestPBTWordsAsBash(t *testing.T) {
	bash := findBash()
	if bash == "" {
		t.Skip("no bash 5")
	}
	dir := t.TempDir()
	env := []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C.UTF-8"}
	for k, v := range bashVars {
		env = append(env, k+"="+v)
	}
	getenv := func(name string) (string, bool) { v, ok := bashVars[name]; return v, ok }
	var opts []pbt.Option
	if f := flag.Lookup("pbt.seed"); f != nil && f.Value.String() == "0" {
		opts = append(opts, pbt.Seed(1))
	}
	pbt.Check(t, func(t *pbt.T) {
		line := "p " + bashWord().Draw(t, "word")
		if emptyAnchor.MatchString(line) {
			return
		}
		cmd := exec.Command(bash, "-fc", "p() { [ $# = 0 ] || printf '%s\\0' \"$@\"; }\n"+line)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.Output()
		if err != nil {
			// Not a command line of bash.
			return
		}
		want := []string{"p"}
		if len(out) > 0 {
			want = append(want, strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")...)
		}
		if slices.ContainsFunc(want, fileGlob) {
			return
		}
		if _, err := parseScript(line); err != nil {
			t.Fatalf("%s: %v, bash: %q", line, err, want)
		}
		// (Without its comment.)
		items, err := splitList(line)
		if err != nil {
			t.Fatalf("%s: %v, bash: %q", line, err, want)
		}
		got, err := parseCommandLine(dir, items[0].line, getenv, nil)
		if err != nil || !slices.Equal(got.args, want) {
			t.Fatalf("%s: %q %v, bash: %q", line, got.args, err, want)
		}
	}, opts...)
}

// bashScript is a list of commands of depth levels of compound commands,
// with their pipes, redirections and substitutions.
// (Not what differs on purpose: "$(nosuchcommand)" is an error, and any
// whose last command cannot run, and a "break"
// out of a loop fails.)
func bashScript(depth int) pbt.Gen[string] {
	one := pbt.SampledFrom([]string{"echo a", `echo "$x-$y"`, `echo "$(pwd | sed 's,.*/,,' | grep -x d)"`, "x=1", "x=$y$x", "y=b", "true", "false", "cat",
		"echo e >&2", "read x", "read -r x y", "export x", "export y=c", "unset x", `sh -c 'echo "[$x$y]"; exit 3'`, "echo $?",
		"exit 2", "(exit 4)", "cd d 2> /dev/null", "cd .", "cat a.txt", "ls", "cat <<< $x", `test "$x"`, "[ -f a.txt ]", "type -t cd",
		"cat <<E\n$x \"b  c\" $((1 + 1))\nE\n", "wc -l"})
	if depth == 0 {
		return one
	}
	list := pbt.Map(pbt.SliceOfN(bashScript(depth-1), 1, 3), func(s []string) string { return strings.Join(s, "\n") })
	format := func(f string) pbt.Gen[string] {
		n := strings.Count(f, "%s")
		return pbt.Map(pbt.SliceOfN(list, n, n), func(s []string) string {
			args := make([]any, n)
			for i := range s {
				args[i] = s[i]
			}
			return fmt.Sprintf(f, args...)
		})
	}
	compound := pbt.OneOf(format("{ %s\n}"), format("( %s\n)"), format("for x in 1 2; do %s\ndone"), format("if %s\nthen %s\nelse %s\nfi"),
		format("while read y; do %s\ndone"), format("for i in 1 2; do %s\n{ %s\n} && break\n%s\ndone"),
		format("for i in 1 2; do for j in 1 2; do { %s\n} && continue 2\n%s\ndone\n%s\ndone"))
	// (Not "{ a; } > o < o": that depends on which is first.)
	redirected := pbt.Bind(compound, func(c string) pbt.Gen[string] {
		return pbt.Map(pbt.SampledFrom([]string{"", "", " 2>&1", " >&2", " > o; cat o", " < a.txt", " &> o; cat o", " 2>> o", " <<< b"}),
			func(r string) string { return c + r })
	})
	return pbt.Frequency(pbt.W(3, one), pbt.W(4, redirected),
		pbt.W(2, pbt.Map(pbt.SliceOfN(pbt.OneOf(compound, one), 2, 3), func(s []string) string {
			// (An assignment or "exit" alone is not a part of one here.)
			for i := range s {
				if !strings.ContainsAny(s[i][:1], "{(fiw") {
					s[i] = "{ " + s[i] + "\n}"
				}
				if i > 0 {
					// (What is written to a part that has ended is an error in
					// bash or not, for "echo" is not a command there.)
					s[i] = "{ " + s[i] + "\nz=$?; cat > /dev/null; (exit $z); }"
				}
			}
			return strings.Join(s, " | ")
		})),
		pbt.W(1, format("echo $(%s\n(exit $?))")), pbt.W(1, format("x=$(%s\n(exit $?))")), pbt.W(1, format("! { %s\n}")),
		pbt.W(1, format("{ %s\n} && { %s\n}")), pbt.W(1, format("{ %s\n} || ( %s\n)")), pbt.W(1, format("{ %s\n} |& cat")))
}

// commandPaths are the paths of commands, in their errors.
var commandPaths = regexp.MustCompile(`/[a-z/]*/([a-z]+):`)

// The output of any compound commands is that of bash.
func TestPBTScriptsAsBash(t *testing.T) {
	bash := findBash()
	if bash == "" || runtime.GOOS != "linux" {
		t.Skip("no bash 5")
	}
	environ := map[string]string{"PATH": os.Getenv("PATH"), "LC_ALL": "C.UTF-8", "HOME": "/"}
	var opts []pbt.Option
	if f := flag.Lookup("pbt.seed"); f != nil && f.Value.String() == "0" {
		opts = append(opts, pbt.Seed(1))
	}
	outer := t
	pbt.Check(t, func(t *pbt.T) {
		line := "( " + bashScript(2).Draw(t, "script") + "\n) < a.txt > out 2> /dev/null; echo \"= $?\"; cat out"
		// (But the errors of the shell, in words of its own. The commands run
		// by their paths.)
		lines := func(l []string) string {
			return commandPaths.ReplaceAllString(strings.Join(slices.DeleteFunc(l, func(l string) bool {
				return l == "" || strings.Contains(l, ": line ") || strings.HasPrefix(l, errorPrefix)
			}), "\n"), "$1:")
		}
		// (Several times: what a command writes to a pipe nobody reads may
		// end it, or not.)
		var got, want string
		for range 5 {
			// (As here, the last part of a pipe is not a subshell.)
			cmd := exec.Command(bash, "-c", "shopt -s lastpipe\n"+line)
			cmd.Dir, cmd.Env = bashFiles(outer), commandEnv(environ, nil)
			out, _ := cmd.Output()
			want = lines(strings.Split(string(out), "\n"))
			script, err := parseScript(line)
			if err != nil {
				t.Fatalf("%s\n%v", line, err)
			}
			h := &bashHost{}
			inst := &instance{bufnr: 1, shellState: shellState{cwd: bashFiles(outer)}}
			in := newInterp(inst, h, term.Args{}, DefaultParams(), environ)
			inst.interp = in
			in.run(script)
			got = lines(h.lines)
			if got == want || strings.Contains(want, "\x00") {
				// (A file made empty as it is written has NULs, which the
				// terminal does not show.)
				return
			}
		}
		if strings.Contains(line, "echo e >&2") && strings.Contains(line, " | ") {
			// (The parts of a pipe write their errors in any order.)
			sorted := func(s string) string { return strings.Join(slices.Sorted(strings.SplitSeq(s, "\n")), "\n") }
			if sorted(got) == sorted(want) {
				return
			}
		}
		t.Fatalf("%s\n%q, bash: %q", line, got, want)
	}, opts...)
}
