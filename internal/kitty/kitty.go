// Package kitty reads the images that a command shows with the kitty
// graphics protocol (APC "G"), as kitten icat writes them, out of its
// output: the output goes on without them, with a marker where an image
// is placed. It also answers what such a command asks the terminal: the
// graphics queries and the size of a cell and of the window in pixels
// (CSI 14t, 16t, 18t).
//
// The reading of the commands is that of ng's internal/kitty
// (github.com/Shougo/ng), for a stream of output instead of a screen.
//
// Supported: transmission of PNG (f=100) and raw RGB/RGBA (f=24, f=32)
// data, zlib compressed or not (o=z), directly (t=d), in a file (t=f), a
// temporary file (t=t) or a shared memory object (t=s, where it is a file
// in /dev/shm), in chunks (m=1, of t=d only: mpv --vo=kitty sends m=1 with
// t=s and no chunk after it); a=t, a=T, a=p, a=q, with the size in
// cells (c, r) and the part of the image (x, y, w, h); virtual placements
// (U=1) for the Unicode placeholders that the command writes (Virtual);
// the sequences in the passthrough of tmux (kitten icat in tmux); the
// deletion of all the images (a=d, d=a or A), and leaving the alternate
// screen, forget those not shown yet (Forget). Not supported: the other deletions (what was shown stays in
// the output), animations, and the offsets in a cell (X, Y).
package kitty

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// Placed is an image shown by the command.
type Placed struct {
	Image image.Image
	// Width and Height are the size it is shown at, in pixels: that of
	// the image, or that of the cells it is given (c, r).
	Width, Height int
	// Cols and Rows are the cells it covers.
	Cols, Rows int
	// Lines: it is at placeholders that the command wrote (Virtual), in
	// Rows lines of the output.
	Lines bool
	// At is where the command put the cursor (the parameters of CSI H)
	// just before it placed the image, when the image has no id (i, I);
	// "" otherwise. An image at the same place as the last one replaces
	// it: a video (mpv --vo=kitty) places each frame so.
	At string
}

// markerPrefix starts the marker of an image in the output: an APC that
// is not one of the graphics protocol (the output has none left).
const markerPrefix = "\x1b_goda-term-image="

// Marker is the marker of the image n (Filter.Placed) in the output.
func Marker(n int) string { return markerPrefix + strconv.Itoa(n) + "\x1b\\" }

// ParseMarker is the image of the APC body s (after ESC _): ok if it is a
// marker, in the form of Marker only. The Filter leaves out those that the
// command writes.
func ParseMarker(body string) (n int, ok bool) {
	s, ok := strings.CutPrefix(body, markerPrefix[2:])
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && strconv.Itoa(n) == s
}

// Filter takes the graphics commands out of the output of a command. It
// is not safe for concurrent use.
type Filter struct {
	// CellWidth and CellHeight are the size of a cell in pixels; Rows and
	// Cols that of the terminal in cells (for CSI 14t, 18t).
	CellWidth, CellHeight int
	Rows, Cols            int
	// BlankLines: an image that moves the cursor (C=0) moves it down to
	// its last row with new lines, where the image is shown over them (in
	// Vim). Without, it stays on the line of the marker (in Neovim, the
	// image is shown under it, in virtual lines).
	BlankLines bool

	images  map[uint32]image.Image
	virtual map[uint32]Placed
	placed  []Placed
	nextID  uint32
	pending []byte
	// altStart is the first image placed in the alternate screen, -1
	// out of it.
	altStart int
	// cup is the parameters of the CSI H that the last sequence was, ""
	// when it was not one (or text came after it).
	cup string

	// the image being transmitted in chunks
	loading     bool
	loadControl map[string]string
	loadData    []byte
	loadCup     string

	responses []string
}

// New is a Filter for a terminal of rows x cols cells of cellWidth x
// cellHeight pixels.
func New(cellWidth, cellHeight, rows, cols int) *Filter {
	return &Filter{CellWidth: cellWidth, CellHeight: cellHeight, Rows: rows, Cols: cols,
		images: map[uint32]image.Image{}, virtual: map[uint32]Placed{}, altStart: -1}
}

