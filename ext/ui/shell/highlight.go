package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// The highlight of the command line being typed, as fast-syntax-highlighting
// makes it in zsh: the command by what it is (unknown in red), options,
// quotes, variables, globs, escapes, the paths that exist, the operators
// between the commands ("&&", "||", ";", "(", ")"), the here-documents and
// the comments.

// DefaultCommandLineHighlights are the groups of the kinds of the command
// line ("" for none).
func DefaultCommandLineHighlights() map[string]string {
	return map[string]string{
		"alias":       "Function",
		"assignment":  "Identifier",
		"builtin":     "Statement",
		"command":     "Function",
		"comment":     "Comment",
		"directory":   "Directory",
		"doubleQuote": "String",
		"escape":      "SpecialChar",
		"glob":        "Special",
		"option":      "Type",
		"path":        "Underlined",
		"precommand":  "Statement",
		"redirect":    "Operator",
		"separator":   "Operator",
		"singleQuote": "String",
		"unknown":     "Error",
		"variable":    "Identifier",
	}
}

// hlSpan is a span of the command line, in bytes, of a kind.
type hlSpan struct {
	start, end int
	kind       string
}

// hlWord is a word of the command line: its span, its text without quotes
// and escapes, whether it is only that text (no quote, variable, glob nor
// escape), and the spans in it.
type hlWord struct {
	start, end int
	text       string
	simple     bool
	inner      []hlSpan
	// separator: an operator between commands; newline: a new line out of
	// quotes (one too, but after one), of no span.
	separator, newline bool
	// comment: "#" at the start of a word, to the end of the line.
	comment bool
	// redirect: a redirection; file: its file is the next word.
	redirect, file bool
	// document: the text of a here-document, with the line of its end
	// (open: that is not there yet).
	document, open bool
}

// precommands run the next word as the command (with their options first).
var precommands = []string{"time", "with", "sudo", "nohup", "nice", "env", "command", "exec"}

// sudoArgOptions are the options of sudo with an argument.
var sudoArgOptions = []string{"-u", "-g", "-C", "-D", "-h", "-p", "-r", "-t", "-U", "-T"}

// hlEnv is what the kinds depend on.
type hlEnv struct {
	cwd, home, path string
	aliases         map[string]string
	builtins        map[string]bool
	// noFiles: no file is looked at (no kind of a command or of a path
	// is wanted, AtCommand).
	noFiles bool
}

// highlightSpans are the spans of the command line line: the words first
// (the command, an option, a path), then what is in them, which is over.
func highlightSpans(line string, env hlEnv) []hlSpan {
	var out, inner []hlSpan
	st := hlState{command: true}
	for _, w := range scanWords(line) {
		inner = append(inner, w.inner...)
		if s, ok := st.span(w, line[w.start:w.end], env); ok {
			out = append(out, s)
		}
	}
	return append(out, inner...)
}

// WordAt is the word that input (the command line before the cursor)
// ends with, being typed (empty after a blank), as the command line
// highlights it: its start, and ok and a command (command "") or the
// arg-th argument (from 1) of the command command. A command is at the
// start of the line, after a separator (";", "&&", "|", "(", a new line), after
// an assignment, a precommand ("sudo", "time", ...) and its options, and
// after the reserved words a command follows ("then", "do", ...). Not ok:
// a word with quotes, variables or escapes, a comment, the file of a
// redirection, the text of a here-document, the argument of an option of
// sudo.
func WordAt(input string) (start int, command string, arg int, ok bool) {
	words := scanWords(input)
	start = len(input)
	if n := len(words); n > 0 {
		last := words[n-1]
		switch {
		case last.comment, last.document && (last.open || !strings.HasSuffix(input, "\n")):
			return start, "", 0, false
		case last.end == len(input) && !last.separator && !last.redirect && !last.newline && !last.document:
			// The word being typed.
			if !last.simple {
				return last.start, "", 0, false
			}
			start, words = last.start, words[:n-1]
		}
	}
	st := hlState{command: true}
	env := hlEnv{noFiles: true}
	for _, w := range words {
		st.span(w, input[w.start:w.end], env)
	}
	switch {
	case st.skip || st.file:
		return start, "", 0, false
	case st.command:
		return start, "", 0, true
	case st.name == "":
		// (After "for".)
		return start, "", 0, false
	}
	return start, st.name, st.args + 1, true
}

