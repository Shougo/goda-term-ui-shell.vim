//go:build !linux && !darwin

package shell

import (
	"os"
	"path/filepath"
	"strings"
)

// defaultPath is the $PATH of "command -p": the directories of Windows.
func defaultPath() string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return strings.Join([]string{filepath.Join(root, "System32"), root,
		filepath.Join(root, "System32", "Wbem"),
		filepath.Join(root, "System32", "WindowsPowerShell", "v1.0")}, string(filepath.ListSeparator))
}

// exeCandidates are the files of the command path: with each extension of
// $PATHEXT (path itself first, when it has one of them).
func exeCandidates(path string) []string {
	var paths []string
	ext := strings.ToLower(filepath.Ext(path))
	for _, e := range pathExts() {
		if e == ext {
			paths = append([]string{path}, paths...)
		} else {
			paths = append(paths, path+e)
		}
	}
	return paths
}
