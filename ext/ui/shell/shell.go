// Package shell is the UI "shell" of ddt-ui-shell: a buffer with a prompt,
// where each command line runs in a pseudo terminal of its own, and its
// output (with the ANSI colors) is written in the buffer. The command line
// is not given to a shell: there are builtins (cd, history, time, vim,
// with), aliases, and the expansions of parse.go.
package shell

import (
	"context"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Shougo/goda.vim/sdk"

	"github.com/Shougo/goda-term-ui-shell.vim/internal/pty"
	"github.com/Shougo/goda-term.vim/term"
)

// ANSIColorHighlights are the highlight groups of the ANSI colors and
// attributes of the output.
type ANSIColorHighlights struct {
	Bgs       []string `json:"bgs,omitempty"`
	Bold      string   `json:"bold,omitempty"`
	Fgs       []string `json:"fgs,omitempty"`
	Italic    string   `json:"italic,omitempty"`
	Underline string   `json:"underline,omitempty"`
}

// Params are the params of the UI (those of ddt-ui-shell).
type Params struct {
	// Aliases replace the first word of a command line.
	Aliases             map[string]string   `json:"aliases"`
	ANSIColorHighlights ANSIColorHighlights `json:"ansiColorHighlights"`
	// CommandLineHighlights are the groups of the command line being typed,
	// by kind (DefaultCommandLineHighlights; "": none).
	CommandLineHighlights map[string]string `json:"commandLineHighlights"`
	Cwd                   string            `json:"cwd"`
	// ExprParams are the params whose strings are Vim expressions (of
	// uiParams, the params).
	ExprParams     []string `json:"exprParams"`
	FloatingBorder any      `json:"floatingBorder"`
	// FlushIntervalMs is how often the output is written.
	FlushIntervalMs int `json:"flushIntervalMs"`
	// NoSaveHistoryCommands are not written in the history.
	NoSaveHistoryCommands []string `json:"noSaveHistoryCommands"`
	// PasswordPattern asks for a password (inputsecret()) when the output
	// matches it.
	PasswordPattern string `json:"passwordPattern"`
	Prompt          string `json:"prompt"`
	PromptHighlight string `json:"promptHighlight"`
	// PromptPattern is the prompt, a Vim regexp.
	PromptPattern       string `json:"promptPattern"`
	ShellHistoryMax     int    `json:"shellHistoryMax"`
	ShellHistoryPath    string `json:"shellHistoryPath"`
	Split               string `json:"split"`
	StartInsert         bool   `json:"startInsert"`
	UserPrompt          string `json:"userPrompt"`
	UserPromptHighlight string `json:"userPromptHighlight"`
	UserPromptPattern   string `json:"userPromptPattern"`
	// WinCol, WinHeight, WinRow and WinWidth are numbers or expressions.
	WinCol    any `json:"winCol"`
	WinHeight any `json:"winHeight"`
	WinRow    any `json:"winRow"`
	WinWidth  any `json:"winWidth"`

	// noSaveHistory: the command line is not written in the history (the
	// send action with noSaveHistory).
	noSaveHistory bool
}

// DefaultParams are those of ddt-ui-shell.
func DefaultParams() Params {
	return Params{
		Aliases:               map[string]string{},
		CommandLineHighlights: DefaultCommandLineHighlights(),
		ExprParams:            []string{"winCol", "winRow", "winHeight", "winWidth"},
		FloatingBorder:        "",
		FlushIntervalMs:       100,
		PasswordPattern:       `(Enter |Repeat |[Oo]ld |[Nn]ew |login |Kerberos |EncFS |CVS |UNIX | SMB |LDAP |\[sudo[^\]]*\] )([Pp]assword|[Pp]assphrase)`,
		Prompt:                "%",
		PromptHighlight:       "Identifier",
		PromptPattern:         "% ",
		ShellHistoryMax:       500,
		UserPromptHighlight:   "Special",
		UserPromptPattern:     "| .*",
		WinCol:                "(&columns - eval(uiParams.winWidth)) / 2",
		WinHeight:             20,
		WinRow:                "&lines / 2 - 10",
		WinWidth:              "&columns / 2",
	}
}

type ui struct{}

// New returns the UI.
func New() term.UI { return ui{} }

func (ui) Name() string { return "shell" }

func (ui) New() term.Instance { return &instance{bufnr: -1} }

type instance struct {
	mu          sync.Mutex
	name        string
	bufnr       int
	cwd, oldCwd string
	// job is the command running, if any.
	job       *pty.Pty
	stack     []string
	with      []string
	startTime time.Time
	// list is the rest of the command line running ("a && b"), nil when
	// none.
	list *commandList
	// subst is the command line whose substitutions run, before it starts
	// (nil: none).
	subst *substRun
}

// substRun is a command line whose substitutions run: cancel stops them.
type substRun struct {
	cancel context.CancelFunc
}

// commandList is the commands of a command line still to run after the
// one running, with what they run with.
type commandList struct {
	items   []listItem
	args    term.Args
	params  Params
	environ map[string]string
}

func params(a term.Args) (Params, error) { return term.DecodeParams(a.Params, DefaultParams()) }

// toInt is the integer of a number from the editor, -1 for another value.
func toInt(v any) int {
	if n, ok := sdk.Int(v); ok {
		return n
	}
	return -1
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func (t *instance) get() (bufnr int, cwd string, job *pty.Pty) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.bufnr, t.cwd, t.job
}

func printError(ctx context.Context, h sdk.Host, msg string) {
	_ = h.Cmd(ctx, "echohl ErrorMsg | echomsg "+vimString("goda-term: "+msg)+" | echohl None")
}

