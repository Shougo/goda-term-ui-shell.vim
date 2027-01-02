package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The command line, as ddt-ui-shell parses it: words with quotes and
// backslashes, leading NAME=value assignments, $VAR and ${VAR}, ~, globs,
// and command substitutions ("$(cmd)"); and commands one after another with "&&", "||", ";" and new
// lines, and in pipes ("|"); "#" at the start of a word is a comment, to
// the end of its line. Each command is run directly, not by a shell. Its
// redirections are "<", ">", ">>" with a file, and ">&" with a descriptor,
// each after a descriptor (0, 1 or 2) or not ("2>err", "2>&1").

type quoteKind int

const (
	quoteNone quoteKind = iota
	quoteSingle
	quoteDouble
)

// segment is a part of a word: text, quoted or not; with subst, text is
// the command of a substitution ("$(text)" or "`text`"), with arith, the
// expression of an arithmetic expansion ("$((text))").
type segment struct {
	text         string
	quote        quoteKind
	subst, arith bool
	// param: text is a "${...}" but "${NAME}".
	param *paramExp
}

type token struct {
	text     string
	segments []segment
	// op: an operator, not a word: "|", or the kind of redir ("<", ">",
	// ">>").
	op    string
	redir redirection
}

// redirection is "[fd]<", "[fd]>", "[fd]>>" with the file path, or
// "[fd]>&dup" (dup is -1 otherwise).
type redirection struct {
	fd, dup int
	op      string
	path    string
}

var (
	// errPipe: a pipe where one command is wanted.
	errPipe       = errors.New("a pipe is not one command")
	errEmptyStage = errors.New("a command is missing in a pipe")
	// errDescriptor: not 0, 1 or 2.
	errDescriptor = errors.New("bad file descriptor")
	errNoFile     = errors.New("a file is missing after")
	errAmbiguous  = errors.New("ambiguous redirection")
)

// redirectAt is the redirection at i of s, with the descriptor before it,
// and its length (0: none). An error has the length read.
func redirectAt(s string, i int) (redirection, int, error) {
	r := redirection{fd: -1, dup: -1}
	j := i
	if j < len(s) && '0' <= s[j] && s[j] <= '9' {
		r.fd = int(s[j] - '0')
		j++
	}
	if j >= len(s) || s[j] != '<' && s[j] != '>' {
		return redirection{}, 0, nil
	}
	r.op = s[j : j+1]
	j++
	if r.op == ">" && j < len(s) && s[j] == '>' {
		r.op = ">>"
		j++
	}
	if r.fd < 0 {
		r.fd = 1
		if r.op == "<" {
			r.fd = 0
		}
	}
	if r.fd > 2 {
		return r, j - i, fmt.Errorf("%w: %d", errDescriptor, r.fd)
	}
	if r.op == ">" && j < len(s) && s[j] == '&' {
		j++
		if j >= len(s) || s[j] < '0' || s[j] > '2' {
			return r, j - i, fmt.Errorf("%w after %q", errDescriptor, s[i:j])
		}
		r.dup = int(s[j] - '0')
		j++
	}
	return r, j - i, nil
}

var (
	errUnclosedQuote = errors.New("unclosed quote")
	// errUnclosedSubst: "$(" without its ")".
	errUnclosedSubst = errors.New("unclosed $(")
	// errUnclosedBackquote: "`" without its "`".
	errUnclosedBackquote = errors.New("unclosed `")
	// errSeveralLines: a new line out of quotes in one command (splitList
	// has made the commands of the lines).
	errSeveralLines = errors.New("several command lines: one at a time")
)

// incomplete: input goes on in the next line, as in a shell: a quote, a
// "$(" or a "${" is not closed, it ends with a backslash, "&&" or "||", or a
// compound command is not ended.
func incomplete(input string) bool {
	// A compound command not ended ("for ...; do" without "done").
	switch _, err := parseScript(input); {
	case errors.Is(err, errIncomplete):
		return true
	case errors.Is(err, errUnsupported):
		// Refused now: not after the lines to come.
		return false
	}
	items, open, err := scanList(input)
	if err != nil {
		return unclosed(err)
	}
	if open {
		return true
	}
	if len(items) == 0 {
		return false
	}
	toks, trailing, err := scanTokens(items[len(items)-1].line)
	// "|" at the end goes on too, as "&&" does.
	return trailing || unclosed(err) ||
		err == nil && len(toks) > 0 && toks[len(toks)-1].op == "|"
}

// unclosed: err is a quote, a "$(", a "${" or a "`" not closed.
func unclosed(err error) bool {
	return errors.Is(err, errUnclosedQuote) || errors.Is(err, errUnclosedSubst) ||
		errors.Is(err, errUnclosedBackquote) || errors.Is(err, errUnclosedParam)
}

