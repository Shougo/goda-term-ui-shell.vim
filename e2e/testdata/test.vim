" The end-to-end scenario: the UI shell in a real Vim or Neovim. Failures go
" to $GODA_TERM_RESULT; it says "ok" at the end.

set nocompatible
set encoding=utf-8
set nomore
syntax on
let s:errors = []
let s:result = $GODA_TERM_RESULT

execute 'set runtimepath^=' . fnameescape($GODA_VIM_DIR)
execute 'set runtimepath^=' . fnameescape($GODA_TERM_DIR)
execute 'set runtimepath^=' . fnameescape($GODA_TERM_UI_DIR)
let g:goda_term#binary = $GODA_TERM_BINARY
" goda-term sets it.
let $EDITOR = ''

" The highlights of the command line in line {lnum}: [col, length, group].
function! s:cl_highlights(lnum) abort
  if has('nvim')
    let ns = nvim_get_namespaces()['goda-term-ui-shell-command-line']
    return nvim_buf_get_extmarks(0, ns, [a:lnum - 1, 0], [a:lnum - 1, -1], #{details: v:true})
          \ ->map({ _, m -> [m[2] + 1, m[3].end_col - m[2], m[3].hl_group] })
          \ ->sort({ a, b -> a[0] - b[0] })
  endif
  return prop_list(a:lnum)
        \ ->filter({ _, p -> p.type =~# '^GodaTermShellCommandLine' })
        \ ->map({ _, p -> [p.col, p.length, prop_type_get(p.type, #{bufnr: bufnr('%')}).highlight] })
        \ ->sort({ a, b -> a[0] - b[0] })
endfunction

function! s:check(name, got, want) abort
  if a:got !=# a:want
    call add(s:errors, printf('%s: got %s, want %s', a:name, string(a:got), string(a:want)))
  endif
endfunction

" Wait for {cond} (an expression) to be true, 5 seconds at most: the job
" writes when it gets to it.
function! s:wait(cond, bufnr = bufnr('%')) abort
  for _ in range(250)
    if eval(a:cond)
      return v:true
    endif
    if has('nvim') || getbufvar(a:bufnr, '&buftype') !=# 'terminal'
      sleep 20m
    else
      call term_wait(a:bufnr, 20)
    endif
  endfor
  let lines = getbufvar(a:bufnr, '&buftype') ==# 'terminal' ? s:lines('') : getbufline(a:bufnr, 1, '$')
  " (Is the job of the terminal running?)
  let job = has('nvim') ? getbufvar(a:bufnr, 'terminal_job_id', -1) : -1
  let status = job > 0 ? ' job ' . job . ' ' . string(jobwait([job], 0)) : ''
  " (And the last messages: an error of the command line.)
  let msgs = split(execute('messages'), "\n")
  let msgs = msgs[max([0, len(msgs) - 5]) :]
  call add(s:errors, 'timed out: ' . a:cond . ' ' . string(lines) . status
        \ . ' messages: ' . string(msgs))
  return v:false
endfunction

" The lines of the job: Vim shows them in the buffer in Terminal-Job mode
" only (its screen has them meanwhile).
function! s:lines(pattern) abort
  if has('nvim')
    let lines = getbufline(s:buf, 1, '$')
  else
    let lines = map(range(1, term_getsize(s:buf)[0]), {_, r -> term_getline(s:buf, r)})
  endif
  return filter(lines, {_, l -> l =~# a:pattern})
endfunction

" Vim: the buffer as the job's screen is.
function! s:refresh() abort
  if !has('nvim') && bufnr('%') == s:buf
    call feedkeys("\<C-\>\<C-n>i\<C-\>\<C-n>", 'xt')
  endif
endfunction

" The error messages since the last call.
function! s:errmsgs() abort
  let msgs = split(execute('messages'), "\n")
  let new = msgs[get(s:, 'nmsgs', 0) :]
  let s:nmsgs = len(msgs)
  return join(new, "\n")
endfunction

" The UI shell: its buffer with the prompts, and the output of the commands.
function! s:shell() abort
  let history = tempname()
  let dir = resolve(fnamemodify(tempname(), ':p'))
  call mkdir(dir, 'p')
  highlight TestRed ctermfg=1 guifg=Red
  highlight TestBold cterm=bold gui=bold ctermfg=2 guifg=Green
  " The options of the UI, given to every start of "sh".
  let s:sh = #{uiParams: #{shell: #{
        \ shellHistoryPath: history,
        \ aliases: #{greet: 'echo aliased', shout: 'tr a-z A-Z | cut -c'},
        \ ansiColorHighlights: #{fgs: repeat(['TestRed'], 16), bold: 'TestBold'},
        \ userPrompt: 'get(g:, "test_user_prompt", "| user")',
        \ noSaveHistoryCommands: ['history'],
        \ }}}
  enew
  call goda_term#start(extend(#{name: 'sh', ui: 'shell'}, s:sh))
  let s:buf = bufnr('%')
  call s:check('shell filetype', &filetype, 'goda-term-shell')
  call s:check('shell prompt', getline(1, '$'), ['| user', '% '])
  call s:check('shell variables', [b:goda_term_name, t:goda_term_ui_shell_last_name], ['sh', 'sh'])
  " The prompt deleted comes back highlighted, as by an undo.
  call s:check('prompt highlight', s:highlights(line('$')), [[1, 1, 'Identifier', 1]])
  call setline('$', 'x')
  call cursor('$', 1)
  call goda_term#ui#shell#_check_prompt()
  stopinsert
  call s:check('prompt back', [getline('$'), s:highlights(line('$'))],
        \ ['% ', [[1, 1, 'Identifier', 1]]])
  " (Its own undo block.)
  let &undolevels = &undolevels
  normal! 0D
  silent undo
  doautocmd TextChanged
  call s:check('prompt undone', [getline('$'), s:highlights(line('$'))],
        \ ['% ', [[1, 1, 'Identifier', 1]]])

  " The user prompt drawn again (as a job of it ended): its lines change,
  " the command line typed and the cursor in it stay.
  call setline('$', '% echo typed')
  call cursor('$', 8)
  let g:test_user_prompt = "| one\n| two"
  call goda_term#ui#shell#redraw_user_prompt()
  call s:check('user prompt redrawn', [getline(1, '$'), b:goda_term_ui_shell_prompt_lnum,
        \ line('.'), col('.')], [['| one', '| two', '% echo typed'], 3, 3, 8])
  call s:check('user prompt highlight', [s:highlights(1), s:highlights(2)],
        \ [[[1, 5, 'Special', 1]], [[1, 5, 'Special', 1]]])
  let tick = b:changedtick
  call goda_term#ui#shell#redraw_user_prompt(s:buf)
  call s:check('user prompt the same', b:changedtick, tick)
  unlet g:test_user_prompt
  call goda_term#ui#shell#redraw_user_prompt()
  call s:check('user prompt back', [getline(1, '$'), b:goda_term_ui_shell_prompt_lnum, line('.')],
        \ [['| user', '% echo typed'], 2, 2])
  " Evaluated again when the buffer is entered (changed outside meanwhile).
  let g:test_user_prompt = '| entered'
  enew
  execute 'buffer' s:buf
  call s:check('user prompt entered', [getline(1, '$'), b:goda_term_ui_shell_prompt_lnum],
        \ [['| entered', '% echo typed'], 2])
  unlet g:test_user_prompt
  call goda_term#ui#shell#redraw_user_prompt()
  call setline('$', '% ')

  if has('win32')
    " A command in ConPTY, and its output.
    call goda_term#ui#do_action('send', #{str: 'cmd /c echo hello'})
    call s:wait('index(getline(1, "$"), "hello") >= 0 && getline("$") ==# "% "')
    " Pipes in the pseudo console.
    call goda_term#ui#do_action('send', #{str: 'cmd /c "echo apple& echo banana" | findstr ban'})
    call s:wait('index(getline(1, "$"), "banana") >= 0 && getline("$") ==# "% "')
    call s:check('pipe on MS-Windows', index(getline(1, '$'), 'apple'), -1)
    " Redirections: the output to a file, not to the buffer.
    let file = tempname()
    call goda_term#ui#do_action('send', #{str: 'cmd /c echo to-file > ' . fnamemodify(file, ':gs?\\?/?')})
    call s:wait('getline("$") ==# "% " && filereadable(' . string(file) . ')'
          \ . ' && join(readfile(' . string(file) . ')) =~# "to-file"')
    call s:check('redirect on MS-Windows', index(getline(1, '$'), 'to-file'), -1)
  else
    call goda_term#ui#do_action('send', #{str: 'echo hello'})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "hello") >= 0')
    call s:check('history', readfile(history), ['echo hello'])
    call goda_term#ui#do_action('send', #{str: 'echo secret', noSaveHistory: v:true})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "secret") >= 0')
    call s:check('noSaveHistory', readfile(history), ['echo hello'])

    " The colors of the output.
    " (The color is over bold, whose group has a color too.)
    call goda_term#ui#do_action('send', #{str: "printf '\033[31mred\033[0m \033[1mbold\033[0m \033[1;31mboth\033[0m\n'"})
    call s:wait('index(getline(1, "$"), "red bold both") >= 0 && getline("$") ==# "% "')
    let lnum = index(getline(1, '$'), 'red bold both') + 1
    call s:check('colors', sort(s:highlights(lnum), {a, b -> a[0] != b[0] ? a[0] - b[0] : a[2] ># b[2] ? 1 : -1}),
          \ [[1, 3, 'TestRed', 30], [5, 4, 'TestBold', 10], [10, 4, 'TestBold', 10], [10, 4, 'TestRed', 30]])

    " goda_term#ui#shell#_flush() itself: the ranges of each highlight, a
    " missing group is told once, and no undo of the output, but of what is
    " typed after it.
    let shell = bufnr('%')
    new
    let before = len(split(execute('messages'), "\n"))
    call goda_term#ui#shell#_flush(bufnr('%'), 1, ['abcdef', 'xy'], [
          \ ['TestRed', 'test_red', 30, [[1, 2, 1, 7], [2, 2, 2, 3]]],
          \ ['NoSuchGroup', 'test_none', 10, [[1, 1, 1, 2]]],
          \ ['TestBold', 'test_bold', 10, [[2, 1, 2, 3]]],
          \ ['NoSuchGroup', 'test_none2', 10, [[2, 1, 2, 2]]],
          \ ])
    call s:check('flush highlights', [s:highlights(1), sort(s:highlights(2))],
          \ [[[2, 5, 'TestRed', 30]], [[1, 2, 'TestBold', 10], [2, 1, 'TestRed', 30]]])
    call s:check('flush missing group',
          \ split(execute('messages'), "\n")[before :]
          \ ->filter({ _, m -> m =~# 'NoSuchGroup' }),
          \ ['goda-term: highlight "NoSuchGroup" does not exist'])
    let undolevels = &undolevels
    silent! undo
    call s:check('flush no undo', getline(1, '$'), ['abcdef', 'xy'])
    call setline(2, 'typed')
    silent undo
    call s:check('undo after flush', [getline(1, '$'), &undolevels], [['abcdef', 'xy'], undolevels])
    bwipeout!
    execute 'buffer' shell

    if has('nvim')
      " goda_term#ui#shell#_image() itself: the placeholders of the image,
      " its first row over its line when nothing is after it there, the
      " others in virtual lines (at its column).
      new
      call setline(1, ['ab', 'xy'])
      let image = #{data: 'AAAA', width: 1, height: 1, cols: 2, rows: 2,
            \ format: 'png', placeholders: ['r0', 'r1']}
      call goda_term#ui#shell#_image(bufnr('%'), 1, 3, image)
      call goda_term#ui#shell#_image(bufnr('%'), 2, 2, image)
      let ns = nvim_get_namespaces()['goda_term_ui_shell_image']
      let marks = nvim_buf_get_extmarks(0, ns, 0, -1, #{details: v:true})
            \ ->map({ _, m -> [m[1], m[2], get(m[3], 'virt_text', []),
            \                  get(m[3], 'virt_lines', [])] })
      " (A group of its own for each: the id is its color.)
      let group = get(get(get(marks, 0, []), 2, []), 0, ['', ''])[1]
      let group2 = get(get(get(get(marks, 1, []), 3, []), 0, []), 1, ['', ''])[1]
      call s:check('image placeholders', marks, [
            \ [0, 2, [['r0', group]], [[['  '], ['r1', group]]]],
            \ [1, 1, [], [[[' '], ['r0', group2]], [[' '], ['r1', group2]]]],
            \ ])
      call s:check('image ids', [nvim_get_hl(0, #{name: group}).fg, group !=# group2 ? 'differ' : 'same'],
            \ [str2nr(matchstr(group, '\d\+$')), 'differ'])
      " The rows that the command wrote (lines): over them.
      bwipeout!
      new
      call setline(1, ['a   ', '    ', 'after'])
      call goda_term#ui#shell#_image(bufnr('%'), 1, 2, extend(copy(image), #{lines: v:true}))
      let marks = nvim_buf_get_extmarks(0, ns, 0, -1, #{details: v:true})
            \ ->map({ _, m -> [m[1], m[2], m[3].virt_text[0][0], m[3].virt_text_pos] })
      call s:check('image over its lines', [marks, b:goda_term_ui_shell_image_end],
            \ [[[0, 1, 'r0', 'overlay'], [1, 1, 'r1', 'overlay']], 2])
      bwipeout!
      execute 'buffer' shell
    endif

    " The lines kept (scrollback): the first ones are deleted while a command
    " writes, and its next output, its colors and the lines it overwrites
    " are where they are.
    tabnew
    call goda_term#start(#{name: 'limit', ui: 'shell', uiParams: #{shell: #{
          \ scrollback: 20,
          \ ansiColorHighlights: #{fgs: repeat(['TestRed'], 16)}}}})
    let limited = bufnr('%')
    call goda_term#ui#do_action('send', #{str: "sh -c 'seq 1 100; sleep 0.3;"
          \ . ' printf "\033[31mred\033[0m\ntwo\n"; sleep 0.3; printf "\033[Aup\nend\n"' . "'"})
    call s:wait('getline(line("$") - 1) ==# "end" && getline("$") ==# "% "')
    let lnum = index(getline(1, '$'), 'red') + 1
    call s:check('scrollback', getline(lnum - 3, '$'),
          \ ['98', '99', '100', 'red', 'up', 'end', '% '])
    call s:check('scrollback colors', [s:highlights(1), s:highlights(lnum)], [[], [[1, 3, 'TestRed', 30]]])
    call s:check('scrollback kept', line('$') >= 19 && line('$') <= 21, v:true)
    tabclose
    execute 'bwipeout!' limited

    " An alias, an error, and one that is not there.
    call goda_term#ui#do_action('send', #{str: 'greet'})
    call s:wait('index(getline(1, "$"), "aliased") >= 0 && getline("$") ==# "% "')
    " Command substitutions: their output in the words, split out of quotes
    " (in those of an alias too).
    call goda_term#ui#do_action('send', #{str: "printf '<%s>' \"$(printf 'a  b')\" $(printf 'c  d') && echo"})
    call s:wait('index(getline(1, "$"), "<a  b><c><d>") >= 0 && getline("$") ==# "% "')
    call goda_term#ui#do_action('send', #{str: "greet $(echo x | tr x y)"})
    call s:wait('index(getline(1, "$"), "aliased y") >= 0 && getline("$") ==# "% "')
    " (Once: the command in the backquotes is not run to find a directory.)
    let ran = tempname()
    call goda_term#ui#do_action('send', #{str: 'echo ran`echo x >> ' . ran . '`'})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "ran") >= 0')
    call s:check('backquotes', readfile(ran), ['x'])
    call goda_term#ui#do_action('send', #{str: "echo `echo b` $((6 * 7))"})
    call s:wait('index(getline(1, "$"), "b 42") >= 0 && getline("$") ==# "% "')
    " A substitution runs out of the action: Vim does not wait for it, and
    " "terminate" (<C-c>) stops it, and the command it is in.
    let start = reltime()
    call goda_term#ui#do_action('send', #{str: 'echo $(sleep 10) after'})
    call s:check('substitution not waited', reltimefloat(reltime(start)) < 5, v:true)
    call s:check('substitution working', b:goda_term_program_status.state, 'working')
    call goda_term#ui#do_action('terminate')
    call s:wait('index(getline(1, "$"), "goda-term: interrupted") >= 0 && getline("$") ==# "% "')
    call s:check('substitution interrupted', [index(getline(1, '$'), 'after'), b:goda_term_program_status],
          \ [-1, {}])
    " In a list, the commands after it do not run.
    call goda_term#ui#do_action('send', #{str: 'echo $(sleep 10); echo listed'})
    call goda_term#ui#do_action('terminate')
    call s:wait('getline("$") ==# "% " && len(filter(getline(1, "$"), "v:val ==# ''goda-term: interrupted''")) == 2')
    " And one that ends goes on.
    call goda_term#ui#do_action('send', #{str: "echo $(sh -c 'sleep 0.2; echo slept') && echo then"})
    call s:wait('index(getline(1, "$"), "then") >= 0 && getline("$") ==# "% "')
    call s:check('substitution then', index(getline(1, '$'), 'slept') >= 0, v:true)
    " One that cannot run: an error, and the next prompt.
    call goda_term#ui#do_action('send', #{str: 'echo $(nothere)'})
    call s:wait('getline(line("$") - 2) ==# "% echo $(nothere)" && getline("$") ==# "% "')
    call goda_term#ui#do_action('send', #{str: 'false'})
    call s:wait('index(getline(1, "$"), "goda-term: exit 1") >= 0 && getline("$") ==# "% "')
    " Nothing written: the next prompt where its output would be.
    let lnum = index(getline(1, '$'), 'goda-term: exit 1') + 1
    call s:check('no output', getline(lnum - 1), '% false')
    " A list of commands that write nothing: no empty lines between its
    " prompt and the next one.
    call goda_term#ui#do_action('send', #{str: 'true && true && true'})
    call s:wait('getline(line("$") - 2) ==# "% true && true && true" && getline("$") ==# "% "')
    call s:check('quiet list', getline(line('$') - 2, '$'),
          \ ['% true && true && true', '| user', '% '])
    " One that writes, after one that does not: its output on the line.
    call goda_term#ui#do_action('send', #{str: 'true && echo next'})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "next") >= 0')
    call s:check('list output', getline(line('$') - 3, '$'),
          \ ['% true && echo next', 'next', '| user', '% '])
    " The state of the commands (b:goda_term_program_status, as the UI
    " terminal keeps OSC 7501): working while they run; when they end, none
    " if the buffer is shown, else done or error until it is entered.
    call s:check('status seen', b:goda_term_program_status, {})
    call goda_term#ui#do_action('send', #{str: 'sleep 1 && true'})
    call s:check('status working', b:goda_term_program_status.state, 'working')
    let shell = bufnr('%')
    tabnew
    call s:wait('getbufvar(' . shell . ', "goda_term_program_status")->get("state", "") ==# "done"', shell)
    call s:check('status done', [getbufvar(shell, 'goda_term_program_status'),
          \ getbufvar(shell, 'goda_term_program_status_unseen')],
          \ [#{state: 'done', app: 'goda-term-ui-shell', code: '0'}, v:true])
    tabclose
    call s:check('status entered', b:goda_term_program_status, {})
    call goda_term#ui#do_action('send', #{str: 'sleep 1; false'})
    tabnew
    call s:wait('getbufvar(' . shell . ', "goda_term_program_status")->get("state", "") ==# "error"', shell)
    call s:check('status error', getbufvar(shell, 'goda_term_program_status').code, '1')
    tabclose
    call s:wait('getline("$") ==# "% "')
    call s:errmsgs()
    call goda_term#ui#do_action('send', #{str: 'no-such-command-x'})
    call s:check('not executable', s:errmsgs() =~# 'not an executable', v:true)

    " What is not supported is refused before any of its line runs.
    let lnum = line('$')
    call goda_term#ui#do_action('send', #{str: 'echo before; [[ -n a ]]'})
    call s:check('not supported', [s:errmsgs() =~# '\[\[.*not supported', getline(lnum + 1, '$')],
          \ [1, ['| user', '% ']])

    " The builtin cd.
    call goda_term#ui#do_action('send', #{str: 'cd ' . dir})
    call s:check('cd', [getcwd(), t:goda_term_ui_last_directory], [dir, dir])
    call goda_term#ui#do_action('send', #{str: 'pwd'})
    call s:wait('index(getline(1, "$"), ' . string(dir) . ') >= 0 && getline("$") ==# "% "')

    " Redirections: the output to a file (not in the buffer), the input
    " from it, the error added to it.
    let file = dir . '/redirect.txt'
    call goda_term#ui#do_action('send', #{str: 'echo to-file > redirect.txt'})
    call s:wait('getline("$") ==# "% " && filereadable(' . string(file) . ')'
          \ . ' && readfile(' . string(file) . ') ==# ["to-file"]')
    call s:check('redirect output', index(getline(1, '$'), 'to-file'), -1)
    call goda_term#ui#do_action('send', #{str: 'echo to-subst > $(echo subst.txt)'})
    let subst = dir . '/subst.txt'
    call s:wait('getline("$") ==# "% " && filereadable(' . string(subst) . ')'
          \ . ' && readfile(' . string(subst) . ') ==# ["to-subst"]')
    call goda_term#ui#do_action('send', #{str: 'cat < redirect.txt'})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "to-file") >= 0')
    call goda_term#ui#do_action('send', #{str: "sh -c 'echo to-err >&2' 2>> redirect.txt"})
    call s:wait('getline("$") ==# "% " && readfile(' . string(file) . ') ==# ["to-file", "to-err"]')
    call s:check('redirect error', index(getline(1, '$'), 'to-err'), -1)
    " Pipes: the output of one, the input of the next; the error of each to
    " the buffer.
    call goda_term#ui#do_action('send', #{str: "printf 'b\\na\\n' | sort | tr a-z A-Z"})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "B") >= 0')
    let lnum = index(getline(1, '$'), 'A') + 1
    call s:check('pipe', getline(lnum, lnum + 1), ['A', 'B'])
    call goda_term#ui#do_action('send', #{str: "sh -c 'echo pipe-err >&2' | cat > redirect.txt"})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "pipe-err") >= 0')
    call s:check('pipe error', readfile(file), [])
    " An alias in a pipe, and an alias that is a pipe (the words to its
    " last command).
    call goda_term#ui#do_action('send', #{str: 'greet | shout 1-7'})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "ALIASED") >= 0')
    call goda_term#ui#do_action('send', #{str: 'echo xyz | shout 3'})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "Z") >= 0')
    " A builtin in a pipe, and compound commands: the last has the terminal.
    call goda_term#ui#do_action('send', #{str: 'type cd | tr a-z A-Z'})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "CD IS A SHELL BUILTIN") >= 0')
    call goda_term#ui#do_action('send',
          \ #{str: 'for i in b a; do echo $i; done | sort | while read x; do last=$x; echo "<$x>"; done; echo "last $last"'})
    call s:wait('getline("$") ==# "% " && getline(line("$") - 4, line("$") - 2) ==# ["<a>", "<b>", "last b"]')
    " The error of a part without the terminal is a message.
    call s:errmsgs()
    call goda_term#ui#do_action('send', #{str: "{ sh -c 'echo oops >&2'; echo piped; } | tr a-z A-Z"})
    call s:wait('getline("$") ==# "% " && getline(line("$") - 2) ==# "PIPED"')
    call s:check('pipe error', s:errmsgs() =~# 'oops', v:true)
    " "terminate" ends all of them.
    call goda_term#ui#do_action('send', #{str: '{ echo first; sleep 30; } | { cat; sleep 30; }; echo never'})
    call s:wait('getline(line("$") - 1) ==# "first"')
    call goda_term#ui#do_action('terminate')
    call s:wait('getline("$") ==# "% "')
    call s:check('pipe terminated', index(getline(1, '$'), 'never'), -1)
    " A subshell: its directory is its own.
    call goda_term#ui#do_action('send', #{str: '(cd / && pwd); pwd'})
    call s:wait('getline("$") ==# "% " && getline(line("$") - 3, line("$") - 2) ==# ["/", ' . string(dir) . ']')
    call s:check('subshell cd', getcwd(), dir)
    " A here-document: its command line is not ended before its end.
    call goda_term#ui#do_action('send', #{str: "cat <<E\nhere $((1 + 1))\nE"})
    call s:wait('getline("$") ==# "% " && getline(line("$") - 2) ==# "here 2"')
    call goda_term#ui#do_action('setCommandLine', #{str: 'cat <<E'})
    call goda_term#ui#do_action('executeLine')
    call s:check('here-document open', getline(line('$') - 1, '$'), ['% cat <<E', ''])
    call goda_term#ui#do_action('setCommandLine', #{str: ''})
    call s:errmsgs()
    call goda_term#ui#do_action('send', #{str: 'echo a | > redirect.txt'})
    call s:check('pipe without a command', s:errmsgs() =~# 'a command is missing in a pipe', v:true)

    " The command line: set, executed, put aside.
    call goda_term#ui#do_action('setCommandLine', #{str: 'echo again'})
    call s:check('setCommandLine', getline('$'), '% echo again')
    call cursor('$', 1)
    call s:check('get_input', goda_term#ui#get_input(), '')
    " Before the cursor, in the middle of the line: the prompt is not
    " counted.
    call cursor('$', len('% echo a'))
    call s:check('get_input normal', goda_term#ui#get_input(), 'echo a')
    call feedkeys("a\<Cmd>let g:input = goda_term#ui#get_input()\<CR>\<Esc>", 'xt')
    call s:check('get_input insert', g:input, 'echo a')
    call goda_term#ui#do_action('executeLine')
    call s:wait('index(getline(1, "$"), "again") >= 0 && getline("$") ==# "% "')
    call goda_term#ui#do_action('setCommandLine', #{str: 'echo あい'})
    call cursor('$', len('% echo あ'))
    call s:check('get_input multibyte', goda_term#ui#get_input(), 'echo あ')
    call goda_term#ui#do_action('setCommandLine', #{str: 'pushed'})
    call goda_term#ui#do_action('pushBufferStack')
    call s:check('pushBufferStack', getline('$'), '% ')
    call goda_term#ui#do_action('send', #{str: 'echo x'})
    call s:wait('getline("$") ==# "% pushed"')

    " The command line being typed is highlighted (as fast-syntax-highlighting
    " does): the command by what it is (unknown: Error), options, quotes.
    call goda_term#ui#do_action('setCommandLine', #{str: "printf -v 'a' nosuchfile"})
    call s:wait('!empty(s:cl_highlights(line("$")))')
    call s:check('command line highlight', s:cl_highlights(line('$')),
          \ [[3, 6, 'Function'], [10, 2, 'Type'], [13, 3, 'String']])
    " As it is typed.
    call goda_term#ui#do_action('setCommandLine', #{str: 'prin'})
    call s:wait('s:cl_highlights(line("$")) ==# [[3, 4, "Error"]]')
    call s:check('unknown command', s:cl_highlights(line('$')), [[3, 4, 'Error']])
    call feedkeys("Atf\<Esc>", 'xt')
    " (feedkeys() types it all at once: no TextChangedI before its end, as
    " there is after each key typed.)
    doautocmd <nomodeline> TextChangedI
    call s:wait('s:cl_highlights(line("$")) ==# [[3, 6, "Function"]]')
    call s:check('typed', s:cl_highlights(line('$')), [[3, 6, 'Function']])
    call goda_term#ui#do_action('setCommandLine', #{str: ''})

    " A command line of several lines. A quote not closed: it goes on in the
    " next line (what is typed there stays), and the lines are one command.
    call goda_term#ui#do_action('setCommandLine', #{str: 'echo "a'})
    call goda_term#ui#do_action('executeLine')
    call s:check('continued', getline(line('$') - 1, '$'), ['% echo "a', ''])
    call feedkeys("Ab\"\<Esc>", 'xt')
    call s:check('typed in the next line', getline('$'), 'b"')
    call goda_term#ui#do_action('executeLine')
    call s:wait('getline("$") ==# "% "')
    call s:check('several lines', getline(line('$') - 5, line('$') - 2), ['% echo "a', 'b"', 'a', 'b'])
    let h = readfile(history)
    call s:check('history of several lines', h[index(h, 'echo "a\') :][: 1], ['echo "a\', 'b"'])
    " Pasted (an empty line in it).
    call goda_term#ui#do_action('setCommandLine', #{str: "printf '%s|' \"tag\n\n- faster\""})
    call s:check('pasted', getline(line('$') - 2, '$'), ["% printf '%s|' \"tag", '', '- faster"'])
    call goda_term#ui#do_action('executeLine')
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "- faster|") >= 0')
    let lnum = index(getline(1, '$'), '- faster|') + 1
    call s:check('pasted output', getline(lnum - 2, lnum), ['tag', '', '- faster|'])
    " Lines of commands pasted, with comments: one after another, as in a
    " shell.
    call goda_term#ui#do_action('setCommandLine',
          \ #{str: "echo one\n# not run: echo no\n\necho two    # nor: echo no"})
    call goda_term#ui#do_action('executeLine')
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "two") >= 0')
    let lnum = index(getline(1, '$'), 'one') + 1
    call s:check('several commands', getline(lnum, lnum + 1), ['one', 'two'])

    " A command that goes on: terminated.
    call goda_term#ui#do_action('send', #{str: 'sleep 30'})
    sleep 200m
    " Before it writes anything, a new line shows that it runs, the cursor
    " there (as in a terminal).
    call s:check('running', [getline(line('$') - 1, '$'), line('.')],
          \ [['% sleep 30', ''], line('$')])
    call goda_term#ui#do_action('terminate')
    call s:wait('getline("$") ==# "% "')
    " What it ends with is on that line, then the next prompt.
    call s:check('after running', getline(line('$') - 3, '$'),
          \ ['% sleep 30', 'goda-term: exit -1', '| user', '% '])

    " A line longer than the window: the cursor is after it as in a
    " terminal, and the window does not scroll to the side.
    let long = repeat('x', &columns * 2)
    call goda_term#ui#do_action('send', #{str: "sh -c 'echo " . long . "; sleep 30'"})
    call s:wait('getline(line("$") - 1) ==# "' . long . '"')
    call s:check('after a long line', [getline('$'), line('.'), winsaveview().leftcol],
          \ ['', line('$'), 0])
    call goda_term#ui#do_action('terminate')
    call s:wait('getline("$") ==# "% "')
    " Not ended (what asks something): at its end.
    call goda_term#ui#do_action('send', #{str: "sh -c 'printf \"a\\nname: \"; sleep 30'"})
    call s:wait('getline("$") ==# "name: "')
    call s:check('not ended', [line('.'), col('.')], [line('$'), len('name: ')])
    call goda_term#ui#do_action('terminate')
    call s:wait('getline("$") ==# "% "')
    " The cursor moved up while a command writes: it stays there, until the
    " next prompt.
    call goda_term#ui#do_action('send', #{str: 'echo up1; sleep 1; echo up2; sleep 30'})
    call s:wait('getline(line("$") - 1) ==# "up1"')
    let lnum = line('$') - 1
    call cursor(lnum, 2)
    call s:wait('getline(line("$") - 1) ==# "up2"')
    call s:check('moved up', getcurpos()[1 : 2], [lnum, 2])
    call goda_term#ui#do_action('terminate')
    call s:wait('getline("$") ==# "% "')
    call s:check('at the next prompt', line('.'), line('$'))
    " A builtin after the output: no empty line between them.
    call goda_term#ui#do_action('send', #{str: 'echo out; command -v cd'})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "out") >= 0')
    call s:check('builtin after output', getline(line('$') - 3, '$'), ['out', 'cd', '| user', '% '])

    " The builtins with and time.
    call goda_term#ui#do_action('send', #{str: 'with echo'})
    call s:check('with', getline('$'), '% echo ')
    call goda_term#ui#do_action('send', #{str: 'with'})
    call s:check('with ended', getline('$'), '% ')
    call goda_term#ui#do_action('send', #{str: 'time echo t'})
    call s:wait('match(getline(1, "$"), ''^goda-term: \d\+ ms$'') >= 0 && getline("$") ==# "% "')
    call s:check('history of time', index(readfile(history), 'time echo t') >= 0, v:true)

    " A builtin of the user (testbin: vimcall), and in $(...).
    call s:check('builtin names', [index(b:goda_term_ui_shell_builtins, 'vimcall') >= 0,
          \ index(b:goda_term_ui_shell_builtins, 'cd') >= 0], [1, 1])
    call s:check('builtin completions', b:goda_term_ui_shell_builtin_completions,
          \ #{vimcall: ['function', '']})
    call goda_term#ui#do_action('send', #{str: 'vimcall toupper abc'})
    call s:wait('getline("$") ==# "% "')
    call s:check('builtin of the user', getline(line('$') - 3, '$'),
          \ ['% vimcall toupper abc', 'ABC', '| user', '% '])
    call goda_term#ui#do_action('send', #{str: 'echo "[$(vimcall toupper x)]"'})
    call s:wait('getline(line("$") - 2) ==# "[X]" && getline("$") ==# "% "')
    call goda_term#ui#do_action('send', #{str: 'vimcall'})
    call s:wait('getline("$") ==# "% "')
    call s:check('builtin of the user error', s:errmsgs() =~# 'vimcall: no function', v:true)

    " Commands one after another: "&&" after a success, "||" after a
    " failure, ";" anyway; cd among them. One line of the history.
    call mkdir(dir . '/sub')
    let line = 'echo l1 && false && echo l2 || echo l3; cd sub && pwd'
    call goda_term#ui#do_action('send', #{str: line})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), ' . string(dir . '/sub') . ') >= 0')
    let lnum = index(getline(1, '$'), '% ' . line) + 1
    call s:check('list', getline(lnum + 1, lnum + 4), ['l1', 'goda-term: exit 1', 'l3', dir . '/sub'])
    call s:check('list cd', getcwd(), dir . '/sub')
    call s:check('list history', readfile(history)[-1], line)
    " In the tab page of the shell, not in that entered meanwhile.
    let shell_tab = tabpagenr()
    let shell_win = win_getid()
    call goda_term#ui#do_action('send', #{str: 'sleep 0.5 && cd ..'})
    tabnew
    call s:wait('gettabvar(' . shell_tab . ', "goda_term_ui_last_directory") ==# ' . string(dir))
    call s:check('cd in another tab page',
          \ [getcwd(), exists('t:goda_term_ui_last_directory')], [dir . '/sub', 0])
    tabclose
    call win_gotoid(shell_win)
    call s:check('cd in its tab page', getcwd(), dir)
    call s:wait('getline("$") ==# "% "')
    call goda_term#ui#do_action('cd', #{directory: dir . '/sub'})
    " The output that looks like a user prompt stays above the new prompt.
    call goda_term#ui#do_action('send', #{str: "printf '| a table\\n'"})
    call s:wait('getline("$") ==# "% " && getline(line("$") - 2) ==# "| a table"')
    call goda_term#ui#do_action('setCommandLine', #{str: ''})
    call s:check('output of "|"', getline(line('$') - 2, '$'), ['| a table', '| user', '% '])
    " "&&" at the end: the next command in the next line.
    call goda_term#ui#do_action('setCommandLine', #{str: 'echo m1 &&'})
    call goda_term#ui#do_action('executeLine')
    call s:check('list continued', getline(line('$') - 1, '$'), ['% echo m1 &&', ''])
    call feedkeys("Aecho m2\<Esc>", 'xt')
    call goda_term#ui#do_action('executeLine')
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "m2") >= 0')
    let lnum = index(getline(1, '$'), '% echo m1 &&') + 1
    call s:check('list of lines', getline(lnum + 1, lnum + 3), ['echo m2', 'm1', 'm2'])
    " Ended by one interrupted.
    call goda_term#ui#do_action('send', #{str: 'sleep 30; echo after'})
    sleep 200m
    call goda_term#ui#do_action('terminate')
    call s:wait('getline("$") ==# "% "')
    sleep 200m
    call s:check('list terminated', index(getline(1, '$'), 'after'), -1)
    " Highlighted: the operators, and the commands after them.
    call goda_term#ui#do_action('setCommandLine', #{str: 'echo a && nosuch; pwd'})
    call s:wait('len(s:cl_highlights(line("$"))) == 5')
    call s:check('list highlight', s:cl_highlights(line('$')),
          \ [[3, 4, 'Function'], [10, 2, 'Operator'], [13, 6, 'Error'], [19, 1, 'Operator'], [21, 3, 'Function']])

    " Compound commands, typed in lines (one goes on until it ends), with
    " variables of the shell: "a" is restored, "b" is not a link.
    let conf = dir . '/conf'
    call mkdir(conf . '/a.bak', 'p')
    call mkdir(conf . '/b')
    call writefile([], conf . '/a.bak/kept')
    call system('ln -s a.bak ' . shellescape(conf . '/a'))
    call goda_term#ui#do_action('setCommandLine', #{str: 's=.bak'})
    call goda_term#ui#do_action('executeLine')
    call s:wait('getline("$") ==# "% "')
    call goda_term#ui#do_action('setCommandLine', #{str: 'for n in a b; do'})
    call goda_term#ui#do_action('executeLine')
    call s:check('for continued', getline(line('$') - 1, '$'), ['% for n in a b; do', ''])
    call feedkeys('Ad=' . conf . "/$n\<Esc>", 'xt')
    call goda_term#ui#do_action('executeLine')
    call feedkeys("A[ -L \"$d\" ] && rm \"$d\" && mv \"$d$s\" \"$d\" && echo \"restored: $d\"\<Esc>", 'xt')
    call goda_term#ui#do_action('executeLine')
    call feedkeys("Adone\<Esc>", 'xt')
    call goda_term#ui#do_action('executeLine')
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "restored: ' . conf . '/a") >= 0')
    call s:check('for', [isdirectory(conf . '/a') && getftype(conf . '/a') ==# 'dir',
          \ filereadable(conf . '/a/kept'), isdirectory(conf . '/a.bak'),
          \ index(getline(1, '$'), 'restored: ' . conf . '/b')], [1, 1, 0, -1])
    " A loop stopped: the commands after it do not run.
    call goda_term#ui#do_action('send', #{str: 'while true; do sleep 0.1; done; echo after-loop'})
    sleep 300m
    call goda_term#ui#do_action('terminate')
    call s:wait('getline("$") ==# "% "')
    sleep 200m
    call s:check('loop terminated', index(getline(1, '$'), 'after-loop'), -1)
    " if: its condition fails quietly.
    call goda_term#ui#do_action('send', #{str: 'if false; then echo yes; else echo no; fi'})
    call s:wait('getline("$") ==# "% " && index(getline(1, "$"), "no") >= 0')
    call s:check('if', getline(line('$') - 3, '$'),
          \ ['% if false; then echo yes; else echo no; fi', 'no', '| user', '% '])
    call goda_term#ui#do_action('setCommandLine', #{str: ''})
  endif

  " Output while another buffer is in Insert mode, the shell hidden: Insert
  " mode goes on there.
  if !has('win32')
    call goda_term#ui#do_action('send', #{str: 'sleep 0.3; echo late'})
    enew
    call feedkeys("i\<Cmd>call s:wait_late()\<CR>\<Cmd>let g:mode = mode()\<CR>\<Esc>", 'xt')
    call s:check('Insert mode in another buffer', g:mode, 'i')
    bwipeout!
    execute 'buffer' s:buf
  endif

  " Shown again: the same buffer.
  wincmd n
  call goda_term#start(extend(#{name: 'sh', ui: 'shell'}, s:sh))
  call s:check('shell again', bufnr('%'), s:buf)
endfunction

" Wait for "late" and the next prompt in the shell buffer.
function! s:wait_late() abort
  call s:wait('index(getbufline(s:buf, 1, "$"), "late") >= 0'
        \ . ' && getbufoneline(s:buf, "$") ==# "% "', s:buf)
endfunction

" The highlights of the line {lnum}: [[col, length, group]].
function! s:highlights(lnum) abort
  if has('nvim')
    let ns = nvim_get_namespaces()['goda-term-ui-shell']
    return map(nvim_buf_get_extmarks(0, ns, [a:lnum - 1, 0], [a:lnum - 1, -1], #{details: v:true}),
          \ {_, m -> [m[2] + 1, m[3].end_col - m[2], m[3].hl_group, m[3].priority]})
  endif
  return map(prop_list(a:lnum), {_, p -> [p.col, p.length]
        \ + map(['highlight', 'priority'], {_, k -> prop_type_get(p.type, #{bufnr: bufnr('%')})[k]})})
endfunction

try
  call s:shell()
catch
  call add(s:errors, v:throwpoint . ': ' . v:exception)
endtry
" Nothing in the log either: an error in a notification is only there (an
" E1098 in one went unnoticed).
call s:check('log', goda#log(), [])
call writefile(s:errors + (empty(s:errors) ? ['ok'] : []) + goda#log(), s:result)
call goda#stop()
qall!
