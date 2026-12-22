package pty

// drain waits until the output written in the terminal fd is read
// (tcdrain()).
func drain(fd uintptr) error { return ioctl(fd, tcsbrk, 1) }

// tcsbrk is TCSBRK of asm-generic/ioctls.h (amd64, arm64, ...), not in
// syscall. (The leader is for macOS: on Linux, only the tests have one.)
const tcsbrk = 0x5409
