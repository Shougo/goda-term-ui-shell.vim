package shell

import "os"

// openRedirectionsFrom are the files of the standard input, output and error,
// std before rs, done left to right as a shell does them (nil: the
// terminal); closeAll closes those opened.
func openRedirectionsFrom(std [3]*os.File, rs []redirection) (files [3]*os.File, closeAll func(), err error) {
	files = std
	var opened []*os.File
	closeAll = func() {
		for _, f := range opened {
			f.Close()
		}
	}
	for _, r := range rs {
		if r.dup >= 0 {
			files[r.fd] = files[r.dup]
			continue
		}
		flag := os.O_RDONLY
		switch r.op {
		case ">":
			flag = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		case ">>":
			flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		}
		f, err := os.OpenFile(r.path, flag, 0o666)
		if err != nil {
			closeAll()
			return [3]*os.File{}, func() {}, err
		}
		opened = append(opened, f)
		files[r.fd] = f
	}
	return files, closeAll, nil
}