func vimString(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func (t *instance) Redraw(ctx context.Context, h sdk.Host, a term.Args) error {
	p, err := params(a)
	if err != nil {
		return err
	}
	cwd, ok, err := startDirectory(ctx, h, p, a)
	if err != nil || !ok {
		return err
	}
	resolved, err := h.Call(ctx, "goda_term#ui#shell#_eval_params", p)
	if err != nil {
		return err
	}
	if err := sdk.Decode(resolved, &p); err != nil {
		return err
	}
	t.mu.Lock()
	t.name = a.Options.Name
	bufnr, prevCwd := t.bufnr, t.cwd
	if prevCwd == "" {
		t.cwd = cwd
	}
	t.mu.Unlock()
	exists := false
	if bufnr > 0 {
		v, err := h.Call(ctx, "bufexists", bufnr)
		if err != nil {
			return err
		}
		exists = toInt(v) == 1
	}
	if exists {
		err = t.showBuffer(ctx, h, p, bufnr, cwd, prevCwd)
	} else {
		bufnr, err = t.newBuffer(ctx, h, p, a.Options.Name, cwd)
	}
	if err != nil {
		return err
	}
	if _, err := h.Call(ctx, "setbufvar", bufnr, "goda_term_ui_shell_prompt_pattern", p.PromptPattern); err != nil {
		return err
	}
	_, err = h.Call(ctx, "goda_term#ui#_init_variables", a.Options.Name, "shell", bufnr, cwd)
	return err
}

// startDirectory is the directory of the start (that of the params, or of
// the context), expanded, made if the user says so: ok is false when it is
// not there.
func startDirectory(ctx context.Context, h sdk.Host, p Params, a term.Args) (cwd string, ok bool, err error) {
	cwd = p.Cwd
	if cwd == "" {
		cwd = a.Context.Cwd
	}
	if v, err := h.Call(ctx, "expand", cwd); err == nil {
		cwd, _ = v.(string)
	}
	if isDir(cwd) {
		return cwd, true, nil
	}
	v, err := h.Call(ctx, "confirm", cwd+" is not a directory.  Create?", "&Yes\n&No\n&Cancel")
	if err != nil || toInt(v) != 1 {
		return "", false, err
	}
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		return "", false, err
	}
	return cwd, true, nil
}

// showBuffer shows the buffer bufnr of the session again: started in
// another directory than prevCwd, the shell goes to cwd; at a prompt
// without a command line, the prompt again.
func (t *instance) showBuffer(ctx context.Context, h sdk.Host, p Params, bufnr int, cwd, prevCwd string) error {
	v, err := h.Call(ctx, "goda_term#ui#shell#_switch", p, bufnr)
	if err != nil {
		return err
	}
	if prevCwd != "" && cwd != prevCwd {
		// Started in another directory: the shell goes there.
		if err := t.newCdPrompt(ctx, h, p, cwd); err != nil {
			return err
		}
		return t.cd(ctx, h, p, cwd)
	}
	if last, _ := v.(string); last == p.Prompt+" " {
		return t.newCommandLine(ctx, h, p, "")
	}
	return nil
}

// newBuffer makes the buffer of the session name in cwd, with its first
// prompt.
func (t *instance) newBuffer(ctx context.Context, h sdk.Host, p Params, name, cwd string) (int, error) {
	if p.Prompt == "" || p.PromptPattern == "" {
		return 0, fmt.Errorf("goda-term: the params \"prompt\" and \"promptPattern\" of the ui shell must be set")
	}
	v, err := h.Call(ctx, "goda_term#ui#shell#_new", name, p)
	if err != nil {
		return 0, err
	}
	t.mu.Lock()
	t.bufnr = toInt(v)
	bufnr := t.bufnr
	t.cwd = cwd
	t.mu.Unlock()
	return bufnr, t.newCommandLine(ctx, h, p, "")
}

func (t *instance) current(ctx context.Context, h sdk.Host) (bool, error) {
	bufnr, _, _ := t.get()
	v, err := h.Call(ctx, "bufnr", "%")
	return err == nil && toInt(v) == bufnr, err
}

// prompt is the last prompt (or message) of the buffer.
func (t *instance) prompt(ctx context.Context, h sdk.Host) string {
	bufnr, _, _ := t.get()
	v, _ := h.Call(ctx, "getbufvar", bufnr, "goda_term_ui_shell_prompt", "")
	s, _ := v.(string)
	return s
}

func (t *instance) commandLine(ctx context.Context, h sdk.Host, p Params) (string, error) {
	v, err := h.Call(ctx, "goda_term#ui#shell#_command_line", p.PromptPattern, t.prompt(ctx, h))
	s, _ := v.(string)
	return s, err
}

func (t *instance) GetInput(ctx context.Context, h sdk.Host, a term.Args) (string, error) {
	p, err := params(a)
	if err != nil {
		return "", err
	}
	if ok, err := t.current(ctx, h); err != nil || !ok || p.PromptPattern == "" {
		return "", err
	}
	v, err := h.Call(ctx, "goda_term#ui#shell#_input", p.PromptPattern, t.prompt(ctx, h))
	s, _ := v.(string)
	return s, err
}

// newCommandLine shows a new prompt with commandLine (or the prefix of
// "with", or the command line of the buffer stack); a command running is
// ended.
func (t *instance) newCommandLine(ctx context.Context, h sdk.Host, p Params, commandLine string) error {
	t.mu.Lock()
	job, subst := t.job, t.subst
	t.job, t.subst = nil, nil
	t.list = nil
	if len(t.with) > 0 {
		commandLine = strings.Join(t.with, " ") + " "
	}
	if commandLine == "" && len(t.stack) > 0 {
		commandLine = t.stack[len(t.stack)-1]
		t.stack = t.stack[:len(t.stack)-1]
	}
	bufnr := t.bufnr
	t.mu.Unlock()
	if job != nil {
		job.Close()
	}
	if subst != nil {
		subst.cancel()
	}
	_, err := h.Call(ctx, "goda_term#ui#shell#_new_command_line", bufnr, p, commandLine)
	return err
}

