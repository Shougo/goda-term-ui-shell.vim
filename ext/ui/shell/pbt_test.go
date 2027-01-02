package shell

// Property-based tests (go.ymotongpoo.com/pbt) of the history file, the
// arithmetic expansion, the rendering of the output, the highlights of the
// command line and the split of a command line.

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Shougo/goda-term.vim/kitty"
	"go.ymotongpoo.com/pbt"
)

// shellRune is a character of a command line: mostly those that mean
// something to a shell, with blanks, new lines, Japanese and the rest of
// Unicode.
func shellRune() pbt.Gen[rune] {
	return pbt.Frequency(
		pbt.W(6, pbt.SampledFrom([]rune("ab1 -./~"))),
		pbt.W(6, pbt.SampledFrom([]rune("\\\n\t\r'\"$(){}`;&|<>#*?=!"))),
		pbt.W(2, pbt.SampledFrom([]rune("あ日ー"))),
		pbt.W(1, pbt.Rune()),
	)
}

// A command line (not only blanks) written to the history and read back
// is itself.
func TestPBTHistoryRoundTrip(t *testing.T) {
	line := pbt.Filter(pbt.StringOfN(shellRune(), 1, 12), func(s string) bool {
		return strings.TrimSpace(s) != ""
	})
	pbt.Check(t, func(t *pbt.T) {
		lines := pbt.SliceOfN(line, 0, 6).Draw(t, "lines")
		var data strings.Builder
		for _, l := range lines {
			data.WriteString(escape(l) + "\n")
		}
		if got := nonEmpty(entries(data.String())); !slices.Equal(got, lines) {
			t.Fatalf("data %q: read %q", data.String(), got)
		}
	})
}

// arithExpr is an arithmetic expression: a number (num with its text),
// an operator of one operand (a), of two (a, b), or "c ? a : b".
type arithExpr struct {
	op      string
	text    string
	num     int64
	a, b, c *arithExpr
}

// arithPrec are the precedences of the binary operators, the lowest
// first ("?:" is 0, the operators of one operand 12, a number 13).
var arithPrec = map[string]int{
	"||": 1, "&&": 2, "|": 3, "^": 4, "&": 5,
	"==": 6, "!=": 6, "<": 7, "<=": 7, ">": 7, ">=": 7,
	"<<": 8, ">>": 8, "+": 9, "-": 9, "*": 10, "/": 10, "%": 10, "**": 11,
}

func (e *arithExpr) prec() int {
	switch {
	case e.op == "num":
		return 13
	case e.op == "?":
		return 0
	case e.b == nil:
		return 12
	}
	return arithPrec[e.op]
}

// arithNumber is the text of v (not negative) as a number of C or of a
// shell: decimal, hexadecimal ("0x", "0X", the digits in either case),
// octal ("0") or "base#digits".
func arithNumber(t *pbt.T, v int64) string {
	u := uint64(v)
	switch pbt.IntRange(0, 4).Draw(t, "form") {
	case 1:
		s := strconv.FormatUint(u, 16)
		if pbt.Bool().Draw(t, "upper digits") {
			s = strings.ToUpper(s)
		}
		return pbt.SampledFrom([]string{"0x", "0X"}).Draw(t, "prefix") + s
	case 2:
		return "0" + strconv.FormatUint(u, 8)
	case 3:
		base := pbt.IntRange(2, 36).Draw(t, "base")
		s := strconv.FormatUint(u, base)
		if pbt.Bool().Draw(t, "upper digits") {
			s = strings.ToUpper(s)
		}
		return strconv.Itoa(base) + "#" + s
	}
	return strconv.FormatUint(u, 10)
}

func arithLeaf(t *pbt.T) *arithExpr {
	v := pbt.Frequency(
		pbt.W(6, pbt.Int64Range(0, 20)),
		pbt.W(3, pbt.Int64Range(0, 1<<16)),
		pbt.W(1, pbt.Int64Range(0, math.MaxInt64)),
	).Draw(t, "number")
	return &arithExpr{op: "num", num: v, text: arithNumber(t, v)}
}

var arithBinary = []string{"||", "&&", "|", "^", "&", "==", "!=", "<", "<=", ">", ">=",
	"<<", ">>", "+", "-", "*", "/", "%", "**"}

