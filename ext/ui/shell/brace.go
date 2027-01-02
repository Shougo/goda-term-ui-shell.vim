package shell

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The braces of a word, as in bash: "{a,b}" is a word for each, "{1..3}" and
// "{a..e}" those of the sequence ("{1..9..2}": by steps). They are expanded
// first, but "$a{b,c}" is "${a}b" and "${a}c", as in zsh ("$ab" and "$ac" in
// bash).  Others are characters ("{}", "@{u}"), and so are those in quotes or
// after a backslash.

// maxBraces is how many words the braces of one may make.
const maxBraces = 1 << 16

var errBraces = errors.New("too many words of braces")

// braceElem is a character of a word out of quotes, a "$NAME" or a "${NAME}",
// or a segment (seg).
type braceElem struct {
	text string
	seg  *segment
}

var (
	braceNumbers = regexp.MustCompile(`^([-+]?[0-9]+)\.\.([-+]?[0-9]+)(?:\.\.([-+]?[0-9]+))?$`)
	braceLetters = regexp.MustCompile(`^([A-Za-z])\.\.([A-Za-z])(?:\.\.([-+]?[0-9]+))?$`)
)

// expandBraces is the words of t (t alone without braces).
func expandBraces(t token) ([]token, error) {
	var elems []braceElem
	braces := false
	for i, s := range t.segments {
		if s.quote != quoteNone || s.subst || s.arith || s.param != nil {
			elems = append(elems, braceElem{seg: &t.segments[i]})
			continue
		}
		for text := s.text; text != ""; {
			_, n := utf8.DecodeRuneInString(text)
			if strings.HasPrefix(text, "${") {
				if end := strings.IndexByte(text, '}'); end > 0 {
					n = end + 1
				}
			} else if text[0] == '$' && len(text) > 1 && isVarStart(text[1]) {
				for n = 2; n < len(text) && isVarChar(text[n]); {
					n++
				}
			}
			braces = braces || text[0] == '{'
			elems = append(elems, braceElem{text: text[:n]})
			text = text[n:]
		}
	}
	if !braces {
		return []token{t}, nil
	}
	words, err := braceWords(elems)
	if err != nil {
		return nil, err
	}
	out := make([]token, len(words))
	for i, w := range words {
		out[i] = braceToken(w)
	}
	return out, nil
}

// braceToken is the token of elems.
func braceToken(elems []braceElem) token {
	var t token
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			t.segments = append(t.segments, segment{text: text.String()})
			text.Reset()
		}
	}
	for _, e := range elems {
		if e.seg != nil {
			flush()
			t.segments = append(t.segments, *e.seg)
			continue
		}
		text.WriteString(e.text)
		if len(e.text) > 1 && e.text[0] == '$' {
			// What a brace puts after a "$NAME" is not in its name.
			flush()
		}
	}
	flush()
	for _, s := range t.segments {
		t.text += s.text
	}
	return t
}

// braceWords is the words of elems.
func braceWords(elems []braceElem) ([][]braceElem, error) {
	for i, e := range elems {
		if e.text != "{" || i == 0 && len(elems) > 1 && elems[1].text == "}" {
			// ("{}" at the start is itself: "{},}".)
			continue
		}
		parts, end, err := braceParts(elems, i)
		if err != nil {
			return nil, err
		}
		if parts == nil {
			continue
		}
		rests, err := braceWords(elems[end:])
		if err != nil {
			return nil, err
		}
		if len(parts)*len(rests) > maxBraces {
			return nil, errBraces
		}
		out := make([][]braceElem, 0, len(parts)*len(rests))
		for _, p := range parts {
			for _, r := range rests {
				w := make([]braceElem, 0, i+len(p)+len(r))
				out = append(out, append(append(append(w, elems[:i]...), p...), r...))
			}
		}
		return out, nil
	}
	return [][]braceElem{elems}, nil
}