func (t *instance) history(ctx context.Context, h sdk.Host, p Params) string {
	if p.ShellHistoryPath == "" {
		return ""
	}
	v, _ := h.Call(ctx, "expand", p.ShellHistoryPath)
	s, _ := v.(string)
	return s
}

func (t *instance) appendHistory(ctx context.Context, h sdk.Host, p Params, line string) {
	if path := t.history(ctx, h, p); path != "" {
		if err := appendHistory(path, line, p.ShellHistoryMax); err != nil {
			printError(ctx, h, "the history: "+err.Error())
		}
	}
}

func quote(dir string) string {
	if runtime.GOOS == "windows" {
		return `"` + dir + `"`
	}
	return "'" + dir + "'"
}

func (t *instance) newCdPrompt(ctx context.Context, h sdk.Host, p Params, dir string) error {
	line := "cd " + quote(dir)
	if err := t.newCommandLine(ctx, h, p, line); err != nil {
		return err
	}
	t.appendHistory(ctx, h, p, line)
	return nil
}

// cd changes the directory ("" is $HOME, "-" the previous one), and shows
// a new prompt.
func (t *instance) cd(ctx context.Context, h sdk.Host, p Params, dir string) error {
	if ok, err := t.chdir(ctx, h, dir); !ok || err != nil {
		return err
	}
	return t.newCommandLine(ctx, h, p, "")
}

// chdir changes the directory: false when dir is not one.
func (t *instance) chdir(ctx context.Context, h sdk.Host, dir string) (bool, error) {
	t.mu.Lock()
	cwd, old := t.cwd, t.oldCwd
	t.mu.Unlock()
	abs := dir
	switch {
	case dir == "":
		abs, _ = os.UserHomeDir()
		if v, err := h.Call(ctx, "expand", "~"); err == nil {
			abs, _ = v.(string)
		}
	case dir == "-":
		abs = old
	case !filepath.IsAbs(dir):
		abs = filepath.Join(cwd, dir)
	}
	if !isDir(abs) {
		printError(ctx, h, dir+" is not a directory.")
		return false, nil
	}
	t.mu.Lock()
	t.oldCwd, t.cwd = t.cwd, abs
	t.mu.Unlock()
	_, err := h.Call(ctx, "goda_term#ui#shell#_cd", abs)
	return err == nil, err
}

// expandDirectory is path as a directory (absolute, ./..., ../..., .../),
// or "".
func (t *instance) expandDirectory(ctx context.Context, h sdk.Host, path string) string {
	_, cwd, _ := t.get()
	v, _ := h.Call(ctx, "expand", path)
	expanded, _ := v.(string)
	abs := filepath.IsAbs(expanded)
	if !abs && !strings.HasPrefix(path, "./") && !strings.HasPrefix(path, "..") && !strings.HasSuffix(path, "/") {
		return ""
	}
	dir := expanded
	if !abs {
		dir = filepath.Join(cwd, path)
	}
	if isDir(dir) {
		return dir
	}
	return ""
}

// execute runs commandLine (or types it in the command running): whether a
// command was started, which writes the next prompt itself. Its commands
// ("a && b") run one after another.
func (t *instance) execute(ctx context.Context, h sdk.Host, a term.Args, p Params, commandLine string) (bool, error) {
	_, cwd, job := t.get()
	if job != nil {
		_, err := job.Write([]byte(commandLine + "\n"))
		return false, err
	}
	if t.substituting() {
		// (No command to type it in yet.)
		printError(ctx, h, "a command substitution is running (<C-c>: terminate)")
		return false, nil
	}
	// (Of several lines, pasted: the empty line after them.)
	commandLine = strings.TrimRight(commandLine, " \t\n")
	if commandLine == "" {
		return false, nil
	}
	items, err := splitList(commandLine)
	if err != nil || len(items) == 0 {
		if err != nil {
			printError(ctx, h, err.Error())
		}
		return false, t.newCommandLine(ctx, h, p, "")
	}
	environ := map[string]string{}
	if v, err := h.Call(ctx, "environ"); err == nil {
		_ = sdk.Decode(v, &environ)
	}
	// (Its substitutions run with it, not to be written in the history.)
	if cls, err := t.parse(cwd, p, items[0].line, environ, noSubst); err == nil && len(cls[0].args) > 0 &&
		!p.noSaveHistory && !slices.Contains(p.NoSaveHistoryCommands, cls[0].args[0]) {
		t.appendHistory(ctx, h, p, commandLine)
	}
	if len(items) == 1 {
		started, _, err := t.run(ctx, h, a, p, items[0].line, environ, false)
		return started, err
	}
	t.mu.Lock()
	t.list = &commandList{items[1:], a, p, environ}
	t.mu.Unlock()
	return t.runList(ctx, h, items[0].line)
}

// runList runs line, then the commands of the list after it, until one is
// started (its end goes on with the list) or there are no more.
func (t *instance) runList(ctx context.Context, h sdk.Host, line string) (bool, error) {
	for {
		t.mu.Lock()
		l := t.list
		t.mu.Unlock()
		if l == nil {
			return false, nil
		}
		started, code, err := t.run(ctx, h, l.args, l.params, line, l.environ, true)
		if err != nil || started {
			return started, err
		}
		next, ok := t.next(code)
		if !ok {
			t.finished(ctx, h, code)
			return false, t.newCommandLine(ctx, h, l.params, "")
		}
		line = next
	}
}

