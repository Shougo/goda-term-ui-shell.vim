package shell

import (
	"regexp"
	"slices"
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

// renderer makes the lines of the output given in chunks: the same lines
// however the output is cut in chunks. Each byte is rendered once (but a few
// at the end of a chunk): a line of megabytes, or a progress bar that
// overwrites its line for hours, comes in thousands of chunks.
type renderer struct {
	st style
	// lines are the last lines, from the line base: those before it were
	// taken, and cannot change (see keepLines).
	lines []outLine
	base  int
	// cur is the line not ended yet (open: there is one), and rest what
	// cannot be rendered before what comes after it is known (split).
	cur  lineRender
	open bool
	rest string
	// partial: the line not ended is shown, as the last line, in place of
	// under (the line that it overwrites and those after it, if any).
	partial bool
	under   []outLine
	// dirty is the first line changed since the last take, and size the
	// bytes written since then.
	dirty, size int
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

// keepLines is how many of the lines taken are kept, at least: a line can
// overwrite one above it (CSI A, in a terminal of termRows lines), and no
// more are kept of an output without end.
const keepLines = 1000

func (r *renderer) touch(i int) {
	if i < r.dirty {
		r.dirty = i
	}
}

// end is the number of the lines: the index of the next one.
func (r *renderer) end() int { return r.base + len(r.lines) }

// write adds the chunk data.
func (r *renderer) write(data string) {
	if data == "" {
		return
	}
	r.size += len(data)
	r.hide()
	for {
		line, rest, ended := strings.Cut(data, "\n")
		if !r.open && (ended || line != "") {
			r.cur.start(r)
			r.open = true
		}
		if !ended {
			r.render(line, false)
			return
		}
		r.render(line, true)
		r.add(r.cur.line(), r.cur.up)
		r.open = false
		data = rest
	}
}

// show shows the line not ended, as it is now, until the next write.
func (r *renderer) show() {
	if r.partial || !r.open {
		return
	}
	l := r.cur
	if r.rest != "" && r.rest[0] != '\x1b' {
		// (In copies: what is added to them is not in the line.)
		l.text = slices.Clone(l.text)
		l.spans = slices.Clone(l.spans)
		l.images = slices.Clone(l.images)
		l.addText(r.rest)
	}
	r.under = r.add(l.line(), l.up)
	r.partial = true
}

// hide takes the line not ended back (show).
func (r *renderer) hide() {
	if !r.partial {
		return
	}
	r.lines = append(r.lines[:len(r.lines)-1], r.under...)
	r.touch(r.end() - len(r.under))
	r.partial, r.under = false, nil
}

// add adds the line l, up lines up (CSI A). It returns the lines that it is
// in place of: the one it overwrites, and those after it.
func (r *renderer) add(l outLine, up int) (under []outLine) {
	n := len(r.lines)
	i := n
	switch {
	case up > 0 && n > 0:
		i = max(n-up, 0)
	case n > 0 && len(l.images) == 0 && isProgressOverwriteLine(r.lines[n-1].text, l.text):
		i = n - 1
	}
	if i < n {
		under = slices.Clone(r.lines[i:])
	}
	r.lines = append(r.lines[:i], l)
	r.touch(r.base + i)
	for _, img := range l.images {
		r.anchors[img.n] = r.base + i
	}
	return under
}

// The output written in the buffer at once, at most (but what one chunk
// has more): a few milliseconds of the editor.
const (
	maxLines = 2000
	maxBytes = 128 * 1024
)

// full: there is enough output for a take. (A long line not ended is taken
// again each time: the longer it is, the less often.)
func (r *renderer) full() bool {
	return r.end()-r.dirty >= maxLines || r.size >= max(maxBytes, len(r.cur.text))
}

// complete is the number of the lines ended (the last one may not be).
func (r *renderer) complete() int {
	if r.partial {
		return r.end() - 1
	}
	return r.end()
}

// take is the lines changed since the last take, that not ended too: from
// the index first.
func (r *renderer) take() (first int, lines []outLine) {
	r.show()
	first = r.dirty
	if first < r.end() {
		lines = r.lines[first-r.base:]
	}
	r.dirty, r.size = r.end(), 0
	if drop := len(r.lines) - keepLines; drop > keepLines {
		// (A copy: the others are let go.)
		r.lines = slices.Clone(r.lines[drop:])
		r.base += drop
	}
	return first, lines
}

// render renders data, the next part of the line (the last one: ended).
func (r *renderer) render(data string, ended bool) {
	if r.rest != "" {
		if !ended && controlString(r.rest) && strings.IndexByte(data, '\a') < 0 &&
			strings.IndexByte(data, '\x1b') < 0 && r.rest[len(r.rest)-1] != '\x1b' {
			// In it, not at its end. (A long one, of an image in sixels, is
			// dropped anyway: only its start is kept.)
			if len(r.rest) < maxControl {
				r.rest += data
			}
			return
		}
		data, r.rest = r.rest+data, ""
	}
	l := &r.cur
	start := 0
	for i := 0; i < len(data); {
		c := data[i]
		if c >= 0x20 && c != 0x7f || c == '\t' {
			i++
			continue
		}
		l.addText(data[start:i])
		l.run = -1
		switch c {
		case '\x1b':
			n, complete := r.escape(data, i, l)
			if !complete && !ended {
				r.rest = data[i:]
				return
			}
			i = n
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
	text := data[start:]
	if !ended {
		n := r.split(text)
		text, r.rest = text[:n], text[n:]
	}
	l.addText(text)
}

// maxControl is more than the length of the control strings that are looked
// at (the markers of kitty).
const maxControl = 4096

// controlString: s starts an OSC, a DCS, ... (escape).
func controlString(s string) bool {
	return len(s) > 1 && s[0] == '\x1b' && strings.IndexByte("]P_^", s[1]) >= 0
}

// split is how much of text, at the end of a chunk, can be rendered: not a
// character cut in two, nor, where the images of the placeholders are
// shown, the last one, whose diacritics may come.
func (r *renderer) split(text string) int {
	n := len(text)
	for k := 1; k < utf8.UTFMax && k <= n; k++ {
		if c := text[n-k]; utf8.RuneStart(c) {
			if !utf8.FullRuneInString(text[n-k:]) {
				n -= k
			}
			break
		}
	}
	if r.virtual == nil {
		return n
	}
	for n > 0 {
		c, size := utf8.DecodeLastRuneInString(text[:n])
		n -= size
		if _, ok := kitty.Diacritic(c); !ok {
			break
		}
	}
	return n
}

// lineRender is the rendering of a line: its text and spans so far.
type lineRender struct {
	r *renderer
	// index: the line it is when it is added (with no CSI A).
	index  int
	text   []byte
	spans  []span
	images []imageAt
	// run is the number of the last spans, of the text that what comes
	// next goes on with (in the next chunk), -1: none.
	run int
	// up: the lines up it overwrites (CSI A).
	up int
	// home: the cursor is back at the start of the line (\r, CSI G), and
	// the next text overwrites it.
	home bool
	// tile: that of the last placeholder cell, for the next.
	tile tile
}

// start starts a new line of r (in the memory of the text of the last one).
func (l *lineRender) start(r *renderer) {
	*l = lineRender{r: r, index: r.end(), text: l.text[:0], run: -1}
}

func (l *lineRender) line() outLine { return outLine{string(l.text), l.spans, l.images} }

// tile is the part of an image of a placeholder cell: its image (low 24
// bits, high 8 bits), row and column (ok: it is one).
type tile struct {
	low, high, row, col int
	ok                  bool
}

func (l *lineRender) reset() {
	l.text = l.text[:0]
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
			b.WriteString(s[i : i+size])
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
	col := len(l.text) + 1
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
	col := len(l.text) + 1
	if strings.ContainsRune(s, kitty.PlaceholderRune) {
		s = l.placeholders(s, col)
	} else {
		l.tile.ok = false
	}
	l.text = append(l.text, s...)
	if l.run >= 0 {
		// The same text, in another chunk.
		for k := len(l.spans) - l.run; k < len(l.spans); k++ {
			l.spans[k].length += len(s)
		}
		return
	}
	n := len(l.spans)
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
	l.run = len(l.spans) - n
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
		l.text = append(l.text, strings.Repeat(" ", n)...)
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
	if _, size := utf8.DecodeLastRune(l.text); size > 0 {
		n := len(l.text) - size
		l.text = l.text[:n]
		l.spans = clip(l.spans, n)
		// An image after the character is where the cursor is now.
		for k := range l.images {
			l.images[k].col = min(l.images[k].col, n+1)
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
// index after it; l gets the CSI other than SGR, and the images. Not
// complete: raw ends before it does.
func (r *renderer) escape(raw string, i int, l *lineRender) (next int, complete bool) {
	if i+1 >= len(raw) {
		return len(raw), false
	}
	switch raw[i+1] {
	case '[':
		j := i + 2
		for j < len(raw) && (raw[j] < 0x40 || raw[j] > 0x7e) {
			j++
		}
		if j >= len(raw) {
			return len(raw), false
		}
		body := raw[i+2 : j]
		private := strings.ContainsAny(body, "?<=>")
		params := parseParams(strings.TrimLeft(body, "?<=>"))
		if raw[j] == 'm' && !private {
			r.sgr(params)
		} else if !private {
			l.csi(raw[j], params)
		}
		return j + 1, true
	case ']', 'P', '_', '^':
		// OSC, DCS, ...: up to BEL or ST.
		for j := i + 2; j < len(raw); j++ {
			if raw[j] == '\a' {
				return j + 1, true
			}
			if raw[j] == '\x1b' && j+1 < len(raw) && raw[j+1] == '\\' {
				if n, ok := kitty.ParseMarker(raw[i+2 : j]); ok && raw[i+1] == '_' {
					l.image(n)
				}
				return j + 2, true
			}
		}
		return len(raw), false
	case '(', ')', '*', '+':
		return min(i+3, len(raw)), i+3 <= len(raw)
	}
	return i + 2, true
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