// substAt is the end of the substitution at i of s ("$(...)", "$((...))",
// "`...`", or a "${...}" but "${NAME}"; double: in double quotes): the index after it, -1 when it is not closed, 0 when there
// is none.
func substAt(s string, i int, double bool) int {
	switch {
	case strings.HasPrefix(s[i:], "$("):
		return substEnd(s, i)
	case strings.HasPrefix(s[i:], "${"):
		return paramEnd(s, i, double)
	case s[i] == '`':
		return backquoteEnd(s, i)
	}
	return 0
}

// substError is the error of a substitution at i of s not closed.
func substError(s string, i int) error {
	if s[i] == '`' {
		return errUnclosedBackquote
	}
	if strings.HasPrefix(s[i:], "${") {
		return errUnclosedParam
	}
	return errUnclosedSubst
}

// backquoteEnd is the index after the "`" that closes the one at i of s
// (a backslash escapes one), or -1.
func backquoteEnd(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '`':
			return j + 1
		}
	}
	return -1
}

// unescapeBackquote is the command of "`text`": "\\`", "\\\\" and "\\$" are
// "`", "\\" and "$" in it, as in a shell.
func unescapeBackquote(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+1 < len(text) && strings.IndexByte("`\\$", text[i+1]) >= 0 {
			i++
		}
		b.WriteByte(text[i])
	}
	return b.String()
}

// arithEnd is the index after the "))" of the "$((" at i of s, or 0 when
// its parentheses make no "$((...))" ("$((a) | b)": a substitution).
func arithEnd(s string, i int) int {
	depth := 0
	for j := i + 3; j < len(s); j++ {
		switch s[j] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
				continue
			}
			if j+1 < len(s) && s[j+1] == ')' {
				return j + 2
			}
			return 0
		}
	}
	return 0
}

// substEnd is the index after the ")" of the "$(" at i of s, or -1 when
// it is not closed. Its quotes, backslashes and parentheses are skipped as
// a shell does ("$(echo ')')").
func substEnd(s string, i int) int {
	depth := 0
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '\'':
			k := strings.IndexByte(s[j+1:], '\'')
			if k < 0 {
				return -1
			}
			j += k + 1
		case '"':
			if j = doubleEnd(s, j); j < 0 {
				return -1
			}
		case '`':
			if j = backquoteEnd(s, j); j < 0 {
				return -1
			}
			j--
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return j + 1
			}
		}
	}
	return -1
}

// doubleEnd is the index of the quote that closes the double quote at i
// of s (with the substitutions in it), or -1.
func doubleEnd(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		switch {
		case s[j] == '\\':
			j++
		case s[j] == '"':
			return j
		case s[j] == '$' || s[j] == '`':
			switch k := substAt(s, j, true); {
			case k < 0:
				return -1
			case k > 0:
				j = k - 1
			}
		}
	}
	return -1
}

// listItem is a command of a command line, and the operator before it
// ("" for the first one, "&&", "||" or ";").
type listItem struct {
	line, op string
}

var errEmptyCommand = errors.New("a command is missing around")

// splitList is the commands of input. A new line after an operator goes on
// with the next command.
func splitList(input string) ([]listItem, error) {
	items, open, err := scanList(input)
	if err == nil && open {
		err = fmt.Errorf("%w %q", errEmptyCommand, items[len(items)-1].op)
	}
	return items, err
}

// scanList splits input at the operators out of quotes; open: it ends
// with "&&" or "||" (the next command is still to come). A ";" at the end
// is nothing.  A new line is a ";", as in a shell (commands pasted with
// their lines run one after another), but after "&&", "||" or "|", where
// the command goes on, and an empty line is nothing.  A comment ("#" at
// the start of a word) is not in the commands.
func scanList(input string) (items []listItem, open bool, err error) {
	l := listScanner{input: input}
	var q listQuote
	for i := 0; i < len(l.input); i++ {
		c := l.input[i]
		if !q.esc && q.st != listSingle && (c == '$' || c == '`') && substAt(l.input, i, q.st == listDouble) != 0 {
			// A substitution: its operators are its own.
			end := substAt(l.input, i, q.st == listDouble)
			if end < 0 {
				return l.items, false, substError(l.input, i)
			}
			l.pipe = false
			i = end - 1
			continue
		}
		if !q.out(c) {
			continue
		}
		if l.comment(i) {
			// Out of the line.
			l.cutComment(i)
			i--
			continue
		}
		l.notePipe(i)
		switch {
		case c == '\n':
			l.newline(i)
		case c == ';' || (c == '&' || c == '|') && i+1 < len(l.input) && l.input[i+1] == c:
			// ("&" and "|" alone are words.)
			n, err := l.operator(i)
			if err != nil {
				return l.items, false, err
			}
			i += n - 1
		}
	}
	if q.st != listNormal {
		return l.items, false, errUnclosedQuote
	}
	return l.end()
}

