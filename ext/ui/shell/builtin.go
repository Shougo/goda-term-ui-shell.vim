package shell

import (
	"context"
	"strings"

	"github.com/Shougo/goda-term.vim/term"
	"github.com/Shougo/goda.vim/sdk"
)

// The builtins of the user (Params.Builtins): Go functions run as
// commands of the shell, as those of the shell are.

// A Builtin is a builtin command added in Params.Builtins. It runs in the
// binary, not in a pseudo terminal: what it prints is in its BuiltinResult.
// It may call Vim with h (h.Call, h.Cmd), as the builtins of the shell do.
//
//	b.AddUI(shell.New(shell.Params{
//		Builtins: map[string]shell.Builtin{
//			// vimcall {func} [{arg}...]: the value of {func}({arg}...).
//			"vimcall": func(ctx context.Context, h sdk.Host, a shell.BuiltinArgs) (shell.BuiltinResult, error) {
//				if len(a.Args) == 0 {
//					return shell.BuiltinResult{Errors: []string{"vimcall: no function"}, Code: 2}, nil
//				}
//				args := make([]any, len(a.Args)-1)
//				for i, s := range a.Args[1:] {
//					args[i] = s
//				}
//				v, err := h.Call(ctx, a.Args[0], args...)
//				if err != nil {
//					return shell.BuiltinResult{}, err
//				}
//				return shell.BuiltinResult{Output: []string{fmt.Sprint(v)}}, nil
//			},
//		},
//	}))
type Builtin func(ctx context.Context, h sdk.Host, a BuiltinArgs) (BuiltinResult, error)

// BuiltinArgs are what a Builtin gets.
type BuiltinArgs struct {
	// Name is the name it runs by.
	Name string
	// Args are the words after the name, expanded (variables, globs,
	// substitutions).
	Args []string
	// Cwd is the directory of the shell.
	Cwd string
	// Bufnr is the buffer of the shell.
	Bufnr int
}

// BuiltinResult is what a Builtin did.
type BuiltinResult struct {
	// Output are its lines: in the buffer, or the output of the
	// substitution ("$(name args)") it is in.
	Output []string
	// Errors are its error messages ("goda-term: " and each, as those of
	// the builtins of the shell).
	Errors []string
	// Code is its exit code.
	Code int
}

// runUserBuiltin runs the builtin b of the user as name: its output, its
// exit code. Its error is printed, as one of its Errors (exit code 1).
func (t *instance) runUserBuiltin(ctx context.Context, h sdk.Host, b Builtin, name string, args []string) ([]string, int) {
	bufnr, cwd, _ := t.get()
	r, err := b(ctx, h, BuiltinArgs{Name: name, Args: args, Cwd: cwd, Bufnr: bufnr})
	for _, e := range r.Errors {
		printError(ctx, h, e)
	}
	if err != nil {
		printError(ctx, h, name+": "+err.Error())
		if r.Code == 0 {
			r.Code = 1
		}
	}
	return r.Output, r.Code
}

// userBuiltin is the builtin of the shell of the builtin b of the user:
// its output goes to the buffer.
func (t *instance) userBuiltin(name string, b Builtin) builtin {
	return func(ctx context.Context, h sdk.Host, _ term.Args, _ Params, args []string) (int, bool, error) {
		out, code := t.runUserBuiltin(ctx, h, b, name, args)
		if len(out) == 0 {
			return code, false, nil
		}
		bufnr, _, _ := t.get()
		// (A line of several lines, each.)
		_, err := h.Call(ctx, "goda_term#ui#shell#_append", bufnr,
			strings.Split(strings.Join(out, "\n"), "\n"))
		return code, false, err
	}
}

// substUserBuiltin is the output of the builtin b of the user in $(...)
// (its exit code not looked at, as that of a command).
func (t *instance) substUserBuiltin(ctx context.Context, h sdk.Host, b Builtin, name string, args []string) string {
	out, _ := t.runUserBuiltin(ctx, h, b, name, args)
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}
