//go:build !linux && !darwin

package pty

import (
	"os"
	"os/exec"
)

// sysPty: sys is what the system keeps of the terminal (the pseudo
// console, the writing end of a pipe).
type sysPty struct {
	sys any
}

func (o Options) redirected() bool { return o.Stdin != nil || o.Stdout != nil || o.Stderr != nil }

// startPipes runs the command with pipes: no colors from most commands,
// and no terminal for those that ask for one.
func startPipes(p *Pty, path string, o Options) error {
	cmd := exec.Command(path, o.Args...)
	cmd.Env, cmd.Dir = o.Env, o.Dir
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		return err
	}
	p.proc, p.wait = cmd.Process, waitCmd(cmd)
	p.r, p.w, p.sys = r, in, w
	return nil
}

// closePipes: the command is gone, so is the writing end of the output
// pipe (reading ends then).
func closePipes(p *Pty) {
	if f, ok := p.sys.(*os.File); ok {
		f.Close()
	}
}