// braceParts is the words of the brace at i of elems, and the index after
// it; nil when it is a character.
func braceParts(elems []braceElem, i int) (parts [][]braceElem, end int, err error) {
	depth := 0
	start := i + 1
	var items [][]braceElem
	for j := i; j < len(elems); j++ {
		switch elems[j].text {
		case "{":
			depth++
		case ",":
			if depth == 1 {
				items = append(items, elems[start:j])
				start = j + 1
			}
		case "}":
			if depth--; depth > 0 {
				continue
			}
			if items == nil {
				if parts, err = braceSequence(elems[start:j]); parts != nil || err != nil {
					return parts, j + 1, err
				}
				if dotsAtTop(elems[start:j]) {
					// A wrong sequence: characters.
					return nil, 0, nil
				}
				// A character: "{a},b}" is "a}" and "b".
				depth = 1
				continue
			}
			for _, item := range append(items, elems[start:j]) {
				ws, err := braceWords(item)
				if err != nil {
					return nil, 0, err
				}
				if parts = append(parts, ws...); len(parts) > maxBraces {
					return nil, 0, errBraces
				}
			}
			return parts, j + 1, nil
		}
	}
	return nil, 0, nil
}

// dotsAtTop is whether ".." is in elems, out of their braces.
func dotsAtTop(elems []braceElem) bool {
	depth := 0
	for i, e := range elems {
		switch e.text {
		case "{":
			depth++
		case "}":
			depth--
		case ".":
			if depth == 0 && i+1 < len(elems) && elems[i+1].text == "." {
				return true
			}
		}
	}
	return false
}

// braceText is the text of elems, a segment as a NUL.
func braceText(elems []braceElem) string {
	var b strings.Builder
	for _, e := range elems {
		if e.seg != nil {
			b.WriteByte(0)
		}
		b.WriteString(e.text)
	}
	return b.String()
}

// braceSequence is the words of "{1..3}" and "{a..e}", elems in the braces;
// nil when they are none.
func braceSequence(elems []braceElem) ([][]braceElem, error) {
	s := braceText(elems)
	letters := false
	m := braceNumbers.FindStringSubmatch(s)
	if m == nil {
		if m = braceLetters.FindStringSubmatch(s); m == nil {
			return nil, nil
		}
		letters = true
	}
	var from, to, step int64
	var errs [3]error
	if letters {
		from, to = int64(m[1][0]), int64(m[2][0])
	} else {
		from, errs[0] = strconv.ParseInt(m[1], 10, 32)
		to, errs[1] = strconv.ParseInt(m[2], 10, 32)
	}
	if m[3] != "" {
		step, errs[2] = strconv.ParseInt(m[3], 10, 32)
	}
	if errors.Join(errs[:]...) != nil {
		return nil, errBraces
	}
	step = max(step, -step, 1)
	n := max(to-from, from-to)/step + 1
	if n > maxBraces {
		return nil, errBraces
	}
	if to < from {
		step = -step
	}
	// "{01..10}": of the same length.
	width := 0
	if !letters && (zeroPadded(m[1]) || zeroPadded(m[2])) {
		width = max(len(m[1]), len(m[2]))
	}
	out := make([][]braceElem, n)
	for k := range out {
		v := from + int64(k)*step
		text := string(rune(v))
		if !letters {
			text = padNumber(v, width)
		}
		out[k] = []braceElem{{text: text}}
		if 'Z' < v && v < 'a' && letters {
			// No glob nor an escape.
			out[k] = []braceElem{{seg: &segment{text: text, quote: quoteSingle}}}
		}
	}
	return out, nil
}

// zeroPadded: the number s starts with a 0 that is not all of it.
func zeroPadded(s string) bool {
	s = strings.TrimLeft(s, "-+")
	return len(s) > 1 && s[0] == '0'
}

// padNumber is v with zeros after its sign, of width bytes.
func padNumber(v int64, width int) string {
	s := strconv.FormatInt(max(v, -v), 10)
	sign := ""
	if v < 0 {
		sign = "-"
	}
	return sign + strings.Repeat("0", max(width-len(sign)-len(s), 0)) + s
}
