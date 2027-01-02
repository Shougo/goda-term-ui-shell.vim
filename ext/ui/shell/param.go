package shell

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The expansions of a variable but "$NAME" and "${NAME}": a word for an
// unset one ("${NAME:-word}"), a part of its value ("${NAME%.txt}",
// "${NAME:1:2}"), and its value changed ("${NAME//a/b}", "${NAME^^}"), as in
// bash.

// errUnclosedParam: "${" without its "}".
var errUnclosedParam = errors.New("unclosed ${")

// errParamUnset: "${NAME:?word}" of a variable that is not set.
var errParamUnset = errors.New("parameter null or not set")

// paramExp is "${name op word}": the word of the operators that test the
// variable, or the pattern of those that change its value, with the
// replacement of "/"; raw is the word as typed (the expressions of ":").
type paramExp struct {
	name, op, raw string
	word, rep     []segment
}

// paramOps are the operators after a name, the longest first. ("${NAME:=word}"
// is none.)
var paramOps = []string{":-", ":+", ":?", "##", "%%", "//", "/#", "/%", "^^", ",,",
	"-", "+", "?", "#", "%", "/", "^", ",", ":"}

// testOp: op gives its word, or not (":-", "-", ":+", "+", ":?", "?").
func testOp(op string) bool { return op != "" && op != ":" && strings.Contains("-+?", op[len(op)-1:]) }

// paramHead is the name and the operator of the "${...}" at the start of s
// (op "length" for "${#NAME}"), and where its word starts: ok is false for
// "${NAME}" and what is not supported.
func paramHead(s string) (name, op string, word int, ok bool) {
	i := len("${")
	length := strings.HasPrefix(s[i:], "#")
	if length {
		i++
	}
	j := i
	for j < len(s) && isVarChar(s[j]) {
		j++
	}
	if name = s[i:j]; !varName.MatchString(name) {
		return "", "", 0, false
	}
	if length {
		return name, "length", j, strings.HasPrefix(s[j:], "}")
	}
	for _, op := range paramOps {
		if !strings.HasPrefix(s[j:], op) {
			continue
		}
		j += len(op)
		switch op {
		case "^", "^^", ",", ",,":
			// (Of all the characters only, not of those of a pattern.)
			return name, op, j, strings.HasPrefix(s[j:], "}")
		case ":":
			// "${NAME:=word}".
			return name, op, j, !strings.HasPrefix(s[j:], "=")
		}
		return name, op, j, true
	}
	return "", "", 0, false
}

// paramEnd is the index after the "}" of the "${...}" at i of s (double: in
// double quotes), -1 when it is not closed, or 0 when it is "${NAME}" or not
// supported.
func paramEnd(s string, i int, double bool) int {
	_, op, word, ok := paramHead(s[i:])
	if !ok {
		return 0
	}
	for j := i + word; j < len(s); j++ {
		switch s[j] {
		case '}':
			return j + 1
		case '\\':
			j++
		case '\'':
			if double && testOp(op) {
				// A character, as in double quotes.
				continue
			}
			k := strings.IndexByte(s[j+1:], '\'')
			if k < 0 {
				return -1
			}
			j += k + 1
		case '"':
			if j = doubleEnd(s, j); j < 0 {
				return -1
			}
		case '$', '`':
			switch k := substAt(s, j, double); {
			case k < 0:
				return -1
			case k > 0:
				j = k - 1
			case strings.HasPrefix(s[j:], "${"):
				k := strings.IndexByte(s[j:], '}')
				if k < 0 {
					return -1
				}
				j += k
			}
		}
	}
	return -1
}

