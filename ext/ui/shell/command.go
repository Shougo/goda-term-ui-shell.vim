package shell

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Shougo/goda-term.vim/term"
	"github.com/Shougo/goda.vim/sdk"
)

// The builtins that say what runs a name: "command -v name" (or -V),
// "type name" and "which name", as in a shell, in $(...) too
// ("$(command -v python3)"). "command name args" runs name, not its alias
// (-p: found in the default $PATH).

// lookupFunc is what a builtin of them says of its args: its lines, its
// errors, and its exit code.
type lookupFunc func(ctx context.Context, h sdk.Host, p Params, args []string) (out, errs []string, code int, err error)

// lookups are the builtins that say what runs a name.
func (t *instance) lookups() map[string]lookupFunc {
	return map[string]lookupFunc{
		"command": t.commandLookup,
		"type":    t.typeLookup,
		"which":   t.whichLookup,
	}
}

// printLookup is the builtin of f: its lines go to the buffer.
func (t *instance) printLookup(f lookupFunc) builtin {
	return func(ctx context.Context, h sdk.Host, _ term.Args, p Params, args []string) (int, bool, error) {
		out, errs, code, err := f(ctx, h, p, args)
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
}

// substLookup is the output of the lookup builtin f in $(...) (its exit
// code not looked at, as that of a command).
func substLookup(ctx context.Context, h sdk.Host, p Params, f lookupFunc, args []string) (string, error) {
	out, errs, _, err := f(ctx, h, p, args)
	for _, e := range errs {
		printError(ctx, h, e)
	}
	if err != nil || len(out) == 0 {
		return "", err
	}
	return strings.Join(out, "\n") + "\n", nil
}

// options is the options of args (each one of letters) and the words
// after them, as getopts reads them ("-ab" is -a and -b, "--" ends them).
func options(name string, args []string, letters string) (opts map[rune]bool, words []string, err error) {
	opts = map[rune]bool{}
	for i, a := range args {
		if a == "--" {
			return opts, args[i+1:], nil
		}
		if len(a) < 2 || a[0] != '-' {
			return opts, args[i:], nil
		}
		for _, c := range a[1:] {
			if !strings.ContainsRune(letters, c) {
				return nil, nil, fmt.Errorf("%s: -%c is not supported", name, c)
			}
			opts[c] = true
		}
	}
	return opts, nil, nil
}

// commandArgs is what the words after "command" are: mode 0 (run names),
// 'v' or 'V' (the last of them); -p; the names after the options.
func commandArgs(args []string) (mode byte, std bool, names []string, err error) {
	opts, names, err := options("command", args, "vVp")
	if err != nil {
		return 0, false, nil, err
	}
	for _, a := range args[:len(args)-len(names)] {
		if i := strings.LastIndexAny(a, "vV"); a != "--" && i > 0 {
			mode = a[i]
		}
	}
	return mode, opts['p'], names, nil
}

// isBuiltin: name is a builtin.
func (t *instance) isBuiltin(name string) bool {
	return t.builtins()[name] != nil || name == "break" || name == "continue"
}

// builtinNames are the names of the builtins (those of the user too),
// sorted.
func (t *instance) builtinNames() []string {
	names := append(slices.Collect(maps.Keys(t.builtins())), "break", "continue")
	slices.Sort(names)
	return names
}

// stripCommand is the stages with "command" taken out where it runs a
// command ("command ls -l" is "ls -l"; "command -p ls" is the ls of the
// default $PATH, an error if there is none).
func (t *instance) stripCommand(stages []parsed) ([]parsed, error) {
	for i, c := range stages {
		if len(c.args) < 2 || c.args[0] != "command" {
			continue
		}
		mode, std, names, err := commandArgs(c.args[1:])
		if err != nil || mode != 0 || len(names) == 0 {
			continue
		}
		if std && !t.isBuiltin(names[0]) {
			_, cwd, _ := t.get()
			paths := searchPath(cwd, names[0], defaultPath(), false)
			if len(paths) == 0 {
				return nil, fmt.Errorf("command: %s: not found", names[0])
			}
			names = append([]string{paths[0]}, names[1:]...)
		}
		stages[i].args = names
	}
	return stages, nil
}

// A resolution is one of what runs a name.
type resolution struct {
	kind  string // "alias", "keyword", "builtin" or "file"
	value string // the alias, or the path of the file
}

// resolve is what runs name: its alias, its reserved word, its builtin
// or its file, the first of them (all: each, and every file of $PATH).
// path: the directories of the files ("": $PATH).
func (t *instance) resolve(ctx context.Context, h sdk.Host, p Params, name string,
	all bool, path string) ([]resolution, error) {
	var rs []resolution
	if alias, ok := p.Aliases[name]; ok {
		rs = append(rs, resolution{"alias", alias})
	}
	if reserved[name] {
		rs = append(rs, resolution{"keyword", ""})
	}
	if t.isBuiltin(name) {
		rs = append(rs, resolution{"builtin", ""})
	}
	if len(rs) > 0 && !all {
		return rs[:1], nil
	}
	files, err := t.files(ctx, h, name, all, path)
	for _, f := range files {
		rs = append(rs, resolution{"file", f})
	}
	return rs, err
}

// files is the executable files of name: the one run (all: every one of
// $PATH), in the directories of path ("": $PATH).
func (t *instance) files(ctx context.Context, h sdk.Host, name string, all bool, path string) ([]string, error) {
	if path == "" && !all || strings.ContainsAny(name, `/\`) {
		// As the command line runs it.
		v, err := h.Call(ctx, "exepath", name)
		if err != nil {
			return nil, err
		}
		if s, _ := v.(string); s != "" {
			return []string{s}, nil
		}
		return nil, nil
	}
	if path == "" {
		// The $PATH of Vim.
		v, err := h.Call(ctx, "getenv", "PATH")
		if err != nil {
			return nil, err
		}
		path, _ = v.(string)
	}
	_, cwd, _ := t.get()
	return searchPath(cwd, name, path, all), nil
}

// searchPath is the executable file name in the directories of list
// (relative ones: in cwd), the first (all: each, in order).
func searchPath(cwd, name, list string, all bool) []string {
	var found []string
	for _, dir := range filepath.SplitList(list) {
		if dir == "" {
			dir = "."
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(cwd, dir)
		}
		for _, f := range exeCandidates(filepath.Join(dir, name)) {
			if st, err := os.Stat(f); err == nil && st.Mode().IsRegular() && accessible(f, st, 1) {
				found = append(found, f)
				break
			}
		}
		if len(found) > 0 && !all {
			break
		}
	}
	return found
}

// commandLookup is "command -v names" (-V: in words): a name not found
// is exit code 1 (-V: and an error).
func (t *instance) commandLookup(ctx context.Context, h sdk.Host, p Params, args []string) ([]string, []string, int, error) {
	mode, std, names, err := commandArgs(args)
	if err != nil {
		return nil, []string{err.Error()}, 2, nil
	}
	if mode == 0 {
		// "command" alone (with a name, the stages run it: stripCommand()).
		return nil, nil, 0, nil
	}
	path := ""
	if std {
		path = defaultPath()
	}
	var out, errs []string
	code := 0
	for _, name := range names {
		rs, err := t.resolve(ctx, h, p, name, false, path)
		if err != nil {
			return nil, nil, 0, err
		}
		switch {
		case len(rs) == 0:
			if mode == 'V' {
				errs = append(errs, "command: "+name+": not found")
			}
			code = 1
		case mode == 'V':
			out = append(out, describe(name, rs[0]))
		case rs[0].kind == "alias":
			out = append(out, "alias "+name+"="+shellQuote(rs[0].value))
		case rs[0].kind == "file":
			out = append(out, rs[0].value)
		default:
			out = append(out, name)
		}
	}
	return out, errs, code, nil
}

// typeLookup is "type [-aptP] names", as in bash: what runs each name, in
// words (-t: its kind; -p: its file, if that runs; -P: its file; -a:
// each, and every file of $PATH).
func (t *instance) typeLookup(ctx context.Context, h sdk.Host, p Params, args []string) ([]string, []string, int, error) {
	opts, names, err := options("type", args, "aptP")
	if err != nil {
		return nil, []string{err.Error()}, 2, nil
	}
	var out, errs []string
	code := 0
	for _, name := range names {
		var rs []resolution
		if opts['P'] {
			files, err := t.files(ctx, h, name, opts['a'], "")
			if err != nil {
				return nil, nil, 0, err
			}
			for _, f := range files {
				rs = append(rs, resolution{"file", f})
			}
		} else if rs, err = t.resolve(ctx, h, p, name, opts['a'], ""); err != nil {
			return nil, nil, 0, err
		}
		if len(rs) == 0 {
			if !opts['t'] && !opts['p'] && !opts['P'] {
				errs = append(errs, "type: "+name+": not found")
			}
			code = 1
			continue
		}
		for _, r := range rs {
			switch {
			case opts['t']:
				out = append(out, r.kind)
			case opts['p'] || opts['P']:
				if r.kind == "file" {
					out = append(out, r.value)
				}
			default:
				out = append(out, describe(name, r))
			}
		}
	}
	return out, errs, code, nil
}

// whichLookup is "which [-a] names": the file of each name (-a: every
// one of $PATH); a name with none is exit code 1.
func (t *instance) whichLookup(ctx context.Context, h sdk.Host, _ Params, args []string) ([]string, []string, int, error) {
	opts, names, err := options("which", args, "a")
	if err != nil {
		return nil, []string{err.Error()}, 2, nil
	}
	var out []string
	code := 0
	for _, name := range names {
		files, err := t.files(ctx, h, name, opts['a'], "")
		if err != nil {
			return nil, nil, 0, err
		}
		if len(files) == 0 {
			code = 1
		}
		out = append(out, files...)
	}
	return out, nil, code, nil
}

// describe is r of name in words ("ls is /usr/bin/ls").
func describe(name string, r resolution) string {
	switch r.kind {
	case "alias":
		return name + " is an alias for " + r.value
	case "keyword":
		return name + " is a reserved word"
	case "builtin":
		return name + " is a shell builtin"
	}
	return name + " is " + r.value
}

// shellQuote is s in single quotes, as a shell reads it.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