// genArith is an expression of up to depth levels of operators.
func genArith(t *pbt.T, depth int) *arithExpr {
	if depth == 0 || pbt.IntRange(0, 3).Draw(t, "leaf") == 0 {
		return arithLeaf(t)
	}
	switch k := pbt.IntRange(0, 5).Draw(t, "kind"); {
	case k == 0:
		op := pbt.SampledFrom([]string{"-", "+", "!", "~"}).Draw(t, "unary")
		return &arithExpr{op: op, a: genArith(t, depth-1)}
	case k == 1:
		return &arithExpr{op: "?", c: genArith(t, depth-1), a: genArith(t, depth-1), b: genArith(t, depth-1)}
	default:
		op := pbt.SampledFrom(arithBinary).Draw(t, "binary")
		return &arithExpr{op: op, a: genArith(t, depth-1), b: genArith(t, depth-1)}
	}
}

// arithBlank is put between two tokens: none, if they are not two
// operators that would make another one ("- -" and "--").
func arithBlank(t *pbt.T, left, right string) string {
	isOp := func(c byte) bool { return strings.IndexByte("+-*/%<>=!&|^~?:", c) >= 0 }
	b := pbt.SampledFrom([]string{"", "", " ", "  ", "\t", "\n"}).Draw(t, "blank")
	if b == "" && left != "" && right != "" && isOp(left[len(left)-1]) && isOp(right[0]) {
		return " "
	}
	return b
}

// format is the text of e, with the parentheses that its precedence needs
// (and some more), and blanks between its tokens.
func (e *arithExpr) format(t *pbt.T) string {
	sub := func(x *arithExpr, min int) string {
		s := x.format(t)
		if x.prec() < min || pbt.IntRange(0, 9).Draw(t, "parentheses") == 0 {
			s = "(" + arithBlank(t, "(", s) + s + arithBlank(t, s, ")") + ")"
		}
		return s
	}
	join := func(parts ...string) string {
		var b strings.Builder
		for i, p := range parts {
			if i > 0 {
				b.WriteString(arithBlank(t, parts[i-1], p))
			}
			b.WriteString(p)
		}
		return b.String()
	}
	switch p := e.prec(); {
	case e.op == "num":
		return e.text
	case e.op == "?":
		return join(sub(e.c, 1), "?", sub(e.a, 0), ":", sub(e.b, 0))
	case e.b == nil:
		return join(e.op, sub(e.a, 12))
	case e.op == "**":
		return join(sub(e.a, 12), "**", sub(e.b, 11))
	default:
		return join(sub(e.a, p), e.op, sub(e.b, p+1))
	}
}

var errModelDivision = errors.New("division by 0")
var errModelExponent = errors.New("a negative exponent")

// eval is the value of e as a shell has it (on 64 bits, a shift by its
// low 6 bits), in a part evaluated (eval) or not, where dividing by 0 and a
// negative exponent are no error.
func (e *arithExpr) eval(eval bool) (int64, error) {
	switch e.op {
	case "num":
		return e.num, nil
	case "?":
		c, err := e.c.eval(eval)
		if err != nil {
			return 0, err
		}
		a, err := e.a.eval(eval && c != 0)
		if err != nil {
			return 0, err
		}
		b, err := e.b.eval(eval && c == 0)
		if err != nil {
			return 0, err
		}
		if c != 0 {
			return a, nil
		}
		return b, nil
	}
	a, err := e.a.eval(eval)
	if err != nil {
		return 0, err
	}
	if e.b == nil {
		switch e.op {
		case "-":
			return -a, nil
		case "+":
			return a, nil
		case "!":
			return bool64(a == 0), nil
		}
		return ^a, nil
	}
	sub := eval
	switch e.op {
	case "||":
		sub = eval && a == 0
	case "&&":
		sub = eval && a != 0
	}
	b, err := e.b.eval(sub)
	if err != nil {
		return 0, err
	}
	switch e.op {
	case "||":
		return bool64(a != 0 || b != 0), nil
	case "&&":
		return bool64(a != 0 && b != 0), nil
	case "|":
		return a | b, nil
	case "^":
		return a ^ b, nil
	case "&":
		return a & b, nil
	case "==":
		return bool64(a == b), nil
	case "!=":
		return bool64(a != b), nil
	case "<":
		return bool64(a < b), nil
	case "<=":
		return bool64(a <= b), nil
	case ">":
		return bool64(a > b), nil
	case ">=":
		return bool64(a >= b), nil
	case "<<":
		return a << (b & 63), nil
	case ">>":
		return a >> (b & 63), nil
	case "+":
		return a + b, nil
	case "-":
		return a - b, nil
	case "*":
		return a * b, nil
	case "/", "%":
		if b == 0 {
			if eval {
				return 0, errModelDivision
			}
			return 0, nil
		}
		if e.op == "/" {
			return a / b, nil
		}
		return a % b, nil
	}
	// "**"
	if b < 0 {
		if eval {
			return 0, errModelExponent
		}
		return 0, nil
	}
	// a ** b on 64 bits: modulo 2 ** 64.
	m := new(big.Int).Lsh(big.NewInt(1), 64)
	r := new(big.Int).Exp(big.NewInt(a), big.NewInt(b), m)
	return int64(r.Uint64()), nil
}