// listQuote is where scanList is in the quotes: a backslash escapes the
// next byte, but in single quotes.
type listQuote struct {
	st  int
	esc bool
}

const (
	listNormal = iota
	listDouble
	listSingle
)

// out moves q past c: whether c is out of quotes and not escaped (a quote
// or a backslash that starts there too).
func (q *listQuote) out(c byte) bool {
	switch {
	case q.esc:
		q.esc = false
	case q.st == listDouble:
		switch c {
		case '\\':
			q.esc = true
		case '"':
			q.st = listNormal
		}
	case q.st == listSingle:
		if c == '\'' {
			q.st = listNormal
		}
	default:
		switch c {
		case '\\':
			q.esc = true
		case '"':
			q.st = listDouble
		case '\'':
			q.st = listSingle
		}
		return true
	}
	return false
}

// listScanner is the scan of scanList: the commands found, and where the
// one being read starts. input loses its comments, and the new lines of
// pipes, as it is read.
type listScanner struct {
	input string
	items []listItem
	// op: the operator before the command being read.
	op    string
	start int
	// pipe: the last of the line out of quotes is a "|".
	pipe bool
}

// comment is whether a "#" at i (out of quotes) starts a comment: at the
// start of a word.
func (l *listScanner) comment(i int) bool {
	return l.input[i] == '#' && (i == 0 || strings.IndexByte(" \t\n;&|", l.input[i-1]) >= 0)
}

// cutComment takes the comment at i out of input, to the end of its line.
func (l *listScanner) cutComment(i int) {
	end := strings.IndexByte(l.input[i:], '\n')
	if end < 0 {
		end = len(l.input) - i
	}
	l.input = l.input[:i] + l.input[i+end:]
}

// notePipe remembers whether the byte at i, out of quotes, is a "|" alone
// (not of "||"), unless it is a blank.
func (l *listScanner) notePipe(i int) {
	if c := l.input[i]; c != ' ' && c != '\t' && c != '\n' {
		l.pipe = c == '|' && !(i+1 < len(l.input) && l.input[i+1] == '|')
	}
}

// newline ends the command of the line at i, as a ";". After a "|", the
// line goes on (one command): the new line is a space. An empty line, or
// one after "&&" or "||", is nothing.
func (l *listScanner) newline(i int) {
	line := strings.TrimSpace(l.input[l.start:i])
	switch {
	case l.pipe:
		l.input = l.input[:i] + " " + l.input[i+1:]
		l.pipe = false
	case line == "":
		l.start = i + 1
	default:
		l.items = append(l.items, listItem{line, l.op})
		l.op = ";"
		l.start = i + 1
	}
}

// operator ends the command before the operator at i (";", "&&" or "||"),
// of n bytes.
func (l *listScanner) operator(i int) (n int, err error) {
	n = 1
	if l.input[i] != ';' {
		n = 2
	}
	line := strings.TrimSpace(l.input[l.start:i])
	if line == "" {
		return n, fmt.Errorf("%w %q", errEmptyCommand, l.input[i:i+n])
	}
	l.items = append(l.items, listItem{line, l.op})
	l.op = l.input[i : i+n]
	l.start = i + n
	return n, nil
}

// end takes the last command; open: there is none after "&&" or "||".
func (l *listScanner) end() ([]listItem, bool, error) {
	line := strings.TrimSpace(l.input[l.start:])
	switch {
	case line != "":
		l.items = append(l.items, listItem{line, l.op})
	case l.op == "&&" || l.op == "||":
		return l.items, true, nil
	}
	return l.items, false, nil
}

func parseTokens(input string) ([]token, error) {
	toks, _, err := scanTokens(input)
	return toks, err
}

// scanTokens is the tokens of input, and whether it ends with a backslash
// (which is kept then).
func scanTokens(input string) (result []token, trailing bool, err error) {
	t := tokenScanner{input: input}
	if err := t.scan(); err != nil {
		return nil, false, err
	}
	switch t.st {
	case tokDouble, tokSingle, tokEscDouble:
		return nil, false, errUnclosedQuote
	case tokEscNormal:
		t.buf.WriteByte('\\')
		trailing = true
	}
	if t.inToken {
		t.push()
	}
	return t.result, trailing, nil
}

// The states of scanTokens: out of quotes, in quotes, and after a
// backslash out of quotes and in double quotes (in single quotes, a
// backslash is a character, as in a POSIX shell).
const (
	tokNormal = iota
	tokDouble
	tokSingle
	tokEscNormal
	tokEscDouble
)

