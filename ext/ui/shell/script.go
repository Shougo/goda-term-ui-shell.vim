package shell

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// The command line as a script: its commands one after another (";", a
// new line), "&&" and "||", "!", and the compound commands of a shell:
// for, while, until, if, { list; } and ( list ), with their redirections
// and pipes. Its simple commands (with their pipes) are kept as their text,
// parsed when they run (parsePipeline): the variables are those of then.

// errIncomplete: the script goes on in the next line (a compound command
// not ended, an operator at its end).
var errIncomplete = errors.New("the command line is not complete")

// scriptNode is a node of a script.
type scriptNode interface{ scriptNode() }

// listNode is commands one after another.
type listNode struct{ items []*andOrNode }

// andOrNode is pipelines with "&&" and "||" between them (ops[i] before
// pipes[i+1]).
type andOrNode struct {
	pipes []*pipeNode
	ops   []string
}

// pipeNode is a command, its exit code negated with "!".
type pipeNode struct {
	neg bool
	cmd scriptNode
}

// simpleNode is a simple command, or a pipe of them: its words, joined
// with spaces.
type simpleNode struct{ line string }

// pipelineNode is a pipe with a compound command: its parts, compound
// commands or simple ones (with the pipes between them).
type pipelineNode struct{ parts []scriptNode }

// redirectNode is a compound command with its redirections, as typed.
type redirectNode struct {
	cmd    scriptNode
	redirs string
}

// timeNode is "time" before a compound command (and what it is piped to).
type timeNode struct{ cmd scriptNode }

// forNode is "for name in words; do body; done".
type forNode struct {
	name  string
	words []string
	body  *listNode
}

// whileNode is "while cond; do body; done" ("until": the negation).
type whileNode struct {
	until      bool
	cond, body *listNode
}

// ifNode is "if conds[0]; then bodies[0]; elif ...; else els; fi".
type ifNode struct {
	conds, bodies []*listNode
	els           *listNode
}

// groupNode is "{ body; }".
type groupNode struct{ body *listNode }

// subshellNode is "( body )".
type subshellNode struct{ body *listNode }

func (*listNode) scriptNode()   {}
func (*simpleNode) scriptNode() {}
func (*forNode) scriptNode()    {}
func (*whileNode) scriptNode()  {}
func (*ifNode) scriptNode()     {}
func (*groupNode) scriptNode()  {}

func (*subshellNode) scriptNode() {}
func (*pipelineNode) scriptNode() {}
func (*redirectNode) scriptNode() {}
func (*timeNode) scriptNode()     {}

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

// reserved are the words of compound commands where a command is.
var reserved = map[string]bool{
	"for": true, "while": true, "until": true, "if": true, "then": true, "elif": true, "else": true,
	"fi": true, "do": true, "done": true, "{": true, "}": true, "!": true, "in": true,
}

// lexScript is the tokens of s, and whether it ends with a backslash (the
// line goes on). A here-document is a word of its command, its text quoted
// (hereDoc.word).
func lexScript(s string) (toks []scriptToken, trailing bool, err error) {
	// depth is how many "(" are open; docs are the here-documents whose text
	// is after the line, at their tokens.
	depth := 0
	docs := map[int]hereDoc{}
	for i := 0; ; {
		// Blanks, and backslashes at the end of lines.
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || strings.HasPrefix(s[i:], "\\\n")) {
			if s[i] == '\\' {
				i++
			}
			i++
		}
		if i >= len(s) {
			if len(docs) > 0 {
				return nil, false, errIncomplete
			}
			return append(toks, scriptToken{kind: tokEOF}), trailing, nil
		}
		c := s[i]
		op := func(n int) {
			toks = append(toks, scriptToken{tokOp, s[i : i+n]})
			i += n
		}
		switch {
		case c == '#':
			// A comment, to the end of the line.
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '\n':
			toks = append(toks, scriptToken{tokNewline, "\n"})
			i++
			for _, k := range slices.Sorted(maps.Keys(docs)) {
				d := docs[k]
				text, n := d.text(s[i:])
				if n < 0 {
					return nil, false, errIncomplete
				}
				toks[k].text = d.word(text)
				i += n
			}
			clear(docs)
		case strings.HasPrefix(s[i:], "&&") || strings.HasPrefix(s[i:], "||") ||
			strings.HasPrefix(s[i:], ";;") || strings.HasPrefix(s[i:], "|&"):
			op(2)
		case c == ';' || c == '|':
			op(1)
		case strings.HasPrefix(s[i:], "(("):
			return nil, false, unsupported(`"(( ))" (use "$(( ))")`)
		case c == '(':
			depth++
			op(1)
		case c == ')' && depth > 0:
			depth--
			op(1)
		default:
			if d, n := hereDocAt(s, i); n > 0 {
				docs[len(toks)] = d
				toks = append(toks, scriptToken{tokWord, s[i : i+n]})
				i += n
				continue
			} else if strings.HasPrefix(s[i:], "<<") && !strings.HasPrefix(s[i:], "<<<") {
				return nil, false, fmt.Errorf("%w %q", errNoFile, "<<")
			}
			end, err := scriptWordEnd(s, i, depth > 0)
			if err != nil {
				return nil, false, err
			}
			trailing = end > len(s)
			end = min(end, len(s))
			if k := strings.IndexAny(s[i:end], "<>&"); k > 0 && slices.Contains([]string{"fi", "done", "}"}, s[i:i+k]) {
				// The redirections of a compound command ("done<f").
				end = i + k
			}
			toks = append(toks, scriptToken{tokWord, s[i:end]})
			i = end
		}
	}
}