// The value of a generated expression is that of a model of it: the same
// value, or an error where the model has one.
// (1000 checks: 100 miss a swap of the precedences of "&" and "^".)
func TestPBTArith(t *testing.T) {
	noVariables := func(string) (string, bool) { return "", false }
	pbt.Check(t, func(t *pbt.T) {
		e := pbt.Custom("expression", func(t *pbt.T) *arithExpr { return genArith(t, 4) }).Draw(t, "tree")
		s := e.format(t)
		t.Logf("expression: %s", s)
		want, wantErr := e.eval(true)
		got, err := evalArith(s, noVariables)
		switch {
		case wantErr != nil && err == nil:
			t.Fatalf("$((%s)) = %d, want %v", s, got, wantErr)
		case wantErr == nil && err != nil:
			t.Fatalf("$((%s)): %v, want %d", s, err, want)
		case wantErr == nil && got != want:
			t.Fatalf("$((%s)) = %d, want %d", s, got, want)
		}
	}, pbt.Checks(1000))
}

// A number written in any of its forms is itself.
func TestPBTArithNumber(t *testing.T) {
	pbt.Check(t, func(t *pbt.T) {
		e := arithLeaf(t)
		if got, err := parseArithNumber(e.text); err != nil || got != e.num {
			t.Fatalf("parseArithNumber(%q) = %d, %v, want %d", e.text, got, err, e.num)
		}
	})
}

