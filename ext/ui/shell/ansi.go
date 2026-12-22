package shell

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Shougo/goda-term.vim/kitty"
)

// The output of a command, as lines with the highlights of their ANSI
// colors (SGR) and attributes. It is not a terminal: a line can be
// overwritten (\r, CSI G, CSI 2K, CSI A: a progress bar), and the rest of
// the escape sequences are dropped (full-screen programs are for the UI
// terminal).  After \r or CSI G the line is overwritten only by text: with
// none (git diff ends a line of CRLF with "\r" and an SGR) it stays, as in
// a terminal. The images are those that goda-term.vim's kitty took out of
// the output, at their markers.

// attr is what a span highlights: "fg", "bg" (with a color 0-15), "bold",
// "italic", "underline".
type span struct {
	col, length int // in bytes, col from 1
	attr        string
	color       int
}

type outLine struct {
	text   string
	spans  []span
	images []imageAt
}

// imageAt is the image n of the kitty.Filter, at the column col (in bytes,
// from 1) of its line.
type imageAt struct {
	n, col int
}

type style struct {
	fg, bg                  int // -1: none
	bold, italic, underline bool
	// image: the foreground color as the id of an image of the Unicode
	// placeholders (24 bits of true colors, or one of 256), -1: none.
	image int
}

var plain = style{fg: -1, bg: -1, image: -1}

// renderer makes the lines of the output given in chunks.
type renderer struct {
	st    style
	lines []outLine
	// pending is the line not ended yet, shown meanwhile as the last line
	// (partial), with the style before it (pendingSt).
	pending   string
	partial   bool
	pendingSt style
	// dirty is the first line changed since the last take.
	dirty int
	// anchors are the lines of the images (by their n).
	anchors map[int]int
	// virtual is the image (n) of the placeholders of the image id that
	// the command writes (kitty.Filter.Virtual; nil: they are text), once
	// for each line, column and id (virtuals): a line not ended is
	// rendered again.
	virtual  func(id uint32) (n int, ok bool)
	virtuals map[[3]int]int
	// at is where the image n was placed (kitty.Placed.At), forget drops
	// it (nil: none): an image at the same place and column of a line as
	// one before replaces it (the frames of a video).
	at     func(n int) string
	forget func(n int)
}

func newRenderer() *renderer {
	return &renderer{st: plain, anchors: map[int]int{}, virtuals: map[[3]int]int{}}
}

func (r *renderer) touch(i int) {
	if i < r.dirty {
		r.dirty = i
	}
}

// write adds the chunk data.
func (r *renderer) write(data string) {
	if r.partial {
		r.lines = r.lines[:len(r.lines)-1]
		r.touch(len(r.lines))
		r.st = r.pendingSt
		r.partial = false
	}
	data = r.pending + data
	parts := strings.Split(data, "\n")
	r.pending = parts[len(parts)-1]
	for _, raw := range parts[:len(parts)-1] {
		r.add(raw)
	}
	if r.pending != "" {
		r.pendingSt = r.st
		r.add(r.pending)
		r.partial = true
	}
}

// add renders one line.
func (r *renderer) add(raw string) {
	l, up := r.render(strings.TrimRight(raw, "\r"))
	n := len(r.lines)
	i := n
	switch {
	case up > 0 && n > 0:
		i = max(n-up, 0)
		r.lines = r.lines[:i+1]
		r.lines[i] = l
	case n > 0 && len(l.images) == 0 && isProgressOverwriteLine(r.lines[n-1].text, l.text):
		i = n - 1
		r.lines[i] = l
	default:
		r.lines = append(r.lines, l)
	}
	r.touch(i)
	for _, img := range l.images {
		r.anchors[img.n] = i
	}
}

// complete is the number of the lines ended (the last one may not be).
func (r *renderer) complete() int {
	if r.partial {
		return len(r.lines) - 1
	}
	return len(r.lines)
}

// take is the lines changed since the last take: from the index first.
func (r *renderer) take() (first int, lines []outLine) {
	first = r.dirty
	if first < len(r.lines) {
		lines = r.lines[first:]
	}
	r.dirty = len(r.lines)
	return first, lines
}

// render is the line of raw, and how many lines up it overwrites (CSI A).
func (r *renderer) render(raw string) (outLine, int) {
	l := lineRender{r: r, index: len(r.lines)}
	start := 0
	for i := 0; i < len(raw); {
		c := raw[i]
		if c >= 0x20 && c != 0x7f || c == '\t' {
			i++
			continue
		}
		l.addText(raw[start:i])
		switch c {
		case '\x1b':
			i = r.escape(raw, i, &l)
		case '\r':
			l.home = true
			i++
		case '\b':
			l.backspace()
			i++
		default:
			i++
		}
		start = i
	}
	l.addText(raw[start:])
	return outLine{l.text.String(), l.spans, l.images}, l.up
}

