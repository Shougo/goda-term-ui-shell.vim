package shell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"slices"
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
//
// A subshell ("( )", "$( )", a part of a pipe) is one too, of its own state
// (child), whose root is that of the command line.
type interp struct {
	root    *interp
	t       *instance
	h       sdk.Host
	a       term.Args
	p       Params
	environ map[string]string
	// st is what its commands change: that of the shell, or a copy.
	st *shellState
	// io are the input, the output and the error of its commands (nil: the
	// terminal, or nothing when not term).
	io [3]*os.File
	// term: its commands may have the terminal, one after another.  Without
	// it, they run beside those that have it.
	term bool
	// captured: in "$(...)"; failed: its last command could not run, which
	// is not said yet (the command line of the "$(...)" does not run).
	captured bool
	// alone: in a "$(...)" of one command.
	alone  bool
	failed error
	// ended: what ends its commands ends those of the command line too (one
	// interrupted).
	ended bool
	// assigned are the assignments before the builtin that runs.
	assigned map[string]string
	// ctx is done when the commands are stopped: "terminate" (cancel
	// alone), or a new prompt (cancel, t.interp no more this one).
	ctx    context.Context
	cancel context.CancelFunc
	// stop: "terminate" closed the command running; those after it do not
	// run (even when it ended before it was closed).
	stop atomic.Bool
	// (Of the root alone, as ready and jobDone.)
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
	// exited: "exit" ended the commands (or a variable unset, as
	// "${NAME:?}"), with exitCode, whatever tested it.
	exited   bool
	exitCode int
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
	in := &interp{t: t, h: h, a: a, p: p, environ: environ, st: &t.shellState, term: true, ctx: ctx, cancel: cancel,
		ready: make(chan struct{}), jobDone: make(chan int, 1)}
	in.root = in
	return in
}

// child is a subshell of the commands: with the terminal (term), when they
// have it.
func (in *interp) child(term bool) *interp {
	in.t.mu.Lock()
	defer in.t.mu.Unlock()
	return &interp{root: in.root, t: in.t, h: in.h, a: in.a, p: in.p, environ: in.environ, st: in.st.clone(),
		io: in.io, term: in.term && term, ctx: in.ctx, cancel: in.cancel, quiet: in.quiet}
}

// cwd is the directory of the commands.
func (in *interp) cwd() string {
	in.t.mu.Lock()
	defer in.t.mu.Unlock()
	return in.st.cwd
}

// setVar sets the variable name.
func (in *interp) setVar(name, value string) {
	in.t.mu.Lock()
	defer in.t.mu.Unlock()
	if in.st.vars == nil {
		in.st.vars = map[string]string{}
	}
	in.st.vars[name] = value
}

// chdir changes the directory of the commands: false when dir is not one.
func (in *interp) chdir(ctx context.Context, dir string) (bool, error) {
	abs := in.t.directory(ctx, in.h, in.st, dir)
	switch {
	case abs == "":
		in.printError(dir + " is not a directory.")
		return false, nil
	case in.st == &in.t.shellState:
		return in.t.enter(ctx, in.h, abs)
	}
	in.t.mu.Lock()
	in.st.oldCwd, in.st.cwd = in.st.cwd, abs
	in.t.mu.Unlock()
	return true, nil
}

// setReady lets the action that started the commands return.
func (in *interp) setReady() { in.root.readyOnce.Do(func() { close(in.root.ready) }) }

// current: the commands are still those of the buffer (a new prompt ends
// them).
func (in *interp) current() bool {
	in.t.mu.Lock()
	defer in.t.mu.Unlock()
	return in.t.interp == in.root
}

// run runs the script, then shows the next prompt.
func (in *interp) run(script *listNode) {
	defer in.setReady()
	defer in.cancel()
	ctx := context.Background()
	code := in.script(script)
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
	if in.ctl == ctlNone && (in.ctx.Err() != nil || in.root.stop.Load()) {
		in.ctl = ctlAbort
	}
	return in.ctl != ctlNone
}

