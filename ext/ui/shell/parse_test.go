package shell

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

func TestSplitArgs(t *testing.T) {
	for in, want := range map[string][]string{
		"ls -la":                   {"ls", "-la"},
		`echo "Hello World"`:       {"echo", "Hello World"},
		"echo 'Hello World'":       {"echo", "Hello World"},
		"  ls    -la   ":           {"ls", "-la"},
		"":                         nil,
		`echo "foo\"bar"`:          {"echo", `foo"bar`},
		`echo 'don'\''t'`:          {"echo", "don't"},
		`echo 'a\b' 'c\'`:          {"echo", `a\b`, `c\`},
		`echo "foo'bar" 'baz"qux'`: {"echo", "foo'bar", `baz"qux`},
		`echo "\\"`:                {"echo", `\`},
		`echo "\\\\"`:              {"echo", `\\`},
		`echo foo\ bar`:            {"echo", "foo bar"},
		// In double quotes, a backslash is one but before what it escapes.
		`grep "\.go$\|\bx\d" "a\` + "`" + `"`:     {"grep", `\.go$\|\bx\d`, "a`"},
		"echo \"a\\\nb\"":                         {"echo", "ab"},
		`cmd "arg with \"quotes\"" 'single'\''s'`: {"cmd", `arg with "quotes"`, "single's"},
		`echo "" ''`:                              {"echo", "", ""},
		// A line continuation is no character, and no empty word.
		"gh pr create \\\n  --base main \\\n  --title x": {"gh", "pr", "create", "--base", "main", "--title", "x"},
		"echo ab\\\ncd": {"echo", "abcd"},
		"echo a \\\n":   {"echo", "a"},
		"echo \\\nb":    {"echo", "b"},
	} {
		got, err := splitArgs(in)
		if err != nil || len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q %v, want %q", in, got, err, want)
		}
	}
	// (In single quotes, a backslash is a character, as in a POSIX shell:
	// 'a\'b' is 'a\' and b with a quote not closed.)
	for _, in := range []string{`echo "unclosed`, `echo "foo\`, "echo 'unclosed", `echo 'foo\`, `echo 'a\'b'`} {
		if _, err := splitArgs(in); err == nil {
			t.Errorf("%s: no error", in)
		}
	}
}

func TestParseCommandLine(t *testing.T) {
	tmp := t.TempDir()
	env := map[string]string{"HOGE": "world", "HOME": tmp}
	getenv := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	for _, tc := range []struct {
		in   string
		env  map[string]string
		args []string
	}{
		{"arg1 arg2", map[string]string{}, []string{"arg1", "arg2"}},
		{"FOO=bar echo file.txt", map[string]string{"FOO": "bar"}, []string{"echo", "file.txt"}},
		{`$BAZ="qux quux" cmd --opt`, map[string]string{"BAZ": "qux quux"}, []string{"cmd", "--opt"}},
		{`FOO=foo\ bar run`, map[string]string{"FOO": "foo bar"}, []string{"run"}},
		{"A=1 B=2 -- cmd", map[string]string{"A": "1", "B": "2"}, []string{"--", "cmd"}},
		// Values expanded as a shell does, without globs or splitting.
		{"A=$HOGE/x cmd", map[string]string{"A": "world/x"}, []string{"cmd"}},
		{`A="$HOGE y" cmd`, map[string]string{"A": "world y"}, []string{"cmd"}},
		{`A='$HOGE' cmd`, map[string]string{"A": "$HOGE"}, []string{"cmd"}},
		{"A=~/x:~/y cmd", map[string]string{"A": tmp + "/x:" + tmp + "/y"}, []string{"cmd"}},
		{`A=a~ B="~" C=~user cmd`, map[string]string{"A": "a~", "B": "~", "C": "~user"}, []string{"cmd"}},
		{"A=1 B=${A}2 cmd", map[string]string{"A": "1", "B": "12"}, []string{"cmd"}},
		{"A=*.txt cmd", map[string]string{"A": "*.txt"}, []string{"cmd"}},
		// An empty value: the next word is the command.
		{"A= cmd arg", map[string]string{"A": ""}, []string{"cmd", "arg"}},
		{`A=x\\ cmd`, map[string]string{"A": `x\`}, []string{"cmd"}},
		// Escaped, a character: not expanded.
		{`echo \$HOGE "\$HOGE" \${HOGE}`, map[string]string{}, []string{"echo", "$HOGE", "$HOGE", "${HOGE}"}},
		{`A=\$HOGE B="a\$HOGE" cmd`, map[string]string{"A": "$HOGE", "B": "a$HOGE"}, []string{"cmd"}},
		{`echo \~/x "~/x" '~'`, map[string]string{}, []string{"echo", "~/x", "~/x", "~"}},
		{`A=\~/x cmd`, map[string]string{"A": "~/x"}, []string{"cmd"}},
		{"echo $HOGE", map[string]string{}, []string{"echo", "world"}},
		{`echo "${HOGE}"`, map[string]string{}, []string{"echo", "world"}},
		{"echo '$HOGE'", map[string]string{}, []string{"echo", "$HOGE"}},
		{"echo foo$HOGEbar", map[string]string{}, []string{"echo", "fooworldbar"}},
		{"HOGE=here echo $HOGE", map[string]string{"HOGE": "here"}, []string{"echo", "here"}},
		{"echo ~/file.txt", map[string]string{}, []string{"echo", tmp + "/file.txt"}},
		{"echo ${bad!name} $", map[string]string{}, []string{"echo", "${bad!name}", "$"}},
	} {
		p, err := parseCommandLine(t.TempDir(), tc.in, getenv, nil)
		if err != nil || !reflect.DeepEqual(p.env, tc.env) || !reflect.DeepEqual(p.args, tc.args) {
			t.Errorf("%s: %q %q %v", tc.in, p.env, p.args, err)
		}
	}
	// Globs, relative to the directory.
	for _, f := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(tmp, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := parseCommandLine(tmp, "ls *.txt nomatch*", getenv, nil)
	if err != nil {
		t.Fatal(err)
	}
	files := slices.Sorted(slices.Values(p.args[1:3]))
	if p.args[0] != "ls" || !slices.Equal(files, []string{"a.txt", "b.txt"}) || p.args[3] != "nomatch*" {
		t.Errorf("glob: %q", p.args)
	}
	// Quoted or escaped, a character of a glob is that character; with an
	// unquoted one, it is matched as itself.
	if err := os.WriteFile(filepath.Join(tmp, "[x].txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string][]string{
		`ls "*.txt"`:    {"ls", "*.txt"},
		`ls '*.txt'`:    {"ls", "*.txt"},
		`ls \*.txt`:     {"ls", "*.txt"},
		`ls a"?".txt`:   {"ls", "a?.txt"},
		`ls "[x]"*`:     {"ls", "[x].txt"},
		`ls \[x\].tx?`:  {"ls", "[x].txt"},
		`ls [ab].txt`:   {"ls", "a.txt", "b.txt"},
		`ls "[ab]".txt`: {"ls", "[ab].txt"},
	} {
		p, err := parseCommandLine(tmp, in, getenv, nil)
		if err != nil || !slices.Equal(p.args, want) {
			t.Errorf("%s: %q %v", in, p.args, err)
		}
	}
	// The value of a variable is no glob, as in zsh; what is typed around it is.
	env["g"], env["c"], env["x"] = "*.txt", "[ab]", "[x]"
	for in, want := range map[string][]string{
		`ls $g ${g} "$g" x$g`:                 {"ls", "*.txt", "*.txt", "*.txt", "x*.txt"},
		`ls $c.txt ${g%.txt} ${g#x}`:          {"ls", "[ab].txt", "*", "*.txt"},
		`ls $x* ${x}.tx?`:                     {"ls", "[x].txt", "[x].txt"},
		`ls $c*`:                              {"ls", "[ab]*"},
		`ls ${u:-[ab].txt} ${g:+b*}`:          {"ls", "a.txt", "b.txt", "b.txt"},
		`ls ${u:-$g} ${u:-"*.txt"} ${u:-$x*}`: {"ls", "*.txt", "*.txt", "[x].txt"},
	} {
		p, err := parseCommandLine(tmp, in, getenv, nil)
		if err != nil || !slices.Equal(p.args, want) {
			t.Errorf("%s: %q %v, want %q", in, p.args, err, want)
		}
	}
	// "~" is the home directory alone or before "/", typed as it is.
	env["TILDE"] = "~"
	for in, want := range map[string][]string{
		"ls ~ ~/x":            {"ls", tmp, tmp + "/x"},
		"ls ~x ~~ $TILDE":     {"ls", "~x", "~~", "~"},
		`ls "$TILDE"/x "~/x"`: {"ls", "~/x", "~/x"},
	} {
		p, err := parseCommandLine(tmp, in, getenv, nil)
		if err != nil || !slices.Equal(p.args, want) {
			t.Errorf("%s: %q %v, want %q", in, p.args, err, want)
		}
	}
	// A directory with a character of a glob in its name.
	dir := filepath.Join(tmp, "d[1]")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "c.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if p, err := parseCommandLine(dir, "ls *.txt", getenv, nil); err != nil || !slices.Equal(p.args, []string{"ls", "c.txt"}) {
		t.Errorf("in %s: %q %v", dir, p.args, err)
	}
}

// The globs match the files that those of a shell do: "rm *" is not for
// the hidden ones, nor "rm [!a]*" for those that start with "a".
func TestGlobShell(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"a", "b", "-rf", ".hidden", "sub/c", "sub/.d", ".git/config"} {
		f = filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	getenv := func(string) (string, bool) { return "", false }
	// Typed with "/" on Windows too: an unquoted backslash is an escape.
	slash := filepath.ToSlash(dir)
	for in, want := range map[string][]string{
		"*":              {"-rf", "a", "b", "sub"},
		"?":              {"a", "b"},
		".h*":            {".hidden"},
		"[.]h*":          {"[.]h*"},
		"[!a]":           {"b"},
		"[^a]":           {"b"},
		"*/":             {"sub/"},
		"./*":            {"./-rf", "./a", "./b", "./sub"},
		"*/*":            {"sub/c"},
		"sub/.*":         {"sub/.d"},
		"a/*/":           {"a/*/"},
		slash + "/*":     {slash + "/-rf", slash + "/a", slash + "/b", slash + "/sub"},
		slash + "/*/":    {slash + "/sub/"},
		"../*/[!a]":      {"b"},
		"nothing[!a]*/":  {"nothing[!a]*/"},
		".git/con[!a]*g": {".git/config"},
	} {
		p, err := parseCommandLine(dir, "ls "+in, getenv, nil)
		for i, a := range p.args {
			p.args[i] = filepath.ToSlash(a)
		}
		if err != nil || !slices.Equal(p.args[1:], want) {
			t.Errorf("%s: %q %v, want %q", in, p.args[1:], err, want)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, `x\y1`), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if p, err := parseCommandLine(dir, `ls 'x\y'*`, getenv, nil); err != nil || !slices.Equal(p.args[1:], []string{`x\y1`}) {
		t.Errorf("a backslash: %q %v", p.args, err)
	}
}

// A command line goes on in the next line when a quote is not closed or it
// ends with a backslash; a new line out of quotes is a second command.
func TestIncomplete(t *testing.T) {
	for in, want := range map[string]bool{
		`echo "a`:                 true,
		"echo 'a":                 true,
		`echo a\`:                 true,
		"echo \"a\nb\"":           false,
		"echo \"a\nb":             true,
		"echo a \\\nb":            false,
		"echo a":                  false,
		`echo "a\"`:               true,
		"git tag -m \"x\n\n- y\"": false,
		"ls |":                    true,
		"ls | grep go":            false,
		"ls '|'":                  false,
		`echo 'a\'`:               false,
		`echo 'a\'b'`:             true,
		`echo 'a\' &&`:            true,
	} {
		if got := incomplete(in); got != want {
			t.Errorf("incomplete(%q) = %v, want %v", in, got, want)
		}
	}
	got, err := splitArgs("git tag -a v0.2.0 -m \"ng v0.2.0\n\n- Start faster\"")
	if want := []string{"git", "tag", "-a", "v0.2.0", "-m", "ng v0.2.0\n\n- Start faster"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("several lines: %q %v, want %q", got, err, want)
	}
	if got, err := splitArgs("echo a \\\nb"); err != nil || !slices.Equal(got, []string{"echo", "a", "b"}) {
		t.Errorf("backslash at the end: %q %v", got, err)
	}
	if _, err := splitArgs("echo 1\necho 2"); !errors.Is(err, errSeveralLines) {
		t.Errorf("two commands: %v", err)
	}
}

// listItem is a command of a command line, and the operator before it
// ("" for the first one, "&&", "||" or ";").
type listItem struct{ line, op string }

// splitList is the simple commands of the command line input.
func splitList(input string) ([]listItem, error) {
	l, err := parseScript(input)
	if err != nil {
		return nil, err
	}
	var items []listItem
	for i, ao := range l.items {
		for k, p := range ao.pipes {
			op := ""
			if k > 0 {
				op = ao.ops[k-1]
			} else if i > 0 {
				op = ";"
			}
			items = append(items, listItem{p.cmd.(*simpleNode).line, op})
		}
	}
	return items, nil
}

func TestSplitList(t *testing.T) {
	for in, want := range map[string][]listItem{
		"go get x@v1 && go mod tidy": {{"go get x@v1", ""}, {"go mod tidy", "&&"}},
		"a || b; c":                  {{"a", ""}, {"b", "||"}, {"c", ";"}},
		"a;":                         {{"a", ""}},
		`echo "a && b" 'c; d' e\;f`:  {{`echo "a && b" 'c; d' e\;f`, ""}},
		"a 2>&1 | b":                 {{"a 2>&1 | b", ""}},
		"a &&\n  b":                  {{"a", ""}, {"b", "&&"}},
		"a&&b":                       {{"a", ""}, {"b", "&&"}},
		`echo 'a\' && ls`:            {{`echo 'a\'`, ""}, {"ls", "&&"}},
		// Lines pasted: one after another, with their comments.
		"git fetch x y:y --force\ngit switch y\ngit log --oneline -2    # 9ab9677, then 8cf5599\n": {
			{"git fetch x y:y --force", ""}, {"git switch y", ";"}, {"git log --oneline -2", ";"}},
		"# first\n\na\n  # second\nb # c\n": {{"a", ""}, {"b", ";"}},
		"a;\nb":                             {{"a", ""}, {"b", ";"}},
		"a ||\n\nb":                         {{"a", ""}, {"b", "||"}},
		"a |\n  b\nc":                       {{"a | b", ""}, {"c", ";"}},
		"a | # it's\nb":                     {{"a | b", ""}},
		"echo a#b '#c' \"d\n#e\" \\#f":      {{"echo a#b '#c' \"d\n#e\" \\#f", ""}},
		"echo a \\\nb\nc":                   {{"echo a b", ""}, {"c", ";"}},
		"a;#b":                              {{"a", ""}},
		"# only":                            nil,
	} {
		if got, err := splitList(in); err != nil || !slices.Equal(got, want) {
			t.Errorf("splitList(%q) = %q %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"&& a", "a && && b", "; a"} {
		if _, err := splitList(in); !errors.Is(err, errEmptyCommand) {
			t.Errorf("splitList(%q): %v", in, err)
		}
	}
	if _, err := splitList(`a && "b`); !errors.Is(err, errUnclosedQuote) {
		t.Errorf("unclosed: %v", err)
	}
	for in, want := range map[string]bool{
		"a &&": true, "a ||  ": true, "a && b": false, "a;": false, `a && "b`: true,
		"a && b \\": true, "a && b\nc": false, "a\nb &&": true, "a # it's": false, "a\nb |": true,
	} {
		if got := incomplete(in); got != want {
			t.Errorf("incomplete(%q) = %v, want %v", in, got, want)
		}
	}
}

// The command line after "time": as it is typed (its quotes and
// redirections), or its words.
func TestTimedLine(t *testing.T) {
	for _, c := range []struct {
		line string
		args []string
		want string
	}{
		{`time echo 'a  b' > f`, []string{"echo", "a  b"}, `echo 'a  b' > f`},
		{"  time\tls", []string{"ls"}, "ls"},
		// Not typed so (an alias, say): its words.
		{"t ls -l", []string{"ls", "-l"}, "ls -l"},
	} {
		if got := timedLine(c.line, c.args); got != c.want {
			t.Errorf("timedLine(%q) = %q, want %q", c.line, got, c.want)
		}
	}
}

// An empty variable out of quotes is no word, and a variable is one word, as
// in zsh (the words are those of zsh 5.9).
func TestEmptyVariables(t *testing.T) {
	env := map[string]string{"e": "", "s": "a b", "sp": " "}
	getenv := func(name string) (string, bool) { v, ok := env[name]; return v, ok }
	subst := func(s string) (string, error) { return map[string]string{"xy": "x y", "sp": " x "}[s], nil }
	for in, want := range map[string][]string{
		"p a $e b":          {"p", "a", "b"},
		"p $e":              {"p"},
		"p a $nosuch b":     {"p", "a", "b"},
		`p a "$e" b`:        {"p", "a", "", "b"},
		"p a $e$e b":        {"p", "a", "b"},
		"p a x$e b":         {"p", "a", "x", "b"},
		`p a $e"" b`:        {"p", "a", "", "b"},
		"p a ''$e b":        {"p", "a", "", "b"},
		"p a ${e} b":        {"p", "a", "b"},
		"p $s":              {"p", "a b"},
		"p a $sp b":         {"p", "a", " ", "b"},
		"p a $(no)$e b":     {"p", "a", "b"},
		`p a "$(no)" b`:     {"p", "a", "", "b"},
		"p a $e$(xy)$e b":   {"p", "a", "x", "y", "b"},
		"p a $e$(sp)$e b":   {"p", "a", "x", "b"},
		"p --o=$e":          {"p", "--o="},
		"$e p a":            {"p", "a"},
		"p '' \"\" a\\\n b": {"p", "", "", "a", "b"},
	} {
		p, err := parseCommandLine(t.TempDir(), in, getenv, subst)
		if err != nil || !slices.Equal(p.args, want) {
			t.Errorf("%s: %q %v, want %q", in, p.args, err, want)
		}
	}
	// No file, not the directory.
	if _, err := parseCommandLine(t.TempDir(), "p > $e", getenv, subst); !errors.Is(err, errAmbiguous) {
		t.Errorf("> $e: %v, want errAmbiguous", err)
	}
}
