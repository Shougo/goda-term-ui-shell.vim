// Package shell is the UI "shell" of ddt-ui-shell: a buffer with a prompt,
// where each command line runs in a pseudo terminal of its own, and its
// output (with the ANSI colors) is written in the buffer. The command line
// is not given to a shell: there are builtins (cd, history, test, time,
// vim, with, and those of the user: builtin.go), aliases, the expansions
// of parse.go, and the compound commands of script.go, run by interp.go.
package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Shougo/goda.vim/sdk"

	"github.com/Shougo/goda-term-ui-shell.vim/internal/pty"
	"github.com/Shougo/goda-term.vim/kitty"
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
	// Builtins are builtin commands of the user, by name (see Builtin):
	// those of New only (not of the uiParams). A builtin of the shell, or
	// a reserved word, of the same name is run instead.
	Builtins map[string]Builtin `json:"-"`
	// BuiltinCompletions are the completions of the arguments of the
	// builtins, by name: the type of getcompletion() of each argument
	// ("function", "file", ...; "": none), the last one that of those
	// after it (the source shellbuiltin).
	BuiltinCompletions map[string][]string `json:"builtinCompletions"`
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
	PromptPattern string `json:"promptPattern"`
	// Scrollback is how many lines the buffer keeps: the first ones are
	// deleted when there are more (negative: all are kept).
	Scrollback          int    `json:"scrollback"`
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
		Scrollback:            10000,
		ShellHistoryMax:       500,
		UserPromptHighlight:   "Special",
		UserPromptPattern:     "| .*",
		WinCol:                "(&columns - eval(uiParams.winWidth)) / 2",
		WinHeight:             20,
		WinRow:                "&lines / 2 - 10",
		WinWidth:              "&columns / 2",
	}
}

type ui struct{ p Params }

// New returns the UI with p, its params in the binary, over DefaultParams
// (the zero fields of p are the defaults): the uiParams of the options go
// over them.
func New(p Params) term.UI { return ui{p} }

func (ui) Name() string { return "shell" }

func (u ui) New() term.Instance { return &instance{p: u.p, bufnr: -1} }

type instance struct {
	// p are the params of New.
	p           Params
	mu          sync.Mutex
	name        string
	bufnr       int
	cwd, oldCwd string
	// job is the command running, if any.
	job   *pty.Pty
	stack []string
	with  []string
	// interp runs the commands of the command line, nil when none.
	interp *interp
	// vars are the variables of the shell ("name=value" alone).
	vars map[string]string
	// status is the exit code of the last command ("$?").
	status int
}

// setVar sets the variable name of the shell.
func (t *instance) setVar(name, value string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.vars == nil {
		t.vars = map[string]string{}
	}
	t.vars[name] = value
}

// running: the commands of a command line run.
func (t *instance) running() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.interp != nil
}

