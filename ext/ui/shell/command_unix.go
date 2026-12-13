//go:build linux || darwin

package shell

import "runtime"

// defaultPath is the $PATH of "command -p": that of getconf PATH.
func defaultPath() string {
	if runtime.GOOS == "darwin" {
		return "/usr/bin:/bin:/usr/sbin:/sbin"
	}
	return "/bin:/usr/bin"
}

// exeCandidates are the files of the command path.
func exeCandidates(path string) []string {
	return []string{path}
}
