package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/Shougo/goda.vim/sdk"
)

// The command substitutions ("$(cmd)"): their commands run as those of the
// command line (a pipe, with redirections), without a terminal, before
// the command they are in; their output is in its words.

// errSubstList: commands one after another in a substitution.
var errSubstList = errors.New(`only one command (or a pipe) can be in "$(...)"`)

// noSubst runs no substitution: its output is "1" (the command line is
// only looked at; with nothing, "> $(cmd)" has no file).
func noSubst(string) (string, error) { return "1", nil }

// substituter runs the substitutions of a command line, in the directory
// of the shell, with the variables of lookup, and environ (the
// environment of their commands); code is the exit code of the last one.
func (t *instance) substituter(ctx context.Context, h sdk.Host, p Params, lookup, environ map[string]string,
	code *int) substFunc {
	var subst substFunc
	subst = func(line string) (string, error) {
		_, cwd, _ := t.get()
		items, err := splitList(strings.TrimSpace(line))
		if err != nil {
			return "", err
		}
		switch {
		case len(items) == 0:
			*code = 0
			return "", nil
		case len(items) > 1:
			return "", fmt.Errorf("%w: $(%s)", errSubstList, line)
		}
		// Its substitutions in it run first.
		stages, err := t.parse(cwd, p, items[0].line, lookup, subst)
		if err != nil {
			return "", err
		}
		if stages, err = t.stripCommand(stages); err != nil {
			return "", err
		}
		if c := stages[0]; len(stages) == 1 && len(c.args) > 0 && len(c.redirs) == 0 {
			if f := t.lookups()[c.args[0]]; f != nil {
				// "command -v name", "type name", "which name": its output.
				out, n, err := substLookup(ctx, h, p, f, c.args[1:])
				*code = n
				return out, err
			}
			if b := t.p.Builtins[c.args[0]]; b != nil && t.ownBuiltins()[c.args[0]] == nil {
				// A builtin of the user: its output.
				out, n := t.substUserBuiltin(ctx, h, b, c.args[0], c.args[1:])
				*code = n
				return out, nil
			}
		}
		paths := make([]string, len(stages))
		for i, c := range stages {
			if len(c.args) == 0 {
				return "", fmt.Errorf("no command in $(%s)", line)
			}
			name := c.args[0]
			if name == "cd" || t.builtins()[name] != nil {
				return "", fmt.Errorf("%s cannot be in $(...)", name)
			}
			v, err := h.Call(ctx, "exepath", name)
			if err != nil {
				return "", err
			}
			if paths[i], _ = v.(string); paths[i] == "" {
				return "", fmt.Errorf("%s is not an executable file", name)
			}
		}
		out, errOut, n, err := runCaptured(ctx, cwd, stages, paths, environ)
		*code = n
		// Its error, as that of a command, to be seen.
		for l := range strings.SplitSeq(strings.TrimRight(errOut, "\r\n"), "\n") {
			if l != "" {
				printError(ctx, h, strings.TrimRight(l, "\r"))
			}
		}
		return out, err
	}
	return subst
}

// runCaptured runs the pipeline of the stages (paths: their commands) in
// cwd, its input nothing: its output, its error and its exit code (not an
// error, as in a shell); a command that cannot start is, and ctx done
// (its commands stopped).
func runCaptured(ctx context.Context, cwd string, stages []parsed, paths []string,
	environ map[string]string) (stdout, stderr string, code int, err error) {
	// The parent's ends of the pipes, closed once the commands have them.
	var parents []io.Closer
	closeParents := func() {
		for _, f := range parents {
			f.Close()
		}
		parents = nil
	}
	defer closeParents()
	outR, outW, err := os.Pipe()
	if err != nil {
		return "", "", 0, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return "", "", 0, err
	}
	parents = append(parents, outW, errW)
	var out, errOut bytes.Buffer
	read := func(b *bytes.Buffer, r *os.File) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer r.Close()
			_, _ = io.Copy(b, r)
		}()
		return done
	}
	outDone, errDone := read(&out, outR), read(&errOut, errR)
	// Stopped, a command left by it (in the background) does not keep
	// them open.
	stop := context.AfterFunc(ctx, func() {
		outR.Close()
		errR.Close()
	})
	defer stop()

	var started []*exec.Cmd
	var in *os.File
	for i, c := range stages {
		std := [3]*os.File{in, outW, errW}
		in = nil
		if i+1 < len(stages) {
			r, w, err := os.Pipe()
			if err != nil {
				return finish(ctx, started, closeParents, outDone, errDone, &out, &errOut, err)
			}
			parents = append(parents, r, w)
			std[1], in = w, r
		}
		files, closeFiles, err := openRedirectionsFrom(std, c.redirs)
		if err != nil {
			return finish(ctx, started, closeParents, outDone, errDone, &out, &errOut, err)
		}
		parents = append(parents, closerFunc(closeFiles))
		cmd := exec.CommandContext(ctx, paths[i], c.args[1:]...)
		cmd.Dir, cmd.Env = cwd, commandEnv(environ, c.env)
		killGroup(cmd)
		// (A nil *os.File is no file for exec: nothing.)
		if files[0] != nil {
			cmd.Stdin = files[0]
		}
		if files[1] != nil {
			cmd.Stdout = files[1]
		}
		if files[2] != nil {
			cmd.Stderr = files[2]
		}
		if err := cmd.Start(); err != nil {
			return finish(ctx, started, closeParents, outDone, errDone, &out, &errOut, err)
		}
		started = append(started, cmd)
	}
	return finish(ctx, started, closeParents, outDone, errDone, &out, &errOut, nil)
}

// finish waits for the commands started, after the parent's ends of their
// pipes are closed, and for their output and error; code is that of the last.
func finish(ctx context.Context, started []*exec.Cmd, closeParents func(), outDone, errDone <-chan struct{},
	out, errOut *bytes.Buffer, err error) (stdout, stderr string, code int, _ error) {
	closeParents()
	if err != nil {
		for _, c := range started {
			_ = c.Process.Kill()
		}
	}
	for _, c := range started {
		_ = c.Wait()
		// (-1: killed.)
		if code = c.ProcessState.ExitCode(); code < 0 {
			code = 128
		}
	}
	<-outDone
	<-errDone
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return out.String(), errOut.String(), code, err
}

// closerFunc is f as an io.Closer.
type closerFunc func()

func (f closerFunc) Close() error {
	f()
	return nil
}