// lineRender is the rendering of a line: its text and spans so far.
type lineRender struct {
	r *renderer
	// index: the line it is when it is added (with no CSI A).
	index  int
	text   strings.Builder
	spans  []span
	images []imageAt
	// up: the lines up it overwrites (CSI A).
	up int
	// home: the cursor is back at the start of the line (\r, CSI G), and
	// the next text overwrites it.
	home bool
	// tile: that of the last placeholder cell, for the next.
	tile tile
}

// tile is the part of an image of a placeholder cell: its image (low 24
// bits, high 8 bits), row and column (ok: it is one).
type tile struct {
	low, high, row, col int
	ok                  bool
}

func (l *lineRender) reset() {
	l.text.Reset()
	l.spans = nil
	l.images = nil
	l.home = false
}

// placeholders is s, written at the column col, with a space for each
// Unicode placeholder cell (U+10EEEE and its diacritics) of an image that
// the command placed (renderer.virtual): the image is at the first cell
// (row 0, column 0) of its placeholders.
func (l *lineRender) placeholders(s string, col int) string {
	id := l.r.st.image
	if l.r.virtual == nil || id < 0 {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		c, size := utf8.DecodeRuneInString(s[i:])
		if c != kitty.PlaceholderRune {
			b.WriteRune(c)
			i += size
			l.tile.ok = false
			continue
		}
		i += size
		var marks []int
		for len(marks) < 3 && i < len(s) {
			d, dsize := utf8.DecodeRuneInString(s[i:])
			n, ok := kitty.Diacritic(d)
			if !ok {
				break
			}
			marks = append(marks, n)
			i += dsize
		}
		l.tile = nextTile(l.tile, id&0xffffff, marks)
		if t := l.tile; t.ok && t.row == 0 && t.col == 0 {
			l.virtualImage(uint32(t.high<<24|t.low), col+b.Len())
		}
		b.WriteByte(' ')
	}
	return b.String()
}

// nextTile is the tile of a placeholder cell of the image low (the
// foreground color) with the diacritics marks, after the cell prev: those
// left out go on from prev, as in kitty.
func nextTile(prev tile, low int, marks []int) (t tile) {
	t.low, t.ok = low, true
	same := prev.ok && prev.low == low
	switch len(marks) {
	case 0:
		if !same {
			t.ok = false
			return t
		}
		t.row, t.col, t.high = prev.row, prev.col+1, prev.high
	case 1:
		t.row = marks[0]
		if same && prev.row == marks[0] {
			t.col, t.high = prev.col+1, prev.high
		}
	case 2:
		t.row, t.col = marks[0], marks[1]
		if same && prev.row == t.row && prev.col+1 == t.col {
			t.high = prev.high
		}
	default:
		t.row, t.col, t.high = marks[0], marks[1], marks[2]
	}
	return t
}

// virtualImage adds the image of the placeholders of the image id at the
// column col.
func (l *lineRender) virtualImage(id uint32, col int) {
	key := [3]int{l.index, col, int(id)}
	n, ok := l.r.virtuals[key]
	if !ok {
		if n, ok = l.r.virtual(id); !ok {
			return
		}
		l.r.virtuals[key] = n
	}
	l.images = append(l.images, imageAt{n, col})
}

// image adds the image n where the cursor is: in place of the one at the
// same place (renderer.at) there.
func (l *lineRender) image(n int) {
	if l.home {
		l.reset()
	}
	col := l.text.Len() + 1
	if at := l.r.placedAt(n); at != "" {
		for k, img := range l.images {
			if img.col == col && l.r.placedAt(img.n) == at {
				l.r.forget(img.n)
				l.images[k].n = n
				return
			}
		}
	}
	l.images = append(l.images, imageAt{n, col})
}

func (r *renderer) placedAt(n int) string {
	if r.at == nil {
		return ""
	}
	return r.at(n)
}

// addText adds s, with the attributes of now.
func (l *lineRender) addText(s string) {
	if s == "" {
		return
	}
	if l.home {
		l.reset()
	}
	col := l.text.Len() + 1
	if strings.ContainsRune(s, kitty.PlaceholderRune) {
		s = l.placeholders(s, col)
	} else {
		l.tile.ok = false
	}
	l.text.WriteString(s)
	add := func(attr string, color int) {
		l.spans = append(l.spans, span{col, len(s), attr, color})
	}
	st := l.r.st
	if st.bg >= 0 {
		add("bg", st.bg)
	}
	if st.fg >= 0 {
		add("fg", st.fg)
	}
	if st.bold {
		add("bold", 0)
	}
	if st.italic {
		add("italic", 0)
	}
	if st.underline {
		add("underline", 0)
	}
}

