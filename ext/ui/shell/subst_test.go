package shell

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"
)

// fakeSubst is the output of the commands of outputs, and the commands run.
func fakeSubst(outputs map[string]string, ran *[]string) substFunc {
	return func(line string) (string, error) {
		*ran = append(*ran, line)
		out, ok := outputs[line]
		if !ok {
			return "", errors.New("no command " + line)
		}
		return out, nil
	}
}

// A substitution is one word with its spaces and operators: "/proc/$(pgrep
// -n dtty)/smaps" is one file, not "/proc/$(pgrep".
func TestSubstitutionWords(t *testing.T) {
	line := `awk '/^Pss:/ {s+=$2} END {print s}' /proc/$(pgrep -n dtty)/smaps | sort -rn | head -15`
	if got, err := splitList(line); err != nil || !slices.Equal(got, []listItem{{line, ""}}) {
		t.Errorf("splitList: %q %v", got, err)
	}
	if got, err := splitArgs(`a $(b c | d; e && f) "x $(g "h i") y" $(j $(k ')'))`); err != nil ||
		!slices.Equal(got, []string{"a", "$(b c | d; e && f)", `x $(g "h i") y`, "$(j $(k ')'))"}) {
		t.Errorf("splitArgs: %q %v", got, err)
	}
	var ran []string
	stages, err := parsePipeline(t.TempDir(), line, func(string) (string, bool) { return "", false },
		fakeSubst(map[string]string{"pgrep -n dtty": "1234\n"}, &ran))
	if err != nil || len(stages) != 3 {
		t.Fatalf("parsePipeline: %v %v", stages, err)
	}
	if want := []string{"awk", `/^Pss:/ {s+=$2} END {print s}`, "/proc/1234/smaps"}; !slices.Equal(stages[0].args, want) {
		t.Errorf("args: %q, want %q", stages[0].args, want)
	}
	if !slices.Equal(ran, []string{"pgrep -n dtty"}) {
		t.Errorf("ran: %q", ran)
	}
}