// Write is data without the graphics commands and the queries it answers
// (TakeResponses), with markers in place of the images placed. A
// sequence split between chunks is kept until the next Write.
func (f *Filter) Write(data []byte) []byte {
	buf := data
	if len(f.pending) > 0 {
		buf = append(f.pending, data...)
		f.pending = nil
	}
	out, rest := f.process(buf)
	if len(rest) > 0 {
		f.pending = slices.Clone(rest)
	}
	return out
}

// process is buf without the graphics commands, and the sequence it ends
// with before it is complete (rest).
func (f *Filter) process(buf []byte) (out, rest []byte) {
	out = make([]byte, 0, len(buf))
	start := 0
	for i := 0; i < len(buf); {
		if buf[i] != 0x1b {
			f.cup = ""
			i++
			continue
		}
		n, repl, complete := f.escape(buf[i:])
		if !complete {
			return append(out, buf[start:i]...), buf[i:]
		}
		if repl != nil {
			out = append(out, buf[start:i]...)
			out = append(out, repl...)
			start = i + n
		}
		i += n
	}
	return append(out, buf[start:]...), nil
}

// escape reads the sequence at the start of b (b[0] == ESC): its length,
// and what it is replaced with (nil: itself). complete == false: b ends
// before it may.
func (f *Filter) escape(b []byte) (n int, repl []byte, complete bool) {
	if len(b) < 3 {
		return 0, nil, false
	}
	switch {
	case b[1] == 'P' && bytes.HasPrefix(tmuxPrefix, b[:min(len(b), len(tmuxPrefix))]):
		if len(b) < len(tmuxPrefix) {
			return 0, nil, false
		}
		inner, n, complete := tmuxPassthrough(b)
		if !complete {
			return 0, nil, false
		}
		repl, _ := f.process(inner)
		return n, repl, true
	case b[1] == '_' && bytes.HasPrefix([]byte(markerPrefix), b[:min(len(b), len(markerPrefix))]):
		// A marker that the command wrote: not one of an image of the
		// Filter, left out.
		if len(b) < len(markerPrefix) {
			return 0, nil, false
		}
		_, n, complete := stringEnd(b)
		if !complete {
			return 0, nil, false
		}
		f.cup = ""
		return n, []byte{}, true
	case b[1] == '_' && b[2] == 'G':
		end, n, complete := stringEnd(b)
		if !complete {
			return 0, nil, false
		}
		repl := f.graphics(b[3:end])
		f.cup = ""
		return n, []byte(repl), true
	case b[1] == '[':
		for i := 2; i < len(b); i++ {
			if b[i] >= 0x40 && b[i] <= 0x7e {
				f.cup = ""
				switch b[i] {
				case 'H', 'f':
					f.cup = string(b[2:i])
				case 'h', 'l':
					f.altScreen(string(b[2:i]), b[i] == 'h')
				}
				if b[i] == 't' && f.windowReport(string(b[2:i])) {
					return i + 1, []byte{}, true
				}
				return i + 1, nil, true
			}
			if i >= maxCSI {
				// Not one: left to the renderer.
				f.cup = ""
				return 1, nil, true
			}
		}
		return 0, nil, false
	}
	f.cup = ""
	return 1, nil, true
}

// tmuxPrefix starts what a program writes for the terminal tmux runs in
// (kitten icat does it in tmux, where TMUX is set): DCS "tmux;", with the
// ESC of the sequence written twice, and ST.
var tmuxPrefix = []byte("\x1bPtmux;")

// tmuxPassthrough is the sequence in the passthrough that b starts with,
// n its length. complete is false if b ends before it does.
func tmuxPassthrough(b []byte) (inner []byte, n int, complete bool) {
	for i := len(tmuxPrefix); i < len(b); i++ {
		if b[i] != 0x1b {
			continue
		}
		if i+1 >= len(b) {
			return nil, 0, false
		}
		switch b[i+1] {
		case 0x1b:
			i++
		case '\\':
			return bytes.ReplaceAll(b[len(tmuxPrefix):i], []byte("\x1b\x1b"), []byte("\x1b")), i + 2, true
		}
	}
	return nil, 0, false
}

// maxCSI is the length of the longest CSI it reads (they are short).
const maxCSI = 64

// Flush is what was kept of the last Write, at the end of the output.
func (f *Filter) Flush() []byte {
	p := f.pending
	f.pending = nil
	return p
}