// csi does the CSI of the final byte with params that moves the cursor or
// erases (not SGR).
func (l *lineRender) csi(final byte, params []int) {
	switch final {
	case 'G':
		if len(params) == 0 || params[0] <= 1 {
			l.home = true
		}
	case 'K':
		// 2: the whole line; 0: from the cursor, all of it at the start.
		if len(params) > 0 && params[0] == 2 || l.home && (len(params) == 0 || params[0] == 0) {
			l.reset()
		}
	case 'A':
		l.up = 1
		if len(params) > 0 && params[0] > 1 {
			l.up = params[0]
		}
		l.reset()
	case 'J':
		l.reset()
	case 'C':
		// Forward: spaces (kitten icat centers an image with "\r" and
		// CSI C). After "\r", over the line as text after it.
		n := 1
		if len(params) > 0 && params[0] > 1 {
			// At most maxForward, as a terminal stops at its last
			// column (a param too large for an int is the largest).
			n = min(params[0], maxForward)
		}
		if l.home {
			l.reset()
		}
		l.text.WriteString(strings.Repeat(" ", n))
	}
}

// maxForward is the most columns that CSI C moves forward: more than a
// terminal has.
const maxForward = 1000

// backspace takes the last character back (nothing before the start of
// the line).
func (l *lineRender) backspace() {
	if l.home {
		return
	}
	s := l.text.String()
	if _, size := utf8.DecodeLastRuneInString(s); size > 0 {
		s = s[:len(s)-size]
		l.text.Reset()
		l.text.WriteString(s)
		l.spans = clip(l.spans, len(s))
		// An image after the character is where the cursor is now.
		for k := range l.images {
			l.images[k].col = min(l.images[k].col, len(s)+1)
		}
	}
}

// clip is spans within the first n bytes.
func clip(spans []span, n int) []span {
	out := spans[:0]
	for _, s := range spans {
		if s.col > n {
			continue
		}
		s.length = min(s.length, n-s.col+1)
		out = append(out, s)
	}
	return out
}

// escape handles the escape sequence at raw[i] (ESC), and returns the
// index after it; l gets the CSI other than SGR, and the images.
func (r *renderer) escape(raw string, i int, l *lineRender) int {
	if i+1 >= len(raw) {
		return len(raw)
	}
	switch raw[i+1] {
	case '[':
		j := i + 2
		for j < len(raw) && (raw[j] < 0x40 || raw[j] > 0x7e) {
			j++
		}
		if j >= len(raw) {
			return len(raw)
		}
		body := raw[i+2 : j]
		private := strings.ContainsAny(body, "?<=>")
		params := parseParams(strings.TrimLeft(body, "?<=>"))
		if raw[j] == 'm' && !private {
			r.sgr(params)
		} else if !private {
			l.csi(raw[j], params)
		}
		return j + 1
	case ']', 'P', '_', '^':
		// OSC, DCS, ...: up to BEL or ST.
		for j := i + 2; j < len(raw); j++ {
			if raw[j] == '\a' {
				return j + 1
			}
			if raw[j] == '\x1b' && j+1 < len(raw) && raw[j+1] == '\\' {
				if n, ok := kitty.ParseMarker(raw[i+2 : j]); ok && raw[i+1] == '_' {
					l.image(n)
				}
				return j + 2
			}
		}
		return len(raw)
	case '(', ')', '*', '+':
		return min(i+3, len(raw))
	}
	return i + 2
}

// parseParams is the params of a CSI. The sub-params of an extended color
// ("38:2:r:g:b", "38:2:space:r:g:b", "38:5:n", as kitten icat writes)
// are given as params, as in "38;2;r;g;b"; the others are dropped.
func parseParams(s string) []int {
	if s == "" {
		return nil
	}
	var out []int
	for p := range strings.SplitSeq(s, ";") {
		subs := strings.Split(p, ":")
		n, _ := strconv.Atoi(subs[0])
		out = append(out, n)
		if len(subs) < 2 || n != 38 && n != 48 && n != 58 {
			continue
		}
		switch subs[1] {
		case "2":
			if len(subs) >= 6 {
				// With the color space.
				subs = append(subs[:2], subs[3:]...)
			}
			if len(subs) < 5 {
				continue
			}
		case "5":
			if len(subs) < 3 {
				continue
			}
		default:
			continue
		}
		for _, sub := range subs[1:] {
			v, _ := strconv.Atoi(sub)
			out = append(out, v)
		}
	}
	return out
}

