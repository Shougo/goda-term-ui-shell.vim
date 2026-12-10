package pty

import (
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

func open() (master, slave *os.File, err error) {
	master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}
	var unlock int32
	if err := ioctl(master.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); err != nil {
		master.Close()
		return nil, nil, err
	}
	var n uint32
	if err := ioctl(master.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&n))); err != nil {
		master.Close()
		return nil, nil, err
	}
	slave, err = os.OpenFile("/dev/pts/"+strconv.Itoa(int(n)), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

// drain waits until the output written in the terminal fd is read
// (tcdrain()).
func drain(fd uintptr) error { return ioctl(fd, tcsbrk, 1) }

// tcsbrk is TCSBRK of asm-generic/ioctls.h (amd64, arm64, ...), not in
// syscall. (The leader is for macOS: on Linux, only the tests have one.)
const tcsbrk = 0x5409