// next is the command of the list to run after one that exited with
// code: "&&" after a success, "||" after a failure, ";" anyway, as in a
// shell. A command interrupted (by a signal) ends the list.
func (t *instance) next(code int) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.list == nil {
		return "", false
	}
	if code < 0 || code > 128 {
		t.list.items = nil
	}
	for len(t.list.items) > 0 {
		it := t.list.items[0]
		t.list.items = t.list.items[1:]
		if it.op == ";" || it.op == "&&" && code == 0 || it.op == "||" && code != 0 {
			return it.line, true
		}
	}
	return "", false
}

// parse is the command line line: its commands (several in a pipe), their
// aliases expanded; subst runs its command substitutions.
func (t *instance) parse(cwd string, p Params, line string, environ map[string]string,
	subst substFunc) ([]parsed, error) {
	getenv := func(k string) (string, bool) {
		v, ok := environ[k]
		return v, ok
	}
	stages, err := parsePipeline(cwd, line, getenv, subst)
	if err != nil {
		return nil, err
	}
	var out []parsed
	for _, cl := range stages {
		alias, ok := "", false
		if len(cl.args) > 0 {
			alias, ok = p.Aliases[cl.args[0]]
		}
		if !ok {
			out = append(out, cl)
			continue
		}
		// An alias may be a pipe: the assignments go to its first command,
		// the words and the redirections (after its own) to its last. (The
		// words are expanded already: not parsed again, not to run the
		// output of a substitution.)
		as, err := parsePipeline(cwd, alias, getenv, subst)
		if err != nil {
			return nil, err
		}
		maps.Copy(as[0].env, cl.env)
		last := &as[len(as)-1]
		last.args = append(last.args, cl.args[1:]...)
		last.redirs = append(last.redirs, cl.redirs...)
		out = append(out, as...)
	}
	return out, nil
}

// run runs the command line line, one command: whether it was started (it
// writes the next prompt itself, or goes on with the list), or how it
// exited. inList: of a list, which shows the next prompt.
func (t *instance) run(ctx context.Context, h sdk.Host, a term.Args, p Params, line string,
	environ map[string]string, inList bool) (started bool, code int, err error) {
	_, cwd, _ := t.get()
	// "time" first: the substitutions of the command after it run once,
	// with it.
	hasSubst := false
	look := func(string) (string, error) {
		hasSubst = true
		return "", nil
	}
	stages, err := t.parse(cwd, p, line, environ, look)
	if err == nil && len(stages[0].args) > 0 && stages[0].args[0] == "time" {
		t.mu.Lock()
		t.startTime = time.Now()
		t.mu.Unlock()
		return t.run(ctx, h, a, p, timedLine(line, stages[0].args[1:]), environ, inList)
	}
	if hasSubst && err == nil {
		return t.runSubstituted(ctx, h, a, p, line, environ, inList)
	}
	return t.runStages(ctx, h, a, p, line, stages, err, environ, inList)
}

// runSubstituted runs the command line line, whose substitutions run
// first, out of the action (Vim does not wait for them, and "terminate"
// stops them): it is started, and goes on as one that ended.
func (t *instance) runSubstituted(ctx context.Context, h sdk.Host, a term.Args, p Params, line string,
	environ map[string]string, inList bool) (started bool, code int, err error) {
	bufnr, cwd, _ := t.get()
	if _, err := h.Call(ctx, "goda_term#ui#shell#_running", bufnr); err != nil {
		return false, 0, err
	}
	sctx, cancel := context.WithCancel(context.Background())
	run := &substRun{cancel: cancel}
	t.mu.Lock()
	t.subst = run
	t.mu.Unlock()
	go func() {
		defer cancel()
		ctx := context.Background()
		stages, err := t.parse(cwd, p, line, environ, t.substituter(sctx, h, p, environ))
		t.mu.Lock()
		mine := t.subst == run
		if mine {
			t.subst = nil
		}
		t.mu.Unlock()
		if !mine {
			// A new prompt ended it.
			return
		}
		if sctx.Err() != nil {
			_, _ = h.Call(ctx, "goda_term#ui#shell#_message", bufnr, "goda-term: interrupted")
			t.afterCommand(ctx, h, p, 130)
			return
		}
		started, code, err := t.runStages(ctx, h, a, p, line, stages, err, environ, inList)
		switch {
		case err != nil:
			log.Printf("goda-term: %v", err)
		case started:
		case inList:
			t.afterCommand(ctx, h, p, code)
		default:
			// (Its prompt is there.)
			t.finished(ctx, h, code)
		}
	}()
	return true, 0, nil
}

// substituting: the substitutions of a command line run.
func (t *instance) substituting() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.subst != nil
}

// afterCommand goes on after a command that exited with code: with the
// list, or the next prompt.
func (t *instance) afterCommand(ctx context.Context, h sdk.Host, p Params, code int) {
	if next, ok := t.next(code); ok {
		if _, err := t.runList(ctx, h, next); err != nil {
			log.Printf("goda-term: %v", err)
		}
		return
	}
	t.finished(ctx, h, code)
	if err := t.newCommandLine(ctx, h, p, ""); err != nil {
		log.Printf("goda-term: %v", err)
	}
}

// runStages runs the commands of the command line line, parsed (err: it
// could not be), as run does.
func (t *instance) runStages(ctx context.Context, h sdk.Host, a term.Args, p Params, line string,
	stages []parsed, err error, environ map[string]string, inList bool) (started bool, code int, _ error) {
	// done: what did not start, and the prompt after it (not in a list).
	done := func(code int) (bool, int, error) {
		if inList {
			return false, code, nil
		}
		return false, code, t.newCommandLine(ctx, h, p, "")
	}
	if err != nil || len(stages[0].args) == 0 {
		if err != nil {
			printError(ctx, h, err.Error())
		}
		return done(1)
	}
	cl := stages[0]
	if msg := t.checkStages(stages); msg != "" {
		printError(ctx, h, msg)
		return done(1)
	}
	if ok, started, code, err := t.runInShell(ctx, h, a, p, line, cl.args, inList, done); ok {
		return started, code, err
	}
	paths, code, err := findCommands(ctx, h, stages)
	if err != nil || code != 0 {
		if err != nil {
			return false, 0, err
		}
		return done(code)
	}
	if code, err := t.start(ctx, h, p, stages, paths, environ); err != nil || code != 0 {
		if err != nil {
			return false, 0, err
		}
		return done(code)
	}
	return true, 0, nil
}

