package shell

import (
	"testing"

	"github.com/Shougo/goda-term.vim/term"
)

func TestNewParams(t *testing.T) {
	in := New(Params{
		Prompt:  ">",
		Aliases: map[string]string{"ls": "ls --color"},
	}).New().(*instance)
	p, err := in.params(term.Args{Params: term.Params{
		"shellHistoryMax": 10000,
		"aliases":         map[string]any{"ll": "ls -l"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// The zero fields are the defaults.
	if p.Prompt != ">" || p.ShellHistoryMax != 10000 || p.PromptPattern != "% " || len(p.Aliases) != 2 {
		t.Errorf("params %+v", p)
	}
	// The uiParams of a session do not change those of New.
	if len(in.p.Aliases) != 1 {
		t.Errorf("New's params changed: %v", in.p.Aliases)
	}
	// An instance without New's params has the defaults.
	if p, err := (&instance{}).params(term.Args{}); err != nil || p.Prompt != "%" {
		t.Errorf("the defaults %+v %v", p.Prompt, err)
	}
}
