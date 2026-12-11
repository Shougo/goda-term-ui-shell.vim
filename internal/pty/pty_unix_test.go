//go:build linux || darwin

package pty

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// With GODA_TERM_PTY_TEST_WINSIZE, the test binary is a command that
// prints the size of its terminal (TIOCGWINSZ): rows, columns and pixels.
func TestMain(m *testing.M) {
	if os.Getenv("GODA_TERM_PTY_TEST_WINSIZE") != "" {
		var ws struct{ row, col, x, y uint16 }
		if err := ioctl(0, syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&ws))); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Printf("%d %d %d %d\n", ws.row, ws.col, ws.x, ws.y)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// The size in pixels is that of the terminal, for the programs that show
// images (kitten icat asks it).
func TestPixelSize(t *testing.T) {
	p, err := Start(os.Args[0], Options{
		Env:  append(os.Environ(), "GODA_TERM_PTY_TEST_WINSIZE=1"),
		Rows: 30, Cols: 100, Width: 1000, Height: 600,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if out := readAll(t, p); !strings.Contains(out, "30 100 1000 600") {
		t.Errorf("output %q", out)
	}
	if p.Wait() != 0 {
		t.Error("exit")
	}
}

// A start that fails tells what had its terminal (terminalUsers).
func init() { startFailed = terminalUsers }

// The terminal is told about before the commands started are stopped and
// before it is closed: the first command (a child of this test) is in it,
// and the terminal is open.
func TestStartFailedTells(t *testing.T) {
	shell := sh(t)
	stages := []Stage{
		{Path: shell, Args: []string{"-c", "exec sleep 30"}, Env: os.Environ()},
		{Path: "/nonexistent/goda-term-test", Env: os.Environ()},
		{Path: shell, Args: []string{"-c", "exec sleep 30"}, Env: os.Environ()},
	}
	p, err := StartPipeline(stages, Options{})
	if err == nil {
		p.Close()
		t.Fatal("no error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "command 2 of 3") || !strings.Contains(msg, "sleep 30") {
		t.Errorf("not told before the first command is stopped:\n%s", msg)
	}
	if _, lerr := exec.LookPath("lsof"); lerr == nil && strings.Contains(msg, "No such file") {
		t.Errorf("not told while the terminal is open:\n%s", msg)
	}
}