// running says that the commands run: a line for their output, and the
// state of the buffer.
func (in *interp) running() error {
	if !in.term {
		in.setReady()
		return nil
	}
	bufnr, _, _ := in.t.get()
	_, err := in.h.Call(context.Background(), "goda_term#ui#shell#_running", bufnr)
	in.setReady()
	return err
}

// script runs all of the commands of the shell, or of a subshell: its exit
// code.
func (in *interp) script(l *listNode) int {
	return in.exitStatus(in.list(l))
}

// exitStatus is the exit code of the commands that ended with code: that of
// "exit", if it ended them.
func (in *interp) exitStatus(code int) int {
	if in.exited {
		return in.setStatus(in.exitCode)
	}
	return code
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
	in.st.status = code
	if code < 0 {
		in.st.status = 130
	}
	in.t.mu.Unlock()
	return code
}

func (in *interp) command(n scriptNode) int {
	in.sayFailed()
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
	case *subshellNode:
		return in.subshell(n)
	case *pipelineNode:
		parts := make([]func(*interp) int, len(n.parts))
		for i, p := range n.parts {
			parts[i] = func(in *interp) int { return in.command(p) }
		}
		return in.pipeline(parts)
	case *redirectNode:
		return in.redirectCmd(n)
	case *timeNode:
		return in.timed(func() int { return in.command(n.cmd) })
	}
	panic(fmt.Sprintf("goda-term: unknown node %T", n))
}

// subshell runs the commands of "( )".
func (in *interp) subshell(n *subshellNode) int {
	c := in.child(true)
	code := c.script(n.body)
	in.endedBy(c)
	return code
}

// endedBy ends the commands when those of the subshell c were interrupted.
func (in *interp) endedBy(c *interp) {
	if c.ended {
		in.ctl, in.ended = ctlAbort, true
	}
}

// redirectCmd runs a compound command with its redirections.
func (in *interp) redirectCmd(n *redirectNode) int {
	cl, err := parseCommandLine(in.cwd(), n.redirs, mapLookup(in.lookup()), in.substituter(new(int)))
	if err != nil {
		in.fail(err)
		return 1
	}
	return in.redirected(cl.redirs, func() int { return in.command(n.cmd) })
}

// redirected runs f, its input and output after the redirections rs.
func (in *interp) redirected(rs []redirection, f func() int) int {
	if len(rs) == 0 {
		return f()
	}
	files, closeFiles, err := openRedirectionsFrom(in.io, rs)
	if err != nil {
		in.fail(err)
		return 1
	}
	defer closeFiles()
	defer func(io [3]*os.File) { in.io = io }(in.io)
	in.io = files
	return f()
}