// Its output is in the words: split out of quotes, one in double quotes,
// none in single quotes; its new lines at the end removed.
func TestSubstitutionExpand(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "a.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"HOME": tmp, "V": "v", "V2": "2"}
	getenv := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	outputs := map[string]string{
		"one": "1\n", "two": "a  b\n\n", "space": " x ", "none": "", "blank": " \n", "glob": "*.txt",
		"tilde": "~", "var": "$V", "nested `one`": "n1", "echo `one`": "e1", "echo $V \\x": "eV",
		"(paren) | x": "p", "nested $(one)": "n1", " nested ": "nested", "cr": "w\r\n",
	}
	for _, tc := range []struct {
		in   string
		env  map[string]string
		args []string
	}{
		{"echo $(one)", map[string]string{}, []string{"echo", "1"}},
		{"echo $(two)", map[string]string{}, []string{"echo", "a", "b"}},
		{`echo "$(two)"`, map[string]string{}, []string{"echo", "a  b"}},
		{`echo '$(two)'`, map[string]string{}, []string{"echo", "$(two)"}},
		{`echo \$(two)`, map[string]string{}, []string{"echo", "$(two)"}},
		{"echo x$(two)y", map[string]string{}, []string{"echo", "xa", "by"}},
		{"echo x$(space)y", map[string]string{}, []string{"echo", "x", "x", "y"}},
		{"echo x$(blank)y", map[string]string{}, []string{"echo", "x", "y"}},
		{"echo $(none) $(blank) z", map[string]string{}, []string{"echo", "z"}},
		{`echo "$(none)" x$(none)`, map[string]string{}, []string{"echo", "", "x"}},
		// Its output is no glob, no "~" and no variable.
		{"echo $(glob) $(tilde) $(var)", map[string]string{}, []string{"echo", "*.txt", "~", "$V"}},
		{"echo $(nested $(one))", map[string]string{}, []string{"echo", "n1"}},
		{"echo $( nested )", map[string]string{}, []string{"echo", "nested"}},
		{"echo $(cr)", map[string]string{}, []string{"echo", "w"}},
		// An assignment: one word.
		{"A=$(two) B=x$(one) cmd", map[string]string{"A": "a  b", "B": "x1"}, []string{"cmd"}},
		{"$(one) arg", map[string]string{}, []string{"1", "arg"}},
		// Backquotes: "\\`", "\\\\" and "\\$" are those characters in them.
		{"echo `one` x`two`y \"`two`\"", map[string]string{}, []string{"echo", "1", "xa", "by", "a  b"}},
		{"echo `nested \\`one\\``", map[string]string{}, []string{"echo", "n1"}},
		{"echo $(echo `one`) `echo \\$V \\\\x`", map[string]string{}, []string{"echo", "e1", "eV"}},
		{"echo '`one`' \\`one\\`", map[string]string{}, []string{"echo", "`one`", "`one`"}},
		// Arithmetic: a word of its value.
		{"echo $((1 + 2 * 3)) x$(( (1+2)*3 ))y \"$((V2 - 1))\" $(($V2 ** 3))", map[string]string{},
			[]string{"echo", "7", "x9y", "1", "8"}},
		{"A=$((V2 << 2)) cmd", map[string]string{"A": "8"}, []string{"cmd"}},
		// Not "$((...))": a substitution of a command in parentheses.
		{"echo $((paren) | x)", map[string]string{}, []string{"echo", "p"}},
	} {
		var ran []string
		p, err := parseCommandLine(tmp, tc.in, getenv, fakeSubst(outputs, &ran))
		if err != nil || !reflect.DeepEqual(p.env, tc.env) || !reflect.DeepEqual(p.args, tc.args) {
			t.Errorf("%s: %q %q %v", tc.in, p.env, p.args, err)
		}
	}
	// A redirection to its output: one file.
	var ran []string
	p, err := parseCommandLine(tmp, "cmd > $(one).log", getenv, fakeSubst(outputs, &ran))
	if err != nil || len(p.redirs) != 1 || p.redirs[0].path != filepath.Join(tmp, "1.log") {
		t.Errorf("redirection: %v %v", p.redirs, err)
	}
	if _, err := parseCommandLine(tmp, "cmd > $(two)", getenv, fakeSubst(outputs, &ran)); !errors.Is(err, errAmbiguous) {
		t.Errorf("two files: %v", err)
	}
	// Errors.
	if _, err := parseCommandLine(tmp, "echo $(nothere)", getenv, fakeSubst(outputs, &ran)); err == nil {
		t.Error("a command that fails: no error")
	}
	if _, err := parseCommandLine(tmp, "echo $(one)", getenv, nil); !errors.Is(err, errNoSubst) {
		t.Errorf("no subst: %v", err)
	}
	if _, err := parseCommandLine(tmp, "echo $((1 / 0))", getenv, fakeSubst(outputs, &ran)); !errors.Is(err, errArithmetic) {
		t.Errorf("arithmetic: %v", err)
	}
	for in, want := range map[string]error{
		"echo $(one": errUnclosedSubst, `echo "$(one"`: errUnclosedSubst, "echo $(one ')'": errUnclosedSubst,
		"echo $((1 + 2)": errUnclosedSubst, "echo `one": errUnclosedBackquote, "echo \"`one\"": errUnclosedBackquote,
		"echo `one \\`": errUnclosedBackquote,
	} {
		if _, err := splitList(in); !errors.Is(err, want) {
			t.Errorf("splitList(%q): %v", in, err)
		}
		if _, err := splitArgs(in); !errors.Is(err, want) {
			t.Errorf("splitArgs(%q): %v", in, err)
		}
		if !incomplete(in) {
			t.Errorf("incomplete(%q): false", in)
		}
	}
	// A new line in it: no second command.
	if got, err := splitList("echo $(a\nb) c"); err != nil || len(got) != 1 {
		t.Errorf("new line in it: %q %v", got, err)
	}
}

