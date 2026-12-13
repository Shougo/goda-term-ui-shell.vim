package shell

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"

	"github.com/Shougo/goda.vim/sdk"
)

// imageHost is the editor of the output: it keeps the images shown.
type imageHost struct {
	fakeHost
	mu     sync.Mutex
	images [][]any // [lnum, col, image]
}

func (h *imageHost) Call(ctx context.Context, fn string, args ...any) (any, error) {
	if fn == "goda_term#ui#shell#_image" {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.images = append(h.images, args[1:])
		return nil, nil
	}
	return h.fakeHost.Call(ctx, fn, args...)
}

var _ sdk.Host = &imageHost{}

func testPNG(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.NRGBA{255, uint8(x), uint8(y), 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

// The image is shown once its line is written, with the blank lines under
// it in Vim; in Neovim with its placeholders.
func TestShowImages(t *testing.T) {
	icat := "\x1b_Ga=T,f=100;" + testPNG(t, 20, 30) + "\x1b\\"
	for _, info := range []imageInfo{
		{ok: true, cellWidth: 8, cellHeight: 16, format: "rgba", blankLines: true},
		{ok: true, cellWidth: 8, cellHeight: 16, format: "png"},
	} {
		h := &imageHost{}
		o := &outputWriter{t: &instance{}, h: h, p: DefaultParams(), bufnr: 1, promptLine: 2,
			r: newRenderer(), info: info, kitty: info.filter(80), shown: map[int]bool{}}
		ctx := context.Background()
		write := func(s string) {
			o.r.write(string(o.kitty.Write([]byte(s))))
			o.flush(ctx)
		}
		write("before\r\nab" + icat[:50])
		write(icat[50:])
		// Vim: the image is not shown before its blank lines (2) are
		// written; Neovim: before its line is.
		if len(h.images) != 0 {
			t.Fatalf("%s: shown early %v", info.format, h.images)
		}
		write("\r\nafter\r\n")
		if len(h.images) != 1 {
			t.Fatalf("%s: images %v", info.format, h.images)
		}
		lnum, col, img := h.images[0][0], h.images[0][1], h.images[0][2].(map[string]any)
		// (The line after the prompt and "before".)
		if lnum != 4 || col != 3 || img["cols"] != 3 || img["rows"] != 2 ||
			img["width"] != 20 || img["height"] != 30 || img["format"] != info.format {
			t.Errorf("%s: %v %v %v", info.format, lnum, col, img)
		}
		data, err := base64.StdEncoding.DecodeString(img["data"].(string))
		if err != nil {
			t.Fatal(err)
		}
		switch info.format {
		case "rgba":
			want := []string{"before", "ab", "", "after"}
			if got := lines(o.r); strings.Join(got, "|") != strings.Join(want, "|") {
				t.Errorf("lines %q", got)
			}
			if len(data) != 20*30*4 || !bytes.Equal(data[:8], []byte{255, 0, 0, 255, 255, 1, 0, 255}) {
				t.Errorf("rgba %d %v", len(data), data[:8])
			}
		case "png":
			if _, err := png.Decode(bytes.NewReader(data)); err != nil {
				t.Error(err)
			}
			if p, _ := img["placeholders"].([]string); len(p) != 2 {
				t.Errorf("placeholders %q", p)
			}
		}
		// Once.
		write("more\r\n")
		o.showImages(ctx, true)
		if len(h.images) != 1 {
			t.Errorf("%s: again %d", info.format, len(h.images))
		}
	}
}

// At the end, the image of the last line is shown, even without the line
// ended.
func TestShowImagesAtEnd(t *testing.T) {
	info := imageInfo{ok: true, cellWidth: 8, cellHeight: 16, format: "rgba", blankLines: true}
	h := &imageHost{}
	o := &outputWriter{t: &instance{}, h: h, p: DefaultParams(), bufnr: 1,
		r: newRenderer(), info: info, kitty: info.filter(80), shown: map[int]bool{}}
	o.r.write(string(o.kitty.Write([]byte("\x1b_Ga=T,f=100,C=1;" + testPNG(t, 4, 4) + "\x1b\\"))))
	o.flush(context.Background())
	if len(h.images) != 0 {
		t.Fatal("shown before the end")
	}
	o.showImages(context.Background(), true)
	if len(h.images) != 1 {
		t.Errorf("images %v", h.images)
	}
}

func TestScale(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	// Left half red, right half transparent.
	for y := range 2 {
		for x := range 2 {
			src.Set(x, y, color.NRGBA{255, 0, 0, 255})
		}
	}
	got := scale(src, 2, 1).Pix
	if !bytes.Equal(got, []byte{255, 0, 0, 255, 0, 0, 0, 0}) {
		t.Errorf("down %v", got)
	}
	// The mean: half transparent, the color of the opaque pixel.
	got = scale(src, 1, 1).Pix
	if !bytes.Equal(got, []byte{255, 0, 0, 127}) {
		t.Errorf("mean %v", got)
	}
	// Up: the nearest.
	if got := scale(src, 8, 4); got.NRGBAAt(3, 3) != (color.NRGBA{255, 0, 0, 255}) || got.NRGBAAt(4, 0).A != 0 {
		t.Errorf("up %v", got.Pix[:16])
	}
	// A part of an image (bounds not at 0, 0) at its size.
	if got := scale(src.SubImage(image.Rect(1, 0, 3, 2)), 2, 2); got.NRGBAAt(0, 0).A != 255 || got.NRGBAAt(1, 0).A != 0 {
		t.Errorf("part %v", got.Pix)
	}
}

// The placeholders that a command writes: the image over their lines,
// once they are written, in Vim and Neovim.
func TestShowVirtualImages(t *testing.T) {
	icat := "\x1bPtmux;\x1b\x1b_Ga=T,q=2,f=100,U=1,i=258,c=2,r=2;" + testPNG(t, 20, 30) + "\x1b\x1b\\\x1b\\"
	row := func(r string) string { return "\x1b[38;2;0;1;2m\U0010EEEE" + r + "\U0010EEEE\x1b[39m\r\n" }
	for _, info := range []imageInfo{
		{ok: true, cellWidth: 8, cellHeight: 16, format: "rgba", blankLines: true},
		{ok: true, cellWidth: 8, cellHeight: 16, format: "png"},
	} {
		h := &imageHost{}
		o := &outputWriter{t: &instance{}, h: h, p: DefaultParams(), bufnr: 1,
			r: newRenderer(), info: info, kitty: info.filter(80), shown: map[int]bool{}}
		o.withImages()
		ctx := context.Background()
		write := func(s string) {
			o.r.write(string(o.kitty.Write([]byte(s))))
			o.flush(ctx)
		}
		write(icat + row("̅"))
		if len(h.images) != 0 {
			t.Fatalf("%s: shown before its rows", info.format)
		}
		write(row("̍"))
		if len(h.images) != 1 {
			t.Fatalf("%s: images %v", info.format, h.images)
		}
		img := h.images[0][2].(map[string]any)
		if h.images[0][0] != 1 || h.images[0][1] != 1 || img["lines"] != true || img["rows"] != 2 {
			t.Errorf("%s: %v", info.format, h.images[0])
		}
		if got := lines(o.r); strings.Join(got, "|") != "  |  " {
			t.Errorf("%s: lines %q", info.format, got)
		}
	}
}

// The frames of a video (mpv --vo=kitty), each placed where CSI H put the
// cursor: the next one replaces it, and none is left once they are
// deleted (a=d) or the alternate screen is left (as mpv 0.37 ends). The
// last frame is shown at the end without them.
func TestFramesReplace(t *testing.T) {
	frame := "\x1b[0;8f\x1b_Ga=T,f=100,C=1,q=2;" + testPNG(t, 16, 16) + "\x1b\\"
	for _, end := range []string{"", "\x1b_Ga=d;\x1b\\", "\x1b[?25h\x1b[?1049l\x1b>"} {
		deleted := end != ""
		info := imageInfo{ok: true, cellWidth: 8, cellHeight: 16, format: "png"}
		h := &imageHost{}
		o := &outputWriter{t: &instance{}, h: h, p: DefaultParams(), bufnr: 1,
			r: newRenderer(), info: info, kitty: info.filter(80), shown: map[int]bool{}}
		o.withImages()
		ctx := context.Background()
		o.r.write(string(o.kitty.Write([]byte("\x1b=\x1b[?25l\x1b[?1049h"))))
		for range 5 {
			o.r.write(string(o.kitty.Write([]byte(frame))))
			o.flush(ctx)
		}
		if got := o.r.lines[0].images; len(got) != 1 || got[0].n != 4 {
			t.Errorf("images of the line %v", got)
		}
		for n := range 4 {
			if p, _ := o.kitty.Placed(n); p.Image != nil {
				t.Errorf("frame %d kept", n)
			}
		}
		o.r.write(string(o.kitty.Write([]byte(end))))
		o.showImages(ctx, true)
		if want := map[bool]int{false: 1, true: 0}[deleted]; len(h.images) != want {
			t.Errorf("end %q: images %v", end, h.images)
		}
	}
}
