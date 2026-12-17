// The binary of the end-to-end tests: the UI shell.
package main

import (
	"context"
	"fmt"

	"github.com/Shougo/goda-term-ui-shell.vim/ext/ui/shell"
	"github.com/Shougo/goda-term.vim/term"
	"github.com/Shougo/goda.vim/sdk"
)

func main() {
	b := term.New()
	b.AddUI(shell.New(shell.Params{
		Builtins:           map[string]shell.Builtin{"vimcall": vimcall},
		BuiltinCompletions: map[string][]string{"vimcall": {"function", ""}},
	}))
	b.Main()
}

// vimcall {func} [{arg}...] is a builtin of the user: the value of
// {func}({arg}...).
func vimcall(ctx context.Context, h sdk.Host, a shell.BuiltinArgs) (shell.BuiltinResult, error) {
	if len(a.Args) == 0 {
		return shell.BuiltinResult{Errors: []string{"vimcall: no function"}, Code: 2}, nil
	}
	args := make([]any, len(a.Args)-1)
	for i, s := range a.Args[1:] {
		args[i] = s
	}
	v, err := h.Call(ctx, a.Args[0], args...)
	if err != nil {
		return shell.BuiltinResult{}, err
	}
	return shell.BuiltinResult{Output: []string{fmt.Sprint(v)}}, nil
}
