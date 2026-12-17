package shell

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The arithmetic expansion "$((expression))": the integers (64 bits) and
// the operators of C, as a shell has them, with the variables by their
// names ("$((n + 1))") or expanded ("$(($n + 1))"). No assignment.

var errArithmetic = errors.New("arithmetic expansion")

// evalArith is the value of the expression expr; lookup is the variables.
func evalArith(expr string, lookup func(string) (string, bool)) (int64, error) {
	p := arithParser{s: expandVariables(expr, lookup), lookup: lookup}
	v, err := p.ternary(true)
	if err == nil {
		p.blank()
		if p.i < len(p.s) {
			err = p.errorf("unexpected %q", p.s[p.i:])
		}
	}
	if err != nil {
		return 0, err
	}
	return v, nil
}

// arithParser reads s from i; eval is false in a part not evaluated (after
// "0 &&", say), where dividing by zero is no error.
type arithParser struct {
	s      string
	i      int
	lookup func(string) (string, bool)
	// depth: of variables in variables.
	depth int
}

func (p *arithParser) errorf(format string, a ...any) error {
	return fmt.Errorf("%w $((%s)): %s", errArithmetic, p.s, fmt.Sprintf(format, a...))
}

func (p *arithParser) blank() {
	for p.i < len(p.s) && strings.IndexByte(" \t\n", p.s[p.i]) >= 0 {
		p.i++
	}
}

// accept reads op when it is next (and not the start of a longer operator
// of not).
func (p *arithParser) accept(op string, not ...string) bool {
	p.blank()
	if !strings.HasPrefix(p.s[p.i:], op) {
		return false
	}
	for _, n := range not {
		if strings.HasPrefix(p.s[p.i:], n) {
			return false
		}
	}
	p.i += len(op)
	return true
}

func (p *arithParser) ternary(eval bool) (int64, error) {
	c, err := p.or(eval)
	if err != nil || !p.accept("?") {
		return c, err
	}
	a, err := p.ternary(eval && c != 0)
	if err != nil {
		return 0, err
	}
	if !p.accept(":") {
		return 0, p.errorf(`":" is missing`)
	}
	b, err := p.ternary(eval && c == 0)
	if err != nil {
		return 0, err
	}
	if c != 0 {
		return a, nil
	}
	return b, nil
}

func (p *arithParser) or(eval bool) (int64, error) {
	a, err := p.and(eval)
	for err == nil && p.accept("||") {
		var b int64
		b, err = p.and(eval && a == 0)
		a = bool64(a != 0 || b != 0)
	}
	return a, err
}

func (p *arithParser) and(eval bool) (int64, error) {
	a, err := p.binary(0, eval)
	for err == nil && p.accept("&&") {
		var b int64
		b, err = p.binary(0, eval && a != 0)
		a = bool64(a != 0 && b != 0)
	}
	return a, err
}

// arithLevels are the binary operators by precedence, the lowest first,
// with the longer operators they are not the start of.
var arithLevels = [][]struct {
	op  string
	not []string
}{
	{{"|", []string{"||", "|="}}},
	{{"^", []string{"^="}}},
	{{"&", []string{"&&", "&="}}},
	{{"==", nil}, {"!=", nil}},
	{{"<=", nil}, {">=", nil}, {"<", []string{"<<"}}, {">", []string{">>"}}},
	{{"<<", []string{"<<="}}, {">>", []string{">>="}}},
	{{"+", []string{"+="}}, {"-", []string{"-="}}},
	{{"*", []string{"**", "*="}}, {"/", []string{"/="}}, {"%", []string{"%="}}},
}

func (p *arithParser) binary(level int, eval bool) (int64, error) {
	if level == len(arithLevels) {
		return p.power(eval)
	}
	a, err := p.binary(level+1, eval)
	for err == nil {
		op := ""
		for _, o := range arithLevels[level] {
			if p.accept(o.op, o.not...) {
				op = o.op
				break
			}
		}
		if op == "" {
			break
		}
		var b int64
		if b, err = p.binary(level+1, eval); err == nil {
			a, err = p.apply(op, a, b, eval)
		}
	}
	return a, err
}

