//go:build linux || darwin

package pty

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"strconv"
	"syscall"
)

// The command with the terminal as its controlling terminal runs under a
// leader on macOS: this executable again, which runs it and waits until
// what it wrote is read before it ends. When the process with a
// controlling terminal exits, macOS revokes the terminal, which drops what
// is not read yet (kern_exit.c: ttywait() may return before, then
// VNOP_REVOKE, whose ttyclose() flushes the output): the output of a
// command that ends at once was lost now and then. The leader ends after
// tcdrain(), and the command, a child of it, is in its session and its
// process group (the signals to the group reach both: the leader lets them
// to the command).

// useLeader: the command with the terminal runs under a leader (the tests
// set it on Linux too).
var useLeader = runtime.GOOS == "darwin"

// leaderEnv is set for the leader: the descriptor of the terminal in it.
const leaderEnv = "GODA_TERM_PTY_LEADER"

func init() {
	if v, ok := os.LookupEnv(leaderEnv); ok {
		os.Exit(lead(v, os.Args[1:]))
	}
}

// leaderCmd is the command of the leader that runs path with args (their
// environment env), the terminal its descriptor fd.
func leaderCmd(path string, args, env []string, fd int) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if env == nil {
		env = os.Environ()
	}
	cmd := exec.Command(exe, append([]string{path}, args...)...)
	cmd.Env = append(slices.Clip(env), leaderEnv+"="+strconv.Itoa(fd))
	return cmd, nil
}

// lead runs the command args (its path, then its arguments) as the leader:
// its exit code, or it is killed by the signal that killed the command.
func lead(fd string, args []string) int {
	os.Unsetenv(leaderEnv)
	tty, err := strconv.Atoi(fd)
	if err != nil || len(args) == 0 {
		fmt.Fprintln(os.Stderr, "goda-term: bad leader:", fd, args)
		return 127
	}
	// The signals to the group are for the command: caught (not ignored,
	// which the command would keep), and nothing done.
	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGHUP, syscall.SIGTERM)
	go func() {
		for range sigs {
		}
	}()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	code := 0
	if err := cmd.Run(); err != nil {
		if _, ok := errors.AsType[*exec.ExitError](err); !ok {
			fmt.Fprintln(os.Stderr, "goda-term:", err)
			code = 127
		}
	}
	for drain(uintptr(tty)) == syscall.EINTR {
	}
	if cmd.ProcessState == nil {
		return code
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		// Killed as it was.
		signal.Reset(ws.Signal())
		_ = syscall.Kill(os.Getpid(), ws.Signal())
		return 128 + int(ws.Signal())
	}
	return cmd.ProcessState.ExitCode()
}
