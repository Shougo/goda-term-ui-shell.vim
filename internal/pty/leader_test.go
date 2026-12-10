//go:build linux || darwin

package pty

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// withLeader runs the commands under a leader (as on macOS) in the test.
func withLeader(t *testing.T) {
	t.Helper()
	old := useLeader
	useLeader = true
	// (A leader built with -race would wait a second when it exits.)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	t.Cleanup(func() { useLeader = old })
}

// Under a leader, a command is as it was: its output, its exit code, its
// terminal (/dev/tty), the signals to it.
func TestLeader(t *testing.T) {
	withLeader(t)
	shell := sh(t)
	run := func(script string) (string, int) {
		t.Helper()
		p, err := Start(shell, Options{Args: []string{"-c", script}, Env: os.Environ()})
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		out := readAll(t, p)
		return out, p.Wait()
	}
	for _, tc := range []struct {
		script, out string
		code        int
	}{
		{"echo hello; exit 3", "hello\r\n", 3},
		{"printf 'a  b'", "a  b", 0},
		{"echo tty > /dev/tty", "tty\r\n", 0},
		{`test "$GODA_TERM_PTY_LEADER" = "" && echo unset`, "unset\r\n", 0},
		// Killed by a signal: as the command was.
		{"kill -TERM $$", "", -1},
	} {
		if out, code := run(tc.script); out != tc.out || code != tc.code {
			t.Errorf("%s: %q %d, want %q %d", tc.script, out, code, tc.out, tc.code)
		}
	}
	// The command is a child of the leader (the process of the Pty).
	p, err := Start(shell, Options{Args: []string{"-c", "echo $PPID"}, Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	if out := readAll(t, p); out != strconv.Itoa(p.Pid())+"\r\n" || p.Pid() == os.Getpid() {
		t.Errorf("not under a leader: %q, the pty %d", out, p.Pid())
	}
	p.Close()
	// The output of a command that ends at once is all read (on macOS, it
	// was lost now and then).
	for i := range 50 {
		if out, _ := run("printf x"); out != "x" {
			t.Fatalf("run %d: %q", i, out)
		}
	}
}

func TestLeaderSignals(t *testing.T) {
	withLeader(t)
	shell := sh(t)
	for _, stop := range []func(*Pty) error{(*Pty).Interrupt, (*Pty).Close} {
		p, err := Start(shell, Options{Args: []string{"-c", "sleep 30"}, Env: os.Environ()})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		start := time.Now()
		if err := stop(p); err != nil {
			t.Fatal(err)
		}
		done := make(chan int, 1)
		go func() { done <- p.Wait() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("not stopped")
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("stopped in %v", d)
		}
		p.Close()
	}
}

// A pipeline, and a redirection (the terminal of the leader is another
// descriptor then).
func TestLeaderPipeline(t *testing.T) {
	withLeader(t)
	shell := sh(t)
	p, err := StartPipeline([]Stage{
		{Path: shell, Args: []string{"-c", "printf 'b\\na\\n'"}, Env: os.Environ()},
		{Path: shell, Args: []string{"-c", "sort"}, Env: os.Environ()},
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if out := readAll(t, p); out != "a\r\nb\r\n" {
		t.Errorf("pipeline: %q", out)
	}
	file := filepath.Join(t.TempDir(), "out")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	q, err := Start(shell, Options{Args: []string{"-c", "echo to-file; echo tty > /dev/tty"}, Env: os.Environ(), Stdout: f})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	out := readAll(t, q)
	q.Wait()
	b, _ := os.ReadFile(file)
	if string(b) != "to-file\n" || !strings.Contains(out, "tty") {
		t.Errorf("redirection: %q %q", b, out)
	}
}
