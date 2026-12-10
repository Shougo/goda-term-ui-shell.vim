//go:build !linux && !darwin

package shell

import "os/exec"

// killGroup: only cmd is stopped when its context is done.
func killGroup(*exec.Cmd) {}
