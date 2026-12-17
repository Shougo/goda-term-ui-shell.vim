// Package shellbuiltin is a completion source of goda-cmp.vim for the
// buffers of the UI shell: the names of its builtins, its own ("cd",
// "with", ...) and those of the user (shell.Params.Builtins), which no
// shell knows, where a command starts; and their arguments, of the types
// of getcompletion() that shell.Params.BuiltinCompletions gives ("vimcall
// goda#" completes the functions). It reads the command line as the
// command line highlights it (shell.WordAt). Add it to the binary of
// goda-cmp.vim:
//
//	import "github.com/Shougo/goda-term-ui-shell.vim/ext/source/shellbuiltin"
//
//	b.AddSource(shellbuiltin.New())
//
// It offers none out of a buffer of the UI shell, and none on the command
// line.
package shellbuiltin

import (
	"context"
	"fmt"
	"strings"

	"github.com/Shougo/goda-cmp.vim/cmp"
	"github.com/Shougo/goda.vim/sdk"

	"github.com/Shougo/goda-term-ui-shell.vim/ext/ui/shell"
)

type source struct{}

// New returns the source, named "shellbuiltin".
func New() cmp.Source { return source{} }

func (source) Name() string { return "shellbuiltin" }

// stateExpr is, in a buffer of the UI shell, the names of its builtins, the
// completions of their arguments and its command line before the cursor
// ([names, completions, input]); [] in another buffer.
const stateExpr = "exists('b:goda_term_ui_shell_builtins') && get(b:, 'goda_term_name', '') !=# ''" +
	" && exists('*goda_term#get_input')" +
	" ? [b:goda_term_ui_shell_builtins, get(b:, 'goda_term_ui_shell_builtin_completions', {})," +
	" goda_term#get_input(b:goda_term_name)] : []"

func (source) Gather(ctx context.Context, h sdk.Host, c *cmp.Context) (cmp.Gathered, error) {
	none := cmp.Gathered{Start: len(c.Input)}
	if c.Mode == "c" {
		return none, nil
	}
	v, err := h.Eval(ctx, stateExpr)
	if err != nil {
		return none, err
	}
	l, _ := v.([]any)
	if len(l) != 3 {
		return none, nil
	}
	input, _ := l[2].(string)
	if len(input) > len(c.Input) {
		return none, nil
	}
	start, command, arg, ok := shell.WordAt(input)
	if !ok {
		return none, nil
	}
	// In the line (with the prompt).
	g := cmp.Gathered{Start: len(c.Input) - (len(input) - start)}
	if command == "" {
		names, _ := l[0].([]any)
		for _, x := range names {
			g.Items = append(g.Items, cmp.Item{Word: fmt.Sprint(x), Kind: "builtin"})
		}
		return g, nil
	}
	completions, _ := l[1].(map[string]any)
	types, _ := completions[command].([]any)
	if len(types) == 0 {
		return none, nil
	}
	typ := fmt.Sprint(types[min(arg, len(types))-1])
	if typ == "" {
		return none, nil
	}
	v, err = h.Call(ctx, "getcompletion", input[start:], typ)
	if err != nil {
		// A wrong type: none.
		return none, nil
	}
	words, _ := v.([]any)
	for _, x := range words {
		w := fmt.Sprint(x)
		if typ == "function" {
			// Its name, without the "(" or "()" of Vim.
			w = strings.TrimSuffix(strings.TrimSuffix(w, ")"), "(")
		}
		g.Items = append(g.Items, cmp.Item{Word: w})
	}
	// Those of what is typed: asked again as it changes.
	g.Incomplete = true
	return g, nil
}
