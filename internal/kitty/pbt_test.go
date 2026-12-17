package kitty

// Property-based tests (go.ymotongpoo.com/pbt) of the Filter and the
// markers.

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.ymotongpoo.com/pbt"
)

// smallPNG is a PNG of w x h pixels.
func smallPNG(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.NRGBA{uint8(x * 40), uint8(y * 40), 200, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// tmux is s in the passthrough of tmux.
func tmux(s string) string {
	return "\x1bPtmux;" + strings.ReplaceAll(s, "\x1b", "\x1b\x1b") + "\x1b\\"
}

// outputToken is a piece of the output of a command: text, CSI (the
// position of the cursor, the queries of the size, the alternate screen,
// one too long), the graphics commands (images in one piece or in chunks,
// raw ones, virtual ones, queries, deletions, broken ones), in the
// passthrough of tmux or not, and pieces of sequences.
func outputToken() pbt.Gen[string] {
	png1 := base64.StdEncoding.EncodeToString(smallPNG(2, 3))
	raw := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1, 2, 3}, 4))
	image := pbt.Bind(pbt.IntRange(0, 3), func(id int) pbt.Gen[string] {
		i := ""
		if id > 0 {
			i = ",i=" + strconv.Itoa(id)
		}
		return pbt.SampledFrom([]string{
			"\x1b_Ga=T,f=100" + i + ";" + png1 + "\x1b\\",
			"\x1b_Ga=T,f=100,c=2,r=1" + i + ";" + png1 + "\x1b\\",
			"\x1b_Ga=T,U=1,f=100" + i + ";" + png1 + "\x1b\\",
			"\x1b_Ga=t,f=100" + i + ";" + png1 + "\x1b\\",
			"\x1b_Ga=p" + i + "\x1b\\",
			"\x1b_Ga=T,f=24,s=2,v=2" + i + ";" + raw + "\x1b\\",
			"\x1b_Ga=T,f=100,m=1" + i + ";" + png1[:8] + "\x1b\\\x1b_Gm=1;" + png1[8:16] + "\x1b\\\x1b_Gm=0;" + png1[16:] + "\x1b\\",
			"\x1b_Ga=q,f=100" + i + ";" + png1 + "\x1b\\",
			"\x1b_Ga=T,f=100" + i + ";broken\x1b\\",
		})
	})
	other := pbt.SampledFrom([]string{
		"\x1b_Ga=d\x1b\\", "\x1b_Ga=d,d=A\x1b\\", "\x1b_Ga=d;",
		"\x1b[3;4H", "\x1b[H", "\x1b[14t", "\x1b[16t", "\x1b[18t", "\x1b[?1049h", "\x1b[?1049l",
		"\x1b[" + strings.Repeat("1;", 40) + "m", "\x1b[31m",
		"\x1b_goda-term-image=1\x1b\\", "\x1b]0;title\a", "\x1bP1$r\x1b\\",
	})
	text := pbt.StringOfN(pbt.SampledFrom([]rune("ab \r\nあ")), 1, 5)
	broken := pbt.SampledFrom([]string{"\x1b", "\x1b[", "\x1b_", "\x1b_G", "\x1bP", "\x1bPtmux;", "\x1b\x1b", "\\", "\xff"})
	seq := pbt.Frequency(pbt.W(3, image), pbt.W(3, other))
	return pbt.Frequency(
		pbt.W(4, text),
		pbt.W(4, seq),
		pbt.W(1, pbt.Map(seq, tmux)),
		pbt.W(1, broken),
	)
}

// result is what a Filter gives for the pieces of data: the output, the
// responses and the images placed.
type result struct {
	out       string
	responses []string
	placed    []Placed
}

func filter(data string, cuts []int) result {
	f := New(10, 20, 24, 80)
	var out []byte
	prev := 0
	for _, c := range append(cuts, len(data)) {
		out = append(out, f.Write([]byte(data[prev:c]))...)
		prev = c
	}
	out = append(out, f.Flush()...)
	r := result{out: string(out), responses: f.TakeResponses()}
	for n := 0; ; n++ {
		p, ok := f.Placed(n)
		if !ok {
			break
		}
		r.placed = append(r.placed, p)
	}
	return r
}

// The output of data written in pieces, at any places, is that of data
// written at once, with the same responses and images.
func TestPBTWritePieces(t *testing.T) {
	pbt.Check(t, func(t *pbt.T) {
		data := strings.Join(pbt.SliceOfN(outputToken(), 0, 8).Draw(t, "tokens"), "")
		cuts := pbt.SliceOfN(pbt.IntRange(0, len(data)), 0, 6).Draw(t, "cuts")
		slices.Sort(cuts)
		whole, pieces := filter(data, nil), filter(data, cuts)
		if whole.out != pieces.out {
			t.Fatalf("data %q at %v:\noutput %q\nat once %q", data, cuts, pieces.out, whole.out)
		}
		if !slices.Equal(whole.responses, pieces.responses) {
			t.Fatalf("data %q at %v:\nresponses %q\nat once %q", data, cuts, pieces.responses, whole.responses)
		}
		if !reflect.DeepEqual(whole.placed, pieces.placed) {
			t.Fatalf("data %q at %v:\nplaced %+v\nat once %+v", data, cuts, pieces.placed, whole.placed)
		}
	}, pbt.Checks(1000))
}

// The marker of n is read back as n.
func TestPBTMarker(t *testing.T) {
	pbt.Check(t, func(t *pbt.T) {
		n := pbt.Frequency(pbt.W(3, pbt.IntRange(0, 100)), pbt.W(1, pbt.Int())).Draw(t, "n")
		m := Marker(n)
		body, ok := strings.CutPrefix(m, "\x1b_")
		if !ok {
			t.Fatalf("Marker(%d) = %q: no APC", n, m)
		}
		body, ok = strings.CutSuffix(body, "\x1b\\")
		if !ok {
			t.Fatalf("Marker(%d) = %q: no ST", n, m)
		}
		if got, ok := ParseMarker(body); !ok || got != n {
			t.Fatalf("ParseMarker(%q) = %d, %v, want %d", body, got, ok, n)
		}
	})
}

// A body that ParseMarker reads as the image n is that of Marker(n): the
// markers have one form.
func TestPBTParseMarker(t *testing.T) {
	pbt.Check(t, func(t *pbt.T) {
		digits := pbt.StringOfN(pbt.SampledFrom([]rune("0123456789+- _x")), 0, 6).Draw(t, "digits")
		body := markerPrefix[2:] + digits
		if n, ok := ParseMarker(body); ok && Marker(n) != "\x1b_"+body+"\x1b\\" {
			t.Fatalf("ParseMarker(%q) = %d: Marker(%d) = %q", body, n, n, Marker(n))
		}
	})
}