// runInShell runs what is no command to start: "cd" in a list, a builtin
// (cmd, args), or a directory alone (cd there). ok is whether it was one
// of them; then started, code and err are those of run (done: what did not
// start).
func (t *instance) runInShell(ctx context.Context, h sdk.Host, a term.Args, p Params, line string,
	cl []string, inList bool, done func(int) (bool, int, error)) (ok, started bool, code int, err error) {
	cmd, args := cl[0], cl[1:]
	if cmd == "cd" && inList {
		dir := ""
		if len(args) > 0 {
			dir = args[0]
		}
		ok, err := t.chdir(ctx, h, dir)
		return true, false, status(ok), err
	}
	if b, found := t.builtins()[cmd]; found {
		started, skip, err := b(ctx, h, a, p, args)
		if err != nil || started || skip {
			return true, started, 0, err
		}
		started, code, err := done(0)
		return true, started, code, err
	}
	if dir := t.expandDirectory(ctx, h, line); dir != "" {
		if inList {
			ok, err := t.chdir(ctx, h, dir)
			return true, false, status(ok), err
		}
		return true, false, 0, t.cd(ctx, h, p, dir)
	}
	return false, false, 0, nil
}

// timedLine is the command line after "time" (args, its words): the rest of
// the line as it is (its quotes and redirections), when it starts with
// time.
func timedLine(line string, args []string) string {
	if l := strings.TrimLeft(line, " \t"); len(l) > 4 && strings.HasPrefix(l, "time") &&
		(l[4] == ' ' || l[4] == '\t') {
		return l[5:]
	}
	return strings.Join(args, " ")
}

// checkStages is what is wrong with the commands of a pipe or of a
// builtin, as their error message ("": nothing).
func (t *instance) checkStages(stages []parsed) string {
	cmd := stages[0].args[0]
	if len(stages[0].redirs) > 0 && (cmd == "cd" || t.builtins()[cmd] != nil) {
		return "the redirections of " + cmd + " are not supported"
	}
	if len(stages) == 1 {
		return ""
	}
	for _, c := range stages {
		if len(c.args) == 0 {
			// Assignments or redirections alone.
			return errEmptyStage.Error()
		}
		if name := c.args[0]; name == "cd" || name == "time" || t.builtins()[name] != nil {
			return name + " cannot be in a pipe"
		}
	}
	if !pty.CanPipe() {
		return pty.ErrPipe.Error()
	}
	return ""
}

// findCommands is the paths of the commands of the stages, all found
// before a file of a redirection is made. code: one is not found (127),
// or redirections cannot be made (1), said already.
func findCommands(ctx context.Context, h sdk.Host, stages []parsed) (paths []string, code int, err error) {
	paths = make([]string, len(stages))
	for i, c := range stages {
		v, err := h.Call(ctx, "exepath", c.args[0])
		if err != nil {
			return nil, 0, err
		}
		paths[i], _ = v.(string)
		if paths[i] == "" {
			printError(ctx, h, c.args[0]+" is not an executable file.")
			return nil, 127, nil
		}
		if len(c.redirs) > 0 && !pty.CanRedirect() {
			printError(ctx, h, pty.ErrRedirect.Error())
			return nil, 1, nil
		}
	}
	return paths, 0, nil
}

// start starts the pipeline of the stages (paths: their commands), whose
// output goes to the buffer after its last line. code: it did not start
// (said already).
func (t *instance) start(ctx context.Context, h sdk.Host, p Params, stages []parsed, paths []string,
	environ map[string]string) (code int, err error) {
	bufnr, cwd, _ := t.get()
	ps := make([]pty.Stage, len(stages))
	for i, c := range stages {
		files, closeFiles, err := openRedirections(c.redirs)
		if err != nil {
			printError(ctx, h, err.Error())
			return 1, nil
		}
		// The command has them now (or did not start).
		defer closeFiles()
		ps[i] = pty.Stage{Path: paths[i], Args: c.args[1:], Env: commandEnv(environ, c.env),
			Stdin: files[0], Stdout: files[1], Stderr: files[2]}
	}
	cols := 80
	if v, err := h.Call(ctx, "goda_term#ui#shell#_width", bufnr); err == nil && toInt(v) > 0 {
		cols = toInt(v)
	}
	j, err := pty.StartPipeline(ps, pty.Options{Dir: cwd, Cols: cols})
	if err != nil {
		printError(ctx, h, err.Error())
		return 127, nil
	}
	t.mu.Lock()
	t.job = j
	t.mu.Unlock()
	// The line of its output, before it writes anything (a build that is
	// quiet for long shows that it runs): a new one, or the empty last line
	// a command before it in a list left.
	v, err := h.Call(ctx, "goda_term#ui#shell#_running", bufnr)
	if err != nil {
		t.mu.Lock()
		t.job = nil
		t.mu.Unlock()
		j.Close()
		return 0, err
	}
	go t.output(h, p, j, bufnr, toInt(v)-1)
	return 0, nil
}

// status is the exit status of what succeeded or not.
func status(ok bool) int {
	if ok {
		return 0
	}
	return 1
}