// stringEnd finds the end of the control string that b starts with: the
// body ends at b[end], and the sequence with its terminator (ST) is n
// bytes long. An ESC of another sequence ends it too, without being part
// of it, as in a terminal: mpv 0.41 ends its a=d so, before it leaves the
// alternate screen. complete is false if b ends first.
func stringEnd(b []byte) (end, n int, complete bool) {
	for i := 2; i < len(b); i++ {
		if b[i] != 0x1b {
			continue
		}
		if i+1 >= len(b) {
			return 0, 0, false
		}
		if b[i+1] == '\\' {
			return i, i + 2, true
		}
		return i, i, true
	}
	return 0, 0, false
}

// altScreen follows the alternate screen (CSI ? 1049 h, 1047, 47) of the
// mode params set (or reset): the images placed there are forgotten when
// the command leaves it (mpv --vo=kitty, which does not delete them), as
// a terminal clears it.
func (f *Filter) altScreen(params string, set bool) {
	modes, ok := strings.CutPrefix(params, "?")
	if !ok || !slices.ContainsFunc(strings.Split(modes, ";"), func(m string) bool {
		return m == "1049" || m == "1047" || m == "47"
	}) {
		return
	}
	switch {
	case set && f.altStart < 0:
		f.altStart = len(f.placed)
	case !set && f.altStart >= 0:
		for n := f.altStart; n < len(f.placed); n++ {
			f.Forget(n)
		}
		f.altStart = -1
	}
}

// windowReport answers CSI 14t (the size of the window in pixels), 16t
// (that of a cell) and 18t (that of the window in cells): ok if params is
// one of them.
func (f *Filter) windowReport(params string) bool {
	if f.CellWidth <= 0 || f.CellHeight <= 0 {
		return false
	}
	switch params {
	case "14":
		f.respond(fmt.Sprintf("\x1b[4;%d;%dt", f.Rows*f.CellHeight, f.Cols*f.CellWidth))
	case "16":
		f.respond(fmt.Sprintf("\x1b[6;%d;%dt", f.CellHeight, f.CellWidth))
	case "18":
		f.respond(fmt.Sprintf("\x1b[8;%d;%dt", f.Rows, f.Cols))
	default:
		return false
	}
	return true
}

// graphics does the APC G command of body ("k=v,k=v;payload"), and is
// what it is replaced with in the output.
func (f *Filter) graphics(body []byte) string {
	ctrl, payload, _ := bytes.Cut(body, []byte{';'})
	c := map[string]string{}
	for kv := range strings.SplitSeq(string(ctrl), ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			c[k] = v
		}
	}

	// A continuation chunk carries only m (and perhaps q): it belongs to
	// the transmission in progress.
	if f.loading {
		f.loadData = append(f.loadData, payload...)
		if c["m"] == "1" {
			return ""
		}
		f.loading = false
		lc, data := f.loadControl, f.loadData
		f.loadControl, f.loadData = nil, nil
		// (Where the cursor was before its first chunk.)
		f.cup = f.loadCup
		return f.load(lc, data)
	}

	switch action(c) {
	case "t", "T", "q":
		// Only the data itself (t=d) comes in chunks: kitty reads m of
		// that only.
		if t := c["t"]; c["m"] == "1" && (t == "" || t == "d") {
			f.loading, f.loadControl, f.loadCup = true, c, f.cup
			f.loadData = slices.Clone(payload)
			return ""
		}
		return f.load(c, payload)
	case "p":
		img, ok := f.images[uint32(num(c, "i"))]
		if !ok {
			f.reply(c, "ENOENT:image not found", true)
			return ""
		}
		return f.place(c, img)
	case "d":
		if d := c["d"]; d == "" || d == "a" || d == "A" {
			for n := range f.placed {
				f.Forget(n)
			}
		}
	}
	return ""
}

func action(c map[string]string) string {
	if a := c["a"]; a != "" {
		return a
	}
	return "t"
}

