package shell

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// What a shell has and this one has not is refused when the script is
// parsed, before any of its commands runs: read as words, a part of it
// would run ("a & b" would run a with "&" and "b", and the lines of a "case"
// would be commands).

// errUnsupported: the syntax of a shell that is not supported.
var errUnsupported = errors.New("not supported, nothing is run")

// unsupported is errUnsupported for the syntax what.
func unsupported(what string) error { return fmt.Errorf("%s: %w", what, errUnsupported) }

// unsupportedCommands are the words of a shell where a command is that
// start what is not supported.
var unsupportedCommands = map[string]string{
	"[[":       `"[[ ]]" (use "[ ]")`,
	"case":     `"case"`,
	"coproc":   `"coproc"`,
	"function": "a function",
	"select":   `"select"`,
}

// checkCommandWord refuses word, as typed, where a command is.
func checkCommandWord(word string) error {
	if what, ok := unsupportedCommands[word]; ok {
		return unsupported(what)
	}
	if strings.HasSuffix(word, "()") {
		return unsupported("a function")
	}
	return nil
}

// arrayWord is the start of "name=(...)" and "name+=(...)".
var arrayWord = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=$`)

// checkWordByte refuses what starts at j of s, out of quotes, in the word
// that starts at i.  A "&" or a "(...)" in a word is its characters
// ("http://host/?a=1&b=2", "file(1).txt").
func checkWordByte(s string, i, j int) error {
	var prev byte
	if j > i {
		prev = s[j-1]
	}
	rest := s[j:]
	switch s[j] {
	case '(':
		switch {
		case prev == '<' || prev == '>':
			return unsupported(fmt.Sprintf(`a process substitution "%c( )"`, prev))
		case arrayWord.MatchString(s[i:j]):
			return unsupported(`an array "( )"`)
		case closedInWord(rest) == 0:
			return unsupported(`"(" in a word`)
		}
	case '<':
		if d, n := hereDocAt(s, j); j > i && '0' <= prev && prev <= '9' && j == i+1 && n > 0 {
			return unsupported(fmt.Sprintf(`"%c<<%s"`, prev, d.end))
		}
	case '&':
		switch {
		case prev == '<' || prev == '>':
			// "2>&1".
		case strings.HasPrefix(rest, "&>"):
			// A redirection.
		case j == i || len(rest) == 1 || strings.IndexByte(" \t\n;|)", rest[1]) >= 0:
			return unsupported(`"&" (a command in the background)`)
		}
	case '$':
		if len(rest) > 1 && (rest[1] == '\'' || rest[1] == '"') {
			return unsupported("$" + rest[1:2] + "..." + rest[1:2])
		}
		return checkVariable(rest)
	}
	return nil
}

// closedInWord is the index after the ")" of the "(" at the start of s, 0
// when it is not closed in its word.
func closedInWord(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i + 1
			}
		case ' ', '\t', '\n', ';', '|', '&', '<', '>', '\'', '"', '`':
			return 0
		}
	}
	return 0
}

// checkVariable refuses the "${...}" at the start of s, one that substAt
// does not take, that is not "${NAME}" ("${NAME[1]}", "${!NAME}", ...).
func checkVariable(s string) error {
	if !strings.HasPrefix(s, "${") {
		return nil
	}
	name, _, closed := strings.Cut(s[2:], "}")
	if closed && (varName.MatchString(name) || name == "?") {
		return nil
	}
	if closed && !strings.Contains(name, "\n") {
		return unsupported("${" + name + "}")
	}
	return unsupported(`"${"`)
}

// checkQuoted refuses what is not supported in the substitutions of s, the
// text in double quotes (double), or the word of a "${...}".
func checkQuoted(s string, double bool) error {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '$', '`':
			end := substAt(s, i, double)
			if end <= 0 {
				if err := checkVariable(s[i:]); err != nil {
					return err
				}
				continue
			}
			if err := checkSubst(s[i:end], double); err != nil {
				return err
			}
			i = end - 1
		}
	}
	return nil
}

// checkSubst refuses what is not supported in the substitution s ("$(...)",
// "$((...))", "`...`" or "${...}"; double: in double quotes). Its other errors are those of its run.
func checkSubst(s string, double bool) error {
	var script string
	switch {
	case s[0] == '`':
		script = unescapeBackquote(s[1 : len(s)-1])
	case strings.HasPrefix(s, "${"):
		return checkQuoted(s[2:len(s)-1], double)
	case strings.HasPrefix(s, "$((") && arithEnd(s, 0) == len(s):
		return checkQuoted(s[3:len(s)-2], true)
	default:
		script = s[2 : len(s)-1]
	}
	if _, err := parseScript(script); errors.Is(err, errUnsupported) {
		return err
	}
	return nil
}
