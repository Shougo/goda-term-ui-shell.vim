package shell

import (
	"context"
	"flag"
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
	{"echo $(echo a; echo b)", "a b", new("")},
	{"echo $(cat < a.txt)", "A", nil},
	// Redirections and pipes.
	{"echo a > o; echo b >> o; cat < o; cat nosuch > o 2>&1; grep -c nosuch o", "a\nb\n1", nil},
	{"sh -c 'echo a >&2' 2>&1 | tr a b; sh -c 'echo a >&2; echo b' 2>&1 >/dev/null | tr a c", "b\nc", nil},
	{"printf 'b\\na\\n' | sort | tr a-z A-Z", "A\nB", nil},
	{"cat <<< a", "a", new("")},
	{"echo a &> o; cat o", "a", new("")},
	{"{ echo a; echo b; } | wc -c", "4", new("")},
	// Compound commands.
	{"for i in 1 2 3; do [ $i = 2 ] && continue; echo $i; done", "1\n3", nil},
	{"i=0; while [ $i -lt 3 ]; do i=$((i + 1)); done; echo $i", "3", nil},
	{"if [ a = b ] || [ a = a ]; then echo yes; fi", "yes", nil},
	{"false && echo a || echo b; true || echo c", "b", nil},
	{"cd d && cat x.go; cd ..; cat a.txt", "X\nA", nil},
	{"echo before; (cd d; cat x.go)", "before\nX", new("")},
	{"sleep 0 & echo a", "a", new("")},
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
				inst := &instance{bufnr: 1, cwd: bashFiles(t)}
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