// tokenScanner is the scan of scanTokens: the tokens found, and the
// segments of the one being read.
type tokenScanner struct {
	input  string
	result []token
	st     int
	segs   []segment
	buf    strings.Builder
	// inToken: a token is being read; force: its segment is kept even
	// empty (quotes); wasInToken: inToken before a backslash, for a line
	// continuation, which is no character.
	inToken, force, wasInToken bool
	quote                      quoteKind
	// word: input is one word, the word of a "${...}": its blanks and
	// operators are characters.
	// double: all of it is in double quotes.
	word, double bool
}

// scan reads the input.
func (t *tokenScanner) scan() (err error) {
	var size int
	for i := 0; i < len(t.input); i += size {
		if (t.st == tokNormal || t.st == tokDouble) && substAt(t.input, i, t.st == tokDouble) != 0 {
			if size, err = t.substitution(i); err != nil {
				return err
			}
			continue
		}
		var c rune
		c, size = utf8.DecodeRuneInString(t.input[i:])
		switch t.st {
		case tokNormal:
			if size, err = t.normal(i, c, size); err != nil {
				return err
			}
		case tokDouble, tokSingle:
			t.quoted(c)
		default:
			t.escaped(c)
		}
	}
	return nil
}

// flush ends the segment being read.
func (t *tokenScanner) flush() {
	if t.buf.Len() > 0 || t.force {
		t.segs = append(t.segs, segment{text: t.buf.String(), quote: t.quote})
		t.buf.Reset()
		t.force = false
	}
}

// literal adds the escaped character c as a segment of its own, not
// expanded ("\$HOME", "\~"), as a single-quoted one.
func (t *tokenScanner) literal(c rune) {
	q := t.quote
	t.flush()
	t.segs = append(t.segs, segment{text: string(c), quote: quoteSingle})
	t.quote = q
}

// push ends the token being read.
func (t *tokenScanner) push() {
	t.flush()
	var text strings.Builder
	for _, s := range t.segs {
		switch {
		case s.subst:
			text.WriteString("$(" + s.text + ")")
		case s.arith:
			text.WriteString("$((" + s.text + "))")
		default:
			text.WriteString(s.text)
		}
	}
	t.result = append(t.result, token{text: text.String(), segments: t.segs})
	t.segs, t.quote, t.inToken, t.force = nil, quoteNone, false, false
	t.buf.Reset()
}

// normal reads c, of size bytes, at i out of quotes: n is the length read
// (that of a redirection for "<" and ">").
func (t *tokenScanner) normal(i int, c rune, size int) (n int, err error) {
	if t.word && strings.ContainsRune("|<> \t\n", c) {
		t.char(c)
		return size, nil
	}
	switch c {
	case '|':
		if t.inToken {
			t.push()
		}
		t.result = append(t.result, token{text: "|", op: "|"})
	case '<', '>':
		return t.redirect(i)
	case '"', '\'':
		t.flush()
		t.quote, t.force, t.inToken = quoteDouble, true, true
		t.st = tokDouble
		if c == '\'' {
			t.quote, t.st = quoteSingle, tokSingle
		}
	case '\\':
		t.wasInToken = t.inToken
		t.quote, t.st, t.inToken = quoteNone, tokEscNormal, true
	case ' ', '\t':
		if t.inToken {
			t.push()
		}
	case '\n':
		return size, errSeveralLines
	default:
		t.char(c)
	}
	return size, nil
}

// char adds c, out of quotes, to the token.
func (t *tokenScanner) char(c rune) {
	if t.quote != quoteNone {
		t.flush()
		t.quote = quoteNone
	}
	t.buf.WriteRune(c)
	t.inToken = true
}

// substitution reads the "$(...)", "$((...))" or "`...`" at i, out of
// quotes or in double quotes: n is its length.
func (t *tokenScanner) substitution(i int) (n int, err error) {
	end := substAt(t.input, i, t.st == tokDouble)
	if end < 0 {
		return 0, substError(t.input, i)
	}
	seg, err := substSegment(t.input[i:end], t.st == tokDouble)
	if err != nil {
		return 0, err
	}
	t.flush()
	t.segs = append(t.segs, seg)
	t.inToken = true
	return end - i, nil
}

// substSegment is the segment of s, a whole substitution (double: in double
// quotes).
func substSegment(s string, double bool) (seg segment, err error) {
	if double {
		seg.quote = quoteDouble
	}
	switch {
	case s[0] == '`':
		seg.text, seg.subst = unescapeBackquote(s[1:len(s)-1]), true
	case strings.HasPrefix(s, "${"):
		seg.text = s
		seg.param, err = parseParam(s, double)
	case strings.HasPrefix(s, "$((") && arithEnd(s, 0) == len(s):
		seg.text, seg.arith = s[3:len(s)-2], true
	default:
		seg.text, seg.subst = s[2:len(s)-1], true
	}
	return seg, err
}

