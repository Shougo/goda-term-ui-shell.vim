package shell

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// The builtin "test" (and "["): in Go, as there is no test command on
// Windows.

// evalTest is whether the expression args of test is true, its files in
// cwd: an error when it is wrong (exit code 2).
func evalTest(cwd string, args []string) (bool, error) {
	e := &testExpr{cwd: cwd, args: args}
	if len(args) == 0 {
		return false, nil
	}
	ok, err := e.or()
	if err == nil && e.i < len(args) {
		err = fmt.Errorf("test: unexpected %q", args[e.i])
	}
	return ok, err
}

// testExpr reads the arguments of test.
type testExpr struct {
	cwd  string
	args []string
	i    int
}

func (e *testExpr) peek(k int) (string, bool) {
	if e.i+k < len(e.args) {
		return e.args[e.i+k], true
	}
	return "", false
}

func (e *testExpr) or() (bool, error) {
	ok, err := e.and()
	for err == nil {
		if a, _ := e.peek(0); a != "-o" {
			break
		}
		e.i++
		var r bool
		r, err = e.and()
		ok = ok || r
	}
	return ok, err
}

func (e *testExpr) and() (bool, error) {
	ok, err := e.not()
	for err == nil {
		if a, _ := e.peek(0); a != "-a" {
			break
		}
		e.i++
		var r bool
		r, err = e.not()
		ok = ok && r
	}
	return ok, err
}

func (e *testExpr) not() (bool, error) {
	// "!" alone is a string ("test !"), and one compared too
	// ("test ! = x").
	op, _ := e.peek(1)
	compared := isTestBinary(op) && len(e.args) == e.i+3
	if a, _ := e.peek(0); a == "!" && e.i+1 < len(e.args) && !compared {
		e.i++
		ok, err := e.not()
		return !ok, err
	}
	return e.primary()
}

var errTestArgument = errors.New("test: an argument is missing")

func (e *testExpr) primary() (bool, error) {
	a, ok := e.peek(0)
	if !ok {
		return false, errTestArgument
	}
	// A binary operator first: "test -n = -n" compares.
	if op, ok := e.peek(1); ok {
		if b, ok := e.peek(2); ok && isTestBinary(op) {
			e.i += 3
			return testBinary(a, op, b)
		}
	}
	if a == "(" {
		e.i++
		ok, err := e.or()
		if err != nil {
			return false, err
		}
		if c, _ := e.peek(0); c != ")" {
			return false, errors.New(`test: ")" is missing`)
		}
		e.i++
		return ok, nil
	}
	if b, ok := e.peek(1); ok && isTestUnary(a) {
		e.i += 2
		return e.unary(a, b)
	}
	e.i++
	return a != "", nil
}

func isTestUnary(op string) bool {
	switch op {
	case "-e", "-f", "-d", "-L", "-h", "-r", "-w", "-x", "-s", "-z", "-n":
		return true
	}
	return false
}

func isTestBinary(op string) bool {
	switch op {
	case "=", "==", "!=", "-eq", "-ne", "-lt", "-le", "-gt", "-ge":
		return true
	}
	return false
}

func (e *testExpr) unary(op, a string) (bool, error) {
	switch op {
	case "-z":
		return a == "", nil
	case "-n":
		return a != "", nil
	}
	path := a
	if !filepath.IsAbs(path) {
		path = filepath.Join(e.cwd, path)
	}
	if op == "-L" || op == "-h" {
		st, err := os.Lstat(path)
		return err == nil && st.Mode()&os.ModeSymlink != 0, nil
	}
	st, err := os.Stat(path)
	if err != nil {
		return false, nil
	}
	switch op {
	case "-f":
		return st.Mode().IsRegular(), nil
	case "-d":
		return st.IsDir(), nil
	case "-s":
		return st.Size() > 0, nil
	case "-r":
		return accessible(path, st, 4), nil
	case "-w":
		return accessible(path, st, 2), nil
	case "-x":
		return accessible(path, st, 1), nil
	}
	// -e
	return true, nil
}

func testBinary(a, op, b string) (bool, error) {
	switch op {
	case "=", "==":
		return a == b, nil
	case "!=":
		return a != b, nil
	}
	x, err := strconv.ParseInt(a, 10, 64)
	if err != nil {
		return false, fmt.Errorf("test: %q is not an integer", a)
	}
	y, err := strconv.ParseInt(b, 10, 64)
	if err != nil {
		return false, fmt.Errorf("test: %q is not an integer", b)
	}
	switch op {
	case "-eq":
		return x == y, nil
	case "-ne":
		return x != y, nil
	case "-lt":
		return x < y, nil
	case "-le":
		return x <= y, nil
	case "-gt":
		return x > y, nil
	}
	return x >= y, nil
}