// hlState is where highlightSpans is in the command line.
type hlState struct {
	// command: the next word is the command (or an assignment, or an
	// option of the precommand pre before).
	command bool
	pre     string
	// skip: the argument of an option of sudo; file: the file of a
	// redirection.
	skip, file bool
	// name is the command (its text), args the number of its arguments
	// so far ("": none, or not known).
	name string
	args int
}

// span is the span of the word w (raw: as typed), if any, and moves st past
// it.
func (st *hlState) span(w hlWord, raw string, env hlEnv) (hlSpan, bool) {
	kind := ""
	switch {
	case w.newline:
		// As a separator (after one: the same).
		*st = hlState{command: true}
	case w.comment:
		kind = "comment"
	case w.document:
		kind = "doubleQuote"
	case w.redirect:
		kind = "redirect"
		st.file = w.file
	case st.file:
		// The file of a redirection (not the command).
		st.file = false
		if w.simple && env.exists(w.text) {
			kind = "path"
		}
	case w.separator:
		// The next word is a command again.
		kind = "separator"
		st.command, st.pre, st.skip, st.name, st.args = true, "", false, "", 0
	case st.skip:
		// (The argument of an option of sudo.)
		st.skip = false
	case st.command:
		return st.commandSpan(w, raw, env)
	default:
		// An argument of the command.
		st.args++
		switch {
		case strings.HasPrefix(raw, "-"):
			kind = "option"
		case w.simple && env.exists(w.text):
			kind = "path"
		}
	}
	return hlSpan{w.start, w.end, kind}, kind != ""
}

// commandSpan is the span of the word w where a command is: an
// assignment, an option of the precommand, a reserved word ("if", "do"),
// or the command.
func (st *hlState) commandSpan(w hlWord, raw string, env hlEnv) (hlSpan, bool) {
	switch {
	case assignment.MatchString(raw):
		eq := strings.IndexByte(raw, '=')
		return hlSpan{w.start, w.start + eq + 1, "assignment"}, true
	case st.pre != "" && strings.HasPrefix(raw, "-"):
		st.skip = st.pre == "sudo" && slices.Contains(sudoArgOptions, raw)
		return hlSpan{w.start, w.end, "option"}, true
	}
	if w.simple && reserved[w.text] && w.text != "in" {
		// A reserved word: a command after those that start a list.
		st.pre = ""
		st.command = !slices.Contains([]string{"for", "done", "fi", "}"}, w.text)
		return hlSpan{w.start, w.end, "builtin"}, true
	}
	kind := env.commandKind(w)
	st.pre = ""
	if w.simple && slices.Contains(precommands, w.text) {
		st.pre = w.text
	} else {
		st.command = false
		st.name, st.args = w.text, 0
	}
	return hlSpan{w.start, w.end, kind}, kind != ""
}

// commandKind is the kind of the command w: what it runs.
func (e hlEnv) commandKind(w hlWord) string {
	if !w.simple || e.noFiles {
		return ""
	}
	name := w.text
	if _, ok := e.aliases[name]; ok {
		return "alias"
	}
	if e.builtins[name] {
		return "builtin"
	}
	if slices.Contains(precommands, name) && e.lookPath(name) {
		return "precommand"
	}
	if strings.ContainsRune(name, '/') || strings.HasPrefix(name, "~") || name == ".." {
		p := e.abs(name)
		if fi, err := os.Stat(p); err == nil {
			if fi.IsDir() {
				return "directory"
			}
			if executable(fi) {
				return "command"
			}
		}
		return "unknown"
	}
	if e.lookPath(name) {
		return "command"
	}
	return "unknown"
}

// abs is the path p: "~" expanded, from the directory.
func (e hlEnv) abs(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		p = e.home + p[1:]
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(e.cwd, p)
	}
	return p
}

// exists: the path p exists.
func (e hlEnv) exists(p string) bool {
	if e.noFiles || p == "" || strings.HasPrefix(p, "~") && e.home == "" {
		return false
	}
	_, err := os.Stat(e.abs(p))
	return err == nil
}

// lookPath: name is an executable in e.path.
func (e hlEnv) lookPath(name string) bool {
	if runtime.GOOS == "windows" {
		_, err := exec.LookPath(name)
		return err == nil
	}
	for _, dir := range filepath.SplitList(e.path) {
		if dir == "" {
			dir = "."
		}
		if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && !fi.IsDir() && executable(fi) {
			return true
		}
	}
	return false
}

func executable(fi os.FileInfo) bool {
	return runtime.GOOS == "windows" || fi.Mode()&0o111 != 0
}

