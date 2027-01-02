package shell

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
)

// The commands that run without the terminal: those of a command
// substitution ("$(cmd)"), whose output is in the words of the command it is
// in, and the parts of a pipe but the last, when one of its parts is a
// compound command or a builtin ("for ...; done | sort").

// noSubst runs no substitution: its output is "1" (the command line is
// only looked at; with nothing, "> $(cmd)" has no file).
func noSubst(string) (string, error) { return "1", nil }

// capture runs the command line text of a "$(...)", in a subshell: its
// output and its exit code. One that could not run is an error, when it is
// the last, and so is ctx done (its commands stopped).
func (in *interp) capture(text string) (string, int, error) {
	l, err := parseScript(strings.TrimSpace(text))
	if err != nil || len(l.items) == 0 {
		return "", 0, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return "", 0, err
	}
	defer outR.Close()
	defer outW.Close()
	c := in.child(false)
	c.captured = true
	c.alone = len(l.items) == 1 && len(l.items[0].pipes) == 1
	c.io[1] = outW
	closeErrors, err := c.errors()
	if err != nil {
		return "", 0, err
	}
	var out strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(&out, outR)
	}()
	// Stopped, a command left by it (in the background) does not keep
	// it open.
	defer context.AfterFunc(c.ctx, func() { outR.Close() })()
	code := c.script(l)
	outW.Close()
	<-done
	closeErrors()
	if in.ctx.Err() != nil {
		return out.String(), code, in.ctx.Err()
	}
	return out.String(), code, c.failed
}

// errors gives the commands a file for their error, when they have none (not
// the terminal): its lines are messages. done waits for them.
func (in *interp) errors() (done func(), err error) {
	if in.io[2] != nil {
		return func() {}, nil
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	in.io[2] = w
	read := make(chan struct{})
	go func() {
		defer close(read)
		for b := bufio.NewReader(r); ; {
			l, err := b.ReadString('\n')
			if l = strings.TrimRight(l, "\r\n"); l != "" {
				printError(context.Background(), in.h, strings.TrimPrefix(l, errorPrefix))
			}
			if err != nil {
				return
			}
		}
	}()
	stop := context.AfterFunc(in.ctx, func() { r.Close() })
	return func() {
		w.Close()
		<-read
		stop()
		r.Close()
	}, nil
}

// pipeline runs the parts of a pipe together, the output of each the input
// of the next: the last with the terminal, as commands of the shell (as in
// zsh: "... | while read x; ..." sets its variables), the others in
// subshells without it.
func (in *interp) pipeline(parts []func(*interp) int) int {
	if err := in.running(); err != nil {
		return in.broken(err)
	}
	ctx, cancel := context.WithCancel(in.ctx)
	defer cancel()
	// c is the subshell of all of them, for their error.
	c := in.child(false)
	c.ctx = ctx
	closeErrors, err := c.errors()
	if err != nil {
		return in.broken(err)
	}
	var running []<-chan struct{}
	stdin := in.io[0]
	// prev is the pipe a part reads, closed after it.
	var prev *os.File
	last := len(parts) - 1
	for _, part := range parts[:last] {
		r, w, err := os.Pipe()
		if err != nil {
			in.fail(err)
			parts = nil
			break
		}
		p := c.child(false)
		p.ctx, p.io[0], p.io[1] = ctx, stdin, w
		done := make(chan struct{})
		running = append(running, done)
		go func(read *os.File) {
			defer close(done)
			part(p)
			w.Close()
			if read != nil {
				read.Close()
			}
		}(prev)
		stdin, prev = r, r
	}
	code := 1
	if parts != nil {
		old := in.io[0]
		in.io[0] = stdin
		code = parts[last](in)
		in.io[0] = old
	}
	if prev != nil {
		prev.Close()
	}
	if in.ctl == ctlAbort || in.stopped() {
		cancel()
	}
	for _, done := range running {
		<-done
	}
	closeErrors()
	return code
}

// runFiles runs the pipe of the stages (paths: their commands) without the
// terminal: the exit code of the last. One killed (by SIGPIPE, say) ends the
// commands.
func (in *interp) runFiles(stages []parsed, paths []string) int {
	// The parent's ends of the pipes, closed once the commands have them.
	var parents []func()
	closeParents := func() {
		for _, f := range parents {
			f()
		}
		parents = nil
	}
	defer closeParents()
	var started []*exec.Cmd
	cwd, environ := in.cwd(), in.exported()
	start := func() error {
		stdin := in.io[0]
		for i, c := range stages {
			std := [3]*os.File{stdin, in.io[1], in.io[2]}
			if i+1 < len(stages) {
				r, w, err := os.Pipe()
				if err != nil {
					return err
				}
				parents = append(parents, func() { r.Close(); w.Close() })
				stdin, std[1] = r, w
			}
			files, closeFiles, err := openRedirectionsFrom(std, c.redirs)
			if err != nil {
				return err
			}
			parents = append(parents, closeFiles)
			cmd := exec.CommandContext(in.ctx, paths[i], c.args[1:]...)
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
				return err
			}
			started = append(started, cmd)
		}
		return nil
	}
	err := start()
	closeParents()
	code := 1
	for _, c := range started {
		if err != nil {
			_ = c.Process.Kill()
		}
		_ = c.Wait()
		code = c.ProcessState.ExitCode()
	}
	switch {
	case err != nil:
		if in.ctx.Err() == nil || !errors.Is(err, in.ctx.Err()) {
			in.fail(err)
		}
		return 1
	case code < 0:
		in.ctl = ctlAbort
		return 128
	}
	return code
}
