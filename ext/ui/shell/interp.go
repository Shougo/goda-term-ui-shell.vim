package shell

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Shougo/goda-term.vim/term"
	"github.com/Shougo/goda.vim/sdk"
)

// interp runs the commands of a command line (its script) one after
// another, out of the action that started it: the action waits only until
// the first command starts (or a substitution runs), so that Vim is not
// held while they run, and "terminate" stops them.
type interp struct {
	t       *instance
	h       sdk.Host
	a       term.Args
	p       Params
	environ map[string]string
	// ctx is done when the commands are stopped: "terminate" (cancel
	// alone), or a new prompt (cancel, t.interp no more this one).
	ctx    context.Context
	cancel context.CancelFunc
	// stop: "terminate" closed the command running; those after it do not
	// run (even when it ended before it was closed).
	stop atomic.Bool
	// ready is closed when the action that started the commands can
	// return.
	ready     chan struct{}
	readyOnce sync.Once
	// jobDone is the exit code of the command started, when it ends.
	jobDone chan int
	// ctl is what ends the commands running.
	ctl control
}

// control is what ends the commands running.
type control int

const (
	ctlNone control = iota
	// ctlAbort: all of them.
	ctlAbort
)

func newInterp(t *instance, h sdk.Host, a term.Args, p Params, environ map[string]string) *interp {
	ctx, cancel := context.WithCancel(context.Background())
	return &interp{t: t, h: h, a: a, p: p, environ: environ, ctx: ctx, cancel: cancel,
		ready: make(chan struct{}), jobDone: make(chan int, 1)}
}

// setReady lets the action that started the commands return.
func (in *interp) setReady() { in.readyOnce.Do(func() { close(in.ready) }) }

// current: the commands are still those of the buffer (a new prompt ends
// them).
func (in *interp) current() bool {
	in.t.mu.Lock()
	defer in.t.mu.Unlock()
	return in.t.interp == in
}

// run runs the script, then shows the next prompt.
func (in *interp) run(script *listNode) {
	defer in.setReady()
	defer in.cancel()
	ctx := context.Background()
	code := in.list(script)
	if !in.current() {
		// A new prompt ended them.
		return
	}
	if in.ctx.Err() != nil {
		code = 130
		bufnr, _, _ := in.t.get()
		_, _ = in.h.Call(ctx, "goda_term#ui#shell#_message", bufnr, "goda-term: interrupted")
	}
	in.t.finished(ctx, in.h, code)
	if err := in.t.newCommandLine(ctx, in.h, in.p, ""); err != nil {
		log.Printf("goda-term: %v", err)
	}
}

// stopped: the commands are stopped.
func (in *interp) stopped() bool {
	if in.ctl == ctlNone && (in.ctx.Err() != nil || in.stop.Load()) {
		in.ctl = ctlAbort
	}
	return in.ctl != ctlNone
}

// running says that the commands run: a line for their output, and the
// state of the buffer.
func (in *interp) running() error {
	bufnr, _, _ := in.t.get()
	_, err := in.h.Call(context.Background(), "goda_term#ui#shell#_running", bufnr)
	in.setReady()
	return err
}

// list runs the commands of l: the exit code of the last.
func (in *interp) list(l *listNode) int {
	code := 0
	for _, ao := range l.items {
		if in.stopped() {
			break
		}
		code = in.andOr(ao)
	}
	return code
}

// andOr runs the pipelines of ao: "&&" after a success, "||" after a
// failure.
func (in *interp) andOr(ao *andOrNode) int {
	code := in.pipe(ao.pipes[0])
	for i, op := range ao.ops {
		if in.stopped() {
			break
		}
		if op == "&&" && code != 0 || op == "||" && code == 0 {
			continue
		}
		code = in.pipe(ao.pipes[i+1])
	}
	return code
}

func (in *interp) pipe(pn *pipeNode) int {
	return in.command(pn.cmd)
}

func (in *interp) command(n scriptNode) int {
	switch n := n.(type) {
	case *simpleNode:
		return in.simple(n.line)
	}
	panic(fmt.Sprintf("goda-term: unknown node %T", n))
}

func mapLookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

// substituter runs the substitutions of the commands, until they are
// stopped.
func (in *interp) substituter() substFunc {
	return in.t.substituter(in.ctx, in.h, in.p, in.environ)
}

// simple runs the simple command (or pipe) line: its exit code.
func (in *interp) simple(line string) int {
	t, h := in.t, in.h
	ctx := context.Background()
	_, cwd, _ := t.get()
	// "time" first: the substitutions of the command after it run once,
	// with it.
	hasSubst := false
	look := func(string) (string, error) {
		hasSubst = true
		return "", nil
	}
	stages, err := t.parse(cwd, in.p, line, in.environ, look)
	if err == nil && len(stages[0].args) > 0 && stages[0].args[0] == "time" {
		start := time.Now()
		code := in.simple(timedLine(line, stages[0].args[1:]))
		if in.current() {
			bufnr, _, _ := t.get()
			_, _ = h.Call(ctx, "goda_term#ui#shell#_message", bufnr,
				fmt.Sprintf("goda-term: %d ms", time.Since(start).Milliseconds()))
		}
		return code
	}
	if hasSubst && err == nil {
		// They run out of the action.
		if err := in.running(); err != nil {
			log.Printf("goda-term: %v", err)
			in.ctl = ctlAbort
			return 1
		}
		stages, err = t.parse(cwd, in.p, line, in.environ, in.substituter())
		if in.stopped() {
			return 130
		}
	}
	return in.stages(line, stages, err)
}

// stages runs the commands of the command line line, parsed (err: it
// could not be).
func (in *interp) stages(line string, stages []parsed, err error) int {
	t, h := in.t, in.h
	ctx := context.Background()
	if err != nil {
		printError(ctx, h, err.Error())
		return 1
	}
	if len(stages[0].args) == 0 {
		return 1
	}
	if msg := t.checkStages(stages); msg != "" {
		printError(ctx, h, msg)
		return 1
	}
	cmd, args := stages[0].args[0], stages[0].args[1:]
	if b, found := t.builtins()[cmd]; found {
		code, skipPrompt, err := b(ctx, h, in.a, in.p, args)
		if err != nil {
			log.Printf("goda-term: %v", err)
			in.ctl = ctlAbort
			return 1
		}
		if skipPrompt {
			// Its prompt is there: the commands end.
			in.ctl = ctlAbort
		}
		return code
	}
	if dir := t.expandDirectory(ctx, h, line); dir != "" {
		ok, err := t.chdir(ctx, h, dir)
		if err != nil {
			log.Printf("goda-term: %v", err)
		}
		return status(ok)
	}
	paths, code, err := findCommands(ctx, h, stages)
	if err != nil {
		log.Printf("goda-term: %v", err)
		in.ctl = ctlAbort
		return 1
	}
	if code != 0 {
		return code
	}
	code, err = t.start(ctx, h, in, stages, paths)
	if err != nil {
		log.Printf("goda-term: %v", err)
		in.ctl = ctlAbort
		return 1
	}
	if code != 0 {
		return code
	}
	in.setReady()
	return in.wait()
}

// wait waits for the command started: its exit code. One interrupted (by
// a signal) ends the commands, as in a shell.
func (in *interp) wait() int {
	var code int
	select {
	case code = <-in.jobDone:
	case <-in.ctx.Done():
		in.t.mu.Lock()
		job := in.t.job
		in.t.mu.Unlock()
		if job != nil && in.current() {
			job.Close()
		}
		code = <-in.jobDone
	}
	if code < 0 || code > 128 {
		in.ctl = ctlAbort
	}
	return code
}
