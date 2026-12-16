# goda-term-ui-shell.vim

The UI `shell` of [goda-term.vim](https://github.com/Shougo/goda-term.vim):
a buffer with a prompt; each command line runs in a pseudo terminal, and
its output (with its colors, and the images of the kitty graphics
protocol) is written in the buffer (ddt-ui-shell).

## Requirements

- [goda-term.vim](https://github.com/Shougo/goda-term.vim)

## Usage

Add it to the configuration of goda-term.vim:

```go
import "github.com/Shougo/goda-term-ui-shell.vim/ext/ui/shell"

b.AddUI(shell.New(shell.Params{}))
```

The params given to New are those of the binary, over the defaults (a zero
field is the default); the uiParams of the options go over them:

```go
b.AddUI(shell.New(shell.Params{
	Aliases:         map[string]string{"ls": "ls --color"},
	ShellHistoryMax: 10000,
}))
```

Then:

```vim
call goda_term#start(#{name: 'shell', ui: 'shell'})
```

See `:help goda-term-ui-shell`.