// scriptWordEnd is the end of the word at i of s: its quotes, escapes and
// substitutions are in it ("<" and ">" too); more than the length of s when
// it ends with a backslash. A ")" ends it in parentheses (paren).  What is
// not supported in it is an error (errUnsupported).
func scriptWordEnd(s string, i int, paren bool) (int, error) {
	j := i
	for j < len(s) {
		c := s[j]
		if substAt(s, j, false) == 0 {
			if err := checkWordByte(s, i, j); err != nil {
				return 0, err
			}
		}
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == ';' || c == '|' || c == ')' && paren ||
			strings.HasPrefix(s[j:], "&&"):
			return j, nil
		case strings.HasPrefix(s[j:], "<<<"):
			j += 3
		case strings.HasPrefix(s[j:], "<<"):
			return j, nil
		case c == '(':
			// (Closed in the word.)
			j += closedInWord(s[j:])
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
				if strings.Contains(s[j+1:], "$(") {
					return 0, errUnclosedSubst
				}
				if strings.Contains(s[j+1:], "`") {
					return 0, errUnclosedBackquote
				}
				return 0, errUnclosedQuote
			}
			if err := checkQuoted(s[j+1:k], true); err != nil {
				return 0, err
			}
			j = k + 1
		case c == '$' || c == '`':
			k := substAt(s, j, false)
			switch {
			case k < 0:
				return 0, substError(s, j)
			case k == 0:
				j++
			default:
				if err := checkSubst(s[j:k], false); err != nil {
					return 0, err
				}
				j = k
			}
		default:
			j++
		}
	}
	return j, nil
}

