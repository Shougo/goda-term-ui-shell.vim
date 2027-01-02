package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

// testEnv has a directory with "file" and "sub/", and a $PATH with the
// executables "mycmd" and "sudo".
func testEnv(t *testing.T) hlEnv {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("executable bits")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{bin, filepath.Join(dir, "sub")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, mode := range map[string]os.FileMode{
		filepath.Join(bin, "mycmd"): 0o755, filepath.Join(bin, "sudo"): 0o755,
		filepath.Join(dir, "file"): 0o644, filepath.Join(dir, "run.sh"): 0o755,
	} {
		if err := os.WriteFile(path, nil, mode); err != nil {
			t.Fatal(err)
		}
	}
	return hlEnv{cwd: dir, home: dir, path: bin, aliases: map[string]string{"ll": "ls -l"},
		builtins: map[string]bool{"cd": true, "time": true}}
}

// kinds are the spans of line as "text:kind".
func kinds(line string, env hlEnv) []string {
	var out []string
	for _, s := range highlightSpans(line, env) {
		out = append(out, line[s.start:s.end]+":"+s.kind)
	}
	return out
}

func TestHighlightSpans(t *testing.T) {
	env := testEnv(t)
	for line, want := range map[string][]string{
		"mycmd -v --all file nofile": {"mycmd:command", "-v:option", "--all:option", "file:path"},
		"nocmd x":                    {"nocmd:unknown"},
		"cd sub":                     {"cd:builtin", "sub:path"},
		"ll":                         {"ll:alias"},
		"./run.sh":                   {"./run.sh:command"},
		"./sub/":                     {"./sub/:directory"},
		"./nothere":                  {"./nothere:unknown"},
		"mycmd ~/file":               {"mycmd:command", "~/file:path"},
		"~/file":                     {"~/file:unknown"},
		`mycmd 'a b' "x $HOME \n" ${V}`: {"mycmd:command", "'a b':singleQuote",
			`"x $HOME \n":doubleQuote`, "$HOME:variable", `\n:escape`, "${V}:variable"},
		`mycmd ${V:-a b} "${V#*}}" ${V:-`: {"mycmd:command", "${V:-a b}:variable",
			`"${V#*}}":doubleQuote`, "${V#*}:variable", "${V:-:variable"},
		`mycmd *.go a\ b`:       {"mycmd:command", "*:glob", `\ :escape`},
		"FOO=1 BAR='x' mycmd":   {"FOO=:assignment", "BAR=:assignment", "mycmd:command", "'x':singleQuote"},
		"time mycmd -x":         {"time:builtin", "mycmd:command", "-x:option"},
		"sudo -u root mycmd":    {"sudo:precommand", "-u:option", "mycmd:command"},
		`mycmd "unclosed`:       {"mycmd:command", `"unclosed:doubleQuote`},
		"mycmd -m \"a\n\n- b\"": {"mycmd:command", "-m:option", "\"a\n\n- b\":doubleQuote"},
		"mycmd a \\\n  file":    {"mycmd:command", "file:path"},
		"(cd sub; ./run.sh f(1)) | mycmd": {"(:separator", "cd:builtin", "sub:path", ";:separator", "./run.sh:command",
			"):separator", "|:separator", "mycmd:command"},
		"mycmd&>o |& mycmd": {"mycmd:command", "&>:redirect", "|&:separator", "mycmd:command"},
		"mycmd <<E | mycmd\n$(nocmd) it's\nE\nnocmd": {"mycmd:command", "<<E:redirect", "|:separator", "mycmd:command",
			"$(nocmd) it's\nE\n:doubleQuote", "nocmd:unknown"},
		"mycmd <<'E'\nnocmd": {"mycmd:command", "<<'E':redirect", "nocmd:doubleQuote"},
		"mycmd <<< file":     {"mycmd:command", "<<<:redirect", "file:path"},
		"":                   nil,
		"   ":                nil,
		`$EDITOR file`:       {"file:path", "$EDITOR:variable"},
		"mycmd file && nocmd -x; cd sub || ll": {"mycmd:command", "file:path", "&&:separator",
			"nocmd:unknown", "-x:option", ";:separator", "cd:builtin", "sub:path", "||:separator", "ll:alias"},
		`mycmd "a && b" x\;y 2>&1`: {"mycmd:command", "2>&1:redirect", `"a && b":doubleQuote`, `\;:escape`},
		// Redirections and their files (not commands), and a pipe.
		"mycmd > file 2>>nofile < file": {"mycmd:command", ">:redirect", "file:path", "2>>:redirect",
			"<:redirect", "file:path"},
		"> file mycmd -x":         {">:redirect", "file:path", "mycmd:command", "-x:option"},
		"mycmd a2>file":           {"mycmd:command", ">:redirect", "file:path"},
		"mycmd '>' x | nocmd":     {"mycmd:command", "|:separator", "nocmd:unknown", "'>':singleQuote"},
		"time mycmd&&FOO=1 mycmd": {"time:builtin", "mycmd:command", "&&:separator", "FOO=:assignment", "mycmd:command"},
		// A command substitution: one span, its operators in it.
		`mycmd $(nocmd a | b; c) "x $(d)"`: {"mycmd:command", "$(nocmd a | b; c):variable",
			`"x $(d)":doubleQuote`, "$(d):variable"},
		"mycmd $(unclosed |": {"mycmd:command", "$(unclosed |:variable"},
		"mycmd `a | b` \"x `c`\" $((1 + 2))": {"mycmd:command", "`a | b`:variable",
			"\"x `c`\":doubleQuote", "`c`:variable", "$((1 + 2)):variable"},
		// Lines pasted: a command in each, and comments.
		"mycmd file\nnocmd -x # it's file\n#x\nmycmd": {"mycmd:command", "file:path", "nocmd:unknown",
			"-x:option", "# it's file:comment", "#x:comment", "mycmd:command"},
		"mycmd a#b |\n  nocmd": {"mycmd:command", "|:separator", "nocmd:unknown"},
		"mycmd '#a' \\#b":      {"mycmd:command", "'#a':singleQuote", `\#:escape`},
		// Reserved words where a command is.
		"for f in file; do mycmd $f; done": {"for:builtin", "file:path", ";:separator", "do:builtin",
			"mycmd:command", ";:separator", "done:builtin", "$f:variable"},
		"if ! nocmd; then mycmd done; else { mycmd; }; fi": {"if:builtin", "!:builtin", "nocmd:unknown",
			";:separator", "then:builtin", "mycmd:command", ";:separator", "else:builtin", "{:builtin",
			"mycmd:command", ";:separator", "}:builtin", ";:separator", "fi:builtin"},
		"while mycmd\ndo x=1\ndone": {"while:builtin", "mycmd:command", "do:builtin", "x=:assignment",
			"done:builtin"},
	} {
		if got := kinds(line, env); !reflect.DeepEqual(got, want) {
			t.Errorf("%q:\n got %q\nwant %q", line, got, want)
		}
	}
}

// The spans of the lines of the buffer: after the prompt in the first.
func TestCommandLineSpans(t *testing.T) {
	env := testEnv(t)
	groups := DefaultCommandLineHighlights()
	groups["option"] = ""
	got := commandLineSpans([]string{`% mycmd -m "a`, `b" file`}, 10, 3, env, groups)
	want := []lineSpan{
		{Lnum: 10, Col: 3, Length: 5, Group: "Function", Name: "GodaTermShellCommandLine_command", Priority: 40},
		{Lnum: 2 + 9, Col: 4, Length: 4, Group: "Underlined", Name: "GodaTermShellCommandLine_path", Priority: 40},
		{Lnum: 10, Col: 12, Length: 2, Group: "String", Name: "GodaTermShellCommandLine_doubleQuote", Priority: 50},
		{Lnum: 11, Col: 1, Length: 2, Group: "String", Name: "GodaTermShellCommandLine_doubleQuote", Priority: 50},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	// None: a List for Vim ("[]"), not null (E1098 in its "for").
	for _, lines := range [][]string{nil, {"%"}, {"% "}, {"% ", ""}} {
		b, err := json.Marshal(commandLineSpans(lines, 1, 3, env, groups))
		if err != nil || string(b) != "[]" {
			t.Errorf("%q: %s %v", lines, b, err)
		}
	}
}

func TestWordAt(t *testing.T) {
	type pos struct {
		start   int
		command string
		arg     int
		ok      bool
	}
	for input, want := range map[string]pos{
		"":                   {0, "", 0, true},
		"  ":                 {2, "", 0, true},
		"vi":                 {0, "", 0, true},
		"ls ":                {3, "ls", 1, true},
		"ls fo":              {3, "ls", 1, true},
		"ls; vi":             {4, "", 0, true},
		"ls;vi":              {3, "", 0, true},
		"ls | vi":            {5, "", 0, true},
		"ls && ":             {6, "", 0, true},
		"ls || ":             {6, "", 0, true},
		"{ vi":               {2, "", 0, true},
		"! vi":               {2, "", 0, true},
		"if vi":              {3, "", 0, true},
		"if true; then vi":   {14, "", 0, true},
		"for i in a; do vi":  {15, "", 0, true},
		"for vi":             {4, "", 0, false},
		"while ":             {6, "", 0, true},
		"time vi":            {5, "", 0, true},
		"command vi":         {8, "", 0, true},
		"command vimcall to": {16, "vimcall", 1, true},
		"sudo -u root vi":    {13, "", 0, true},
		"sudo -u ro":         {8, "", 0, false},
		"a=1 vi":             {4, "", 0, true},
		"a=1 vimcall x go":   {14, "vimcall", 2, true},
		"vimcall goda#ex":    {8, "vimcall", 1, true},
		"vim dir/fo":         {4, "vim", 1, true},
		"echo then ":         {10, "echo", 2, true},
		"echo a b c":         {9, "echo", 3, true},
		"echo -n ":           {8, "echo", 2, true},
		"ls > ou":            {5, "", 0, false},
		"ls >ou":             {4, "", 0, false},
		"ls > out ":          {9, "ls", 1, true},
		"ls > out; vi":       {10, "", 0, true},
		"echo 'a; ":          {5, "", 0, false},
		"echo $HO":           {5, "", 0, false},
		"ls # x ":            {7, "", 0, false},
		"(vi":                {1, "", 0, true},
		"(cd a; cat fo":      {11, "cat", 1, true},
		"(a) | vi":           {6, "", 0, true},
		"a |& vi":            {5, "", 0, true},
		"a &> ou":            {5, "", 0, false},
		"a&>o ":              {5, "a", 1, true},
		"a <<E fo":           {6, "a", 1, true},
		"a <<E\nvi":          {8, "", 0, false},
		"a <<E\n":            {6, "", 0, false},
		"a <<E\nb\nE":        {9, "", 0, false},
		"a <<E\nb\nE\nvi":    {10, "", 0, true},
		"a <<E\nb\nE\n":      {10, "", 0, true},
		"a <<< fo":           {6, "", 0, false},
		"ls\nvi":             {3, "", 0, true},
		"git commit -m x ":   {16, "git", 4, true},
	} {
		if s, c, a, ok := WordAt(input); (pos{s, c, a, ok}) != want {
			t.Errorf("%q: %d %q %d %v, want %+v", input, s, c, a, ok, want)
		}
	}
}
