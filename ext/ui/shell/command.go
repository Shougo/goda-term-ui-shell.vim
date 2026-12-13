package shell

import (
	"context"
	"fmt"
	"strings"

	"github.com/Shougo/goda.vim/sdk"
)

// The builtin "command": "command -v name" (or -V) says what runs name, as
// in a shell, in $(...) too ("$(command -v python3)"); "command name args"
// runs name, not its alias.

// commandArgs is what the words after "command" are: mode 0 (run names),
// 'v' or 'V'; the names after the options.
func commandArgs(args []string) (mode byte, names []string, err error) {
	for i, a := range args {
		if a == "--" {
			return mode, args[i+1:], nil
		}
		if len(a) < 2 || a[0] != '-' {
			return mode, args[i:], nil
		}
		for _, c := range a[1:] {
			switch c {
			case 'v', 'V':
				mode = byte(c)
			default:
				return 0, nil, fmt.Errorf("command: -%c is not supported", c)
			}
		}
	}
	return mode, nil, nil
}

// stripCommand is the stages with "command" taken out where it runs a
// command ("command ls -l" is "ls -l").
func stripCommand(stages []parsed) []parsed {
	for i, c := range stages {
		if len(c.args) < 2 || c.args[0] != "command" {
			continue
		}
		if mode, names, err := commandArgs(c.args[1:]); err == nil && mode == 0 && len(names) > 0 {
			stages[i].args = names
		}
	}
	return stages
}

// lookupCommands is what "command -v" (verbose: "command -V") says of the
// names: its lines, its errors, and its exit code (1: one is not found).
func (t *instance) lookupCommands(ctx context.Context, h sdk.Host, p Params, names []string,
	verbose bool) (out, errs []string, code int, err error) {
	builtins := t.builtins()
	for _, name := range names {
		if alias, ok := p.Aliases[name]; ok {
			if verbose {
				out = append(out, name+" is an alias for "+alias)
			} else {
				out = append(out, "alias "+name+"="+shellQuote(alias))
			}
			continue
		}
		if reserved[name] {
			if verbose {
				out = append(out, name+" is a reserved word")
			} else {
				out = append(out, name)
			}
			continue
		}
		if builtins[name] != nil || name == "break" || name == "continue" {
			if verbose {
				out = append(out, name+" is a shell builtin")
			} else {
				out = append(out, name)
			}
			continue
		}
		v, err := h.Call(ctx, "exepath", name)
		if err != nil {
			return nil, nil, 0, err
		}
		path, _ := v.(string)
		switch {
		case path == "":
			if verbose {
				errs = append(errs, "command: "+name+": not found")
			}
			code = 1
		case verbose:
			out = append(out, name+" is "+path)
		default:
			out = append(out, path)
		}
	}
	return out, errs, code, nil
}

// command is the builtin "command" (out of $(...)): its lines go to the
// buffer.
func (t *instance) command(ctx context.Context, h sdk.Host, p Params, args []string) (int, bool, error) {
	mode, names, err := commandArgs(args)
	if err != nil {
		printError(ctx, h, err.Error())
		return 2, false, nil
	}
	if mode == 0 {
		// "command" alone (with a name, it is not run as a builtin).
		return 0, false, nil
	}
	out, errs, code, err := t.lookupCommands(ctx, h, p, names, mode == 'V')
	if err != nil {
		return 1, false, err
	}
	for _, e := range errs {
		printError(ctx, h, e)
	}
	if len(out) > 0 {
		bufnr, _, _ := t.get()
		_, err = h.Call(ctx, "goda_term#ui#shell#_append", bufnr, out)
	}
	return code, false, err
}

// shellQuote is s in single quotes, as a shell reads it.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// substCommand is the output of "command args" in $(...).
func (t *instance) substCommand(ctx context.Context, h sdk.Host, p Params, args []string) (string, error) {
	mode, names, err := commandArgs(args)
	if err != nil || mode == 0 {
		return "", err
	}
	out, errs, _, err := t.lookupCommands(ctx, h, p, names, mode == 'V')
	for _, e := range errs {
		printError(ctx, h, e)
	}
	if err != nil || len(out) == 0 {
		return "", err
	}
	return strings.Join(out, "\n") + "\n", nil
}