// parseScript parses the command line s: errIncomplete when it goes on,
// errUnsupported when a part of it is not supported.
func parseScript(s string) (*listNode, error) {
	toks, _, err := lexScript(s)
	if err != nil {
		return nil, err
	}
	p := &scriptParser{toks: toks}
	l, err := p.list(nil)
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != tokEOF {
		return nil, fmt.Errorf("syntax error near %q", t.text)
	}
	return l, nil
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

// isWord: t is the word w, as typed (a reserved word quoted is none).
func isWord(t scriptToken, w string) bool { return t.kind == tokWord && t.text == w }

// isOp: t is the operator op.
func isOp(t scriptToken, op string) bool { return t.kind == tokOp && t.text == op }

// endsList: t is one of ends, reserved words or ")".
func endsList(t scriptToken, ends []string) bool {
	return (t.kind == tokWord || isOp(t, ")")) && slices.Contains(ends, t.text)
}

// startsCompound: t starts a compound command.
func startsCompound(t scriptToken) bool {
	return isOp(t, "(") || t.kind == tokWord && slices.Contains([]string{"for", "while", "until", "if", "{"}, t.text)
}

// newlines skips the new lines (and ";" with semi).
func (p *scriptParser) newlines(semi bool) {
	for t := p.peek(); t.kind == tokNewline || semi && t.kind == tokOp && t.text == ";"; t = p.peek() {
		p.next()
	}
}

// list reads commands until a reserved word of ends where a command is, or
// the end.
func (p *scriptParser) list(ends []string) (*listNode, error) {
	l := &listNode{}
	for {
		p.newlines(false)
		t := p.peek()
		if t.kind == tokEOF {
			if ends != nil {
				return nil, errIncomplete
			}
			return l, nil
		}
		if endsList(t, ends) {
			if t.kind == tokOp && len(l.items) == 0 {
				return nil, fmt.Errorf("%w %q", errEmptyCommand, t.text)
			}
			return l, nil
		}
		if t.kind == tokOp && t.text != "(" {
			return nil, fmt.Errorf("%w %q", errEmptyCommand, t.text)
		}
		ao, err := p.andOr(ends)
		if err != nil {
			return nil, err
		}
		l.items = append(l.items, ao)
		switch t := p.peek(); {
		case t.kind == tokOp && t.text == ";", t.kind == tokNewline:
			p.next()
		case t.kind == tokEOF, endsList(t, ends):
		default:
			return nil, fmt.Errorf("syntax error near %q", t.text)
		}
	}
}

func (p *scriptParser) andOr(ends []string) (*andOrNode, error) {
	ao := &andOrNode{}
	for {
		pipe, err := p.pipe(ends)
		if err != nil {
			return nil, err
		}
		ao.pipes = append(ao.pipes, pipe)
		t := p.peek()
		if t.kind != tokOp || t.text != "&&" && t.text != "||" {
			return ao, nil
		}
		p.next()
		ao.ops = append(ao.ops, t.text)
		p.newlines(false)
		if p.peek().kind == tokEOF {
			return nil, errIncomplete
		}
	}
}

func (p *scriptParser) pipe(ends []string) (*pipeNode, error) {
	pn := &pipeNode{}
	if isWord(p.peek(), "!") {
		p.next()
		pn.neg = true
	}
	timed := false
	if isWord(p.peek(), "time") && startsCompound(p.toks[p.i+1]) {
		p.next()
		timed = true
	}
	var parts []scriptNode
	for {
		cmd, err := p.command(ends)
		if err != nil {
			return nil, err
		}
		t := p.peek()
		if isOp(t, "|&") {
			// (Of a compound command: simple has made it a "|".)
			cmd = &redirectNode{cmd, "2>&1"}
		}
		parts = append(parts, cmd)
		if !isOp(t, "|") && !isOp(t, "|&") {
			break
		}
		p.next()
		p.newlines(false)
	}
	if len(parts) == 1 {
		pn.cmd = parts[0]
	} else {
		pn.cmd = &pipelineNode{parts}
	}
	if timed {
		pn.cmd = &timeNode{pn.cmd}
	}
	return pn, nil
}

// command reads a compound command with its redirections, or a simple one
// (with the simple ones it is piped to).
func (p *scriptParser) command(ends []string) (scriptNode, error) {
	t := p.peek()
	if t.kind == tokEOF {
		return nil, errIncomplete
	}
	if t.kind != tokWord && !isOp(t, "(") {
		return nil, fmt.Errorf("%w %q", errEmptyCommand, t.text)
	}
	var n scriptNode
	var err error
	// group reads the list to its end.
	group := func(end string) *listNode {
		p.next()
		var body *listNode
		if body, err = p.list([]string{end}); err == nil {
			p.next()
		}
		return body
	}
	switch t.text {
	case "for":
		n, err = p.forCmd()
	case "while", "until":
		n, err = p.whileCmd()
	case "if":
		n, err = p.ifCmd()
	case "{":
		n = &groupNode{group("}")}
	case "(":
		n = &subshellNode{group(")")}
	case "then", "elif", "else", "fi", "do", "done", "}", "in", "!":
		return nil, fmt.Errorf("syntax error near %q", t.text)
	default:
		return p.simple()
	}
	if err != nil {
		return nil, err
	}
	redirs, err := p.redirections()
	if err != nil {
		return nil, err
	}
	if redirs != "" {
		n = &redirectNode{n, redirs}
	}
	if t := p.peek(); t.kind == tokWord && !endsList(t, ends) || isOp(t, "(") {
		return nil, fmt.Errorf("%q after a compound command", t.text)
	}
	return n, nil
}

var (
	// redirectWord is the start of a word that is a redirection,
	// redirectAlone one whose file is the next word.
	redirectWord  = regexp.MustCompile(`^([0-9]?[<>]|&>)`)
	redirectAlone = regexp.MustCompile(`^([0-9]?(<|>|>>|<<<)|&>>?)$`)
)

// redirections reads those after a compound command, as typed.
func (p *scriptParser) redirections() (string, error) {
	var words []string
	for t := p.peek(); t.kind == tokWord && redirectWord.MatchString(t.text); t = p.peek() {
		words = append(words, p.next().text)
		if !redirectAlone.MatchString(t.text) {
			continue
		}
		if p.peek().kind != tokWord {
			return "", fmt.Errorf("%w %q", errNoFile, t.text)
		}
		words = append(words, p.next().text)
	}
	return strings.Join(words, " "), nil
}

// simple reads the words of a simple command, and those of the simple
// commands piped after it.
func (p *scriptParser) simple() (scriptNode, error) {
	var words []string
	// start: the next word is that of a command (after "time" too).
	start := true
	for {
		t := p.peek()
		switch {
		case t.kind == tokWord:
			if start {
				if err := checkCommandWord(t.text); err != nil {
					return nil, err
				}
				start = t.text == "time"
			}
			// A reserved word ends it where it ends a list ("a; done" is
			// read as "a" and "done" by list: here only after ";").
			words = append(words, t.text)
			p.next()
			continue
		case isOp(t, "("):
			if len(words) == 1 && isOp(p.toks[p.i+1], ")") {
				return nil, unsupported("a function")
			}
			return nil, unsupported(`"(" in the words of a command`)
		case isOp(t, "|") || isOp(t, "|&"):
			if t.text == "|&" {
				words = append(words, "2>&1")
				p.toks[p.i].text = "|"
			}
			at := p.i
			p.next()
			p.newlines(false)
			switch n := p.peek(); {
			case n.kind == tokEOF:
				return nil, errIncomplete
			case startsCompound(n):
				// (pipe goes on with it.)
				p.i = at
				return &simpleNode{strings.Join(words, " ")}, nil
			case n.kind == tokWord && reserved[n.text] && n.text != "!" && n.text != "in":
				return nil, fmt.Errorf("syntax error near %q", n.text)
			case n.kind != tokWord:
				return nil, errEmptyStage
			}
			words = append(words, "|")
			start = true
			continue
		case isOp(t, ";;"):
			return nil, errors.New(`";;" (case) is not supported`)
		}
		return &simpleNode{strings.Join(words, " ")}, nil
	}
}

func (p *scriptParser) forCmd() (scriptNode, error) {
	p.next()
	t := p.next()
	if t.kind == tokEOF {
		return nil, errIncomplete
	}
	if t.kind != tokWord || !varName.MatchString(t.text) {
		return nil, fmt.Errorf("bad variable of for: %q", t.text)
	}
	f := &forNode{name: t.text}
	p.newlines(false)
	if !isWord(p.peek(), "in") {
		if p.peek().kind == tokEOF {
			return nil, errIncomplete
		}
		return nil, errors.New(`"for" without "in" (the arguments) is not supported`)
	}
	p.next()
	for p.peek().kind == tokWord {
		f.words = append(f.words, p.next().text)
	}
	if t := p.peek(); t.kind == tokEOF {
		return nil, errIncomplete
	} else if t.kind != tokNewline && !(t.kind == tokOp && t.text == ";") {
		return nil, fmt.Errorf("syntax error near %q", t.text)
	}
	body, err := p.doGroup()
	if err != nil {
		return nil, err
	}
	f.body = body
	return f, nil
}

// doGroup reads "do list done" (after new lines and ";").
func (p *scriptParser) doGroup() (*listNode, error) {
	p.newlines(true)
	t := p.next()
	if t.kind == tokEOF {
		return nil, errIncomplete
	}
	if !isWord(t, "do") {
		return nil, fmt.Errorf(`"do" is missing before %q`, t.text)
	}
	body, err := p.list([]string{"done"})
	if err != nil {
		return nil, err
	}
	p.next()
	return body, nil
}

func (p *scriptParser) whileCmd() (scriptNode, error) {
	w := &whileNode{until: p.next().text == "until"}
	cond, err := p.list([]string{"do"})
	if err != nil {
		return nil, err
	}
	if w.body, err = p.doGroup(); err != nil {
		return nil, err
	}
	w.cond = cond
	return w, nil
}

func (p *scriptParser) ifCmd() (scriptNode, error) {
	p.next()
	n := &ifNode{}
	for {
		cond, err := p.list([]string{"then"})
		if err != nil {
			return nil, err
		}
		p.next()
		body, err := p.list([]string{"elif", "else", "fi"})
		if err != nil {
			return nil, err
		}
		n.conds, n.bodies = append(n.conds, cond), append(n.bodies, body)
		switch p.next().text {
		case "elif":
			continue
		case "else":
			if n.els, err = p.list([]string{"fi"}); err != nil {
				return nil, err
			}
			p.next()
		}
		return n, nil
	}
}