// redirect reads the redirection at i, with a word of one digit just
// before it as its descriptor: n is its length from i.
func (t *tokenScanner) redirect(i int) (n int, err error) {
	start := i
	if t.inToken && len(t.segs) == 0 && !t.force && t.quote == quoteNone && t.buf.Len() == 1 &&
		'0' <= t.buf.String()[0] && t.buf.String()[0] <= '9' {
		start = i - 1
		t.buf.Reset()
		t.inToken = false
	} else if t.inToken {
		t.push()
	}
	r, m, err := redirectAt(t.input, start)
	if err != nil {
		return 0, err
	}
	t.result = append(t.result, token{text: t.input[start : start+m], op: r.op, redir: r})
	return start + m - i, nil
}

// quoted reads c in quotes: in single quotes, all but the quote is a
// character.
func (t *tokenScanner) quoted(c rune) {
	end := '"'
	if t.st == tokSingle {
		end = '\''
	}
	switch {
	case c == '"' && t.double:
		// (That of a word in double quotes: its characters are in them.)
	case c == end:
		t.flush()
		t.quote, t.st = quoteNone, tokNormal
	case c == '\\' && t.st == tokDouble:
		t.st = tokEscDouble
	default:
		t.buf.WriteRune(c)
	}
}

// escaped reads c after a backslash: out of quotes, "\t" is a tab and a
// new line is nothing; in double quotes, "\n", "\r" and "\t" are those
// characters, and the backslash stays before a character that is not one of
// a shell to escape there ("\d" of a regexp).
func (t *tokenScanner) escaped(c rune) {
	switch t.st {
	case tokEscNormal:
		switch c {
		case '\n':
			// A line continuation: nothing, not an empty word ("a \⏎ b"
			// is "a b", "a\⏎b" is "ab").
			t.inToken = t.wasInToken
		case 't':
			t.buf.WriteByte('\t')
		default:
			t.literal(c)
		}
		t.st = tokNormal
	case tokEscDouble:
		switch c {
		case 'n':
			t.buf.WriteByte('\n')
		case 'r':
			t.buf.WriteByte('\r')
		case 't':
			t.buf.WriteByte('\t')
		case '\n':
			// A line continuation.
		case '"', '\\', '$', '`':
			t.literal(c)
		case '}':
			if !t.word {
				t.buf.WriteByte('\\')
			}
			t.buf.WriteRune(c)
		default:
			t.buf.WriteByte('\\')
			t.buf.WriteRune(c)
		}
		t.st = tokDouble
	}
}

// splitArgs is the words of input, without expansions.
func splitArgs(input string) ([]string, error) {
	toks, err := parseTokens(input)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(toks))
	for i, t := range toks {
		out[i] = t.text
	}
	return out, nil
}

var assignment = regexp.MustCompile(`(?s)^\$?([A-Za-z_][A-Za-z0-9_]*)=(.*)$`)

// parsed is a command line: its assignments, its words and its
// redirections (in their order).
type parsed struct {
	env    map[string]string
	args   []string
	redirs []redirection
}

// substFunc is the output of the command line of a command substitution
// ("$(cmd)"), as it is run.
type substFunc func(commandLine string) (string, error)

// errNoSubst: a command substitution where none can run.
var errNoSubst = errors.New("command substitution is not available")

// substitute is the output of the substitution of command by subst: its
// new lines at the end removed, as a shell does.
func substitute(subst substFunc, command string) (string, error) {
	if subst == nil {
		return "", errNoSubst
	}
	out, err := subst(command)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(out, "\r\n"), nil
}

// expandSubst is the text of the substitution s: the output of its
// command, or the value of its expression.
func expandSubst(s segment, lookup func(string) (string, bool), subst substFunc) (string, error) {
	if s.arith {
		expr, err := expandArith(s.text, lookup, subst)
		if err != nil {
			return "", err
		}
		v, err := evalArith(expr, lookup)
		return strconv.FormatInt(v, 10), err
	}
	return substitute(subst, s.text)
}

// parseCommandLine parses input, one command, in the directory cwd;
// getenv is the environment ($HOME for ~ too); subst runs its command
// substitutions (nil: none can be).
func parseCommandLine(cwd, input string, getenv func(string) (string, bool), subst substFunc) (parsed, error) {
	stages, err := parsePipeline(cwd, input, getenv, subst)
	if err != nil {
		return parsed{}, err
	}
	if len(stages) > 1 {
		return parsed{}, errPipe
	}
	return stages[0], nil
}

