package shell

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"strconv"
	"strings"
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
	// quiet: the exit code of the commands is tested (by "if", "while" or
	// "!"): their failure is not said.
	quiet int
	// ctl is what ends the commands running: break or continue (of levels
	// loops), or all of them.
	ctl    control
	levels int
	// loops is how many loops run (the levels of break and continue).
	loops int
}

// control is what ends the commands running.
type control int

const (
	ctlNone control = iota
	ctlBreak
	ctlContinue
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
		code = in.setStatus(130)
		bufnr, _, _ := in.t.get()
		_, _ = in.h.Call(ctx, "goda_term#ui#shell#_message", bufnr, "goda-term: interrupted")
	}
	in.t.finished(ctx, in.h, code)
	if err := in.t.newCommandLine(ctx, in.h, in.p, ""); err != nil {
		log.Printf("goda-term: %v", err)
	}
}

// stopped: the commands are stopped (or ended by break or continue).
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
	if !pn.neg {
		return in.setStatus(in.command(pn.cmd))
	}
	in.quiet++
	code := in.command(pn.cmd)
	in.quiet--
	return in.setStatus(status(code != 0))
}

// setStatus makes code "$?" (that of a command killed: 130), and gives it.
func (in *interp) setStatus(code int) int {
	in.t.mu.Lock()
	in.t.status = code
	if code < 0 {
		in.t.status = 130
	}
	in.t.mu.Unlock()
	return code
}

func (in *interp) command(n scriptNode) int {
	switch n := n.(type) {
	case *simpleNode:
		return in.simple(n.line)
	case *groupNode:
		return in.list(n.body)
	case *ifNode:
		return in.ifCmd(n)
	case *whileNode:
		return in.whileCmd(n)
	case *forNode:
		return in.forCmd(n)
	}
	panic(fmt.Sprintf("goda-term: unknown node %T", n))
}

// cond runs the condition l: whether it succeeded.
func (in *interp) cond(l *listNode) bool {
	in.quiet++
	defer func() { in.quiet-- }()
	return in.list(l) == 0
}

func (in *interp) ifCmd(n *ifNode) int {
	for i, c := range n.conds {
		ok := in.cond(c)
		if in.stopped() {
			return 1
		}
		if ok {
			return in.list(n.bodies[i])
		}
	}
	if n.els != nil {
		return in.list(n.els)
	}
	return 0
}

func (in *interp) whileCmd(n *whileNode) int {
	in.loops++
	defer func() { in.loops-- }()
	code := 0
	for !in.stopped() {
		ok := in.cond(n.cond)
		if in.loopEnd() || ok == n.until {
			break
		}
		code = in.list(n.body)
		if in.loopEnd() {
			break
		}
	}
	return code
}

func (in *interp) forCmd(n *forNode) int {
	words, err := in.words(n.words)
	if err != nil {
		in.printError(err.Error())
		if errors.Is(err, errParamUnset) {
			in.ctl = ctlAbort
		}
		return 1
	}
	in.loops++
	defer func() { in.loops-- }()
	code := 0
	for _, w := range words {
		if in.stopped() {
			break
		}
		in.t.setVar(n.name, w)
		code = in.list(n.body)
		if in.loopEnd() {
			break
		}
	}
	return code
}

// words is the words of "for", expanded.
func (in *interp) words(words []string) ([]string, error) {
	if len(words) == 0 {
		return nil, nil
	}
	_, cwd, _ := in.t.get()
	line := "for " + strings.Join(words, " ")
	// (As the words of a command, "for": no assignments.)
	cl, err := parseCommandLine(cwd, line, mapLookup(in.lookup()), in.substituter(new(int)))
	if err != nil {
		return nil, err
	}
	if len(cl.redirs) > 0 {
		return nil, fmt.Errorf("a redirection in the words of for: %s", line)
	}
	return cl.args[1:], nil
}

// loopEnd: the loop that runs ends after its body (break, or what ends
// more than it); a continue of it goes on with the next.
func (in *interp) loopEnd() bool {
	switch in.ctl {
	case ctlNone:
		return false
	case ctlBreak, ctlContinue:
		if in.levels--; in.levels > 0 {
			return true
		}
		end := in.ctl == ctlBreak
		in.ctl = ctlNone
		return end
	}
	return true
}

