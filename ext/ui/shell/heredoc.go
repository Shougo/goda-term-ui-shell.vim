package shell

import "strings"

// The here-documents ("<<EOF" and the lines after the command line, until
// "EOF"). The script has one as a word of its command, as a here-string
// ("<<<"), with an operator of its own: hereOp and its text, quoted.

// hereOp is the operator of a here-document in a script ("<<<" adds a new
// line to its text).
const hereOp = "<<="

// hereDoc is a here-document to read.
type hereDoc struct {
	end string
	// tabs: the tabs at the start of its lines are dropped ("<<-");
	// literal: its end is quoted: it has no variables nor substitutions.
	tabs, literal bool
}

// hereDocAt is the "<<word" at i of s, and its length (0: none there).
func hereDocAt(s string, i int) (d hereDoc, n int) {
	if !strings.HasPrefix(s[i:], "<<") || strings.HasPrefix(s[i:], "<<<") {
		return d, 0
	}
	j := i + 2
	if j < len(s) && s[j] == '-' {
		d.tabs = true
		j++
	}
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	start := j
	var end strings.Builder
	for j < len(s) && strings.IndexByte(" \t\n;|&<>()", s[j]) < 0 {
		switch c := s[j]; c {
		case '\'', '"':
			k := strings.IndexByte(s[j+1:], c)
			if k < 0 {
				return d, 0
			}
			end.WriteString(s[j+1 : j+1+k])
			d.literal = true
			j += k + 2
		case '\\':
			d.literal = true
			if j++; j < len(s) {
				end.WriteByte(s[j])
				j++
			}
		default:
			end.WriteByte(c)
			j++
		}
	}
	if j == start {
		return d, 0
	}
	d.end = end.String()
	return d, j - i
}

// text is the text of d, that s starts with, and its length with the line
// of its end (-1: that is not there yet).
func (d hereDoc) text(s string) (text string, n int) {
	var b strings.Builder
	for n < len(s) {
		line, _, more := strings.Cut(s[n:], "\n")
		n += len(line)
		if more {
			n++
		}
		if d.tabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == d.end {
			return b.String(), n
		}
		if !more {
			break
		}
		b.WriteString(line + "\n")
	}
	return "", -1
}

// word is the word of a script of d, with its text: in double quotes, where
// "\"" is a character, and a backslash is one but before "$", "`", a
// backslash and a new line.
func (d hereDoc) word(text string) string {
	if d.literal {
		return hereOp + shellQuote(text)
	}
	var b strings.Builder
	b.WriteString(hereOp + `"`)
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteByte(c)
			if i+1 < len(text) && strings.IndexByte("$`\\\n", text[i+1]) >= 0 {
				i++
				b.WriteByte(text[i])
			} else {
				b.WriteByte(c)
			}
		case '$', '`':
			end := substAt(text, i, true)
			if end <= 0 {
				b.WriteByte(c)
				continue
			}
			b.WriteString(text[i:end])
			i = end - 1
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}