// outputToken is a piece of the output of a command: text, the controls
// that a line has (\r, \b, \n), SGR, CSI that move the cursor, OSC, the
// markers of the images, the Unicode placeholders and broken sequences.
func outputToken() pbt.Gen[string] {
	param := pbt.Frequency(
		pbt.W(8, pbt.Map(pbt.IntRange(0, 20), strconv.Itoa)),
		pbt.W(2, pbt.SampledFrom([]string{"", "38", "48", "2", "5", "255", "256", "-1"})),
		pbt.W(1, pbt.Just("99999999999999999999")),
	)
	params := pbt.Map(pbt.SliceOfN(param, 0, 6), func(p []string) string { return strings.Join(p, ";") })
	sgr := pbt.Map(params, func(p string) string { return "\x1b[" + p + "m" })
	csi := pbt.Bind(params, func(p string) pbt.Gen[string] {
		return pbt.Map(pbt.SampledFrom([]string{"G", "K", "A", "J", "C", "H", "m", "?25h"}),
			func(f string) string { return "\x1b[" + p + f })
	})
	subColor := pbt.Map(pbt.SliceOfN(pbt.Map(pbt.IntRange(0, 300), strconv.Itoa), 0, 6),
		func(p []string) string { return "\x1b[38:" + strings.Join(p, ":") + "m" })
	marker := pbt.Map(pbt.IntRange(-1, 5), kitty.Marker)
	placeholder := pbt.Map(pbt.SliceOfN(pbt.IntRange(0, kitty.MaxPlaceholderRows-1), 0, 4), func(ds []int) string {
		var b strings.Builder
		b.WriteRune(kitty.PlaceholderRune)
		for _, d := range ds {
			b.WriteString(kitty.Placeholders(1, d+1)[d][len(string(kitty.PlaceholderRune)):])
		}
		return b.String()
	})
	return pbt.Frequency(
		pbt.W(6, pbt.StringOfN(pbt.SampledFrom([]rune("ab -=#あ")), 1, 6)),
		pbt.W(4, pbt.SampledFrom([]string{"\r", "\b", "\n", "\r\n", "\t", "\x1b", "\x1b[", "\x7f", "\xff", "\xe3\x81"})),
		pbt.W(3, sgr),
		pbt.W(3, csi),
		pbt.W(1, subColor),
		pbt.W(1, pbt.SampledFrom([]string{"\x1b]0;title\a", "\x1b]8;;x\x1b\\", "\x1bP1$r\x1b\\", "\x1b(B", "\x1b)", "\x1b_x"})),
		pbt.W(2, marker),
		pbt.W(2, placeholder),
		pbt.W(1, pbt.Map(pbt.IntRange(0, 1<<24), func(n int) string { return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", n>>16, n>>8&255, n&255) })),
	)
}

// The rendering of any output in any chunks does not panic, and its spans
// and images are in their lines.
func TestPBTRender(t *testing.T) {
	pbt.Check(t, func(t *pbt.T) {
		chunks := pbt.SliceOfN(pbt.Map(pbt.SliceOfN(outputToken(), 0, 8), func(s []string) string {
			return strings.Join(s, "")
		}), 1, 4).Draw(t, "chunks")
		r := newRenderer()
		next := 0
		r.virtual = func(uint32) (int, bool) { next++; return next, true }
		r.at = func(n int) string { return strconv.Itoa(n % 2) }
		r.forget = func(int) {}
		check := func(lines []outLine) {
			for _, l := range lines {
				for _, s := range l.spans {
					if s.col < 1 || s.length < 0 || s.col-1+s.length > len(l.text) {
						t.Fatalf("chunks %q: span %+v out of %q", chunks, s, l.text)
					}
				}
				for _, img := range l.images {
					if img.col < 1 || img.col-1 > len(l.text) {
						t.Fatalf("chunks %q: image %+v out of %q", chunks, img, l.text)
					}
				}
			}
		}
		for _, c := range chunks {
			r.write(c)
			first, lines := r.take()
			if first < 0 || first+len(lines) != len(r.lines) {
				t.Fatalf("chunks %q: take %d, %d lines of %d", chunks, first, len(lines), len(r.lines))
			}
			check(lines)
		}
		check(r.lines)
	}, pbt.Checks(1000))
}

// The lines are the same however the output is cut in chunks, in the middle
// of a character or of an escape sequence too, and whenever they are taken;
// those taken, written in a buffer from their index, are the lines.
func TestPBTRenderChunks(t *testing.T) {
	pbt.Check(t, func(t *pbt.T) {
		token := pbt.Frequency(
			pbt.W(6, outputToken()),
			pbt.W(3, pbt.SampledFrom([]string{"\n", "\r\n", "\r", "\x1b[2A", "\x1b]0;title\x07", "\x1b]8;;x\x1b\\",
				"\x1bP0q~~\x1b\\", kitty.Marker(3), "Downloading 10/100\n", "Downloading 20/100\n", "日本", "\b"})),
		)
		out := strings.Join(pbt.SliceOfN(token, 0, 30).Draw(t, "output"), "")
		images := pbt.Bool().Draw(t, "images")
		render := func() *renderer {
			r := newRenderer()
			if images {
				r.virtual = func(id uint32) (int, bool) { return int(id) + 10, true }
			}
			return r
		}
		want := render()
		want.write(out)
		want.show()
		r := render()
		var buffer []outLine
		take := func() {
			first, lines := r.take()
			if first > len(buffer) {
				t.Fatalf("%q: taken from %d, after %d lines", out, first, len(buffer))
			}
			for i, l := range lines {
				l.spans, l.images = slices.Clone(l.spans), slices.Clone(l.images)
				if first+i < len(buffer) {
					buffer[first+i] = l
				} else {
					buffer = append(buffer, l)
				}
			}
		}
		for rest := out; rest != ""; {
			n := pbt.IntRange(1, min(len(rest), 12)).Draw(t, "chunk")
			r.write(rest[:n])
			rest = rest[n:]
			if pbt.Bool().Draw(t, "take") {
				take()
			}
		}
		take()
		same := func(name string, got []outLine) {
			if len(got) != len(want.lines) {
				t.Fatalf("%q: %s: %d lines, want %d", out, name, len(got), len(want.lines))
			}
			for i, w := range want.lines {
				if g := got[i]; g.text != w.text || !slices.Equal(g.spans, w.spans) || !slices.Equal(g.images, w.images) {
					t.Fatalf("%q: %s: line %d: %+v, want %+v", out, name, i, g, w)
				}
			}
		}
		same("rendered", r.lines)
		// (The buffer keeps the lines under one that went up, as before.)
		if len(buffer) < len(want.lines) {
			t.Fatalf("%q: %d lines taken, want %d", out, len(buffer), len(want.lines))
		}
		same("taken", buffer[:len(want.lines)])
	}, pbt.Checks(3000))
}

// pbtEnv is a hlEnv with an alias and builtins, in a directory without
// files.
func pbtEnv(dir string) hlEnv {
	return hlEnv{cwd: dir, home: dir, path: "",
		aliases:  map[string]string{"ll": "ls -l", "a": "b"},
		builtins: map[string]bool{"cd": true, "echo": true, "test": true, "[": true}}
}

// commandLine is a command line: words, operators, quotes, substitutions
// and variables, as a shell has them, and any character.
func commandLine() pbt.Gen[string] {
	return pbt.Map(pbt.SliceOfN(pbt.Frequency(
		pbt.W(6, pbt.SampledFrom([]string{"ls", "cd", "a", "ll", "sudo", "-u", "env", "time", "x=1", "-l", "--all", "~/", "/", "./a", "*.go"})),
		pbt.W(6, pbt.SampledFrom([]string{" ", "  ", "\n", "&&", "||", "|", ";", "&", ">", ">>", "2>&1", "<", "#"})),
		pbt.W(4, pbt.SampledFrom([]string{"'", "\"", "\\", "$", "$(", ")", "`", "${", "}", "$((", "))", "$HOME", "${a}", "(", "{"})),
		pbt.W(2, pbt.Map(shellRune(), func(r rune) string { return string(r) })),
	), 0, 14), func(s []string) string { return strings.Join(s, "") })
}

// The spans of any command line are in it.
func TestPBTHighlightSpans(t *testing.T) {
	env := pbtEnv(t.TempDir())
	pbt.Check(t, func(t *pbt.T) {
		line := commandLine().Draw(t, "line")
		for _, s := range highlightSpans(line, env) {
			if s.start < 0 || s.start > s.end || s.end > len(line) {
				t.Fatalf("%q: span %+v", line, s)
			}
		}
	})
}

// The spans of the lines of any command line, from any column of its
// first line, are in their lines.
func TestPBTCommandLineSpans(t *testing.T) {
	env := pbtEnv(t.TempDir())
	groups := DefaultCommandLineHighlights()
	pbt.Check(t, func(t *pbt.T) {
		lines := strings.Split(commandLine().Draw(t, "line"), "\n")
		lines[0] = "$ " + lines[0]
		col := pbt.IntRange(-1, len(lines[0])+2).Draw(t, "col")
		for _, s := range commandLineSpans(lines, 5, col, env, groups) {
			k := s.Lnum - 5
			if k < 0 || k >= len(lines) || s.Col < 1 || s.Length <= 0 || s.Col-1+s.Length > len(lines[k]) {
				t.Fatalf("%q from %d: span %+v", lines, col, s)
			}
			if k == 0 && s.Col < col {
				t.Fatalf("%q from %d: span %+v before the column", lines, col, s)
			}
		}
	})
}

// Any command line is read, as the same script with a comment after it, and
// its simple commands are read again when they run.
func TestPBTParseScript(t *testing.T) {
	dir := t.TempDir()
	getenv := func(string) (string, bool) { return "", false }
	pbt.Check(t, func(t *pbt.T) {
		line := commandLine().Draw(t, "line")
		incomplete(line)
		l, err := parseScript(line)
		if err != nil {
			return
		}
		got := dumpScript(l)
		if !utf8.ValidString(got) && utf8.ValidString(line) {
			t.Fatalf("%q: %q is not UTF-8", line, got)
		}
		if l, err := parseScript(line + "\n# it's (a"); !strings.HasSuffix(line, `\`) && (err != nil || dumpScript(l) != got) {
			t.Fatalf("%q with a comment: %v %v, want %s", line, l, err, got)
		}
		for _, ao := range l.items {
			for _, p := range ao.pipes {
				if n, ok := p.cmd.(*simpleNode); ok {
					if _, err := parsePipeline(dir, n.line, getenv, noSubst); errors.Is(err, errSeveralLines) || unclosed(err) {
						t.Fatalf("%q: %q: %v", line, n.line, err)
					}
				}
			}
		}
	}, pbt.Checks(2000))
}
