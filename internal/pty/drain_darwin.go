package pty

import "syscall"

// drain waits until the output written in the terminal fd is read
// (tcdrain()).
func drain(fd uintptr) error { return ioctl(fd, syscall.TIOCDRAIN, 0) }
