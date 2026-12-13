package shell

import (
	"context"
	"slices"
	"testing"
)

func TestCommandArgs(t *testing.T) {
	for _, c := range []struct {
		args  []string
		mode  byte
		names []string
		err   bool
	}{
		{nil, 0, nil, false},
		{[]string{"ls", "-l"}, 0, []string{"ls", "-l"}, false},
		{[]string{"-v", "ls"}, 'v', []string{"ls"}, false},
		{[]string{"-V", "ls", "cd"}, 'V', []string{"ls", "cd"}, false},
		{[]string{"-vV", "ls"}, 'V', []string{"ls"}, false},
		{[]string{"--", "-v"}, 0, []string{"-v"}, false},
		{[]string{"-v", "--", "-x"}, 'v', []string{"-x"}, false},
		{[]string{"-", "x"}, 0, []string{"-", "x"}, false},
		{[]string{"-p", "ls"}, 0, nil, true},
	} {
		mode, names, err := commandArgs(c.args)
		if mode != c.mode || !slices.Equal(names, c.names) || (err != nil) != c.err {
			t.Errorf("%q: %c %q %v, want %c %q (error: %v)", c.args, mode, names, err, c.mode, c.names, c.err)
		}
	}
}

func TestStripCommand(t *testing.T) {
	for _, c := range []struct {
		args, want []string
	}{
		{[]string{"command", "ls", "-l"}, []string{"ls", "-l"}},
		{[]string{"command", "--", "ls"}, []string{"ls"}},
		{[]string{"command", "-v", "ls"}, []string{"command", "-v", "ls"}},
		{[]string{"command"}, []string{"command"}},
		{[]string{"command", "-p", "ls"}, []string{"command", "-p", "ls"}},
		{[]string{"ls", "command"}, []string{"ls", "command"}},
	} {
		got := stripCommand([]parsed{{args: slices.Clone(c.args)}})
		if !slices.Equal(got[0].args, c.want) {
			t.Errorf("%q: %q, want %q", c.args, got[0].args, c.want)
		}
	}
}

func TestLookupCommands(t *testing.T) {
	inst := &instance{}
	p := DefaultParams()
	p.Aliases = map[string]string{"ll": "ls -l", "q": "echo 'a'"}
	names := []string{"ll", "q", "if", "cd", "break", "dtty", "nothere"}
	out, errs, code, err := inst.lookupCommands(context.Background(), &fakeHost{}, p, names, false)
	if want := []string{"alias ll='ls -l'", `alias q='echo '\''a'\'''`, "if", "cd", "break",
		"/opt/bin/dtty"}; !slices.Equal(out, want) || len(errs) > 0 || code != 1 || err != nil {
		t.Errorf("-v: %q %q %d %v, want %q", out, errs, code, err, want)
	}
	out, errs, code, err = inst.lookupCommands(context.Background(), &fakeHost{}, p, names, true)
	if want := []string{"ll is an alias for ls -l", "q is an alias for echo 'a'",
		"if is a reserved word", "cd is a shell builtin", "break is a shell builtin",
		"dtty is /opt/bin/dtty"}; !slices.Equal(out, want) ||
		!slices.Equal(errs, []string{"command: nothere: not found"}) || code != 1 || err != nil {
		t.Errorf("-V: %q %q %d %v, want %q", out, errs, code, err, want)
	}
}