func (r *renderer) sgr(params []int) {
	if len(params) == 0 {
		params = []int{0}
	}
	for i := 0; i < len(params); i++ {
		p := params[i]
		if p == 38 || p == 48 || p == 58 {
			// 256 colors (5;n) and true colors (2;r;g;b): only the 16 of
			// the highlights (58: the color of underlines, none).
			color, n := extendedColor(params[i+1:])
			switch p {
			case 38:
				r.st.fg = color
				r.st.image = imageColor(params[i+1 : i+1+n])
			case 48:
				r.st.bg = color
			}
			i += n
			continue
		}
		r.st = r.st.with(p)
	}
}

// imageColor is the image id of the params of an extended foreground
// color (after 38): 5;n or 2;r;g;b (-1: none).
func imageColor(params []int) int {
	switch {
	case len(params) == 2:
		return params[1]
	case len(params) == 4:
		return params[1]<<16 | params[2]<<8 | params[3]
	}
	return -1
}

// extendedColor is the color of the params after 38 or 48 (-1: not one of
// the 16), and how many of them it is.
func extendedColor(params []int) (color, n int) {
	switch {
	case len(params) > 1 && params[0] == 5:
		if params[1] < 16 {
			return params[1], 2
		}
		return -1, 2
	case len(params) > 3 && params[0] == 2:
		return -1, 4
	}
	return -1, 0
}

// with is st with the SGR attribute p (but 38 and 48).
func (st style) with(p int) style {
	switch {
	case p == 0:
		return plain
	case p == 1, p == 22:
		st.bold = p == 1
	case p == 3, p == 23:
		st.italic = p == 3
	case p == 4, p == 24:
		st.underline = p == 4
	case 30 <= p && p <= 37, 90 <= p && p <= 97, p == 39:
		st.fg = sgrColor(p, 30)
		st.image = -1
	case 40 <= p && p <= 47, 100 <= p && p <= 107, p == 49:
		st.bg = sgrColor(p, 40)
	}
	return st
}

// sgrColor is the color of p, of the SGR attributes from base (30 for the
// foreground, 40 for the background): base..base+7, base+60..base+67 (the
// bright ones, 8..15), and base+9 (the default, -1).
func sgrColor(p, base int) int {
	switch {
	case p == base+9:
		return -1
	case p >= base+60:
		return p - base - 60 + 8
	}
	return p - base
}

var (
	progressWords = regexp.MustCompile(`(?i)\b(progress|downloading|uploading|processing|writing|receiving|resolving|enumerating|counting|compressing|fetching|step|chunk|copying|syncing|building|installing|testing|verifying|extracting|transferring|loading|saving|updating)\b`)
	percent       = regexp.MustCompile(`\d+%`)
	fraction      = regexp.MustCompile(`\d+/\d+`)
	ofCount       = regexp.MustCompile(`(?i)\d+ of \d+`)
	digitOrPct    = regexp.MustCompile(`[\d%]`)
	normPercent   = regexp.MustCompile(`\b\d+%`)
	normFraction  = regexp.MustCompile(`\b\d+/\d+\b`)
	normOf        = regexp.MustCompile(`(?i)\b\d+ of \d+\b`)
	normNumber    = regexp.MustCompile(`\b\d+\b`)
	spaces        = regexp.MustCompile(`\s+`)
)

// isProgressOverwriteLine: next is prev, a progress line, with other
// counts (ddt-ui-shell overwrites those). It is asked for every line of an
// output, so how much the lines start the same, which is cheap and false for
// most of them, is looked at before the patterns.
func isProgressOverwriteLine(prev, next string) bool {
	n := min(len(prev), len(next))
	prefix := 0
	for prefix < n && prev[prefix] == next[prefix] {
		prefix++
	}
	if prefix < max(12, n*7/10) || !isProgressLike(prev) || !isProgressLike(next) {
		return false
	}
	norm := normalizeProgress(prev)
	return norm != "" && norm == normalizeProgress(next)
}

func isProgressLike(s string) bool {
	return digitOrPct.MatchString(s) && (progressWords.MatchString(s) ||
		percent.MatchString(s) || fraction.MatchString(s) || ofCount.MatchString(s))
}

func normalizeProgress(s string) string {
	s = normPercent.ReplaceAllString(s, "%")
	s = normFraction.ReplaceAllString(s, "#/#")
	s = normOf.ReplaceAllString(s, "# of #")
	s = normNumber.ReplaceAllString(s, "#")
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}
