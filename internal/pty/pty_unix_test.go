//go:build linux || darwin

package pty

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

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
