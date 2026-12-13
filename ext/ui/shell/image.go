package shell

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/draw"
	"image/png"
	"log"
	"maps"
	"slices"

	"github.com/Shougo/goda.vim/sdk"

	"github.com/Shougo/goda-term-ui-shell.vim/internal/kitty"
)

// The images that a command shows with the kitty graphics protocol
// (kitten icat): internal/kitty takes them out of its output, the renderer
// keeps the lines of their markers, and the editor shows them there once
// their lines are written (goda_term#ui#shell#_image()).

// imageInfo is how the editor shows images (goda_term#ui#shell#_image_info()).
type imageInfo struct {
	// ok: it shows them.
	ok bool
	// cellWidth and cellHeight: the size of a cell in pixels.
	cellWidth, cellHeight int
	// format of the data: "rgba" (the pixels at the size shown, for the
	// popups of Vim) or "png" (for the Unicode placeholders of the kitty
	// graphics protocol in Neovim, whose terminal scales them).
	format string
	// blankLines: the image is shown over the lines under its marker (the
	// cursor moves down to its last row, as in a terminal); otherwise in
	// virtual lines under it.
	blankLines bool
}

// termRows is the height of the terminal of the commands: the output is
// not a screen, as that of a terminal of 24 lines.
const termRows = 24

func getImageInfo(ctx context.Context, h sdk.Host, bufnr int) imageInfo {
	v, err := h.Call(ctx, "goda_term#ui#shell#_image_info", bufnr)
	m, _ := v.(map[string]any)
	if err != nil || m == nil {
		return imageInfo{}
	}
	cell, _ := m["cell"].([]any)
	if len(cell) != 2 {
		return imageInfo{}
	}
	info := imageInfo{cellWidth: toInt(cell[0]), cellHeight: toInt(cell[1])}
	info.format, _ = m["format"].(string)
	info.blankLines = toInt(m["blankLines"]) > 0 || m["blankLines"] == true
	info.ok = info.cellWidth > 0 && info.cellHeight > 0 && (info.format == "rgba" || info.format == "png")
	return info
}

// filter is the kitty.Filter of the output of a terminal of cols columns
// (nil: the editor does not show images).
func (info imageInfo) filter(cols int) *kitty.Filter {
	if !info.ok {
		return nil
	}
	f := kitty.New(info.cellWidth, info.cellHeight, termRows, cols)
	f.BlankLines = info.blankLines
	return f
}

// withImages gives the renderer the images of the kitty.Filter.
func (o *outputWriter) withImages() {
	if o.kitty == nil {
		return
	}
	o.r.virtual = o.kitty.Virtual
	o.r.at = func(n int) string {
		p, _ := o.kitty.Placed(n)
		return p.At
	}
	o.r.forget = o.kitty.Forget
}

// showImages shows the images of the lines written (all at the end): with
// the blank lines under them when the image is over those.
func (o *outputWriter) showImages(ctx context.Context, end bool) {
	if o.kitty == nil {
		return
	}
	complete := o.r.complete()
	for _, n := range slices.Sorted(maps.Keys(o.r.anchors)) {
		if o.shown[n] {
			continue
		}
		p, ok := o.kitty.Placed(n)
		if !ok || p.Image == nil {
			continue
		}
		i := o.r.anchors[n]
		last := i
		if o.info.blankLines || p.Lines {
			last = i + p.Rows - 1
		}
		if last >= complete && !end {
			continue
		}
		o.shown[n] = true
		o.kitty.Forget(n)
		col := imageColumn(o.r, i, n)
		if col == 0 {
			// Overwritten.
			continue
		}
		data, err := encodeImage(p, o.info.format)
		if err != nil {
			log.Printf("goda-term: %v", err)
			continue
		}
		img := map[string]any{"data": data, "width": p.Width, "height": p.Height,
			"cols": p.Cols, "rows": p.Rows, "format": o.info.format, "lines": p.Lines}
		if o.info.format == "png" {
			img["placeholders"] = kitty.Placeholders(p.Cols, p.Rows)
		}
		if _, err := o.h.Call(ctx, "goda_term#ui#shell#_image", o.bufnr, o.promptLine+1+i, col, img); err != nil {
			log.Printf("goda-term: %v", err)
		}
	}
}

// imageColumn is the column of the image n on the line i of r (0: not
// there now).
func imageColumn(r *renderer, i, n int) int {
	if i >= len(r.lines) {
		return 0
	}
	for _, img := range r.lines[i].images {
		if img.n == n {
			return img.col
		}
	}
	return 0
}

// encodeImage is the data of p in format, in base64.
func encodeImage(p kitty.Placed, format string) (string, error) {
	if format == "png" {
		var b bytes.Buffer
		if err := png.Encode(&b, p.Image); err != nil {
			return "", err
		}
		return base64.StdEncoding.EncodeToString(b.Bytes()), nil
	}
	return base64.StdEncoding.EncodeToString(scale(p.Image, p.Width, p.Height).Pix), nil
}

// scale is img at w x h pixels, not alpha premultiplied: each pixel the
// mean of those of img it covers (the nearest one, when it is larger).
func scale(img image.Image, w, h int) *image.NRGBA {
	b := img.Bounds()
	src := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	if b.Dx() == w && b.Dy() == h {
		return src
	}
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		y0, y1 := y*sh/h, max((y+1)*sh/h, y*sh/h+1)
		for x := range w {
			x0, x1 := x*sw/w, max((x+1)*sw/w, x*sw/w+1)
			// The colors weighed by their alpha, as premultiplied.
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					p := src.Pix[sy*src.Stride+sx*4:]
					pa := uint64(p[3])
					r += uint64(p[0]) * pa
					g += uint64(p[1]) * pa
					bl += uint64(p[2]) * pa
					a += pa
					n++
				}
			}
			d := dst.Pix[y*dst.Stride+x*4:]
			if a > 0 {
				d[0], d[1], d[2] = uint8(r/a), uint8(g/a), uint8(bl/a)
			}
			d[3] = uint8(a / n)
		}
	}
	return dst
}
