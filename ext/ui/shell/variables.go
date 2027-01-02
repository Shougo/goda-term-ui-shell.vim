package shell

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
)

// The builtins of the variables: export, unset and read.

// export runs "export name[=value]...": variables of the shell in the
// environment of its commands. None (or -p): what they are.
func export(ctx context.Context, in *interp, args []string) (int, bool, error) {
	opts, words, err := options("export", args, "p")
	if err != nil {
		in.printError(err.Error())
		return 2, false, nil
	}
	if len(words) == 0 || opts['p'] {
		m := in.exported()
		var out []string
		for _, k := range slices.Sorted(maps.Keys(m)) {
			out = append(out, "export "+k+"="+shellQuote(m[k]))
		}
		return 0, false, in.print(ctx, out)
	}
	code := 0
	for _, w := range words {
		name, value, set := strings.Cut(w, "=")
		if !varName.MatchString(name) {
			in.printError(fmt.Sprintf("export: bad name: %s", name))
			code = 1
			continue
		}
		if set {
			in.setVar(name, value)
		}
		in.t.mu.Lock()
		if in.st.exports == nil {
			in.st.exports = map[string]bool{}
		}
		in.st.exports[name] = true
		in.t.mu.Unlock()
	}
	return code, false, nil
}

// unset runs "unset name...": no more variables, of the shell nor of the
// environment of its commands.
func unset(_ context.Context, in *interp, args []string) (int, bool, error) {
	_, words, err := options("unset", args, "v")
	if err != nil {
		in.printError(err.Error())
		return 2, false, nil
	}
	code := 0
	in.t.mu.Lock()
	for _, name := range words {
		if !varName.MatchString(name) {
			code = 1
			continue
		}
		delete(in.st.vars, name)
		delete(in.st.exports, name)
		if _, ok := in.environ[name]; ok {
			if in.st.unset == nil {
				in.st.unset = map[string]bool{}
			}
			in.st.unset[name] = true
		}
	}
	in.t.mu.Unlock()
	if code != 0 {
		in.printError("unset: bad name in: " + strings.Join(words, " "))
	}
	return code, false, nil
}

// read runs "read [-r] [-d char] name...": a line of the input (of a pipe or
// a file), its words in the variables, the last with the rest of it
// ("REPLY" without a name). $IFS before it splits it ("IFS=: read a b"; "IFS="
// not at all). Exit code 1: there are no more lines.
func read(_ context.Context, in *interp, args []string) (int, bool, error) {
	raw, delim := false, byte('\n')
	for len(args) > 0 && len(args[0]) > 1 && args[0][0] == '-' {
		opt := args[0]
		args = args[1:]
		switch {
		case opt == "--":
		case opt == "-r":
			raw = true
			continue
		case opt == "-d" || opt == "-rd":
			raw = raw || opt == "-rd"
			if len(args) == 0 {
				in.printError("read: -d without a character")
				return 2, false, nil
			}
			if delim = 0; args[0] != "" {
				delim = args[0][0]
			}
			args = args[1:]
			continue
		default:
			in.printError("read: " + opt + " is not supported")
			return 2, false, nil
		}
		break
	}
	if len(args) == 0 {
		args = []string{"REPLY"}
	}
	for _, name := range args {
		if !varName.MatchString(name) {
			in.printError("read: bad name: " + name)
			return 2, false, nil
		}
	}
	if in.io[0] == nil {
		in.printError("read: no input (it reads a pipe or a file)")
		return 1, false, nil
	}
	line, escaped, ok := readLine(in.io[0], delim, raw)
	ifs, set := in.assigned["IFS"]
	if !set {
		if ifs, set = in.lookup()["IFS"]; !set {
			ifs = " \t\n"
		}
	}
	for i, v := range splitRead(line, escaped, ifs, len(args)) {
		in.setVar(args[i], v)
	}
	return status(ok), false, nil
}

// readLine reads f to delim (not more: the next command reads the rest).
// Unless raw, a backslash escapes the next byte (its escaped is true), and a
// new line after one is nothing. Not ok: f ended before it.
func readLine(f *os.File, delim byte, raw bool) (line []byte, escaped []bool, ok bool) {
	esc := false
	for b := make([]byte, 1); ; {
		if n, err := f.Read(b); n == 0 || err != nil {
			return line, escaped, false
		}
		c := b[0]
		switch {
		case esc:
			esc = false
			if c != '\n' {
				line, escaped = append(line, c), append(escaped, true)
			}
		case c == '\\' && !raw:
			esc = true
		case c == delim:
			return line, escaped, true
		default:
			line, escaped = append(line, c), append(escaped, false)
		}
	}
}

// splitRead is line as n words, split at the bytes of ifs (blanks around a
// word are dropped; another byte ends one, empty or not), the last with the
// rest.
func splitRead(line []byte, escaped []bool, ifs string, n int) []string {
	is := func(i int) bool { return !escaped[i] && strings.IndexByte(ifs, line[i]) >= 0 }
	blank := func(i int) bool { return is(i) && strings.IndexByte(" \t\n", line[i]) >= 0 }
	out := make([]string, n)
	i, end := 0, len(line)
	for i < end && blank(i) {
		i++
	}
	for end > i && blank(end-1) {
		end--
	}
	for k := range out {
		if k == n-1 {
			// (A separator at the end alone is not in it: "a:" is "a".)
			if last := end - 1; last >= i && is(last) && !anyAt(is, i, last) {
				end = last
			}
			out[k] = string(line[i:end])
			break
		}
		start := i
		for i < end && !is(i) {
			i++
		}
		out[k] = string(line[start:i])
		for i < end && blank(i) {
			i++
		}
		if i < end && is(i) {
			i++
			for i < end && blank(i) {
				i++
			}
		}
	}
	return out
}

// anyAt is whether f is true of an index from i to end.
func anyAt(f func(int) bool, i, end int) bool {
	for ; i < end; i++ {
		if f(i) {
			return true
		}
	}
	return false
}