// output writes what the command j writes after the line promptLine, then
// the next prompt.
func (t *instance) output(h sdk.Host, p Params, j *pty.Pty, bufnr, promptLine int) {
	ctx := context.Background()
	o := &outputWriter{t: t, h: h, p: p, j: j, bufnr: bufnr, promptLine: promptLine, r: newRenderer()}
	var err error
	if o.password, err = regexp.Compile(p.PasswordPattern); err != nil {
		printError(ctx, h, "passwordPattern: "+err.Error())
		o.password = nil
	}
	chunks := readChunks(j)
	interval := time.Duration(max(p.FlushIntervalMs, 1)) * time.Millisecond
	tick := time.NewTicker(interval)
	defer tick.Stop()
loop:
	for {
		select {
		case c, ok := <-chunks:
			if !ok {
				break loop
			}
			o.write(ctx, c)
		case <-tick.C:
			o.flush(ctx)
		}
	}
	o.flush(ctx)
	o.end(ctx)
}

// readChunks is what j writes, until it ends.
func readChunks(j *pty.Pty) <-chan string {
	chunks := make(chan string)
	go func() {
		defer close(chunks)
		buf := make([]byte, 32*1024)
		for {
			n, err := j.Read(buf)
			if n > 0 {
				chunks <- string(buf[:n])
			}
			if err != nil {
				if err != io.EOF {
					log.Printf("goda-term: %v", err)
				}
				return
			}
		}
	}()
	return chunks
}

// outputWriter writes the output of the command j in the buffer bufnr,
// after the line promptLine.
type outputWriter struct {
	t          *instance
	h          sdk.Host
	p          Params
	j          *pty.Pty
	bufnr      int
	promptLine int
	r          *renderer
	da1        da1Scanner
	// password: the prompt of a password (passwordPattern; nil: none).
	password *regexp.Regexp
}

// ours: the command is still that of the buffer (a new prompt ends it, and
// the output is no more written then).
func (o *outputWriter) ours() bool {
	o.t.mu.Lock()
	defer o.t.mu.Unlock()
	return o.t.job == o.j
}

// write renders c, answers the device attributes it asks (DA1), and asks a
// password it prompts for.
func (o *outputWriter) write(ctx context.Context, c string) {
	o.r.write(c)
	if n := o.da1.count(c); n > 0 && o.j.Terminal() {
		if _, err := o.j.Write([]byte(strings.Repeat(da1Reply, n))); err != nil {
			log.Printf("goda-term: %v", err)
		}
	}
	if o.password != nil && o.password.MatchString(c) {
		o.flush(ctx)
		_ = o.h.Cmd(ctx, "normal! zz")
		v, err := o.h.Call(ctx, "inputsecret", "Password: ")
		s, _ := v.(string)
		if err == nil {
			_, _ = o.j.Write([]byte(s + "\n"))
		}
	}
}

// flush writes the lines changed in the buffer, with their colors.
func (o *outputWriter) flush(ctx context.Context) {
	first, lines := o.r.take()
	if len(lines) == 0 || !o.ours() {
		return
	}
	texts := make([]string, len(lines))
	hls := [][]any{}
	for i, l := range lines {
		texts[i] = l.text
		for _, s := range l.spans {
			if g, name, prio := o.p.ANSIColorHighlights.group(s); g != "" {
				hls = append(hls, []any{i, s.col, s.length, g, name, prio})
			}
		}
	}
	if _, err := o.h.Call(ctx, "goda_term#ui#shell#_flush", o.bufnr, o.promptLine+1+first, texts, hls); err != nil {
		log.Printf("goda-term: %v", err)
	}
}

// end waits for the command, says how it exited (and how long it took, for
// time), then goes on with the list or the next prompt.
func (o *outputWriter) end(ctx context.Context) {
	t, h := o.t, o.h
	code := o.j.Wait()
	t.mu.Lock()
	mine := t.job == o.j
	if mine {
		t.job = nil
	}
	start := t.startTime
	t.startTime = time.Time{}
	t.mu.Unlock()
	o.j.Close()
	if !mine {
		return
	}
	if code != 0 {
		_, _ = h.Call(ctx, "goda_term#ui#shell#_message", o.bufnr, fmt.Sprintf("goda-term: exit %d", code))
	}
	if !start.IsZero() {
		_, _ = h.Call(ctx, "goda_term#ui#shell#_message", o.bufnr,
			fmt.Sprintf("goda-term: %d ms", time.Since(start).Milliseconds()))
	}
	// The next command of the list ("a && b").
	t.afterCommand(ctx, h, o.p, code)
}

// finished says that the commands of the command line ended, the last
// with code: the state of the buffer, when one of them ran
// (goda_term#ui#shell#_finished()).
func (t *instance) finished(ctx context.Context, h sdk.Host, code int) {
	bufnr, _, _ := t.get()
	if _, err := h.Call(ctx, "goda_term#ui#shell#_finished", bufnr, code); err != nil {
		log.Printf("goda-term: %v", err)
	}
}

// group is the highlight of a span: the group, the name of its text
// property, and its priority. The colors are over the attributes: the
// group of bold (often with colors of its own, "Bold") adds bold to the
// color, it does not replace it.
func (c ANSIColorHighlights) group(s span) (string, string, int) {
	switch s.attr {
	case "fg":
		if s.color < len(c.Fgs) {
			return c.Fgs[s.color], fmt.Sprintf("ANSIColorFG%d", s.color), 30
		}
	case "bg":
		if s.color < len(c.Bgs) {
			return c.Bgs[s.color], fmt.Sprintf("ANSIColorBG%d", s.color), 20
		}
	case "bold":
		return c.Bold, "ANSIColorBold", 10
	case "italic":
		return c.Italic, "ANSIColorItalic", 10
	case "underline":
		return c.Underline, "ANSIColorUnderline", 10
	}
	return "", "", 0
}