// load reads the image of a transmission (a=t, a=T) or a query (a=q,
// which only tells if it could be read), and is what it is replaced with.
func (f *Filter) load(c map[string]string, payload []byte) string {
	img, err := decode(c, payload)
	if err != nil {
		f.reply(c, "EINVAL:"+err.Error(), true)
		return ""
	}
	a := action(c)
	if a == "q" {
		f.reply(c, "OK", false)
		return ""
	}
	id := uint32(num(c, "i"))
	if id == 0 && c["I"] != "" {
		// The command gave a number (I): the terminal gives the id.
		f.nextID++
		id = 1<<31 | f.nextID
		c["i"] = strconv.FormatUint(uint64(id), 10)
	}
	if id != 0 {
		f.images[id] = img
	}
	f.reply(c, "OK", false)
	if a == "T" {
		return f.place(c, img)
	}
	return ""
}

// reply answers the command c with status, unless it asked not to (q=1:
// only errors, q=2: nothing) or it has no id (kitty does not answer it).
func (f *Filter) reply(c map[string]string, status string, isError bool) {
	q := num(c, "q")
	if q >= 2 || q == 1 && !isError || c["i"] == "" && c["I"] == "" {
		return
	}
	var b strings.Builder
	b.WriteString("\x1b_G")
	var ids []string
	for _, k := range []string{"i", "I", "p"} {
		if v := c[k]; v != "" {
			ids = append(ids, k+"="+v)
		}
	}
	b.WriteString(strings.Join(ids, ","))
	b.WriteString(";" + status + "\x1b\\")
	f.respond(b.String())
}

func (f *Filter) respond(s string) { f.responses = append(f.responses, s) }

// place shows img (a=T, a=p), and is the marker of it with what moves the
// cursor after it.
func (f *Filter) place(c map[string]string, img image.Image) string {
	b := img.Bounds()
	if x, y, w, h := num(c, "x"), num(c, "y"), num(c, "w"), num(c, "h"); x > 0 || y > 0 || w > 0 || h > 0 {
		r := image.Rect(b.Min.X+x, b.Min.Y+y, b.Max.X, b.Max.Y)
		if w > 0 {
			r.Max.X = min(r.Min.X+w, b.Max.X)
		}
		if h > 0 {
			r.Max.Y = min(r.Min.Y+h, b.Max.Y)
		}
		if si, ok := img.(interface {
			SubImage(image.Rectangle) image.Image
		}); ok && !r.Empty() {
			img = si.SubImage(r)
			b = img.Bounds()
		}
	}
	p := f.size(img, num(c, "c"), num(c, "r"))
	if c["i"] == "" && c["I"] == "" {
		p.At = f.cup
	}
	if num(c, "U") == 1 {
		// A virtual placement: the command writes its placeholders
		// (Virtual).
		if id := uint32(num(c, "i")); id != 0 {
			p.Lines = true
			f.virtual[id] = p
		}
		return ""
	}
	f.placed = append(f.placed, p)
	s := Marker(len(f.placed) - 1)
	if f.BlankLines && num(c, "C") != 1 && p.Rows > 1 {
		s += strings.Repeat("\n", p.Rows-1)
	}
	return s
}

// size is img placed in cols x rows cells: 0, from its size. With one of
// them only, the other keeps its aspect ratio (as in kitty).
func (f *Filter) size(img image.Image, cols, rows int) Placed {
	cw, ch := f.CellWidth, f.CellHeight
	if cw <= 0 || ch <= 0 {
		cw, ch = 10, 20
	}
	b := img.Bounds()
	w, h := max(b.Dx(), 1), max(b.Dy(), 1)
	switch {
	case cols > 0 && rows > 0:
		w, h = cols*cw, rows*ch
	case cols > 0:
		w, h = cols*cw, max(h*cols*cw/w, 1)
	case rows > 0:
		w, h = max(w*rows*ch/h, 1), rows*ch
	}
	return Placed{Image: img, Width: w, Height: h,
		Cols: max(cols, (w+cw-1)/cw), Rows: max(rows, (h+ch-1)/ch)}
}

// Virtual is a new image (as those of the markers) of the virtual
// placement of the image id (U=1), whose placeholders the command writes:
// ok is false when there is none.
func (f *Filter) Virtual(id uint32) (n int, ok bool) {
	p, ok := f.virtual[id]
	if !ok {
		return 0, false
	}
	f.placed = append(f.placed, p)
	return len(f.placed) - 1, true
}

// Placed is the image of the marker n.
func (f *Filter) Placed(n int) (Placed, bool) {
	if n < 0 || n >= len(f.placed) {
		return Placed{}, false
	}
	return f.placed[n], true
}

