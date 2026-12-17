package shellbuiltin

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Shougo/goda-cmp.vim/cmp"
	"github.com/Shougo/goda.vim/sdk"
)

// fakeHost is the editor: stateExpr is state; getcompletion() gives the
// type and the word typed, or an error for the type "wrong".
type fakeHost struct {
	state []any
}

func (f *fakeHost) Meta() sdk.Meta { return sdk.Meta{} }

func (f *fakeHost) Call(_ context.Context, fn string, args ...any) (any, error) {
	if fn != "getcompletion" {
		return nil, nil
	}
	switch args[1] {
	case "wrong":
		return nil, errors.New("E475")
	case "function":
		// As Vim: "(" after a name.
		return []any{args[0].(string) + "xists(", "getcwd()"}, nil
	}
	return []any{args[1].(string) + ":" + args[0].(string)}, nil
}

func (f *fakeHost) Notify(context.Context, string, ...any) error { return nil }

func (f *fakeHost) Eval(_ context.Context, expr string) (any, error) {
	if expr != stateExpr {
		return nil, nil
	}
	return f.state, nil
}

func (f *fakeHost) Cmd(context.Context, string) error { return nil }

func TestGather(t *testing.T) {
	names := []any{"cd", "vimcall"}
	completions := map[string]any{
		"vimcall": []any{"function", ""},
		"view":    []any{"file"},
		"bad":     []any{"wrong"},
	}
	for _, c := range []struct {
		input, mode string
		state       []any
		words       []string
		start       int
	}{
		// The buffer line has the prompt "% ".
		{"% vi", "i", []any{names, completions, "vi"}, []string{"cd", "vimcall"}, 2},
		{"% ls && vi", "i", []any{names, completions, "ls && vi"}, []string{"cd", "vimcall"}, 8},
		{"% a=1 vi", "i", []any{names, completions, "a=1 vi"}, []string{"cd", "vimcall"}, 6},
		{"% ls vi", "i", []any{names, completions, "ls vi"}, nil, 7},
		{"% vimcall goda#ex", "i", []any{names, completions, "vimcall goda#ex"}, []string{"goda#exxists", "getcwd"}, 10},
		{"% vimcall ", "i", []any{names, completions, "vimcall "}, []string{"xists", "getcwd"}, 10},
		{"% vimcall f x", "i", []any{names, completions, "vimcall f x"}, nil, 13},
		{"% view a b/c", "i", []any{names, completions, "view a b/c"}, []string{"file:b/c"}, 9},
		{"% bad x", "i", []any{names, completions, "bad x"}, nil, 7},
		{"% echo 'x", "i", []any{names, completions, "echo 'x"}, nil, 9},
		{"vi", "c", []any{names, completions, "vi"}, nil, 2},
		{"% vi", "i", []any{}, nil, 4},
	} {
		ctx := &cmp.Context{Input: c.input, Mode: c.mode, Bufnr: 1}
		g, err := source{}.Gather(context.Background(), &fakeHost{c.state}, ctx)
		var words []string
		for _, it := range g.Items {
			words = append(words, it.Word)
		}
		if err != nil || g.Start != c.start || !slices.Equal(words, c.words) {
			t.Errorf("%q (%s): %d %q %v, want %d %q", c.input, c.mode, g.Start, words, err, c.start, c.words)
		}
	}
}
