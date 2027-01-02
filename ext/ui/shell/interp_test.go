package shell

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shougo/goda-term.vim/term"
	"github.com/Shougo/goda.vim/sdk"
)

// fakeHost is the editor for the commands that are builtins: it keeps
// the messages and the errors. Its executables are fakePaths.
type fakeHost struct {
	mu       sync.Mutex
	messages []string
	path     string // $PATH
}

// fakePaths are the paths exepath() of fakeHost gives.
var fakePaths = map[string]string{"dtty": "/opt/bin/dtty"}

func (f *fakeHost) Meta() sdk.Meta { return sdk.Meta{} }

func (f *fakeHost) Call(_ context.Context, fn string, args ...any) (any, error) {
	switch fn {
	case "goda_term#ui#shell#_message":
		f.add(args[1].(string))
	case "expand":
		return args[0], nil
	case "exepath":
		return fakePaths[args[0].(string)], nil
	case "getenv":
		return f.path, nil
	}
	return int64(1), nil
}

func (f *fakeHost) Notify(context.Context, string, ...any) error { return nil }

func (f *fakeHost) Eval(context.Context, string) (any, error) { return nil, nil }

func (f *fakeHost) Cmd(_ context.Context, cmd string) error {
	// printError: "echohl ErrorMsg | echomsg 'goda-term: ...' | ...".
	if _, msg, ok := strings.Cut(cmd, "echomsg '"); ok {
		msg, _, _ = strings.Cut(msg, "' | echohl")
		f.add(strings.ReplaceAll(msg, "''", "'"))
	}
	return nil
}

func (f *fakeHost) add(msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, msg)
}

// runScript runs the script in dir (its commands builtins), with the
// variables vars: the variables after it, and the messages.
func runScript(t *testing.T, dir, script string, vars map[string]string) (map[string]string, []string) {
	t.Helper()
	l, err := parseScript(script)
	if err != nil {
		t.Fatalf("%q: %v", script, err)
	}
	h := &fakeHost{}
	inst := &instance{bufnr: 1, shellState: shellState{cwd: dir, vars: vars}}
	in := newInterp(inst, h, term.Args{}, DefaultParams(), map[string]string{"HOME": dir, "EXPORTED": "e"})
	inst.interp = in
	done := make(chan struct{})
	go func() {
		defer close(done)
		in.run(l)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%q: not ended", script)
	}
	return inst.vars, h.messages
}