// scanWords are the words of line, as parseTokens reads them, with their
// spans; it never fails (a quote not closed goes to the end).
func scanWords(line string) []hlWord {
	var words []hlWord
	// depth is how many "(" are open; docs are the here-documents whose text
	// is after the line.
	depth := 0
	var docs []hereDoc
	i := 0
	for i < len(line) {
		if w, n, ok := blankAt(line, i); ok {
			if w != nil {
				words = append(words, *w)
			}
			i += n
			if w == nil || !w.newline {
				continue
			}
			for _, d := range docs {
				_, n := d.text(line[i:])
				open := n < 0
				if open {
					n = len(line) - i
				}
				words = append(words, hlWord{start: i, end: i + n, document: true, open: open})
				i += n
			}
			docs = nil
			continue
		}
		if d, n := hereDocAt(line, i); n > 0 {
			docs = append(docs, d)
			words = append(words, hlWord{start: i, end: i + n, redirect: true})
			i += n
			continue
		}
		n := separatorAt(line, i)
		switch {
		case line[i] == '(':
			depth++
			n = 1
		case line[i] == ')' && depth > 0:
			depth--
			n = 1
		}
		if n > 0 {
			words = append(words, hlWord{start: i, end: i + n, text: line[i : i+n], separator: true})
			i += n
			continue
		}
		if r, n, err := redirectAt(line, i); n > 0 {
			words = append(words, hlWord{start: i, end: i + n, text: line[i : i+n], redirect: true,
				file: err == nil && r.dup < 0})
			i += n
			continue
		}
		var w hlWord
		w, i = scanWord(line, i, depth > 0)
		words = append(words, w)
	}
	return words
}

// blankAt reads what is no word at i: spaces, a backslash at the end of a
// line, a new line (a word of its own) or a comment (as lexScript reads
// it). n is its length; ok is false for a word.
func blankAt(line string, i int) (w *hlWord, n int, ok bool) {
	switch {
	case line[i] == ' ' || line[i] == '\t':
		return nil, 1, true
	case line[i] == '\n':
		return &hlWord{start: i, end: i, newline: true}, 1, true
	case strings.HasPrefix(line[i:], "\\\n"):
		return nil, 2, true
	case line[i] == '#' && (i == 0 || strings.IndexByte(" \t\n;&|()", line[i-1]) >= 0):
		end := strings.IndexByte(line[i:], '\n')
		if end < 0 {
			end = len(line) - i
		}
		return &hlWord{start: i, end: i + end, comment: true}, end, true
	}
	return nil, 0, false
}

// scanWord reads the word at i, with its spans (quotes, escapes, variables,
// globs): the index after it. A ")" ends it in parentheses (paren).
func scanWord(line string, i int, paren bool) (hlWord, int) {
	w := hlWord{start: i, simple: true}
	var text strings.Builder
	for i < len(line) {
		c := line[i]
		if c == ' ' || c == '\t' || c == '\n' || strings.HasPrefix(line[i:], "\\\n") ||
			c == '<' || c == '>' || c == ')' && paren || strings.HasPrefix(line[i:], "&>") || separatorAt(line, i) > 0 {
			break
		}
		end, span := wordPart(line, i, &w)
		switch span {
		case "":
			text.WriteString(line[i:end])
		case "doubleQuote":
			// (Its spans are in w.)
			w.simple = false
		default:
			w.inner = append(w.inner, hlSpan{i, end, span})
			w.simple = false
		}
		i = end
	}
	w.end, w.text = i, text.String()
	return w, i
}

// wordPart reads the part of a word at i: the index after it, and the
// kind of its span ("": text). A double quote adds its spans to w itself
// (scanDouble).
func wordPart(line string, i int, w *hlWord) (end int, span string) {
	switch c := line[i]; {
	case c == '\'':
		end := strings.IndexByte(line[i+1:], '\'')
		if end < 0 {
			return len(line), "singleQuote"
		}
		return end + i + 2, "singleQuote"
	case c == '"':
		return scanDouble(line, i, w), "doubleQuote"
	case c == '\\':
		return min(i+2, len(line)), "escape"
	case strings.HasPrefix(line[i:], "$(") || c == '`':
		return substSpanEnd(line, i), "variable"
	case c == '$':
		end := scanVariable(line, i, false)
		if end == i+1 {
			// A "$" alone.
			return i + 1, ""
		}
		return end, "variable"
	case c == '(':
		return i + max(1, closedInWord(line[i:])), ""
	case c == '*' || c == '?' || c == '[':
		return i + 1, "glob"
	}
	return i + 1, ""
}