// parseParam parses s, a "${...}" that paramEnd takes.
func parseParam(s string, double bool) (*paramExp, error) {
	name, op, i, _ := paramHead(s)
	p := &paramExp{name: name, op: op, raw: s[i : len(s)-1]}
	var err error
	switch {
	case op == "length" || op == ":":
	case testOp(op):
		p.word, err = wordSegments(p.raw, double)
	default:
		// The quotes of a pattern are its own, in double quotes too.
		pattern, rep := p.raw, ""
		if op[0] == '/' {
			// (A "/" at the start is of the pattern: "${NAME///}".)
			n := min(len(p.raw), 1)
			if op != "//" || p.raw[:n] != "/" {
				n = 0
			}
			pattern, rep = cutWord(p.raw[n:], '/')
			pattern = p.raw[:n] + pattern
		}
		if p.word, err = wordSegments(pattern, false); err == nil {
			p.rep, err = wordSegments(rep, false)
		}
	}
	return p, err
}

// cutWord cuts s at its first c out of quotes, substitutions, parentheses
// and "? :".
func cutWord(s string, c byte) (before, after string) {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == c && depth == 0:
			return s[:i], s[i+1:]
		case s[i] == '\\':
			i++
		case s[i] == '\'':
			if k := strings.IndexByte(s[i+1:], '\''); k >= 0 {
				i += k + 1
			}
		case s[i] == '"':
			if k := doubleEnd(s, i); k >= 0 {
				i = k
			}
		case s[i] == '$' || s[i] == '`':
			if k := substAt(s, i, false); k > 0 {
				i = k - 1
			} else if k := strings.IndexByte(s[i:], '}'); k >= 0 && strings.HasPrefix(s[i:], "${") {
				i += k
			}
		case c == ':' && (s[i] == '(' || s[i] == '?'):
			depth++
		case c == ':' && (s[i] == ')' || s[i] == ':'):
			depth--
		}
	}
	return s, ""
}

// wordSegments is the segments of s, one word with its spaces (double: in
// double quotes).
func wordSegments(s string, double bool) ([]segment, error) {
	t := tokenScanner{input: s, word: true, double: double}
	if double {
		t.st, t.quote = tokDouble, quoteDouble
	}
	if err := t.scan(); err != nil {
		return nil, err
	}
	t.flush()
	return t.segs, nil
}

// piece is a part of an expanded word; literal: its characters of globs
// are not (quoted); value: it is that of a variable or the output of a
// command, whose characters of globs are not either, as in zsh.
type piece struct {
	text                   string
	quoted, literal, value bool
}

func joinPieces(ps []piece) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.text)
	}
	return b.String()
}

// expandPieces is the segments segs expanded.
func expandPieces(segs []segment, lookup func(string) (string, bool), subst substFunc) ([]piece, error) {
	var out []piece
	for i, s := range segs {
		quoted := s.quote != quoteNone
		switch {
		case s.param != nil:
			ps, err := expandParam(s.param, lookup, subst)
			if err != nil {
				return nil, err
			}
			for _, p := range ps {
				out = append(out, piece{p.text, quoted || p.quoted, quoted || p.literal, p.value})
			}
		case s.subst || s.arith:
			text, err := expandSubst(s, lookup, subst)
			if err != nil {
				return nil, err
			}
			out = append(out, piece{text, quoted, quoted, true})
		case s.quote == quoteSingle:
			out = append(out, piece{s.text, true, true, false})
		default:
			text := s.text
			if i == 0 && !quoted && (text == "~" || strings.HasPrefix(text, "~/")) {
				out = append(out, piece{text: expandTildes("~", true, lookup), value: true})
				text = text[1:]
			}
			for _, p := range variablePieces(text, lookup) {
				out = append(out, piece{p.text, quoted, quoted, p.value})
			}
			if quoted && text == "" {
				out = append(out, piece{quoted: true})
			}
		}
	}
	return out, nil
}