// timed runs f, and says how long it took.
func (in *interp) timed(f func() int) int {
	start := time.Now()
	code := f()
	msg := fmt.Sprintf("goda-term: %d ms", time.Since(start).Milliseconds())
	if !in.term || in.io[2] != nil {
		in.printError(strings.TrimPrefix(msg, errorPrefix))
	} else if in.current() {
		bufnr, _, _ := in.t.get()
		_, _ = in.h.Call(context.Background(), "goda_term#ui#shell#_message", bufnr, msg)
	}
	return code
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
		in.fail(err)
		return 1
	}
	in.loops++
	defer func() { in.loops-- }()
	code := 0
	for _, w := range words {
		if in.stopped() {
			break
		}
		in.setVar(n.name, w)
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
	cwd := in.cwd()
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

// errorPrefix is before the errors of the shell.
const errorPrefix = "goda-term: "

// printError says the error msg: in the file of the error, or as a message.
func (in *interp) printError(msg string) {
	if f := in.io[2]; f != nil {
		fmt.Fprintln(f, errorPrefix+msg)
		return
	}
	printError(context.Background(), in.h, msg)
}

// fail says why a command could not run (in "$(...)", it is kept: when it
// is that of the last command, the command line does not run). Without a
// variable that "${NAME:?word}" wants, the commands end.
func (in *interp) fail(err error) {
	if in.captured {
		in.sayFailed()
		in.failed = err
	} else {
		in.printError(err.Error())
	}
	if errors.Is(err, errParamUnset) {
		in.ctl, in.exited, in.exitCode = ctlAbort, true, 1
	}
}

// sayFailed says the error kept by fail: another command runs after it.
func (in *interp) sayFailed() {
	if in.failed != nil {
		in.printError(in.failed.Error())
		in.failed = nil
	}
}

// broken ends the commands after err, an error of the editor.
func (in *interp) broken(err error) int {
	log.Printf("goda-term: %v", err)
	in.ctl, in.ended = ctlAbort, true
	return 1
}

// print writes the output lines of a builtin: in the buffer, or its file.
func (in *interp) print(ctx context.Context, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	text := strings.Join(lines, "\n")
	if f := in.io[1]; f != nil {
		if _, err := f.WriteString(text + "\n"); err != nil {
			// (As a command killed by SIGPIPE: nobody reads it.)
			in.ctl = ctlAbort
		}
		return nil
	}
	if !in.term {
		return nil
	}
	bufnr, _, _ := in.t.get()
	// (A line of several lines, each.)
	_, err := in.h.Call(ctx, "goda_term#ui#shell#_append", bufnr, strings.Split(text, "\n"))
	return err
}

// lookup is the variables of the commands: those of the shell, over the
// environment, "?", and the directories of the shell, not those of Vim.
func (in *interp) lookup() map[string]string {
	m := maps.Clone(in.environ)
	in.t.mu.Lock()
	defer in.t.mu.Unlock()
	maps.DeleteFunc(m, func(k, _ string) bool { return in.st.unset[k] })
	m["PWD"] = in.st.cwd
	if in.st.oldCwd != "" {
		m["OLDPWD"] = in.st.oldCwd
	}
	maps.Copy(m, in.st.vars)
	m["?"] = strconv.Itoa(in.st.status)
	return m
}

// exported is the environment of the commands: that of Vim, with the
// values the shell gave to its variables, and those of "export".
func (in *interp) exported() map[string]string {
	m := maps.Clone(in.environ)
	in.t.mu.Lock()
	defer in.t.mu.Unlock()
	maps.DeleteFunc(m, func(k, _ string) bool { return in.st.unset[k] })
	for k, v := range in.st.vars {
		if _, ok := m[k]; ok || in.st.exports[k] {
			m[k] = v
		}
	}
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
	return func(text string) (out string, err error) {
		out, *code, err = in.capture(text)
		return out, err
	}
}

// simple runs the simple command (or pipe) line: its exit code.
func (in *interp) simple(line string) int {
	t, cwd := in.t, in.cwd()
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
		return in.timed(func() int { return in.simple(timedLine(line, stages[0].args[1:])) })
	}
	if hasSubst && (err == nil || errors.Is(err, errArithmetic)) {
		// They run out of the action. (An expression may be wrong only
		// without their output: "$((6 / ($(nproc) - 1)))".)
		if err := in.running(); err != nil {
			return in.broken(err)
		}
		stages, err = t.parse(cwd, in.p, line, lookup, in.substituter(&substCode))
		if in.stopped() {
			return 130
		}
	}
	if err != nil {
		in.fail(err)
		return 1
	}
	if stages, err = in.stripCommand(stages); err != nil {
		in.fail(err)
		return 127
	}
	if len(stages) > 1 {
		return in.stages(stages)
	}
	if c := stages[0]; len(c.args) == 0 {
		// Redirections alone make their files. Assignments alone: variables
		// of the shell ("x=$(false)" fails). Or empty words: nothing.
		return in.redirected(c.redirs, func() int {
			for k, v := range c.env {
				in.setVar(k, v)
			}
			if in.alone && len(c.redirs) == 1 && c.redirs[0].fd == 0 && len(c.env) == 0 {
				// "$(< file)" is what the file has.
				if _, err := io.Copy(in.io[1], in.io[0]); err != nil {
					in.fail(err)
					return 1
				}
			}
			return substCode
		})
	}
	if !t.isBuiltin(stages[0].args[0]) {
		if dir := expandDirectory(context.Background(), in.h, cwd, line); dir != "" {
			ok, err := in.chdir(context.Background(), dir)
			if err != nil {
				log.Printf("goda-term: %v", err)
			}
			return status(ok)
		}
	}
	return in.run1(stages)
}