// Forget drops the image of the marker n (it was shown, or replaced): its
// Placed is no more, but where it was placed (At).
func (f *Filter) Forget(n int) {
	if n >= 0 && n < len(f.placed) {
		f.placed[n] = Placed{At: f.placed[n].At}
	}
}

// TakeResponses returns the replies a terminal would write back to the
// command, and forgets them.
func (f *Filter) TakeResponses() []string {
	r := f.responses
	f.responses = nil
	return r
}

func decode(c map[string]string, payload []byte) (image.Image, error) {
	raw, err := base64Decode(payload)
	if err != nil {
		return nil, err
	}
	if raw, err = readMedium(c, raw); err != nil {
		return nil, err
	}
	switch o := c["o"]; o {
	case "":
	case "z":
		zr, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		if raw, err = io.ReadAll(zr); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("compression %q not supported", o)
	}
	switch f := num(c, "f"); f {
	case 0, 32, 24:
		if f == 0 {
			f = 32
		}
		w, h := num(c, "s"), num(c, "v")
		bpp := f / 8
		if w <= 0 || h <= 0 || len(raw) < w*h*bpp {
			return nil, fmt.Errorf("raw image %dx%d needs %d bytes, got %d", w, h, w*h*bpp, len(raw))
		}
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for i := range w * h {
			copy(img.Pix[i*4:i*4+3], raw[i*bpp:i*bpp+3])
			if bpp == 4 {
				img.Pix[i*4+3] = raw[i*4+3]
			} else {
				img.Pix[i*4+3] = 0xff
			}
		}
		return img, nil
	case 100:
		return png.Decode(bytes.NewReader(raw))
	default:
		return nil, fmt.Errorf("format %d not supported", f)
	}
}

func base64Decode(payload []byte) ([]byte, error) {
	raw := make([]byte, base64.StdEncoding.DecodedLen(len(payload)))
	n, err := base64.StdEncoding.Decode(raw, bytes.TrimRight(payload, "\r\n"))
	if err != nil {
		// Some writers drop the padding (kitten icat): a little more room.
		p := bytes.TrimRight(payload, "=\r\n")
		raw = make([]byte, base64.RawStdEncoding.DecodedLen(len(p)))
		n, err = base64.RawStdEncoding.Decode(raw, p)
		if err != nil {
			return nil, err
		}
	}
	return raw[:n], nil
}

// readMedium is the data of the transmission medium t of the payload raw:
// raw itself (t=d), or the file it names, from the offset O, S bytes (0:
// to its end).
func readMedium(c map[string]string, raw []byte) ([]byte, error) {
	var path string
	switch t := c["t"]; t {
	case "", "d":
		return raw, nil
	case "f", "t":
		path = string(raw)
	case "s":
		if runtime.GOOS != "linux" {
			return nil, fmt.Errorf("transmission medium %q not supported", t)
		}
		name := strings.TrimPrefix(string(raw), "/")
		if name == "" || strings.Contains(name, "/") {
			return nil, fmt.Errorf("shared memory %q", raw)
		}
		path = filepath.Join("/dev/shm", name)
	default:
		return nil, fmt.Errorf("transmission medium %q not supported", t)
	}
	if t := c["t"]; t == "s" || t == "t" && temporary(path) {
		// The terminal removes them once read.
		defer os.Remove(path)
	}
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	if o := num(c, "O"); o > 0 {
		if _, err := fh.Seek(int64(o), io.SeekStart); err != nil {
			return nil, err
		}
	}
	var r io.Reader = fh
	if s := num(c, "S"); s > 0 {
		r = io.LimitReader(fh, int64(s))
	}
	return io.ReadAll(r)
}

// temporary: the file of t=t may be removed: kitty removes only those in
// a directory for temporary files with "tty-graphics-protocol" in their
// name.
func temporary(path string) bool {
	if !strings.Contains(filepath.Base(path), "tty-graphics-protocol") {
		return false
	}
	dir := filepath.Dir(filepath.Clean(path))
	for _, d := range []string{os.TempDir(), "/tmp", "/dev/shm"} {
		if dir == filepath.Clean(d) {
			return true
		}
	}
	return false
}

func num(c map[string]string, k string) int {
	v, _ := strconv.Atoi(c[k])
	return v
}