// params are those of New over DefaultParams, and the uiParams over them.
func (t *instance) params(a term.Args) (Params, error) {
	p := t.p
	v, def := reflect.ValueOf(&p).Elem(), reflect.ValueOf(DefaultParams())
	for i := range v.NumField() {
		if f := v.Field(i); f.CanSet() && f.IsZero() {
			f.Set(def.Field(i))
		}
	}
	// A copy: the uiParams go over its maps and slices.
	b, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	var base Params
	if err := json.Unmarshal(b, &base); err != nil {
		return p, err
	}
	return term.DecodeParams(a.Params, base)
}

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
	p, err := t.params(a)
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
	// The names of the builtins, for a completion of the command lines.
	if _, err := h.Call(ctx, "setbufvar", bufnr, "goda_term_ui_shell_builtins", t.builtinNames()); err != nil {
		return err
	}
	completions := p.BuiltinCompletions
	if completions == nil {
		completions = map[string][]string{}
	}
	if _, err := h.Call(ctx, "setbufvar", bufnr, "goda_term_ui_shell_builtin_completions", completions); err != nil {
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
	if !isDir(cwd) {
		// (expand() runs a command in backquotes, and matches "[x]": not
		// for a directory that is there.)
		if v, err := h.Call(ctx, "expand", cwd); err == nil {
			cwd, _ = v.(string)
		}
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
	p, err := t.params(a)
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
	job, in := t.job, t.interp
	t.job, t.interp = nil, nil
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
	if in != nil {
		in.cancel()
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
	return shellQuote(dir)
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
	bufnr := t.bufnr
	t.mu.Unlock()
	_, err := h.Call(ctx, "goda_term#ui#shell#_cd", abs, bufnr)
	return err == nil, err
}

// expandDirectory is path as a directory (absolute, ./..., ../..., .../),
// or "".
func (t *instance) expandDirectory(ctx context.Context, h sdk.Host, path string) string {
	_, cwd, _ := t.get()
	expanded := path
	if !filepath.IsAbs(path) || !isDir(path) {
		if strings.Contains(path, "`") {
			// A command line: expand() would run what is in the
			// backquotes, which the command line runs itself.
			return ""
		}
		v, _ := h.Call(ctx, "expand", path)
		expanded, _ = v.(string)
	}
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

// isDirectoryLine is whether line, as it is, is a directory that
// expandDirectory takes.
func (t *instance) isDirectoryLine(line string) bool {
	if filepath.IsAbs(line) {
		return isDir(line)
	}
	_, cwd, _ := t.get()
	return (strings.HasPrefix(line, "./") || strings.HasPrefix(line, "..") || strings.HasSuffix(line, "/")) &&
		isDir(filepath.Join(cwd, line))
}

// execute runs commandLine (or types it in the command running). Its
// commands run out of the action, which waits only until the first one
// starts.
func (t *instance) execute(ctx context.Context, h sdk.Host, a term.Args, p Params, commandLine string) error {
	_, cwd, job := t.get()
	if job != nil {
		_, err := job.Write([]byte(commandLine + "\n"))
		return err
	}
	if t.running() {
		// (No command to type it in.)
		printError(ctx, h, "a command line is running (<C-c>: terminate)")
		return nil
	}
	// (Of several lines, pasted: the empty line after them.)
	commandLine = strings.TrimRight(commandLine, " \t\n")
	if commandLine == "" {
		return nil
	}
	script, err := parseScript(commandLine)
	if errors.Is(err, errUnsupported) && t.isDirectoryLine(commandLine) {
		// "cd" to it, whatever its name has ("./Program Files (x86)").
		script, err = &listNode{items: []*andOrNode{{pipes: []*pipeNode{{cmd: &simpleNode{commandLine}}}}}}, nil
	}
	if err != nil || len(script.items) == 0 {
		if err != nil {
			printError(ctx, h, err.Error())
		}
		return t.newCommandLine(ctx, h, p, "")
	}
	environ := map[string]string{}
	if v, err := h.Call(ctx, "environ"); err == nil {
		_ = sdk.Decode(v, &environ)
	}
	if name := t.firstCommand(cwd, p, script, environ); name != "" &&
		!p.noSaveHistory && !slices.Contains(p.NoSaveHistoryCommands, name) {
		t.appendHistory(ctx, h, p, commandLine)
	}
	in := newInterp(t, h, a, p, environ)
	t.mu.Lock()
	t.interp = in
	t.mu.Unlock()
	go in.run(script)
	// (A loop of builtins alone does not hold Vim either.)
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-in.ready:
	case <-timer.C:
	}
	return nil
}

// firstCommand is the name of the first command of the script, "" when it
// cannot be parsed (its substitutions do not run). That of a compound
// command is its reserved word.
func (t *instance) firstCommand(cwd string, p Params, script *listNode, environ map[string]string) string {
	switch n := script.items[0].pipes[0].cmd.(type) {
	case *simpleNode:
		lookup := maps.Clone(environ)
		t.mu.Lock()
		maps.Copy(lookup, t.vars)
		t.mu.Unlock()
		if cls, err := t.parse(cwd, p, n.line, lookup, noSubst); err == nil && len(cls[0].args) > 0 {
			return cls[0].args[0]
		}
		return ""
	case *forNode:
		return "for"
	case *whileNode:
		if n.until {
			return "until"
		}
		return "while"
	case *ifNode:
		return "if"
	}
	return "{"
}

// parse is the command line line: its commands (several in a pipe), their
// aliases expanded, with the variables of lookup; subst runs its command
// substitutions.
func (t *instance) parse(cwd string, p Params, line string, lookup map[string]string,
	subst substFunc) ([]parsed, error) {
	getenv := mapLookup(lookup)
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
		if _, err := parseScript(alias); errors.Is(err, errUnsupported) {
			return nil, err
		}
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

// start starts the pipeline of the stages (paths: their commands) of the
// commands of in, whose output goes to the buffer after its last line.
// code: it did not start (said already).
func (t *instance) start(ctx context.Context, h sdk.Host, in *interp, stages []parsed, paths []string) (code int, err error) {
	bufnr, cwd, _ := t.get()
	p, environ := in.p, in.exported()
	ps := make([]pty.Stage, len(stages))
	var stdin *os.File
	for i, c := range stages {
		std := [3]*os.File{stdin, nil, nil}
		if i+1 < len(stages) {
			// (Its redirections are from it: "a 2>&1 | b" gives b the error.)
			r, w, err := os.Pipe()
			if err != nil {
				return 0, err
			}
			defer r.Close()
			defer w.Close()
			stdin, std[1] = r, w
		}
		files, closeFiles, err := openRedirectionsFrom(std, c.redirs)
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
	info := getImageInfo(ctx, h, bufnr)
	opts := pty.Options{Dir: cwd, Rows: termRows, Cols: cols, Piped: true}
	if info.ok {
		opts.Width, opts.Height = cols*info.cellWidth, termRows*info.cellHeight
	}
	j, err := pty.StartPipeline(ps, opts)
	if err != nil {
		printError(ctx, h, err.Error())
		return 127, nil
	}
	t.mu.Lock()
	ours := t.interp == in && in.ctx.Err() == nil
	if ours {
		t.job = j
	}
	t.mu.Unlock()
	if !ours {
		// Stopped before it started.
		j.Close()
		return 130, nil
	}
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
	go t.output(h, p, in, j, bufnr, toInt(v)-1, info, cols)
	return 0, nil
}

// status is the exit status of what succeeded or not.
func status(ok bool) int {
	if ok {
		return 0
	}
	return 1
}

// output writes what the command j (of the commands of in) writes after
// the line promptLine, with the images it shows as info says (in a
// terminal of cols columns).
func (t *instance) output(h sdk.Host, p Params, in *interp, j *pty.Pty, bufnr, promptLine int,
	info imageInfo, cols int) {
	ctx := context.Background()
	o := &outputWriter{t: t, h: h, p: p, in: in, quiet: in.quiet > 0, j: j, bufnr: bufnr,
		promptLine: promptLine, r: newRenderer(), info: info, kitty: info.filter(cols),
		shown: map[int]bool{}}
	o.withImages()
	var err error
	if o.password, err = regexp.Compile(p.PasswordPattern); err != nil {
		printError(ctx, h, "passwordPattern: "+err.Error())
		o.password = nil
	}
	chunks := readChunks(j)
	pace := pace{interval: time.Duration(max(p.FlushIntervalMs, 1)) * time.Millisecond}
	// due: the output is written in the buffer then (stopped: there is none).
	due := time.NewTimer(0)
	due.Stop()
loop:
	for {
		in := chunks
		if o.r.full() {
			// The command waits, as for a terminal that is slow.
			in = nil
		}
		select {
		case c, ok := <-in:
			if !ok {
				break loop
			}
			waiting := o.r.size > 0
			o.write(ctx, c)
			if full := o.r.full(); full || !waiting {
				due.Reset(pace.wait(time.Now(), full))
			}
		case <-due.C:
			start := time.Now()
			o.flush(ctx)
			pace.flushed(start, time.Now())
		}
	}
	due.Stop()
	if o.kitty != nil {
		o.r.write(string(o.kitty.Flush()))
	}
	o.flush(ctx)
	if o.ours() {
		o.showImages(ctx, true)
	}
	o.end(ctx)
}

// pace is when the output is written in the buffer: each interval, and
// sooner when there is much of it, but the editor has at least as much time
// for the user as it takes for the output.
type pace struct {
	interval time.Duration
	// last is when it was written last, took how long that took.
	last time.Time
	took time.Duration
}

// firstWait is how long the first output waits for more, at most.
const firstWait = 10 * time.Millisecond

// wait is how long the output waits at now (full: it is much).
func (p *pace) wait(now time.Time, full bool) time.Duration {
	if full {
		return max(p.last.Add(p.took).Sub(now), 0)
	}
	return max(p.last.Add(max(p.interval, p.took)).Sub(now), min(firstWait, p.interval))
}

func (p *pace) flushed(start, end time.Time) { p.last, p.took = end, end.Sub(start) }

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
// after the line promptLine (0 or less: lines of the output were deleted at
// the start of the buffer, scrollback).
type outputWriter struct {
	t *instance
	h sdk.Host
	p Params
	// in runs the commands, j among them; quiet: its exit code is tested
	// (not said).
	in         *interp
	quiet      bool
	j          *pty.Pty
	bufnr      int
	promptLine int
	r          *renderer
	da1        da1Scanner
	// password: the prompt of a password (passwordPattern; nil: none).
	password *regexp.Regexp
	// The images it shows (kitty: nil when the editor does not), and
	// those shown already (by the n of kitty).
	info  imageInfo
	kitty *kitty.Filter
	shown map[int]bool
}

// ours: the command is still that of the buffer (a new prompt ends it, and
// the output is no more written then).
func (o *outputWriter) ours() bool {
	o.t.mu.Lock()
	defer o.t.mu.Unlock()
	return o.t.job == o.j
}

// write renders c, answers the device attributes it asks (DA1) and what
// kitty answers, and asks a password it prompts for.
func (o *outputWriter) write(ctx context.Context, c string) {
	if o.kitty != nil {
		c = string(o.kitty.Write([]byte(c)))
		if rs := o.kitty.TakeResponses(); len(rs) > 0 && o.j.Terminal() {
			if _, err := o.j.Write([]byte(strings.Join(rs, ""))); err != nil {
				log.Printf("goda-term: %v", err)
			}
		}
	}
	o.r.write(c)
	if n := o.da1.count(c); n > 0 && o.j.Terminal() {
		if _, err := o.j.Write([]byte(strings.Repeat(da1Reply, n))); err != nil {
			log.Printf("goda-term: %v", err)
		}
	}
	if o.password != nil && o.password.MatchString(lastPart(c)) {
		o.flush(ctx)
		_ = o.h.Cmd(ctx, "normal! zz")
		v, err := o.h.Call(ctx, "inputsecret", "Password: ")
		s, _ := v.(string)
		if err == nil {
			_, _ = o.j.Write([]byte(s + "\n"))
		}
	}
}

// maxPrompt is how much of the end of the output the prompt of a password is
// looked for in.
const maxPrompt = 512

// lastPart is the last lines of the output c, of maxPrompt bytes at most (or
// the end of the last one): a command that asks something waits after it. The
// pattern of a password is slow for the whole of a large output, and is not a
// prompt in the middle of it.
func lastPart(c string) string {
	if len(c) <= maxPrompt {
		return c
	}
	c = c[len(c)-maxPrompt:]
	if i := strings.IndexByte(c, '\n'); i >= 0 && i < len(c)-1 {
		c = c[i+1:]
	}
	return c
}

// flush writes the lines changed in the buffer, with their colors.
func (o *outputWriter) flush(ctx context.Context) {
	first, lines := o.r.take()
	lnum := o.promptLine + 1 + first
	if lnum < 1 {
		// Above the lines kept (scrollback).
		lines = lines[min(1-lnum, len(lines)):]
		lnum = 1
	}
	if len(lines) == 0 || !o.ours() {
		return
	}
	texts, hls := o.p.ANSIColorHighlights.texts(lines, lnum)
	v, err := o.h.Call(ctx, "goda_term#ui#shell#_flush", o.bufnr, lnum, texts, hls, !o.r.partial, o.p.Scrollback)
	if err != nil {
		log.Printf("goda-term: %v", err)
		return
	}
	// The lines deleted at the start of the buffer.
	o.promptLine -= max(toInt(v), 0)
	o.showImages(ctx, false)
}

// end waits for the command, says how it exited, and gives its exit code
// to the commands it is of.
func (o *outputWriter) end(ctx context.Context) {
	t, h := o.t, o.h
	code := o.j.Wait()
	t.mu.Lock()
	mine := t.job == o.j
	if mine {
		t.job = nil
	}
	t.mu.Unlock()
	o.j.Close()
	if mine && code != 0 && !o.quiet {
		_, _ = h.Call(ctx, "goda_term#ui#shell#_message", o.bufnr, fmt.Sprintf("goda-term: exit %d", code))
	}
	select {
	case o.in.jobDone <- code:
	default:
	}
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

// texts are the texts of the lines, from the line lnum of the buffer, and
// their highlights, [group, name, priority, ranges] for each name, the
// ranges as prop_add_list() of Vim has them: [lnum, col, lnum, the col after
// it]. (Thousands of them in the colored output of a command: the editor
// takes longer to read them than to add them.)
func (c ANSIColorHighlights) texts(lines []outLine, lnum int) ([]string, [][]any) {
	type key struct {
		attr  string
		color int
	}
	texts := make([]string, len(lines))
	var keys []key
	ranges := map[key][][4]int{}
	for i, l := range lines {
		texts[i] = l.text
		for _, s := range l.spans {
			k := key{s.attr, s.color}
			rs, ok := ranges[k]
			if !ok {
				keys = append(keys, k)
			}
			ranges[k] = append(rs, [4]int{lnum + i, s.col, lnum + i, s.col + s.length})
		}
	}
	hls := [][]any{}
	for _, k := range keys {
		if g, name, prio := c.group(span{attr: k.attr, color: k.color}); g != "" {
			hls = append(hls, []any{g, name, prio, ranges[k]})
		}
	}
	return texts, hls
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

// builtin runs a builtin command: its exit code, and whether it showed
// the next prompt itself (the commands after it do not run).
type builtin func(ctx context.Context, h sdk.Host, a term.Args, p Params, args []string) (code int, skipPrompt bool, err error)

func (t *instance) builtins() map[string]builtin {
	bs := map[string]builtin{}
	for name, b := range t.p.Builtins {
		if b != nil {
			bs[name] = t.userBuiltin(name, b)
		}
	}
	// Those of the shell over those of the user.
	maps.Copy(bs, t.ownBuiltins())
	return bs
}

// ownBuiltins are the builtins of the shell.
func (t *instance) ownBuiltins() map[string]builtin {
	return map[string]builtin{
		// cd [dir]: $HOME without one.
		"cd": func(ctx context.Context, h sdk.Host, _ term.Args, _ Params, args []string) (int, bool, error) {
			dir := ""
			if len(args) > 0 {
				dir = args[0]
			}
			ok, err := t.chdir(ctx, h, dir)
			return status(ok), false, err
		},
		// command -v|-V name..., type name..., which name...: what runs
		// each name (command.go). (With a name and no -v or -V, "command"
		// runs the name: stripCommand().)
		"command": t.printLookup(t.commandLookup),
		"type":    t.printLookup(t.typeLookup),
		"which":   t.printLookup(t.whichLookup),
		// history: the history.
		"history": func(ctx context.Context, h sdk.Host, _ term.Args, p Params, _ []string) (int, bool, error) {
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
			return 0, false, err
		},
		// test expr, [ expr ]: whether expr is true (as test(1), in Go for
		// Windows).
		"test": t.test("test"),
		"[":    t.test("["),
		// time command...: and how long it took.
		// (Run by interp.simple(): of the command after it.)
		"time": func(context.Context, sdk.Host, term.Args, Params, []string) (int, bool, error) {
			return 0, false, nil
		},
		// vim file: edited.
		"vim": func(ctx context.Context, h sdk.Host, _ term.Args, p Params, args []string) (int, bool, error) {
			if len(args) == 0 {
				return 0, false, nil
			}
			if err := t.newCommandLine(ctx, h, p, ""); err != nil {
				return 0, true, err
			}
			_, cwd, _ := t.get()
			path := args[0]
			if !filepath.IsAbs(path) {
				path = filepath.Join(cwd, path)
			}
			if err := h.Cmd(ctx, "execute 'edit' fnameescape("+vimString(path)+")"); err != nil {
				return 0, true, err
			}
			return 0, true, h.Cmd(ctx, "stopinsert")
		},
		// with words...: the command lines start with them (none: no
		// more).
		"with": func(_ context.Context, _ sdk.Host, _ term.Args, _ Params, args []string) (int, bool, error) {
			t.mu.Lock()
			t.with = args
			t.mu.Unlock()
			return 0, false, nil
		},
	}
}

// test is the builtin test (name "test" or "["): its exit code is 0 when
// the expression is true, 1 when it is false, 2 when it is wrong.
func (t *instance) test(name string) builtin {
	return func(ctx context.Context, h sdk.Host, _ term.Args, _ Params, args []string) (int, bool, error) {
		if name == "[" {
			if len(args) == 0 || args[len(args)-1] != "]" {
				printError(ctx, h, `[: "]" is missing`)
				return 2, false, nil
			}
			args = args[:len(args)-1]
		}
		_, cwd, _ := t.get()
		ok, err := evalTest(cwd, args)
		if err != nil {
			printError(ctx, h, err.Error())
			return 2, false, nil
		}
		return status(ok), false, nil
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
		"insert":               t.anywhere(t.actInsert),
		"nextPrompt":           t.search("Wn"),
		"pastePrompt":          t.onPrompt(t.actPastePrompt),
		"previousPrompt":       t.search("bWn"),
		"pushBufferStack":      t.onPrompt(t.actPushBufferStack),
		"highlightCommandLine": t.anywhere(t.actHighlightCommandLine),
		"redraw":               t.inBuffer(t.actRedraw),
		"send":                 t.anywhere(t.actSend),
		"setCommandLine":       t.anywhere(t.actSetCommandLine),
		"terminate":            t.inBuffer(t.actTerminate),
	}
}

// shellAction is an action of the UI, with its params.
type shellAction func(ctx context.Context, h sdk.Host, a term.Args, p Params, ap term.Params) error

// anywhere is the action f, wherever it is run.
func (t *instance) anywhere(f shellAction) term.Action {
	return func(ctx context.Context, h sdk.Host, a term.Args, ap term.Params) error {
		p, err := t.params(a)
		if err != nil {
			return err
		}
		return f(ctx, h, a, p, ap)
	}
}

// inBuffer is the action f, in the UI's buffer only.
func (t *instance) inBuffer(f shellAction) term.Action {
	return t.anywhere(func(ctx context.Context, h sdk.Host, a term.Args, p Params, ap term.Params) error {
		if ok, err := t.current(ctx, h); err != nil || !ok {
			return err
		}
		return f(ctx, h, a, p, ap)
	})
}

// onPrompt is the action f, in the UI's buffer, with a prompt pattern.
func (t *instance) onPrompt(f shellAction) term.Action {
	return t.anywhere(func(ctx context.Context, h sdk.Host, a term.Args, p Params, ap term.Params) error {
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
	if bufnr, _, job := t.get(); job == nil && !t.running() && !info.NotLast && incomplete(line) {
		_, err := h.Call(ctx, "goda_term#ui#shell#_continue", bufnr)
		return err
	}
	if info.NotLast || line == "" {
		// A command line of the history.
		if err := t.newCommandLine(ctx, h, p, line); err != nil {
			return err
		}
	}
	return t.execute(ctx, h, a, p, line)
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
	if req.Bufnr != bufnr || job != nil || t.running() {
		return nil
	}
	home, _ := os.UserHomeDir()
	env := hlEnv{cwd: cwd, home: home, path: req.Path, aliases: p.Aliases,
		builtins: map[string]bool{}}
	for name := range t.builtins() {
		env.builtins[name] = true
	}
	env.builtins["break"], env.builtins["continue"] = true, true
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
	if _, _, job := t.get(); job == nil && !t.running() {
		if err := t.newCommandLine(ctx, h, p, str(ap, "str")); err != nil {
			return err
		}
	}
	return t.execute(ctx, h, a, p, str(ap, "str"))
}

// setCommandLine {str}: the command line of a new prompt.
func (t *instance) actSetCommandLine(ctx context.Context, h sdk.Host, _ term.Args, p Params, ap term.Params) error {
	return t.newCommandLine(ctx, h, p, str(ap, "str"))
}

// terminate: the command running ends (or a new prompt).
func (t *instance) actTerminate(ctx context.Context, h sdk.Host, _ term.Args, p Params, _ term.Params) error {
	t.mu.Lock()
	job, in := t.job, t.interp
	t.mu.Unlock()
	if job != nil {
		if in != nil {
			in.stop.Store(true)
		}
		return job.Close()
	}
	if in != nil {
		// The commands stop: they say so, and the next prompt.
		in.cancel()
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