// builtin runs a builtin command: whether it started a command, and
// whether it shows the next prompt itself.
type builtin func(ctx context.Context, h sdk.Host, a term.Args, p Params, args []string) (started, skipPrompt bool, err error)

func (t *instance) builtins() map[string]builtin {
	return map[string]builtin{
		// cd [dir]: $HOME without one.
		"cd": func(ctx context.Context, h sdk.Host, _ term.Args, p Params, args []string) (bool, bool, error) {
			dir := ""
			if len(args) > 0 {
				dir = args[0]
			}
			return false, true, t.cd(ctx, h, p, dir)
		},
		// history: the history.
		"history": func(ctx context.Context, h sdk.Host, _ term.Args, p Params, _ []string) (bool, bool, error) {
			lines, err := readHistory(t.history(ctx, h, p))
			if err != nil {
				printError(ctx, h, err.Error())
			}
			bufnr, _, _ := t.get()
			if len(lines) > 0 {
				// (A command line of several lines, each.)
				_, err = h.Call(ctx, "goda_term#ui#shell#_append", bufnr,
					strings.Split(strings.Join(lines, "\n"), "\n"))
			}
			return false, false, err
		},
		// time command...: and how long it took.
		// (Run by run(): of the command after it.)
		"time": func(context.Context, sdk.Host, term.Args, Params, []string) (bool, bool, error) {
			return false, false, nil
		},
		// vim file: edited.
		"vim": func(ctx context.Context, h sdk.Host, _ term.Args, p Params, args []string) (bool, bool, error) {
			if len(args) == 0 {
				return false, false, nil
			}
			if err := t.newCommandLine(ctx, h, p, ""); err != nil {
				return false, true, err
			}
			_, cwd, _ := t.get()
			path := args[0]
			if !filepath.IsAbs(path) {
				path = filepath.Join(cwd, path)
			}
			if err := h.Cmd(ctx, "execute 'edit' fnameescape("+vimString(path)+")"); err != nil {
				return false, true, err
			}
			return false, true, h.Cmd(ctx, "stopinsert")
		},
		// with words...: the command lines start with them (none: no
		// more).
		"with": func(_ context.Context, _ sdk.Host, _ term.Args, _ Params, args []string) (bool, bool, error) {
			t.mu.Lock()
			t.with = args
			t.mu.Unlock()
			return false, false, nil
		},
	}
}

func str(p term.Params, key string) string {
	s, _ := p[key].(string)
	return s
}

func (t *instance) Actions() map[string]term.Action {
	return map[string]term.Action{
		"cd":                   t.inBuffer(t.actCd),
		"executeLine":          t.onPrompt(t.actExecuteLine),
		"insert":               anywhere(t.actInsert),
		"nextPrompt":           t.search("Wn"),
		"pastePrompt":          t.onPrompt(t.actPastePrompt),
		"previousPrompt":       t.search("bWn"),
		"pushBufferStack":      t.onPrompt(t.actPushBufferStack),
		"highlightCommandLine": anywhere(t.actHighlightCommandLine),
		"redraw":               t.inBuffer(t.actRedraw),
		"send":                 anywhere(t.actSend),
		"setCommandLine":       anywhere(t.actSetCommandLine),
		"terminate":            t.inBuffer(t.actTerminate),
	}
}

// shellAction is an action of the UI, with its params.
type shellAction func(ctx context.Context, h sdk.Host, a term.Args, p Params, ap term.Params) error

// anywhere is the action f, wherever it is run.
func anywhere(f shellAction) term.Action {
	return func(ctx context.Context, h sdk.Host, a term.Args, ap term.Params) error {
		p, err := params(a)
		if err != nil {
			return err
		}
		return f(ctx, h, a, p, ap)
	}
}

// inBuffer is the action f, in the UI's buffer only.
func (t *instance) inBuffer(f shellAction) term.Action {
	return anywhere(func(ctx context.Context, h sdk.Host, a term.Args, p Params, ap term.Params) error {
		if ok, err := t.current(ctx, h); err != nil || !ok {
			return err
		}
		return f(ctx, h, a, p, ap)
	})
}

// onPrompt is the action f, in the UI's buffer, with a prompt pattern.
func (t *instance) onPrompt(f shellAction) term.Action {
	return anywhere(func(ctx context.Context, h sdk.Host, a term.Args, p Params, ap term.Params) error {
		if ok, err := t.current(ctx, h); err != nil || !ok || p.PromptPattern == "" {
			return err
		}
		return f(ctx, h, a, p, ap)
	})
}

// search is the action that goes to the prompt the search flags of Vim
// find.
func (t *instance) search(flags string) term.Action {
	return t.onPrompt(func(ctx context.Context, h sdk.Host, _ term.Args, p Params, _ term.Params) error {
		_, err := h.Call(ctx, "goda_term#ui#_search_prompt", p.PromptPattern, flags)
		return err
	})
}

// cd {directory}: the shell goes there.
func (t *instance) actCd(ctx context.Context, h sdk.Host, _ term.Args, p Params, ap term.Params) error {
	dir := str(ap, "directory")
	if err := t.newCdPrompt(ctx, h, p, dir); err != nil {
		return err
	}
	return t.cd(ctx, h, p, dir)
}