func TestInterp(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		script string
		want   string
	}{
		{"x=1", "1"},
		{"x=a; x=${x}b", "ab"},
		{"x=$EXPORTED", "e"},
		{"x=a && x=b || x=c", "b"},
		{"[ a = b ] && x=b || x=c", "c"},
		{"e=; for i in $e 1 \"$e\" $nosuch; do x=$x[$i]; done", "[1][]"},
		{"e=; $e cd sub && [ -d ../sub ] && x=in", "in"},
		{"e=; $e && x=yes", "yes"},
		{"for f in a.txt b.txt; do x=$x${f%.txt}.md; done", "a.mdb.md"},
		{"x=1; y=${e:?}; x=2", "1"},
		{"x=1; for i in ${e:?}; do x=2; done; x=3", "1"},
		{"e=; x=1 $e", "1"},
		{"[ a = b ]; x=$?", "1"},
		{"[ a = b ]; [ a = a ]; x=$?${?}", "00"},
		{"nothere; x=$?", "127"},
		{"! [ a = a ]; x=\"code $?\"", "code 1"},
		{"[ a = b ] || x=$?", "1"},
		{"if [ a = b ]; then x=1; else x=$?; fi", "1"},
		{"if [ a = b ]; then x=1; fi; x=$?", "0"},
		{"[ a = b ]; x=$(($? + 1))", "2"},
		{"y=$(command -v nothere) || x=no", "no"},
		{"y=$(command -v dtty) && x=$?$y", "0/opt/bin/dtty"},
		{"if y=$(type nothere); then x=1; else x=$?; fi", "1"},
		{"y=$(command -v nothere)$(command -v dtty); x=$?", "0"},
		{"y=$(command -v nothere); y=a; x=$?", "0"},
		{"$(command -v nothere) || x=no", "no"},
		{"e=; [ -n $e ] && x=yes", "yes"},
		{"e=; [ -n \"$e\" ] || x=no", "no"},
		{"! [ a = b ] && x=y", "y"},
		{"for i in a b c; do x=$x$i; done", "abc"},
		{"for i in {1..3} {a,b}; do x=$x$i; done", "123ab"},
		{"for i in 'a b' c; do x=$x[$i]; done", "[a b][c]"},
		{"s=1; for i in $s 2; do x=$x$i; done", "12"},
		{"for i in a b c; do if [ $i = b ]; then continue; fi; x=$x$i; done", "ac"},
		{"for i in a b c; do [ $i = b ] && break; x=$x$i; done", "a"},
		{"for i in 1 2; do for j in a b; do [ $j = b ] && continue 2; x=$x$i$j; done; done", "1a2a"},
		{"for i in 1 2; do for j in a b; do break 2; done; x=no; done; x=$x$i", "1"},
		{"n=; while [ \"$n\" != aaa ]; do n=${n}a; x=$n; done", "aaa"},
		{"n=; until [ \"$n\" = aa ]; do n=${n}a; done; x=$n", "aa"},
		{"if [ a = b ]; then x=1; elif [ a = a ]; then x=2; else x=3; fi", "2"},
		{"if [ a = b ]; then x=1; else x=3; fi", "3"},
		{"{ x=a; x=${x}b; }", "ab"},
		{"cd sub; [ -d ../sub ] && x=in", "in"},
		{`x="$(command -v dtty)"`, "/opt/bin/dtty"},
		{`x="$(command -V dtty)"`, "dtty is /opt/bin/dtty"},
		{`x="[$(command -v nothere)]"`, "[]"},
		{`x="$(command -v cd for)"`, "cd\nfor"},
		{"command -v dtty && x=yes", "yes"},
		{"command -v nothere || x=no", "no"},
		{"command -V dtty nothere || x=no", "no"},
		{"cd sub; x=$PWD; cd -; [ \"$OLDPWD\" = \"$x\" ] && [ \"$PWD\" != \"$x\" ] && x=sub", "sub"},
		{"command cd sub; [ -d ../sub ] && x=in", "in"},
		{"command -- cd sub; [ -d ../sub ] && x=in", "in"},
		{"command -p cd sub; [ -d ../sub ] && x=in", "in"},
		{`x="$(type dtty cd)"`, "dtty is /opt/bin/dtty\ncd is a shell builtin"},
		{`x="$(which dtty)"`, "/opt/bin/dtty"},
		{`x="[$(which cd)]"`, "[]"},
		{"type dtty && x=yes", "yes"},
		{"which nothere || x=no", "no"},
		{"x=a\nfor i in b\ndo\n  x=$x$i\ndone\n", "ab"},
	} {
		vars, msgs := runScript(t, dir, c.script, nil)
		if got := vars["x"]; got != c.want {
			t.Errorf("%q: x = %q, want %q (%q)", c.script, got, c.want, msgs)
		}
	}
	for script, want := range map[string]string{
		"break":                        "goda-term: break: not in a loop",
		"for i in a; do break x; done": "goda-term: break: bad arguments",
		"[ a":                          `goda-term: [: "]" is missing`,
		"test a -eq 1":                 `goda-term: test: "a" is not an integer`,
		"nothere":                      "goda-term: nothere is not an executable file",
		"> file":                       "",
		"command -V nothere":           "goda-term: command: nothere: not found",
		"command -x ls":                "goda-term: command: -x is not supported",
		"x=$(command -x ls)":           "goda-term: command: -x is not supported",
		"command nothere":              "goda-term: nothere is not an executable file",
		"x=$(command nothere)":         "goda-term: nothere is not an executable file",
		"command -p nothere":           "goda-term: command: nothere: not found",
		"x=$(command -p nothere)":      "goda-term: command: nothere: not found",
		"type nothere":                 "goda-term: type: nothere: not found",
		"x=$(type nothere)":            "goda-term: type: nothere: not found",
		"which -x ls":                  "goda-term: which: -x is not supported",
	} {
		_, msgs := runScript(t, dir, script, nil)
		if want != "" && !slices.Contains(msgs, want) || want == "" && len(msgs) > 0 {
			t.Errorf("%q: %q, want %q", script, msgs, want)
		}
	}
	// The variables of the shell are not in the environment of the
	// commands, unless they are there already.
	inst := &instance{shellState: shellState{cwd: "/now", vars: map[string]string{"EXPORTED": "x", "y": "1"}}}
	in := newInterp(inst, &fakeHost{}, term.Args{}, DefaultParams(), map[string]string{"EXPORTED": "e"})
	if got := in.exported(); !maps.Equal(got, map[string]string{"EXPORTED": "x"}) {
		t.Errorf("exported: %v", got)
	}
	if got := in.lookup(); !maps.Equal(got, map[string]string{"EXPORTED": "x", "y": "1", "?": "0", "PWD": "/now"}) {
		t.Errorf("lookup: %v", got)
	}
}