// stages runs the commands of a pipe: the builtins among them as parts of
// their own.
func (in *interp) stages(stages []parsed) int {
	var parts []func(*interp) int
	start := 0
	add := func(end int) {
		if part := stages[start:end]; len(part) > 0 {
			parts = append(parts, func(in *interp) int { return in.run1(part) })
		}
		start = end
	}
	for i, c := range stages {
		if len(c.args) == 0 {
			// Assignments or redirections alone.
			in.fail(errEmptyStage)
			return 1
		}
		if name := c.args[0]; in.t.isBuiltin(name) {
			if name == "time" || slices.Contains(controls, name) {
				in.fail(fmt.Errorf("%s cannot be in a pipe", name))
				return 1
			}
			add(i)
			add(i + 1)
		}
	}
	add(len(stages))
	if len(parts) == 1 {
		return in.run1(stages)
	}
	return in.pipeline(parts)
}

// run1 runs a builtin, or the executables of a pipe.
func (in *interp) run1(stages []parsed) int {
	ctx := context.Background()
	if c := stages[0]; in.t.isBuiltin(c.args[0]) {
		return in.redirected(c.redirs, func() int {
			in.assigned = c.env
			return in.builtin(ctx, c.args[0], c.args[1:])
		})
	}
	// All of them are found before a file of a redirection is made.
	paths := make([]string, len(stages))
	for i, c := range stages {
		path, err := in.commandPath(ctx, c.args[0], c.env)
		if err != nil {
			return in.broken(err)
		}
		if path == "" {
			in.fail(fmt.Errorf("%s is not an executable file", c.args[0]))
			return 127
		}
		paths[i] = path
	}
	if !in.term {
		return in.runFiles(stages, paths)
	}
	code, err := in.t.start(ctx, in, stages, paths)
	if err != nil {
		return in.broken(err)
	}
	if code != 0 {
		return code
	}
	in.setReady()
	return in.wait()
}

// builtin runs the builtin name.
func (in *interp) builtin(ctx context.Context, name string, args []string) int {
	switch name {
	case "break", "continue":
		return in.loopControl(name, args)
	case "exit":
		return in.exit(args)
	case "vim", "with":
		if !in.term {
			in.fail(fmt.Errorf("%s cannot be in $(...), nor in a pipe", name))
			return 1
		}
	}
	code, skipPrompt, err := in.t.builtins()[name](ctx, in, args)
	if err != nil {
		return in.broken(err)
	}
	if skipPrompt {
		// Its prompt is there: the commands end.
		in.ctl, in.ended = ctlAbort, true
	}
	return code
}

// exit runs "exit [n]": the commands of the subshell end, or those of the
// command line (the shell stays).
func (in *interp) exit(args []string) int {
	in.t.mu.Lock()
	code := in.st.status
	in.t.mu.Unlock()
	if len(args) > 0 {
		n, err := strconv.Atoi(args[0])
		if err != nil || len(args) > 1 {
			in.printError("exit: bad arguments")
			n = 2
		}
		code = n & 0xff
	}
	in.ctl, in.exited, in.exitCode = ctlAbort, true, code
	return code
}

// wait waits for the command started: its exit code. One interrupted (by
// a signal) ends the commands, as in a shell.
func (in *interp) wait() int {
	var code int
	select {
	case code = <-in.root.jobDone:
	case <-in.ctx.Done():
		in.t.mu.Lock()
		job := in.t.job
		in.t.mu.Unlock()
		if job != nil && in.current() {
			job.Close()
		}
		code = <-in.root.jobDone
	}
	if code < 0 || code > 128 {
		in.ctl, in.ended = ctlAbort, true
	}
	return code
}