// expandParam is the value of p: the pieces of its word, or one.
func expandParam(p *paramExp, lookup func(string) (string, bool), subst substFunc) ([]piece, error) {
	value, set := lookup(p.name)
	if strings.HasPrefix(p.op, ":") && p.op != ":" {
		set = value != ""
	}
	one := func(s string, err error) ([]piece, error) { return []piece{{text: s, value: true}}, err }
	switch p.op {
	case ":-", "-":
		if set {
			return one(value, nil)
		}
		return expandPieces(p.word, lookup, subst)
	case ":+", "+":
		if !set {
			return nil, nil
		}
		return expandPieces(p.word, lookup, subst)
	case ":?", "?":
		if set {
			return one(value, nil)
		}
		ps, err := expandPieces(p.word, lookup, subst)
		if err != nil {
			return nil, err
		}
		if msg := joinPieces(ps); msg != "" {
			return nil, unsetError{p.name + ": " + msg}
		}
		return nil, unsetError{p.name + ": " + errParamUnset.Error()}
	case "length":
		return one(fmt.Sprint(utf8.RuneCountInString(value)), nil)
	case "^^":
		return one(strings.ToUpper(value), nil)
	case ",,":
		return one(strings.ToLower(value), nil)
	case "^", ",":
		r, n := utf8.DecodeRuneInString(value)
		if n == 0 || r == utf8.RuneError {
			return one(value, nil)
		}
		if p.op == "^" {
			return one(string(unicode.ToUpper(r))+value[n:], nil)
		}
		return one(string(unicode.ToLower(r))+value[n:], nil)
	case ":":
		return one(substring(p, value, lookup, subst))
	}
	if !set {
		return one("", nil)
	}
	pattern, err := expandPieces(p.word, lookup, subst)
	if err != nil {
		return nil, err
	}
	if p.op[0] != '/' {
		return one(trimPattern(value, p.op, pattern), nil)
	}
	rep, err := expandPieces(p.rep, lookup, subst)
	if err != nil {
		return nil, err
	}
	return one(replacePattern(value, p.op, pattern, joinPieces(rep)), nil)
}

// unsetError is errParamUnset with its message.
type unsetError struct{ msg string }

func (e unsetError) Error() string        { return e.msg }
func (e unsetError) Is(target error) bool { return target == errParamUnset }

// substring is "${NAME:offset}" and "${NAME:offset:length}", in characters; a
// negative one is from the end.
func substring(p *paramExp, value string, lookup func(string) (string, bool), subst substFunc) (string, error) {
	eval := func(expr string) (int64, error) {
		if strings.TrimSpace(expr) == "" {
			return 0, nil
		}
		expr, err := expandArith(expr, lookup, subst)
		if err != nil {
			return 0, err
		}
		return evalArith(expr, lookup)
	}
	offset, length := cutWord(p.raw, ':')
	rs := []rune(value)
	size := int64(len(rs))
	from, err := eval(offset)
	if err != nil {
		return "", err
	}
	if from < 0 {
		from += size
	}
	if from < 0 || from > size {
		return "", nil
	}
	to := size
	if len(offset) < len(p.raw) {
		n, err := eval(length)
		switch {
		case err != nil:
			return "", err
		case n >= 0:
			to = from + min(n, size-from)
		case size+n < from:
			return "", fmt.Errorf("${%s:%s}: the end is before the start", p.name, p.raw)
		default:
			to = size + n
		}
	}
	return string(rs[from:to]), nil
}

// expandArith is the expression s with the substitutions and the "${...}"
// in it expanded (its "$NAME" are those of evalArith).
func expandArith(s string, lookup func(string) (string, bool), subst substFunc) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		end := 0
		if s[i] == '$' || s[i] == '`' {
			end = substAt(s, i, true)
		}
		if end <= 0 {
			b.WriteByte(s[i])
			continue
		}
		seg, err := substSegment(s[i:end], true)
		if err != nil {
			return "", err
		}
		ps, err := expandPieces([]segment{seg}, lookup, subst)
		if err != nil {
			return "", err
		}
		b.WriteString(joinPieces(ps))
		i = end - 1
	}
	return b.String(), nil
}

