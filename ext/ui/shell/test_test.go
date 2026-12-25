package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEvalTest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "empty"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := runtime.GOOS != "windows"
	if link {
		if err := os.Symlink("sub", filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
	}
	for in, want := range map[string]bool{
		"":                    false,
		"x":                   true,
		"''":                  false,
		"-n x":                true,
		"-n ''":               false,
		"-z ''":               true,
		"-e file":             true,
		"-e nothere":          false,
		"-f file":             true,
		"-f sub":              false,
		"-d sub":              true,
		"-s file":             true,
		"-s empty":            false,
		"-r file":             true,
		"! -e nothere":        true,
		"a = a":               true,
		"a == b":              false,
		"a != b":              true,
		"-n = -n":             true,
		"1 -lt 2":             true,
		"2 -le 2":             true,
		"3 -gt 2 -a 1 -ge 2":  false,
		"3 -gt 2 -o 1 -ge 2":  true,
		"( a = b -o x ) -a y": true,
		"!":                   true,
		"! = y":               false,
		"! = !":               true,
		"! a = b":             true,
		"-n":                  true,
		"-L file":             false,
	} {
		args := strings.Fields(in)
		for i, a := range args {
			if a == "''" {
				args[i] = ""
			}
		}
		got, err := evalTest(dir, args)
		if err != nil || got != want {
			t.Errorf("test %s = %v %v, want %v", in, got, err, want)
		}
	}
	if link {
		for in, want := range map[string]bool{"-L link": true, "-h link": true, "-d link": true, "-L sub": false} {
			if got, err := evalTest(dir, strings.Fields(in)); err != nil || got != want {
				t.Errorf("test %s = %v %v, want %v", in, got, err, want)
			}
		}
	}
	for _, in := range []string{"a -eq 1", "( a", "a b"} {
		if _, err := evalTest(dir, strings.Fields(in)); err == nil {
			t.Errorf("test %s: no error", in)
		}
	}
}