// parsePipeline parses input, its commands separated by "|", as
// parseCommandLine.
func parsePipeline(cwd, input string, getenv func(string) (string, bool), subst substFunc) ([]parsed, error) {
	toks, err := parseTokens(input)
	if err != nil {
		return nil, err
	}
	var stages []parsed
	start := 0
	for i := 0; i <= len(toks); i++ {
		if i < len(toks) && toks[i].op != "|" {
			continue
		}
		if i == start && (i < len(toks) || start > 0) {
			return nil, errEmptyStage
		}
		c, err := parseCommand(cwd, toks[start:i], getenv, subst)
		if err != nil {
			return nil, err
		}
		stages = append(stages, c)
		start = i + 1
	}
	return stages, nil
}

// parseCommand parses the tokens of one command.
func parseCommand(cwd string, toks []token, getenv func(string) (string, bool), subst substFunc) (parsed, error) {
	env, n, err := parseAssignments(toks, getenv, subst)
	if err != nil {
		return parsed{}, err
	}
	lookup := func(name string) (string, bool) {
		if v, ok := env[name]; ok {
			return v, true
		}
		return getenv(name)
	}
	var args []string
	var redirs []redirection
	rest := toks[n:]
	for k := 0; k < len(rest); k++ {
		t := rest[k]
		if t.op == "" {
			ts, err := expandBraces(t)
			if err != nil {
				return parsed{}, err
			}
			for _, t := range ts {
				words, err := expandArg(cwd, t, lookup, subst)
				if err != nil {
					return parsed{}, err
				}
				args = append(args, words...)
			}
			continue
		}
		r := t.redir
		if r.dup < 0 {
			if k+1 >= len(rest) || rest[k+1].op != "" {
				return parsed{}, fmt.Errorf("%w %q", errNoFile, t.text)
			}
			k++
			path, err := redirectPath(cwd, rest[k], lookup, subst)
			if err != nil {
				return parsed{}, err
			}
			r.path = path
		}
		redirs = append(redirs, r)
	}
	return parsed{env, args, redirs}, nil
}

// parseAssignments is the NAME=value of the start of toks, and how many
// tokens they are. The values are expanded (assignedValue()), with the
// variables of getenv and of the assignments before.
func parseAssignments(toks []token, getenv func(string) (string, bool), subst substFunc) (map[string]string, int, error) {
	env := map[string]string{}
	lookup := func(name string) (string, bool) {
		if v, ok := env[name]; ok {
			return v, true
		}
		return getenv(name)
	}
	i := 0
	for ; i < len(toks); i++ {
		m := assignment.FindStringSubmatch(toks[i].text)
		if m == nil || toks[i].op != "" {
			break
		}
		// "A= cmd": A is empty, and cmd the command.
		key, val := m[1], m[2]
		v, err := assignedValue(toks[i], len(toks[i].text)-len(val), lookup, subst)
		if err != nil {
			return nil, 0, err
		}
		env[key] = v
	}
	return env, i, nil
}

// assignedValue is the value of a NAME=value, the word t without its
// first skip bytes, as a shell gives it: the variables expanded but in
// single quotes, and an unquoted "~" (alone or before "/") at its start or
// after a ":" the home directory (PATH=~/bin:~/go/bin), and the output
// of its command substitutions. No globs, no splitting.
func assignedValue(t token, skip int, lookup func(string) (string, bool), subst substFunc) (string, error) {
	var b strings.Builder
	for _, s := range t.segments {
		if s.subst || s.arith || s.param != nil {
			ps, err := expandPieces([]segment{s}, lookup, subst)
			if err != nil {
				return "", err
			}
			b.WriteString(joinPieces(ps))
			continue
		}
		text := s.text
		n := min(skip, len(text))
		text, skip = text[n:], skip-n
		switch s.quote {
		case quoteSingle:
			b.WriteString(text)
		case quoteDouble:
			b.WriteString(expandVariables(text, lookup))
		default:
			b.WriteString(expandVariables(expandTildes(text, b.Len() == 0, lookup), lookup))
		}
	}
	return b.String(), nil
}

