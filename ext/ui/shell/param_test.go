package shell

import (
	"errors"
	"slices"
	"testing"
)

// The expansions of variables: the words are those of bash 5.2 (but the
// spaces of a value do not split it, and its globs are characters, as in
// zsh).
func TestParam(t *testing.T) {
	env := map[string]string{"x": "/a/b/c.tar.gz", "h": "hello", "j": "あいう", "e": "", "s": "a b", "m": "aXbXc", "p": "*", "n": "2", "r": "a-h"}
	getenv := func(name string) (string, bool) { v, ok := env[name]; return v, ok }
	subst := func(s string) (string, error) { return s + "\n", nil }
	for in, want := range map[string][]string{
		"${u:-d} ${e:-d} ${e-d} ${h:-d}":                   {"d", "d", "hello"},
		`"${e-d}" ${u-} "${u:-}"`:                          {"", ""},
		"${h:+y}${e:+n}${u:+n} ${e+y}":                     {"y", "y"},
		`${u:-a b} "${u:-a  b}" ${u:-"a b"c} ${u:-$s}`:     {"a b", "a  b", "a bc", "a b"},
		`${u:-""} ${u:-''}`:                                {"", ""},
		`${u:-${v:-$h}} ${u:-$(cmd)} ${u:-$((1 + 1))}`:     {"hello", "cmd", "2"},
		`"${u:-it's}" "${u:-"q"}" "${u:-a\}b}" ${u:-a\}b}`: {"it's", "q", "a}b", "a}b"},
		"${u:-~/d} ${u:-~}":                                {"~/d", "~"},
		"${x##*/} ${x#*/} ${x%.*} ${x%%.*} ${x%/*}":        {"c.tar.gz", "a/b/c.tar.gz", "/a/b/c.tar", "/a/b/c", "/a/b"},
		`"${x##*/}.bak" ${x%.zip} ${x#/a}`:                 {"c.tar.gz.bak", "/a/b/c.tar.gz", "/b/c.tar.gz"},
		`"${h#'he'}" "${h#"he"}" ${h#h?} ${h#[a-h]}`:       {"llo", "llo", "llo", "ello"},
		`${h#[!h]} ${h%[[:lower:]]} ${h#*} ${h##*}x`:       {"hello", "hell", "hello", "x"},
		// (A value is no pattern, as in zsh.)
		`${h#$p} ${h##$p} ${h/$p/x} ${h##$(h*)} ${h##${u:-h*}}x`: {"hello", "hello", "hello", "hello", "x"},
		`${h//[$r]/x} ${h//[a-h]/x} ${h//["a-h"]/x}`:             {"xello", "xxllo", "xello"},
		`${h#[$h]} ${h#[${h}x]} ${h#"["$h]}`:                     {"ello", "ello", "hello"},
		`${h#"$p"} ${h#\*}`:                                      {"hello", "hello"},
		"${m/X/-} ${m//X/-} ${m/#a/Z} ${m/%c/Z} ${m/X}":          {"a-bXc", "a-b-c", "ZXbXc", "aXbXZ", "abXc"},
		`${m//X} ${m//[XY]/'/ '} ${x//\//:} ${m/b*/}`:            {"abc", "a/ b/ c", ":a:b:c.tar.gz", "aX"},
		"${h:1} ${h:1:2} ${h: -2} ${h:0:-1} ${h:10}x":            {"ello", "el", "lo", "hell", "x"},
		"${h:n} ${h:$n:1} ${h:(1+1):n} ${h:n>1?1:2:1}":           {"llo", "l", "ll", "e"},
		"${#h} ${#j} ${#u} ${j:1:1} ${j#?} $((${#h} * 2))":       {"5", "3", "0", "い", "いう", "10"},
		"${h^} ${h^^} ${m,,} ${m,}":                              {"Hello", "HELLO", "axbxc", "aXbXc"},
		"$(($(cmd)))x":                                           {"0x"},
		"a${h%o}b":                                               {"ahellb"},
	} {
		// (No home directory: "~" is itself.)
		env["HOME"] = ""
		p, err := parseCommandLine(t.TempDir(), "p "+in, getenv, subst)
		if err != nil || !slices.Equal(p.args[1:], want) {
			t.Errorf("%s: %q %v, want %q", in, p.args, err, want)
		}
		if _, err := parseScript("p " + in); err != nil {
			t.Errorf("parseScript(%q): %v", in, err)
		}
	}
	env["HOME"] = "/home/me"
	p, err := parseCommandLine(t.TempDir(), `A=${x##*/} B="${u:-a b}" p ${u:-~/d} "${u:-~/d}"`, getenv, subst)
	if err != nil || p.env["A"] != "c.tar.gz" || p.env["B"] != "a b" || !slices.Equal(p.args, []string{"p", "/home/me/d", "~/d"}) {
		t.Errorf("%q %q %v", p.env, p.args, err)
	}
	for in, want := range map[string]string{
		"${u:?no u}": "u: no u", "${e:?}": "e: parameter null or not set", "${u?}": "u: parameter null or not set",
	} {
		_, err := parseCommandLine(t.TempDir(), "p "+in, getenv, subst)
		if !errors.Is(err, errParamUnset) || err.Error() != want {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
	if p, err := parseCommandLine(t.TempDir(), "p ${e?} ${h:?no}", getenv, subst); err != nil || !slices.Equal(p.args, []string{"p", "hello"}) {
		t.Errorf("%q %v", p.args, err)
	}
	if _, err := parseCommandLine(t.TempDir(), "p ${h:3:-4}", getenv, subst); err == nil {
		t.Error("${h:3:-4}: no error")
	}
	// Not closed, it goes on in the next line.
	for _, in := range []string{"p ${h:-", `p "${h:-a`, "p ${h:-'}", "p ${h%"} {
		if !incomplete(in) {
			t.Errorf("incomplete(%q): false", in)
		}
	}
}