// runCaptured runs a pipe without a terminal: its output, its error.
func TestRunCaptured(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX commands")
	}
	// (Its real path: pwd says "/private/var/..." of "/var/..." on macOS.)
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	getenv := func(string) (string, bool) { return "", false }
	run := func(line string) (string, string, int, error) {
		t.Helper()
		stages, err := parsePipeline(cwd, line, getenv, nil)
		if err != nil {
			t.Fatal(err)
		}
		paths := make([]string, len(stages))
		for i, c := range stages {
			if paths[i], err = exec.LookPath(c.args[0]); err != nil {
				t.Skip(err)
			}
		}
		return runCaptured(context.Background(), cwd, stages, paths, map[string]string{"PATH": os.Getenv("PATH")})
	}
	for _, tc := range []struct {
		in, out, err string
		code         int
	}{
		{"printf 'a b\n'", "a b\n", "", 0},
		{"printf 'x\ny\n' | tr a-z A-Z | sort -r", "Y\nX\n", "", 0},
		{"sh -c 'echo out; echo err >&2'", "out\n", "err\n", 0},
		{"sh -c 'echo err >&2' 2>&1", "err\n", "", 0},
		{"A=1 sh -c 'echo $A; exit 3'", "1\n", "", 3},
		{"pwd", cwd + "\n", "", 0},
		{"cat", "", "", 0},
		{"printf x > file", "", "", 0},
		{"cat < file", "x", "", 0},
		{"false | true", "", "", 0},
		{"true | false", "", "", 1},
	} {
		out, errOut, code, err := run(tc.in)
		if err != nil || out != tc.out || errOut != tc.err || code != tc.code {
			t.Errorf("%s: %q %q %d %v", tc.in, out, errOut, code, err)
		}
	}
	// Stopped: its commands too, and those they started.
	for _, in := range []string{"sleep 10", "sh -c 'sleep 10; echo no'", "sh -c 'sleep 10 & wait'", "sleep 10 | cat"} {
		stages, err := parsePipeline(cwd, in, getenv, nil)
		if err != nil {
			t.Fatal(err)
		}
		paths := make([]string, len(stages))
		for i, c := range stages {
			if paths[i], err = exec.LookPath(c.args[0]); err != nil {
				t.Skip(err)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		start := time.Now()
		out, _, _, err := runCaptured(ctx, cwd, stages, paths, map[string]string{"PATH": os.Getenv("PATH")})
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || out != "" || time.Since(start) > 5*time.Second {
			t.Errorf("%s stopped: %q %v in %v", in, out, err, time.Since(start))
		}
	}
	if _, _, _, err := runCaptured(context.Background(), cwd, []parsed{{args: []string{"x"}}},
		[]string{filepath.Join(cwd, "nothere")}, nil); err == nil {
		t.Error("no command: no error")
	}
}

func TestEvalArith(t *testing.T) {
	env := map[string]string{"N": "6", "E": "", "X": "N * 2", "BAD": "a b", "LOOP": "LOOP"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	for in, want := range map[string]int64{
		"1 + 2 * 3": 7, "(1 + 2) * 3": 9, "7 / 2": 3, "-7 / 2": -3, "7 % 3": 1, "-2 ** 2": 4, "2 ** 3 ** 2": 512,
		"2 ** 0": 1, "1 << 4 >> 2": 4, "5 & 3 | 8 ^ 1": 9, "~0": -1, "!0 + !5": 1, "-N": -6, "+N": 6,
		"1 < 2 && 2 <= 2 && 3 > 2 && 3 >= 3 && 1 == 1 && 1 != 2": 1, "0 || 0": 0, "2 || 0": 1,
		"N > 5 ? 10 : 20": 10, "0 ? 1 : 0 ? 2 : 3": 3, "N": 6, "$N + 1": 7, "${N}0": 60, "E + 1": 1,
		"UNSET": 0, "X + 1": 13, "0x1f": 31, "010": 8, "2#101": 5, "16#ff": 255, " 1 ": 1,
		"3 ** 40": 12157665459056928801 - 1<<64, "1 ** 0x7fffffffffffffff": 1, "-1 ** 0x7fffffffffffffff": -1,
		"2 ** 0x7fffffffffffffff": 0, "0xb": 11, "0XB": 11, "16#ab": 171, "16#AB": 171, "25#o": 24, "36#Bo": 420,
		// The part not evaluated divides by zero without an error.
		"0 && 1 / 0": 0, "1 || 1 / 0": 1, "1 ? 2 : 1 % 0": 2, "0 ? 2 ** -1 : 3": 3,
	} {
		if got, err := evalArith(in, lookup); err != nil || got != want {
			t.Errorf("$((%s)) = %d %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "1 +", "1 / 0", "5 % 0", "2 ** -1", "(1", "1)", "N = 1", "N += 1", "N++",
		"++N", "1 ? 2", "08", "1_000", "0b1", "0B1", "0o7", "0O7", "0x_1", "16#_1", "BAD", "LOOP", "1 2", "a.b", "37#1"} {
		if _, err := evalArith(in, lookup); !errors.Is(err, errArithmetic) {
			t.Errorf("$((%s)): %v", in, err)
		}
	}
}