// patternText is pattern as one text, a backslash before the characters that
// are no globs in it, quoted or those of a value ("[$x]": its class has the
// characters of $x).
func patternText(pattern []piece) string {
	var b strings.Builder
	for _, p := range pattern {
		if !p.literal && !p.value {
			b.WriteString(p.text)
			continue
		}
		for i := range len(p.text) {
			if strings.IndexByte(`*?[]\!^-`, p.text[i]) >= 0 {
				b.WriteByte('\\')
			}
			b.WriteByte(p.text[i])
		}
	}
	return b.String()
}

// patternRegexp is pattern as a regexp, between before and after; shortest:
// its "*" match the least. nil: it matches nothing.
func patternRegexp(before string, pattern []piece, after string, shortest bool) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("(?s)" + before + "(?:")
	text := patternText(pattern)
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		switch {
		case r == '*':
			b.WriteString(".*")
			if shortest {
				b.WriteByte('?')
			}
		case r == '?':
			b.WriteByte('.')
		case r == '\\' && i+1 < len(text):
			i++
			_, n = utf8.DecodeRuneInString(text[i:])
			b.WriteString(regexp.QuoteMeta(text[i : i+n]))
		case r == '[':
			class, m := patternClass(text[i:])
			b.WriteString(class)
			n = m
		default:
			b.WriteString(regexp.QuoteMeta(text[i : i+n]))
		}
		i += n
	}
	b.WriteString(")" + after)
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil
	}
	if !shortest {
		re.Longest()
	}
	return re
}

// patternClass is the "[...]" at the start of s in a regexp, and its length
// (1: a "[" alone, a character).
func patternClass(s string) (string, int) {
	var b strings.Builder
	b.WriteByte('[')
	i := 1
	if i < len(s) && (s[i] == '!' || s[i] == '^') {
		b.WriteByte('^')
		i++
	}
	for start := i; i < len(s); i++ {
		switch c := s[i]; {
		case c == ']' && i > start:
			b.WriteByte(']')
			return b.String(), i + 1
		case strings.HasPrefix(s[i:], "[:"):
			k := strings.Index(s[i:], ":]")
			if k < 0 {
				b.WriteString(`\[`)
				continue
			}
			b.WriteString(s[i : i+k+2])
			i += k + 1
		case c == '\\' && i+1 < len(s):
			i++
			if s[i] == '-' {
				b.WriteByte('\\')
			}
			b.WriteString(regexp.QuoteMeta(s[i : i+1]))
		case c == '[' || c == ']' || c == '^' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return `\[`, 1
}

// trimPattern is value without its start ("#", the longest with "##") or
// its end ("%", "%%") that pattern matches.
func trimPattern(value, op string, pattern []piece) string {
	switch op {
	case "#", "##":
		if re := patternRegexp("^", pattern, "", op == "#"); re != nil {
			if m := re.FindStringIndex(value); m != nil {
				return value[m[1]:]
			}
		}
	case "%%":
		// (The first that matches to the end is the longest.)
		if re := patternRegexp("", pattern, "$", false); re != nil {
			if m := re.FindStringIndex(value); m != nil {
				return value[:m[0]]
			}
		}
	case "%":
		re := patternRegexp("^", pattern, "$", false)
		for i := len(value); re != nil && i >= 0; i-- {
			if (i == len(value) || utf8.RuneStart(value[i])) && re.MatchString(value[i:]) {
				return value[:i]
			}
		}
	}
	return value
}

// replacePattern is value with what pattern matches replaced by rep: the
// first ("/"), each ("//"), at its start ("/#") or at its end ("/%").
func replacePattern(value, op string, pattern []piece, rep string) string {
	before, after := "", ""
	switch op {
	case "/#":
		before = "^"
	case "/%":
		after = "$"
	default:
		if joinPieces(pattern) == "" {
			return value
		}
	}
	re := patternRegexp(before, pattern, after, false)
	if re == nil {
		return value
	}
	if op == "//" {
		return re.ReplaceAllLiteralString(value, rep)
	}
	m := re.FindStringIndex(value)
	if m == nil {
		return value
	}
	return value[:m[0]] + rep + value[m[1]:]
}