// expandTildes is text with each "~" at its start (with start) or after a
// ":", alone or before a "/" or a ":", the home directory.
func expandTildes(text string, start bool, lookup func(string) (string, bool)) string {
	if !strings.Contains(text, "~") {
		return text
	}
	home, ok := lookup("HOME")
	if !ok {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		atStart := i == 0 && start || i > 0 && text[i-1] == ':'
		if c == '~' && atStart && (i+1 == len(text) || text[i+1] == '/' || text[i+1] == ':') {
			b.WriteString(home)
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// redirectPath is the file of a redirection, the word tok: one file, from
// cwd.
func redirectPath(cwd string, tok token, lookup func(string) (string, bool), subst substFunc) (string, error) {
	toks, err := expandBraces(tok)
	if err != nil {
		return "", err
	}
	if len(toks) != 1 {
		return "", fmt.Errorf("%w: %s", errAmbiguous, tok.text)
	}
	words, err := expandArg(cwd, toks[0], lookup, subst)
	if err != nil {
		return "", err
	}
	if len(words) != 1 {
		return "", fmt.Errorf("%w: %s", errAmbiguous, tok.text)
	}
	path := words[0]
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	return path, nil
}

// expandArg is the words of t: its variables expanded (not in single
// quotes), an unquoted "~" at its start the home directory, and the files
// it matches when it has an unquoted "*", "?" or "[" (a quoted or escaped
// one is that character). The output of a command substitution is in it,
// as its characters (no glob); out of quotes, split into words at its
// spaces, tabs and new lines, as a shell does.  The value of a variable is
// its characters too, and is not split, as in zsh. What is empty out of
// quotes is no word ("$(true)", "$EMPTY").
func expandArg(cwd string, t token, lookup func(string) (string, bool), subst substFunc) ([]string, error) {
	// cur is the word being made, with its pattern: its characters of
	// globs that are not quoted written as globs; started: it has
	// something (a quote).
	cur := &globWord{}
	words := []*globWord{cur}
	started := false
	next := func() {
		if started {
			cur = &globWord{}
			words = append(words, cur)
			started = false
		}
	}
	for _, s := range t.segments {
		if s.param != nil {
			ps, err := expandParam(s.param, lookup, subst)
			if err != nil {
				return nil, err
			}
			quoted := s.quote != quoteNone
			started = started || quoted
			for _, p := range ps {
				cur.add(p.text, !quoted && !p.literal && !p.value)
				started = started || p.quoted || p.text != ""
			}
			continue
		}
		if s.subst || s.arith {
			out, err := expandSubst(s, lookup, subst)
			if err != nil {
				return nil, err
			}
			if s.quote != quoteNone {
				cur.add(out, false)
				started = true
				continue
			}
			fields := strings.FieldsFunc(out, isIFS)
			if out != "" && isIFS(rune(out[0])) {
				next()
			}
			for k, f := range fields {
				if k > 0 {
					next()
				}
				cur.add(f, false)
				started = true
			}
			if len(fields) > 0 && isIFS(rune(out[len(out)-1])) {
				next()
			}
			continue
		}
		ps := []piece{{text: s.text}}
		if s.quote != quoteSingle {
			ps = variablePieces(s.text, lookup)
		}
		started = started || s.quote != quoteNone
		for _, p := range ps {
			cur.add(p.text, s.quote == quoteNone && !p.value)
			started = started || p.text != ""
		}
	}
	if !started {
		words = words[:len(words)-1]
	}
	// An unquoted "~" only ("\~", "'~'" are one).
	if len(words) > 0 && len(t.segments) > 0 && strings.HasPrefix(t.segments[0].text, "~") && t.segments[0].quote == quoteNone &&
		!t.segments[0].subst && !t.segments[0].arith {
		words[0].expandHome(lookup)
	}
	var out []string
	for _, w := range words {
		out = append(out, w.expand(cwd)...)
	}
	return out, nil
}

// isIFS is whether c splits the output of a command substitution.
func isIFS(c rune) bool { return c == ' ' || c == '\t' || c == '\n' }

// globWord is a word of expandArg: its text, and its pattern, whose
// characters of globs are globs only when glob is.
type globWord struct {
	text, pattern strings.Builder
	glob          bool
}

// add adds text to w; glob: its characters of globs are globs.
func (w *globWord) add(text string, glob bool) {
	w.text.WriteString(text)
	if glob && strings.ContainsAny(text, "*?[") {
		w.glob = true
		// ("[!a]" is "[^a]" for filepath.Glob.)
		w.pattern.WriteString(strings.ReplaceAll(text, "[!", "[^"))
	} else {
		w.pattern.WriteString(escapeGlob(text))
	}
}

// expandHome makes a "~" at the start of w, alone or before a separator,
// the home directory ("~name" is itself).
func (w *globWord) expandHome(lookup func(string) (string, bool)) {
	arg := w.text.String()
	if !strings.HasPrefix(arg, "~") || len(arg) > 1 && !os.IsPathSeparator(arg[1]) {
		return
	}
	home, ok := lookup("HOME")
	if !ok {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return
	}
	p := w.pattern.String()
	w.text.Reset()
	w.text.WriteString(home + arg[1:])
	w.pattern.Reset()
	w.pattern.WriteString(escapeGlob(home) + p[1:])
}

// expand is the files w matches as a glob from cwd, or w.
func (w *globWord) expand(cwd string) []string {
	arg := w.text.String()
	if !w.glob {
		return []string{arg}
	}
	pattern := w.pattern.String()
	abs := filepath.IsAbs(pattern)
	// "dir*/" matches directories only, and "./*" keeps its "./" (a file
	// "-x" is no option then).
	onlyDirs := os.IsPathSeparator(pattern[len(pattern)-1])
	dot := ""
	if len(arg) > 2 && arg[0] == '.' && os.IsPathSeparator(arg[1]) {
		dot = arg[:2]
	}
	if abs {
		pattern = filepath.Clean(pattern)
	} else {
		pattern = filepath.Join(escapeGlob(cwd), pattern)
	}
	files, err := filepath.Glob(pattern)
	if err != nil {
		return []string{arg}
	}
	var matches []string
	for _, m := range files {
		if hiddenMatch(pattern, m) || onlyDirs && !isDir(m) {
			continue
		}
		if rel, err := filepath.Rel(cwd, m); err == nil && !abs {
			m = dot + rel
		}
		if onlyDirs {
			m += string(filepath.Separator)
		}
		matches = append(matches, m)
	}
	if len(matches) == 0 {
		return []string{arg}
	}
	return matches
}

// hiddenMatch is whether a name of the path m, which pattern matches,
// starts with a "." that the pattern does not have: the globs of a shell do
// not match it ("rm *" is not for ".git").
func hiddenMatch(pattern, m string) bool {
	sep := string(filepath.Separator)
	ps, ms := strings.Split(pattern, sep), strings.Split(m, sep)
	for i := range min(len(ps), len(ms)) {
		if strings.HasPrefix(ms[i], ".") && !strings.HasPrefix(ps[i], ".") {
			return true
		}
	}
	return false
}

// escapeGlob is s as a glob that matches it: "*", "?" and "[" as classes
// of themselves ("[*]"), as a backslash cannot escape them on Windows (there,
// it is a separator; elsewhere, it escapes itself).
func escapeGlob(s string) string {
	if !strings.ContainsAny(s, `*?[\`) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '*', '?', '[':
			b.WriteByte('[')
			b.WriteRune(r)
			b.WriteByte(']')
		case '\\':
			if filepath.Separator != '\\' {
				b.WriteByte('\\')
			}
			b.WriteByte('\\')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isVarStart(c byte) bool {
	return c == '_' || 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z'
}

func isVarChar(c byte) bool { return isVarStart(c) || '0' <= c && c <= '9' }

var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// expandVariables expands $VAR, ${VAR} and $?; invalid ones stay as they are.
func expandVariables(text string, lookup func(string) (string, bool)) string {
	return joinPieces(variablePieces(text, lookup))
}

// variablePieces is expandVariables, the values apart from the text.
func variablePieces(text string, lookup func(string) (string, bool)) []piece {
	var ps []piece
	var out strings.Builder
	flush := func() {
		if out.Len() > 0 {
			ps = append(ps, piece{text: out.String()})
			out.Reset()
		}
	}
	value := func(v string) {
		flush()
		ps = append(ps, piece{text: v, value: true})
	}
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c != '$' || i+1 >= len(text) {
			out.WriteByte(c)
			continue
		}
		if text[i+1] == '?' {
			// (Without one, not in a command line that runs, it is itself.)
			if v, ok := lookup("?"); ok {
				value(v)
				i++
				continue
			}
		}
		if text[i+1] == '{' {
			end := strings.IndexByte(text[i+2:], '}')
			if end < 0 {
				out.WriteByte(c)
				continue
			}
			end += i + 2
			name := text[i+2 : end]
			if !varName.MatchString(name) && name != "?" {
				out.WriteString(text[i : end+1])
			} else {
				v, _ := lookup(name)
				value(v)
			}
			i = end
			continue
		}
		if !isVarStart(text[i+1]) {
			out.WriteByte(c)
			continue
		}
		end := i + 2
		for end < len(text) && isVarChar(text[end]) {
			end++
		}
		name := resolveVariableName(text[i+1:end], lookup)
		v, _ := lookup(name)
		value(v)
		i += len(name)
	}
	flush()
	return ps
}

// resolveVariableName prefers the whole name, but falls back from
// "$HOGEbar" to "HOGE" when that is set (the rest stays as text).
func resolveVariableName(candidate string, lookup func(string) (string, bool)) string {
	if _, ok := lookup(candidate); ok {
		return candidate
	}
	if i := strings.IndexFunc(candidate, func(r rune) bool { return 'a' <= r && r <= 'z' }); i > 0 {
		if _, ok := lookup(candidate[:i]); ok {
			return candidate[:i]
		}
	}
	return candidate
}
