package shell

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shougo/goda.vim/sdk"

	"github.com/Shougo/goda-term.vim/term"
)

// expandHost expands every path to another one.
type expandHost struct {
	sdk.Host
	path string
}

func (h expandHost) Call(context.Context, string, ...any) (any, error) { return h.path, nil }

// A directory that is there is that of its name: expand() of Vim matches
// "[ab]" with "a", and runs what is in backquotes.
func TestDirectoryName(t *testing.T) {
	root := t.TempDir()
	a, ab := filepath.Join(root, "a"), filepath.Join(root, "[ab]")
	for _, d := range []string{a, ab} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h := expandHost{path: a}
	for _, tt := range []struct {
		p    Params
		cwd  string
		want string
	}{
		{Params{}, ab, ab},
		{Params{Cwd: ab}, root, ab},
		{Params{Cwd: "$DIR"}, root, a},
	} {
		got, ok, err := startDirectory(t.Context(), h, tt.p, term.Args{Context: term.Context{Cwd: tt.cwd}})
		if got != tt.want || !ok || err != nil {
			t.Errorf("start in %q (cwd %q): %q %v %v", tt.p.Cwd, tt.cwd, got, ok, err)
		}
	}
	in := &instance{cwd: root}
	for path, want := range map[string]string{ab: ab, "$DIR": a, "echo `cmd`": ""} {
		if got := in.expandDirectory(t.Context(), h, path); got != want {
			t.Errorf("%q: the directory %q, want %q", path, got, want)
		}
	}
}
