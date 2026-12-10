//go:build linux || darwin

package shell

import (
	"os"
	"syscall"
)

// accessible: the file path can be read (mode 4), written (2) or executed
// (1) by this process.
func accessible(path string, _ os.FileInfo, mode uint32) bool {
	return syscall.Access(path, mode) == nil
}
