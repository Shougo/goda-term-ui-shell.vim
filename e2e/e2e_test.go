// Package e2e runs the UI shell in a real Vim and Neovim: the scenario
// testdata/test.vim, with the binary of testbin.
package e2e

import (
	"path/filepath"
	"testing"

	"github.com/Shougo/goda.vim/sdk/e2etest"
)

// setup builds the binary and returns the environment of the scenario.
func setup(t *testing.T) []string {
	t.Helper()
	return setupBinary(t, "./testbin")
}

// setupBinary builds the binary of pkg and returns the environment of a
// scenario.
func setupBinary(t *testing.T, pkg string) []string {
	t.Helper()
	dir := t.TempDir()
	bin := e2etest.Build(t, "goda-term", pkg)
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	return append(e2etest.Environ(),
		// The Vim script of goda.vim and goda-term.vim: the modules this
		// module requires.
		"GODA_VIM_DIR="+e2etest.ModuleDir(t, "github.com/Shougo/goda.vim"),
		"GODA_TERM_DIR="+e2etest.ModuleDir(t, "github.com/Shougo/goda-term.vim"),
		"GODA_TERM_UI_DIR="+root,
		"GODA_TERM_BINARY="+bin,
		"GODA_TERM_RESULT="+filepath.Join(dir, "result"),
	)
}

func run(t *testing.T, env []string, name string, args ...string) {
	t.Helper()
	e2etest.Run(t, env, "GODA_TERM_RESULT", name, args...)
}

func script(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs("testdata/test.vim")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestVim(t *testing.T) {
	vim := e2etest.Editor(t, "GODA_VIM", "vim")
	env := setup(t)
	run(t, env, vim, "-N", "-u", "NONE", "-i", "NONE", "-n", "--not-a-term",
		"-S", script(t))
}

func TestNeovim(t *testing.T) {
	nvim := e2etest.Editor(t, "GODA_NVIM", "nvim")
	env := setup(t)
	run(t, env, nvim, "--headless", "--clean", "-n", "-S", script(t))
}
