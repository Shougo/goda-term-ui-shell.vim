//go:build linux || darwin

package shell

import (
	"os/exec"
	"syscall"
)

// killGroup makes cmd stopped with its children (its process group) when
// its context is done: "sh -c 'sleep 100'" too.
func killGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