func (p *arithParser) apply(op string, a, b int64, eval bool) (int64, error) {
	switch op {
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
	case "<=":
		return bool64(a <= b), nil
	case ">=":
		return bool64(a >= b), nil
	case "<":
		return bool64(a < b), nil
	case ">":
		return bool64(a > b), nil
	case "<<":
		return a << uint64(b&63), nil
	case ">>":
		return a >> uint64(b&63), nil
	case "+":
		return a + b, nil
	case "-":
		return a - b, nil
	case "*":
		return a * b, nil
	}
	// "/" and "%".
	if b == 0 {
		if !eval {
			return 0, nil
		}
		return 0, p.errorf("division by 0")
	}
	if op == "/" {
		return a / b, nil
	}
	return a % b, nil
}

// power is "a ** b", of the right first, over the unary operators.
func (p *arithParser) power(eval bool) (int64, error) {
	a, err := p.unary(eval)
	if err != nil || !p.accept("**", "**=") {
		return a, err
	}
	b, err := p.power(eval)
	if err != nil {
		return 0, err
	}
	if b < 0 {
		if !eval {
			return 0, nil
		}
		return 0, p.errorf("a negative exponent")
	}
	// By squaring: of the bits of b, not b times (the same value on 64
	// bits).
	r := int64(1)
	for ; b > 0; b >>= 1 {
		if b&1 != 0 {
			r *= a
		}
		a *= a
	}
	return r, nil
}

func (p *arithParser) unary(eval bool) (int64, error) {
	switch {
	case p.accept("++") || p.accept("--"):
		return 0, p.errorf("assignment is not supported")
	case p.accept("+"):
		return p.unary(eval)
	case p.accept("-"):
		v, err := p.unary(eval)
		return -v, err
	case p.accept("!", "!="):
		v, err := p.unary(eval)
		return bool64(v == 0), err
	case p.accept("~"):
		v, err := p.unary(eval)
		return ^v, err
	}
	return p.primary(eval)
}

func (p *arithParser) primary(eval bool) (int64, error) {
	if p.accept("(") {
		v, err := p.ternary(eval)
		if err != nil {
			return 0, err
		}
		if !p.accept(")") {
			return 0, p.errorf(`")" is missing`)
		}
		return v, nil
	}
	p.blank()
	start := p.i
	for p.i < len(p.s) && (isVarChar(p.s[p.i]) || p.s[p.i] == '#' && !isVarStart(p.s[start])) {
		p.i++
	}
	word := p.s[start:p.i]
	var v int64
	var err error
	switch {
	case word == "":
		if p.i == len(p.s) {
			return 0, p.errorf("an operand is missing")
		}
		return 0, p.errorf("unexpected %q", p.s[p.i:])
	case isVarStart(word[0]):
		v, err = p.variable(word, eval)
	default:
		v, err = parseArithNumber(word)
		if err != nil {
			err = p.errorf("bad number %q", word)
		}
	}
	if err == nil && p.accept("=", "==") {
		err = p.errorf("assignment is not supported")
	}
	return v, err
}

// variable is the value of the variable name: an expression too (unset or
// empty: 0).
func (p *arithParser) variable(name string, eval bool) (int64, error) {
	s, _ := p.lookup(name)
	if strings.TrimSpace(s) == "" {
		return 0, nil
	}
	if p.depth > 16 {
		return 0, p.errorf("%s: too deep", name)
	}
	q := arithParser{s: s, lookup: p.lookup, depth: p.depth + 1}
	v, err := q.ternary(eval)
	if err == nil {
		q.blank()
		if q.i < len(q.s) {
			err = q.errorf("unexpected %q", q.s[q.i:])
		}
	}
	return v, err
}

// parseArithNumber is a number of C: decimal, "0x" hexadecimal or "0"
// octal, or "base#digits" (2 to 36).
func parseArithNumber(s string) (int64, error) {
	if b, digits, ok := strings.Cut(s, "#"); ok {
		base, err := strconv.Atoi(b)
		if err != nil || base < 2 || base > 36 {
			return 0, errors.New("bad base")
		}
		v, err := strconv.ParseUint(digits, base, 64)
		return int64(v), err
	}
	if prefix := strings.ToLower(s[:min(len(s), 2)]); strings.Contains(s, "_") || prefix == "0o" || prefix == "0b" {
		// Not of C, but of ParseUint: "1_000", "0o7", "0b1" (the "b" of
		// "0xb" is a digit).
		return 0, errors.New("bad number")
	}
	v, err := strconv.ParseUint(s, 0, 64)
	return int64(v), err
}

func bool64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