// separatorAt is the length of the operator between commands at i ("&&",
// "||", ";", as lexScript reads them, "|" and "|&"), or 0.
func separatorAt(line string, i int) int {
	switch {
	case line[i] == ';':
		return 1
	case (line[i] == '&' || line[i] == '|') && i+1 < len(line) && line[i+1] == line[i],
		strings.HasPrefix(line[i:], "|&"):
		return 2
	case line[i] == '|':
		return 1
	}
	return 0
}

// scanDouble reads the double quote at i into w: its escapes and variables
// in it. It is the index after it.
func scanDouble(line string, i int, w *hlWord) int {
	start := i
	i++
	var in []hlSpan
	for i < len(line) && line[i] != '"' {
		switch line[i] {
		case '\\':
			end := min(i+2, len(line))
			in = append(in, hlSpan{i, end, "escape"})
			i = end
		case '$':
			end := scanVariable(line, i, true)
			if strings.HasPrefix(line[i:], "$(") {
				end = substSpanEnd(line, i)
			}
			if end > i+1 {
				in = append(in, hlSpan{i, end, "variable"})
			}
			i = end
		case '`':
			end := substSpanEnd(line, i)
			if end > i+1 {
				in = append(in, hlSpan{i, end, "variable"})
			}
			i = end
		default:
			i++
		}
	}
	if i < len(line) {
		i++
	}
	w.inner = append(w.inner, hlSpan{start, i, "doubleQuote"})
	w.inner = append(w.inner, in...)
	return i
}

// scanVariable is the index after the variable at i ("$NAME", "${NAME}",
// "${NAME:-word}"; double: in double quotes), or i+1 when it is not one.
func scanVariable(line string, i int, double bool) int {
	j := i + 1
	if j < len(line) && line[j] == '{' {
		if end := substAt(line, i, double); end != 0 {
			if end < 0 {
				return len(line)
			}
			return end
		}
		if end := strings.IndexByte(line[j:], '}'); end >= 0 {
			return j + end + 1
		}
		return len(line)
	}
	for j < len(line) && (line[j] == '_' || line[j] >= 'a' && line[j] <= 'z' ||
		line[j] >= 'A' && line[j] <= 'Z' || j > i+1 && line[j] >= '0' && line[j] <= '9') {
		j++
	}
	return j
}

// substSpanEnd is the end of the substitution at i ("$(", "`"): after
// its end, or the end of line when it is not closed.
func substSpanEnd(line string, i int) int {
	if end := substAt(line, i, false); end >= 0 {
		return end
	}
	return len(line)
}

// hlPriority is the priority of a kind: what is in the words is over them.
func hlPriority(kind string) int {
	switch kind {
	case "doubleQuote", "singleQuote":
		return 50
	case "escape", "variable", "glob":
		return 60
	}
	return 40
}

// lineSpan is a span of a line of the buffer, for
// goda_term#ui#shell#_highlight_command_line().
type lineSpan struct {
	Lnum     int    `json:"lnum"`
	Col      int    `json:"col"`
	Length   int    `json:"length"`
	Group    string `json:"group"`
	Name     string `json:"name"`
	Priority int    `json:"priority"`
}

// commandLineSpans are the spans of the lines of a command line, from line
// lnum, its first one from byte col (after the prompt), with the groups of
// groups.  None is [], not nil: Vim gets a List (null is no List to "for").
func commandLineSpans(lines []string, lnum, col int, env hlEnv, groups map[string]string) []lineSpan {
	if len(lines) == 0 || col < 1 || col-1 > len(lines[0]) {
		return []lineSpan{}
	}
	// starts: the offset of each line in the command line.
	parts := append([]string{lines[0][col-1:]}, lines[1:]...)
	starts := make([]int, len(parts))
	for k := 1; k < len(parts); k++ {
		starts[k] = starts[k-1] + len(parts[k-1]) + 1
	}
	out := []lineSpan{}
	for _, s := range highlightSpans(strings.Join(parts, "\n"), env) {
		group := groups[s.kind]
		if group == "" {
			continue
		}
		for k, st := range starts {
			b, e := max(s.start, st), min(s.end, st+len(parts[k]))
			if b >= e {
				continue
			}
			c := b - st + 1
			if k == 0 {
				c += col - 1
			}
			out = append(out, lineSpan{Lnum: lnum + k, Col: c, Length: e - b, Group: group,
				Name: "GodaTermShellCommandLine_" + s.kind, Priority: hlPriority(s.kind)})
		}
	}
	return out
}
