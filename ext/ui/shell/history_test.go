package shell

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	if got, err := readHistory(path); err != nil || got != nil {
		t.Errorf("none: %q %v", got, err)
	}
	for _, l := range []string{"cmd1", "cmd2", "cmd2", "cmd3"} {
		if err := appendHistory(path, l, 10); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := readHistory(path); !slices.Equal(got, []string{"cmd1", "cmd2", "cmd3"}) {
		t.Errorf("read %q", got)
	}
	// Trimmed and deduplicated over the limit.
	if err := os.WriteFile(path, []byte("a\nb\nb\nc\nd\ne\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := trimHistory(path, 3); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "c\nd\ne\n" {
		t.Errorf("trimmed %q", b)
	}
}

// A command line of several lines is one entry, written as zsh does.
func TestHistorySeveralLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	multi := "git tag -m \"v1\n\n- fix\""
	for _, l := range []string{"cmd1", multi, "cmd2"} {
		if err := appendHistory(path, l, 10); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != "cmd1\ngit tag -m \"v1\\\n\\\n- fix\"\ncmd2\n" {
		t.Errorf("written %q", b)
	}
	if got, _ := readHistory(path); !slices.Equal(got, []string{"cmd1", multi, "cmd2"}) {
		t.Errorf("read %q", got)
	}
	// Trimmed by entries.
	if err := trimHistory(path, 2); err != nil {
		t.Fatal(err)
	}
	if got, _ := readHistory(path); !slices.Equal(got, []string{multi, "cmd2"}) {
		t.Errorf("trimmed %q", got)
	}
}

// A command line that ends with a backslash has a blank more, as zsh
// writes it: it does not join the next one.
func TestHistoryBackslash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	lines := []string{"echo \\", "ls", "a \\  ", "b\\\nc\\"}
	for _, l := range lines {
		if err := appendHistory(path, l, 10); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != "echo \\ \nls\na \\   \nb\\\\\nc\\ \n" {
		t.Errorf("written %q", b)
	}
	if got, _ := readHistory(path); !slices.Equal(got, lines) {
		t.Errorf("read %q", got)
	}
}

// The history file is a symbolic link (of dotfiles): it stays one.
func TestHistoryLink(t *testing.T) {
	dir := t.TempDir()
	path, link := filepath.Join(dir, "history"), filepath.Join(dir, "link")
	if err := os.WriteFile(path, []byte("a\nb\nc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, link); err != nil {
		t.Skip(err)
	}
	if err := trimHistory(link, 2); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "b\nc\n" {
		t.Errorf("the file of the link %q", b)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is replaced: %v %v", st, err)
	}
}