// executeLine: the command line of the cursor (a directory under it: cd
// there).
func (t *instance) actExecuteLine(ctx context.Context, h sdk.Host, a term.Args, p Params, _ term.Params) error {
	v, err := h.Call(ctx, "goda_term#ui#shell#_line_info", p.PromptPattern, t.prompt(ctx, h))
	if err != nil {
		return err
	}
	var info struct {
		CommandLine string `json:"commandLine"`
		Cfile       string `json:"cfile"`
		NotLast     bool   `json:"notLast"`
	}
	if err := sdk.Decode(v, &info); err != nil {
		return err
	}
	line := info.CommandLine
	if line == "" {
		line = t.expandDirectory(ctx, h, info.Cfile)
	}
	// A quote not closed, or a backslash at the end: it goes on in
	// the next line, as in a shell.
	if bufnr, _, job := t.get(); job == nil && !info.NotLast && incomplete(line) {
		_, err := h.Call(ctx, "goda_term#ui#shell#_continue", bufnr)
		return err
	}
	if info.NotLast || line == "" {
		// A command line of the history.
		if err := t.newCommandLine(ctx, h, p, line); err != nil {
			return err
		}
	}
	_, err = t.execute(ctx, h, a, p, line)
	return err
}

// insert {str}: typed in the command running, or the command line.
func (t *instance) actInsert(ctx context.Context, h sdk.Host, _ term.Args, p Params, ap term.Params) error {
	if _, _, job := t.get(); job != nil {
		_, err := job.Write([]byte(str(ap, "str")))
		return err
	}
	return t.newCommandLine(ctx, h, p, str(ap, "str"))
}

// pastePrompt: the command line of the cursor, in a new prompt.
func (t *instance) actPastePrompt(ctx context.Context, h sdk.Host, _ term.Args, p Params, _ term.Params) error {
	line, err := t.commandLine(ctx, h, p)
	if err != nil {
		return err
	}
	return t.newCommandLine(ctx, h, p, line)
}

// pushBufferStack: the command line put aside for the next prompt.
func (t *instance) actPushBufferStack(ctx context.Context, h sdk.Host, _ term.Args, p Params, _ term.Params) error {
	line, err := t.commandLine(ctx, h, p)
	if err != nil || line == "" {
		return err
	}
	t.mu.Lock()
	stack := append(t.stack, line)
	t.stack = nil
	t.mu.Unlock()
	err = t.newCommandLine(ctx, h, p, "")
	t.mu.Lock()
	t.stack = stack
	t.mu.Unlock()
	return err
}

// highlightCommandLine: the command line being typed is highlighted (the
// buffer notifies it as it changes: lines from lnum, the first from byte
// col, at changedtick, and $PATH).
func (t *instance) actHighlightCommandLine(ctx context.Context, h sdk.Host, _ term.Args, p Params, ap term.Params) error {
	var req struct {
		Bufnr       int      `json:"bufnr"`
		Changedtick int      `json:"changedtick"`
		Lnum        int      `json:"lnum"`
		Col         int      `json:"col"`
		Lines       []string `json:"lines"`
		Path        string   `json:"path"`
	}
	if err := sdk.Decode(map[string]any(ap), &req); err != nil {
		return err
	}
	bufnr, cwd, job := t.get()
	if req.Bufnr != bufnr || job != nil {
		return nil
	}
	home, _ := os.UserHomeDir()
	env := hlEnv{cwd: cwd, home: home, path: req.Path, aliases: p.Aliases,
		builtins: map[string]bool{}}
	for name := range t.builtins() {
		env.builtins[name] = true
	}
	spans := commandLineSpans(req.Lines, req.Lnum, req.Col, env, p.CommandLineHighlights)
	_, err := h.Call(ctx, "goda_term#ui#shell#_highlight_command_line", bufnr, req.Changedtick, req.Lnum, spans)
	return err
}

// redraw: the prompt again.
func (t *instance) actRedraw(ctx context.Context, h sdk.Host, _ term.Args, p Params, _ term.Params) error {
	bufnr, _, _ := t.get()
	v, err := h.Call(ctx, "getbufoneline", bufnr, "$")
	if last, _ := v.(string); err == nil && last == p.Prompt+" " {
		return t.newCommandLine(ctx, h, p, "")
	}
	return err
}

// send {str}: executed (noSaveHistory: not written in the history).
func (t *instance) actSend(ctx context.Context, h sdk.Host, a term.Args, p Params, ap term.Params) error {
	p.noSaveHistory, _ = ap["noSaveHistory"].(bool)
	if _, _, job := t.get(); job == nil && !t.substituting() {
		if err := t.newCommandLine(ctx, h, p, str(ap, "str")); err != nil {
			return err
		}
	}
	_, err := t.execute(ctx, h, a, p, str(ap, "str"))
	return err
}

// setCommandLine {str}: the command line of a new prompt.
func (t *instance) actSetCommandLine(ctx context.Context, h sdk.Host, _ term.Args, p Params, ap term.Params) error {
	return t.newCommandLine(ctx, h, p, str(ap, "str"))
}

// terminate: the command running ends (or a new prompt).
func (t *instance) actTerminate(ctx context.Context, h sdk.Host, _ term.Args, p Params, _ term.Params) error {
	if _, _, job := t.get(); job != nil {
		return job.Close()
	}
	t.mu.Lock()
	subst := t.subst
	t.mu.Unlock()
	if subst != nil {
		// Its substitutions stop: it says so, and goes on.
		subst.cancel()
		return nil
	}
	return t.newCommandLine(ctx, h, p, "")
}

// commandEnv is the environment of a command: environ, its assignments,
// and no pager (the buffer is no terminal for one).
func commandEnv(environ, assigned map[string]string) []string {
	fixed := map[string]string{"GIT_PAGER": "cat", "MANPAGER": "cat", "PAGER": "cat", "TERM": "xterm"}
	env := make([]string, 0, len(environ)+len(assigned)+len(fixed))
	for k, v := range environ {
		if _, ok := assigned[k]; !ok && fixed[k] == "" {
			env = append(env, k+"="+v)
		}
	}
	for k, v := range assigned {
		if fixed[k] == "" {
			env = append(env, k+"="+v)
		}
	}
	for k, v := range fixed {
		env = append(env, k+"="+v)
	}
	return env
}
