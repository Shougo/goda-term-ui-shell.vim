//go:build !linux && !darwin

package shell

import (
	"os"
	"path/filepath"
	"strings"
)

// accessible: the file path can be read (mode 4), written (2) or executed
// (1), as its mode says (an executable file of Windows: by its extension,
// of $PATHEXT).
func accessible(path string, st os.FileInfo, mode uint32) bool {
	switch mode {
	case 2:
		return st.Mode().Perm()&0o200 != 0
	case 1:
		if st.IsDir() {
			return true
		}
		exts := os.Getenv("PATHEXT")
		if exts == "" {
			exts = ".com;.exe;.bat;.cmd"
		}
		ext := strings.ToLower(filepath.Ext(path))
		for e := range strings.SplitSeq(strings.ToLower(exts), ";") {
			if e != "" && e == ext {
				return true
			}
		}
		return false
	}
	return true
}
