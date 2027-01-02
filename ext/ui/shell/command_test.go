package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Shougo/goda-term.vim/term"
)

func TestCommandArgs(t *testing.T) {
	for _, c := range []struct {
		args  []string
		mode  byte
		std   bool
		names []string
		err   bool
	}{
		{nil, 0, false, nil, false},
		{[]string{"ls", "-l"}, 0, false, []string{"ls", "-l"}, false},
		{[]string{"-v", "ls"}, 'v', false, []string{"ls"}, false},
		{[]string{"-V", "ls", "cd"}, 'V', false, []string{"ls", "cd"}, false},
		{[]string{"-vV", "ls"}, 'V', false, []string{"ls"}, false},
		{[]string{"-V", "-v", "ls"}, 'v', false, []string{"ls"}, false},
		{[]string{"-pv", "ls"}, 'v', true, []string{"ls"}, false},
		{[]string{"-p", "ls"}, 0, true, []string{"ls"}, false},
		{[]string{"--", "-v"}, 0, false, []string{"-v"}, false},
		{[]string{"-v", "--", "-x"}, 'v', false, []string{"-x"}, false},
		{[]string{"-", "x"}, 0, false, []string{"-", "x"}, false},
		{[]string{"-x", "ls"}, 0, false, nil, true},
	} {
		mode, std, names, err := commandArgs(c.args)
		if mode != c.mode || std != c.std || !slices.Equal(names, c.names) || (err != nil) != c.err {
			t.Errorf("%q: %c %v %q %v, want %c %v %q (error: %v)", c.args, mode, std, names, err,
				c.mode, c.std, c.names, c.err)
		}
	}
}

func TestStripCommand(t *testing.T) {
	inst := &instance{}
	cases := []struct {
		args, want []string
	}{
		{[]string{"command", "ls", "-l"}, []string{"ls", "-l"}},
		{[]string{"command", "--", "ls"}, []string{"ls"}},
		{[]string{"command", "-v", "ls"}, []string{"command", "-v", "ls"}},
		{[]string{"command"}, []string{"command"}},
		{[]string{"command", "-x", "ls"}, []string{"command", "-x", "ls"}},
		{[]string{"command", "-p", "cd", "x"}, []string{"cd", "x"}},
		{[]string{"ls", "command"}, []string{"ls", "command"}},
	}
	if runtime.GOOS != "windows" {
		// The first of getconf PATH.
		cases = append(cases, struct{ args, want []string }{
			[]string{"command", "-p", "sh", "-c", "x"}, []string{"/bin/sh", "-c", "x"}})
	}
	for _, c := range cases {
		got, err := newInterp(inst, &fakeHost{}, term.Args{}, DefaultParams(), nil).stripCommand([]parsed{{args: slices.Clone(c.args)}})
		if err != nil || !slices.Equal(got[0].args, c.want) {
			t.Errorf("%q: %q %v, want %q", c.args, got[0].args, err, c.want)
		}
	}
	if _, err := newInterp(inst, &fakeHost{}, term.Args{}, DefaultParams(), nil).stripCommand([]parsed{{args: []string{"command", "-p", "nothere"}}}); err == nil ||
		err.Error() != "command: nothere: not found" {
		t.Errorf("command -p nothere: %v", err)
	}
}

// exeFile makes the executable file name in dir: its path.
func exeFile(t *testing.T, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLookups(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()
	tool1, tool2 := exeFile(t, dir1, "tool"), exeFile(t, dir2, "tool")
	cdFile := exeFile(t, dir2, "cd")
	if err := os.WriteFile(filepath.Join(dir1, "data"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h := &fakeHost{path: strings.Join([]string{dir1, dir2}, string(filepath.ListSeparator))}
	// exepath() of fakeHost: fakePaths.
	fakePaths["tool"] = tool1
	defer delete(fakePaths, "tool")
	inst := &instance{shellState: shellState{cwd: dir1}}
	p := DefaultParams()
	p.Aliases = map[string]string{"ll": "ls -l", "q": "echo 'a'", "tool": "tool -x"}
	for _, c := range []struct {
		cmd  string
		args []string
		out  []string
		errs []string
		code int
	}{
		{"command", []string{"-v", "ll", "q", "if", "cd", "break", "dtty", "nothere"},
			[]string{"alias ll='ls -l'", `alias q='echo '\''a'\'''`, "if", "cd", "break",
				"/opt/bin/dtty"}, nil, 1},
		{"command", []string{"-V", "ll", "if", "cd", "dtty", "nothere"},
			[]string{"ll is an alias for ls -l", "if is a reserved word", "cd is a shell builtin",
				"dtty is /opt/bin/dtty"}, []string{"command: nothere: not found"}, 1},
		{"command", []string{"ls"}, nil, nil, 0},
		{"command", []string{"-x"}, nil, []string{"command: -x is not supported"}, 2},
		{"type", []string{"tool", "cd", "dtty"},
			[]string{"tool is an alias for tool -x", "cd is a shell builtin", "dtty is /opt/bin/dtty"}, nil, 0},
		{"type", []string{"-a", "tool"},
			[]string{"tool is an alias for tool -x", "tool is " + tool1, "tool is " + tool2}, nil, 0},
		{"type", []string{"-a", "cd"}, []string{"cd is a shell builtin", "cd is " + cdFile}, nil, 0},
		{"type", []string{"-t", "ll", "if", "cd", "dtty", "nothere"},
			[]string{"alias", "keyword", "builtin", "file"}, nil, 1},
		{"type", []string{"-p", "ll", "dtty"}, []string{"/opt/bin/dtty"}, nil, 0},
		{"type", []string{"-P", "tool"}, []string{tool1}, nil, 0},
		{"type", []string{"-aP", "tool"}, []string{tool1, tool2}, nil, 0},
		{"type", []string{"-P", "cd"}, nil, nil, 1},
		{"type", []string{"nothere"}, nil, []string{"type: nothere: not found"}, 1},
		{"which", []string{"tool", "dtty", "cd", "data"}, []string{tool1, "/opt/bin/dtty"}, nil, 1},
		{"which", []string{"-a", "tool", "data"}, []string{tool1, tool2}, nil, 1},
		{"which", []string{"-s", "tool"}, nil, []string{"which: -s is not supported"}, 2},
	} {
		f := map[string]lookupFunc{"command": (*interp).commandLookup, "type": (*interp).typeLookup,
			"which": (*interp).whichLookup}[c.cmd]
		out, errs, code, err := f(newInterp(inst, h, term.Args{}, p, nil), t.Context(), c.args)
		if !slices.Equal(out, c.out) || !slices.Equal(errs, c.errs) || code != c.code || err != nil {
			t.Errorf("%s %q: %q %q %d %v, want %q %q %d", c.cmd, c.args, out, errs, code, err,
				c.out, c.errs, c.code)
		}
	}
}
