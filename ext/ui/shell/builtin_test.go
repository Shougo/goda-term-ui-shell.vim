package shell

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shougo/goda-term.vim/term"
	"github.com/Shougo/goda.vim/sdk"
)

// appendHost is fakeHost with the lines appended to the buffer.
type appendHost struct {
	fakeHost
	appended []string
}

func (f *appendHost) Call(ctx context.Context, fn string, args ...any) (any, error) {
	if fn == "goda_term#ui#shell#_append" {
		f.mu.Lock()
		f.appended = append(f.appended, args[1].([]string)...)
		f.mu.Unlock()
		return nil, nil
	}
	return f.fakeHost.Call(ctx, fn, args...)
}

// runUserScript runs the script in dir with the builtins bs of the user:
// the variables after it, the messages and the lines appended.
func runUserScript(t *testing.T, dir, script string, bs map[string]Builtin) (map[string]string, []string, []string) {
	t.Helper()
	l, err := parseScript(script)
	if err != nil {
		t.Fatalf("%q: %v", script, err)
	}
	h := &appendHost{}
	inst := New(Params{Builtins: bs}).New().(*instance)
	inst.bufnr, inst.cwd = 1, dir
	in := newInterp(inst, h, term.Args{}, DefaultParams(), map[string]string{"HOME": dir})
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
	return inst.vars, h.messages, h.appended
}

func TestUserBuiltins(t *testing.T) {
	dir := t.TempDir()
	var got []BuiltinArgs
	ranCd := false
	bs := map[string]Builtin{
		"greet": func(_ context.Context, _ sdk.Host, a BuiltinArgs) (BuiltinResult, error) {
			got = append(got, a)
			return BuiltinResult{Output: []string{"hello " + strings.Join(a.Args, " ")}}, nil
		},
		"lines": func(context.Context, sdk.Host, BuiltinArgs) (BuiltinResult, error) {
			return BuiltinResult{Output: []string{"a\nb", "c"}}, nil
		},
		"fail": func(context.Context, sdk.Host, BuiltinArgs) (BuiltinResult, error) {
			return BuiltinResult{Errors: []string{"fail: no"}, Code: 3}, nil
		},
		"boom": func(context.Context, sdk.Host, BuiltinArgs) (BuiltinResult, error) {
			return BuiltinResult{}, errors.New("broke")
		},
		"cd": func(context.Context, sdk.Host, BuiltinArgs) (BuiltinResult, error) {
			ranCd = true
			return BuiltinResult{}, nil
		},
		"none": nil,
	}
	for _, c := range []struct {
		script         string
		x              string
		msgs, appended []string
	}{
		{"greet a 'b c'", "", nil, []string{"hello a b c"}},
		{"lines", "", nil, []string{"a", "b", "c"}},
		{`x="$(greet $HOME)"`, "hello " + dir, nil, nil},
		{`x=$(lines)`, "a\nb\nc", nil, nil},
		{"greet && x=yes", "yes", nil, []string{"hello "}},
		{"fail || x=no", "no", []string{"goda-term: fail: no"}, nil},
		{"boom || x=no", "no", []string{"goda-term: boom: broke"}, nil},
		{`x="[$(boom)]"`, "[]", []string{"goda-term: boom: broke"}, nil},
		{"command greet x", "", nil, []string{"hello x"}},
		{`x="$(type greet)"`, "greet is a shell builtin", nil, nil},
		{`x="$(command -v greet)"`, "greet", nil, nil},
		{"command -v none || x=no", "no", nil, nil},
		{"greet | greet a", "", nil, []string{"hello a"}},
		{"lines | while read l; do x=$x[$l]; done", "[a][b][c]", nil, nil},
		{"greet a > out; read x < out", "hello a", nil, nil},
		{"boom 2> err; read x < err", "goda-term: boom: broke", nil, nil},
		{"(greet a; x=b)", "", nil, []string{"hello a"}},
		{"cd .", "", nil, nil},
	} {
		got = nil
		vars, msgs, appended := runUserScript(t, dir, c.script, bs)
		if vars["x"] != c.x || !slices.Equal(msgs, c.msgs) || !slices.Equal(appended, c.appended) {
			t.Errorf("%q: x = %q, messages %q, appended %q; want %q, %q, %q",
				c.script, vars["x"], msgs, appended, c.x, c.msgs, c.appended)
		}
	}
	if ranCd {
		t.Error("the cd of the user ran instead of that of the shell")
	}
	got = nil
	runUserScript(t, dir, "greet a", bs)
	if want := (BuiltinArgs{Name: "greet", Args: []string{"a"}, Cwd: dir, Bufnr: 1}); len(got) != 1 ||
		got[0].Name != want.Name || !slices.Equal(got[0].Args, want.Args) || got[0].Cwd != want.Cwd || got[0].Bufnr != want.Bufnr {
		t.Errorf("args %+v, want %+v", got, want)
	}
}

func TestUserBuiltinsParams(t *testing.T) {
	in := New(Params{Builtins: map[string]Builtin{
		"x": func(context.Context, sdk.Host, BuiltinArgs) (BuiltinResult, error) { return BuiltinResult{}, nil },
	}}).New().(*instance)
	if _, err := in.params(term.Args{Params: term.Params{"prompt": ">"}}); err != nil {
		t.Errorf("params: %v", err)
	}
	if !in.isBuiltin("x") || !in.isBuiltin("cd") {
		t.Error("x or cd is not a builtin")
	}
	names := in.builtinNames()
	if !slices.IsSorted(names) || !slices.Contains(names, "x") || !slices.Contains(names, "cd") ||
		!slices.Contains(names, "break") {
		t.Errorf("builtinNames %q", names)
	}
}