// loopControl runs "break [n]" and "continue [n]".
func (in *interp) loopControl(cmd string, args []string) int {
	n := 1
	if len(args) > 0 {
		var err error
		if n, err = strconv.Atoi(args[0]); err != nil || n < 1 || len(args) > 1 {
			in.printError(cmd + ": bad arguments")
			return 1
		}
	}
	if in.loops == 0 {
		in.printError(cmd + ": not in a loop")
		return 1
	}
	in.ctl, in.levels = ctlBreak, min(n, in.loops)
	if cmd == "continue" {
		in.ctl = ctlContinue
	}
	return 0
}

func (in *interp) printError(msg string) { printError(context.Background(), in.h, msg) }

// lookup is the variables of the commands: those of the shell, over the
// environment, "?", and the directories of the shell, not those of Vim.
func (in *interp) lookup() map[string]string {
	m := maps.Clone(in.environ)
	in.t.mu.Lock()
	m["PWD"] = in.t.cwd
	if in.t.oldCwd != "" {
		m["OLDPWD"] = in.t.oldCwd
	}
	maps.Copy(m, in.t.vars)
	m["?"] = strconv.Itoa(in.t.status)
	in.t.mu.Unlock()
	return m
}

// exported is the environment of the commands: that of Vim, with the
// values the shell gave to its variables.
func (in *interp) exported() map[string]string {
	m := maps.Clone(in.environ)
	in.t.mu.Lock()
	for k, v := range in.t.vars {
		if _, ok := m[k]; ok {
			m[k] = v
		}
	}
	in.t.mu.Unlock()
	return m
}

func mapLookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

// substituter runs the substitutions of the commands, until they are
// stopped; code is the exit code of the last one.
func (in *interp) substituter(code *int) substFunc {
	return in.t.substituter(in.ctx, in.h, in.p, in.lookup(), in.exported(), code)
}

// simple runs the simple command (or pipe) line: its exit code.
func (in *interp) simple(line string) int {
	t, h := in.t, in.h
	ctx := context.Background()
	_, cwd, _ := t.get()
	// "time" first: the substitutions of the command after it run once,
	// with it.
	hasSubst := false
	look := func(s string) (string, error) {
		hasSubst = true
		return noSubst(s)
	}
	// substCode is the exit code of the last substitution.
	substCode := 0
	lookup := in.lookup()
	stages, err := t.parse(cwd, in.p, line, lookup, look)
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
	if hasSubst && (err == nil || errors.Is(err, errArithmetic)) {
		// They run out of the action. (An expression may be wrong only
		// without their output: "$((6 / ($(nproc) - 1)))".)
		if err := in.running(); err != nil {
			log.Printf("goda-term: %v", err)
			in.ctl = ctlAbort
			return 1
		}
		stages, err = t.parse(cwd, in.p, line, lookup, in.substituter(&substCode))
		if in.stopped() {
			return 130
		}
	}
	return in.stages(line, stages, substCode, err)
}

// stages runs the commands of the command line line, parsed (err: it
// could not be); substCode is the exit code of its last substitution.
func (in *interp) stages(line string, stages []parsed, substCode int, err error) int {
	t, h := in.t, in.h
	ctx := context.Background()
	if err != nil {
		printError(ctx, h, err.Error())
		if errors.Is(err, errParamUnset) {
			// "${NAME:?word}" ends the command line.
			in.ctl = ctlAbort
		}
		return 1
	}
	if stages, err = t.stripCommand(stages); err != nil {
		printError(ctx, h, err.Error())
		return 127
	}
	if len(stages[0].args) == 0 {
		if c := stages[0]; len(stages) == 1 && len(c.redirs) == 0 {
			// Assignments alone: variables of the shell ("x=$(false)"
			// fails). Or empty words: nothing.
			for k, v := range c.env {
				t.setVar(k, v)
			}
			return substCode
		}
		return 1
	}
	if msg := t.checkStages(stages); msg != "" {
		printError(ctx, h, msg)
		return 1
	}
	cmd, args := stages[0].args[0], stages[0].args[1:]
	if cmd == "break" || cmd == "continue" {
		return in.loopControl(cmd, args)
	}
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
