package shell

import (
	"errors"
	"fmt"
	"strings"
)

// The command line as a script: its commands one after another (";", a
// new line), with "&&" and "||". Its simple commands (with their pipes)
// are kept as their text, parsed when they run (parsePipeline).

// errIncomplete: the script goes on in the next line (an operator at its
// end).
var errIncomplete = errors.New("the command line is not complete")

// listNode is commands one after another.
type listNode struct{ items []*andOrNode }

// andOrNode is pipelines with "&&" and "||" between them (ops[i] before
// pipes[i+1]).
type andOrNode struct {
	pipes []*pipeNode
	ops   []string
}

// pipeNode is a command.
type pipeNode struct {
	cmd scriptNode
}

// scriptNode is a command of a script.
type scriptNode interface{ scriptNode() }

// simpleNode is a simple command, or a pipe of them: its words, joined
// with spaces.
type simpleNode struct{ line string }

func (*simpleNode) scriptNode() {}

// The kinds of a token of a script.
const (
	tokWord = iota
	tokOp
	tokNewline
	tokEOF
)

// scriptToken is a word (as typed), an operator, a new line or the end.
type scriptToken struct {
	kind int
	text string
}

// lexScript is the tokens of s.
func lexScript(s string) ([]scriptToken, error) {
	var toks []scriptToken
	for i := 0; ; {
		// Blanks, and backslashes at the end of lines.
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || strings.HasPrefix(s[i:], "\\\n")) {
			if s[i] == '\\' {
				i++
			}
			i++
		}
		if i >= len(s) {
			return append(toks, scriptToken{kind: tokEOF}), nil
		}
		c := s[i]
		switch {
		case c == '#':
			// A comment, to the end of the line.
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '\n':
			toks = append(toks, scriptToken{tokNewline, "\n"})
			i++
		case strings.HasPrefix(s[i:], "&&") || strings.HasPrefix(s[i:], "||") || strings.HasPrefix(s[i:], ";;"):
			toks = append(toks, scriptToken{tokOp, s[i : i+2]})
			i += 2
		case c == ';' || c == '|':
			toks = append(toks, scriptToken{tokOp, s[i : i+1]})
			i++
		default:
			end, err := scriptWordEnd(s, i)
			if err != nil {
				return nil, err
			}
			toks = append(toks, scriptToken{tokWord, s[i:end]})
			i = end
		}
	}
}

// scriptWordEnd is the end of the word at i of s: its quotes, escapes and
// substitutions are in it ("&" alone, "<" and ">" too).
func scriptWordEnd(s string, i int) (int, error) {
	j := i
	for j < len(s) {
		c := s[j]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == ';' || c == '|' ||
			strings.HasPrefix(s[j:], "&&"):
			return j, nil
		case c == '\\':
			j += 2
		case c == '\'':
			k := strings.IndexByte(s[j+1:], '\'')
			if k < 0 {
				return 0, errUnclosedQuote
			}
			j += k + 2
		case c == '"':
			k := doubleEnd(s, j)
			if k < 0 {
				if substAt(s, j) == 0 && strings.Contains(s[j+1:], "$(") {
					return 0, errUnclosedSubst
				}
				return 0, errUnclosedQuote
			}
			j = k + 1
		case c == '$' || c == '`':
			k := substAt(s, j)
			switch {
			case k < 0:
				return 0, substError(s, j)
			case k == 0:
				j++
			default:
				j = k
			}
		default:
			j++
		}
	}
	return min(j, len(s)), nil
}

// parseScript parses the command line s: errIncomplete when it goes on.
func parseScript(s string) (*listNode, error) {
	toks, err := lexScript(s)
	if err != nil {
		return nil, err
	}
	p := &scriptParser{toks: toks}
	return p.list()
}

// scriptParser reads the tokens of a script.
type scriptParser struct {
	toks []scriptToken
	i    int
}

func (p *scriptParser) peek() scriptToken { return p.toks[p.i] }

func (p *scriptParser) next() scriptToken {
	t := p.toks[p.i]
	if t.kind != tokEOF {
		p.i++
	}
	return t
}

// newlines skips the new lines.
func (p *scriptParser) newlines() {
	for p.peek().kind == tokNewline {
		p.next()
	}
}

// list reads the commands, to the end.
func (p *scriptParser) list() (*listNode, error) {
	l := &listNode{}
	for {
		p.newlines()
		t := p.peek()
		if t.kind == tokEOF {
			return l, nil
		}
		if t.kind == tokOp {
			return nil, fmt.Errorf("%w %q", errEmptyCommand, t.text)
		}
		ao, err := p.andOr()
		if err != nil {
			return nil, err
		}
		l.items = append(l.items, ao)
		switch t := p.peek(); {
		case t.kind == tokOp && t.text == ";", t.kind == tokNewline:
			p.next()
		case t.kind == tokEOF:
		default:
			return nil, fmt.Errorf("syntax error near %q", t.text)
		}
	}
}

func (p *scriptParser) andOr() (*andOrNode, error) {
	ao := &andOrNode{}
	for {
		cmd, err := p.simple()
		if err != nil {
			return nil, err
		}
		ao.pipes = append(ao.pipes, &pipeNode{cmd})
		t := p.peek()
		if t.kind != tokOp || t.text != "&&" && t.text != "||" {
			return ao, nil
		}
		p.next()
		ao.ops = append(ao.ops, t.text)
		p.newlines()
		switch t := p.peek(); {
		case t.kind == tokEOF:
			return nil, errIncomplete
		case t.kind == tokOp:
			return nil, fmt.Errorf("%w %q", errEmptyCommand, t.text)
		}
	}
}

// simple reads the words of a simple command, and those of the commands
// piped after it.
func (p *scriptParser) simple() (scriptNode, error) {
	var words []string
	for {
		t := p.peek()
		switch {
		case t.kind == tokWord:
			words = append(words, t.text)
			p.next()
			continue
		case t.kind == tokOp && t.text == "|":
			p.next()
			words = append(words, "|")
			p.newlines()
			switch n := p.peek(); {
			case n.kind == tokEOF:
				return nil, errIncomplete
			case n.kind != tokWord:
				return nil, errEmptyStage
			}
			continue
		case t.kind == tokOp && t.text == ";;":
			return nil, errors.New(`";;" (case) is not supported`)
		}
		return &simpleNode{strings.Join(words, " ")}, nil
	}
}
