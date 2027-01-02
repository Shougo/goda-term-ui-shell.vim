" The Vim script of the UI "shell": a buffer with a prompt, and the output
" of the commands.

let s:namespace = has('nvim') ? nvim_create_namespace('goda-term-ui-shell') : 0
" (The highlight of the command line being typed.)
let s:cl_namespace = has('nvim') ? nvim_create_namespace('goda-term-ui-shell-command-line') : 0

" The params whose values are expressions (exprParams), evaluated: with
" uiParams, the params as they were given.
function! goda_term#ui#shell#_eval_params(params) abort
  let uiParams = deepcopy(a:params)
  let params = deepcopy(a:params)
  for name in get(a:params, 'exprParams', [])
    if type(get(params, name, 0)) == v:t_string
      try
        let params[name] = eval(params[name])
      catch
        echohl ErrorMsg
        echomsg 'goda-term: invalid expression in the param ' . name . ': ' . v:exception
        echohl None
      endtry
    endif
  endfor
  return params
endfunction

" A new buffer of the session {name} in the window of {params}: its number.
function! goda_term#ui#shell#_new(name, params) abort
  call goda_term#ui#_split(a:params)
  let prev = bufnr('%')
  let bufnr = bufadd('goda-term-shell-' . a:name)
  execute 'buffer' bufnr
  " The empty buffer it was is gone.
  if a:params.split ==# '' && bufname(prev) ==# '' && bufexists(prev)
        \ && !getbufvar(prev, '&modified') && prev != bufnr
    execute 'silent! bwipeout!' prev
  endif
  if a:params.startInsert
    startinsert
  endif
  let winid = win_getid()
  for [name, value] in items(#{list: 0, foldenable: 0, number: 0,
        \ relativenumber: 0, spell: 0, wrap: 0, colorcolumn: '',
        \ foldcolumn: 0, signcolumn: 'no'})
    call setwinvar(winid, '&' . name, value)
  endfor
  if exists('+statuscolumn')
    call setwinvar(winid, '&statuscolumn', '')
  endif
  setlocal buftype=nofile bufhidden=hide noswapfile nomodified
  augroup goda-term-shell
    autocmd! * <buffer>
    autocmd CursorMovedI,TextChangedI,TextChangedP,InsertEnter <buffer>
          \ call goda_term#ui#shell#_check_prompt()
    autocmd TextChanged,TextChangedI,TextChangedP <buffer>
          \ call s:notify_command_line(bufnr('%'))
    " (An undo brings the prompt back, not its highlight.)
    autocmd TextChanged <buffer> call s:highlight_prompt(bufnr('%'))
    autocmd BufEnter <buffer> call s:entered(bufnr('%'))
  augroup END
  setlocal filetype=goda-term-shell
  if has('nvim')
    " The size of a cell, for the images (the answer comes later).
    lua require('goda_term.ui.shell.image').query()
  endif
  return bufnr
endfunction

" The buffer {bufnr} of the session again: its last line.
function! goda_term#ui#shell#_switch(params, bufnr) abort
  call goda_term#ui#_split(a:params)
  execute 'buffer' a:bufnr
  return getbufoneline(a:bufnr, '$')
endfunction

" A new prompt (the user prompt above it), with {command_line} typed (its
" lines after the first under it). b:goda_term_ui_shell_prompt_lnum is the
" line of the prompt: the lines under it go on with its command line (0:
" there is output).
function! goda_term#ui#shell#_new_command_line(bufnr, params, command_line) abort
  let prompt = a:params.prompt . ' '
  call setbufvar(a:bufnr, 'goda_term_ui_shell_prompt', prompt)
  call setbufvar(a:bufnr, 'goda_term_ui_shell_prompt_highlight', a:params.promptHighlight)
  let user_prompts = a:params.userPrompt ==# '' ? []
        \ : split(eval(a:params.userPrompt), "\n")
  call s:trim(a:bufnr, a:params.scrollback)
  " (Not all the lines: the output above may have many.)
  let end = s:line_count(a:bufnr)
  let last = getbufoneline(a:bufnr, '$')
  if last ==# prompt
    " The user prompt of the prompt replaced goes too.
    let pos = -1
    let check = end - 1
    " (Not more: the output above it may look like one, a table of "|".)
    let first = end - getbufvar(a:bufnr, 'goda_term_ui_shell_user_prompt', {})
          \ ->get('lines', 0)
    while check > 0 && check >= first
          \ && getbufoneline(a:bufnr, check) =~# '^' . a:params.userPromptPattern
      let pos = check
      let check -= 1
    endwhile
    if pos > 0
      call deletebufline(a:bufnr, pos + 1, '$')
    endif
  endif
  let [first; rest] = split(a:command_line, "\n", 1)
  let prompt_lines = user_prompts + [prompt . first] + rest
  if last ==# prompt || s:last_empty(a:bufnr)
    call setbufline(a:bufnr, '$', prompt_lines)
  else
    call appendbufline(a:bufnr, '$', prompt_lines)
  endif
  call setbufvar(a:bufnr, '&modified', 0)
  let lnum = s:line_count(a:bufnr) - len(rest)
  call setbufvar(a:bufnr, 'goda_term_ui_shell_prompt_lnum', lnum)
  " For goda_term#ui#shell#redraw_user_prompt().
  call setbufvar(a:bufnr, 'goda_term_ui_shell_user_prompt', #{
        \ expr: a:params.userPrompt, highlight: a:params.userPromptHighlight,
        \ lines: len(user_prompts)})
  if a:command_line !=# ''
    call s:notify_command_line(a:bufnr)
  endif
  call s:highlight_user_prompt(a:bufnr, lnum, len(user_prompts), a:params.userPromptHighlight)
  call s:highlight_prompt(a:bufnr)
  call goda_term#ui#shell#_move_cursor_last(a:bufnr)
  " Also when the output of a command ended (no key, no redraw).
  redraw
endfunction

function! s:line_count(bufnr) abort
  return getbufinfo(a:bufnr)[0].linecount
endfunction

" Deletes the first lines of {bufnr} over the last {max} (the param
" scrollback; 0 or less: none), with no undo. Returns how many.
function! s:trim(bufnr, max) abort
  let over = a:max > 0 ? s:line_count(a:bufnr) - a:max : 0
  if over <= 0
    return 0
  endif
  if has('nvim')
    " (The marks of a line deleted would go to the next one.)
    call nvim_buf_clear_namespace(a:bufnr, -1, 0, over)
  endif
  let undolevels = getbufvar(a:bufnr, '&undolevels')
  call setbufvar(a:bufnr, '&undolevels', -1)
  try
    silent call deletebufline(a:bufnr, 1, over)
  finally
    call setbufvar(a:bufnr, '&undolevels', undolevels)
  endtry
  let image_end = getbufvar(a:bufnr, 'goda_term_ui_shell_image_end', 0)
  if image_end > 0
    call setbufvar(a:bufnr, 'goda_term_ui_shell_image_end', max([image_end - over, 0]))
  endif
  return over
endfunction

" The {count} lines of the user prompt above the prompt of line {lnum}.
function! s:highlight_user_prompt(bufnr, lnum, count, group) abort
  for row in range(a:lnum - a:count, a:lnum - 1)
    call s:highlight(a:group, 'userPrompt', 1, a:bufnr, row, 1, 0)
  endfor
endfunction

" The user prompt of the prompt of {bufnr} (0: every buffer of the UI shell)
" evaluated again and drawn, when it is not the same: for a user prompt
" that changes later (the result of a job). Not while a command runs (its
" prompt is gone), nor in a buffer not shown (the expression is evaluated
" in its window: getcwd() is its own).
function! goda_term#ui#shell#redraw_user_prompt(bufnr = 0) abort
  let bufnrs = a:bufnr > 0 ? [a:bufnr]
        \ : getbufinfo()->filter({ _, b ->
        \   getbufvar(b.bufnr, '&filetype') ==# 'goda-term-shell' })
        \ ->map({ _, b -> b.bufnr })
  for bufnr in bufnrs
    call s:redraw_user_prompt(bufnr)
  endfor
endfunction

function! s:redraw_user_prompt(bufnr) abort
  let user = getbufvar(a:bufnr, 'goda_term_ui_shell_user_prompt', {})
  let lnum = getbufvar(a:bufnr, 'goda_term_ui_shell_prompt_lnum', 0)
  let winid = get(win_findbuf(a:bufnr), 0, -1)
  if empty(user) || user.expr ==# '' || lnum <= 0 || winid < 0
    return
  endif
  let s:user_prompt = []
  call win_execute(winid,
        \ 'let s:user_prompt = split(eval(' . string(user.expr) . '), "\n")')
  let lines = s:user_prompt
  let first = lnum - user.lines
  if lines ==# getbufline(a:bufnr, first, lnum - 1)
    return
  endif
  " The lines above the prompt: the cursor in the prompt stays in it.
  if user.lines > 0
    silent call deletebufline(a:bufnr, first, lnum - 1)
  endif
  if !empty(lines)
    call appendbufline(a:bufnr, first - 1, lines)
  endif
  let lnum += len(lines) - user.lines
  call setbufvar(a:bufnr, 'goda_term_ui_shell_prompt_lnum', lnum)
  call setbufvar(a:bufnr, 'goda_term_ui_shell_user_prompt',
        \ extend(user, #{lines: len(lines)}))
  call setbufvar(a:bufnr, '&modified', 0)
  call s:highlight_user_prompt(a:bufnr, lnum, len(lines), user.highlight)
  " The highlight of the command line typed: of the lines as they are now.
  call s:notify_command_line(a:bufnr)
  redraw
endfunction

" The cursor is on the last line of {bufnr}: it follows the output. Moved up
" (to read it), it stays there until the next prompt.
function! s:on_last_line(bufnr) abort
  let winid = get(win_findbuf(a:bufnr), 0, -1)
  return winid >= 0 && line('.', winid) >= getbufinfo(a:bufnr)[0].linecount
endfunction

function! goda_term#ui#shell#_move_cursor_last(bufnr) abort
  let winid = get(win_findbuf(a:bufnr), 0, -1)
  " Not shown: the cursor of another buffer (maybe in Insert mode) is not
  " its.
  if winid < 0
    return
  endif
  call win_execute(winid, 'call cursor(line("$"), col([line("$"), "$"]) + 1)')
  " Scrolled to the side for a long command line: back, when the prompt
  " fits.
  call win_execute(winid, 'if virtcol(".") < winwidth(0) | call winrestview(#{leftcol: 0}) | endif')
endfunction

" The command line of the cursor: its line without the prompt ({prompt},
" the last one, when the line is not one of {pattern}), or '' when it is not
" a prompt line. In the last prompt, its lines (a quote not closed, a
" backslash at the end, or pasted) are one command line.
function! goda_term#ui#shell#_command_line(pattern, prompt) abort
  let prompt_lnum = s:prompt_lnum()
  if prompt_lnum > 0
    return join([s:strip_prompt(getline(prompt_lnum), a:pattern, a:prompt)]
          \ + getline(prompt_lnum + 1, '$'), "\n")
  endif
  let line = getline('.')
  if line !~# a:pattern && line('.') != line('$')
    return ''
  endif
  return s:strip_prompt(line, a:pattern, a:prompt)
endfunction

function! s:strip_prompt(line, pattern, prompt) abort
  let sub = substitute(a:line, a:pattern, '', '')
  return sub ==# a:line ? a:line[len(a:prompt) :] : sub
endfunction

" The line of the last prompt, when the cursor is in its command line (0
" otherwise).
function! s:prompt_lnum() abort
  let lnum = get(b:, 'goda_term_ui_shell_prompt_lnum', 0)
  return lnum > 0 && line('.') >= lnum ? lnum : 0
endfunction

" For executeLine: the command line, the file under the cursor, and whether
" the cursor is not in the last command line.
function! goda_term#ui#shell#_line_info(pattern, prompt) abort
  return #{commandLine: goda_term#ui#shell#_command_line(a:pattern, a:prompt),
        \ cfile: expand('<cfile>'),
        \ notLast: line('.') != line('$') && s:prompt_lnum() == 0 ? v:true : v:false}
endfunction

" What is typed before the cursor (in a line under the prompt: of that line,
" which has no prompt).
function! goda_term#ui#shell#_input(pattern, prompt) abort
  let prompt_lnum = s:prompt_lnum()
  if prompt_lnum > 0 && line('.') > prompt_lnum
    return s:before_cursor(getline('.'), 0)
  endif
  let line = getline('.')
  let input = line !~# a:pattern && line('.') != line('$') ? ''
        \ : s:strip_prompt(line, a:pattern, a:prompt)
  " The cursor column is of the line, which has the prompt.
  return s:before_cursor(input, len(line) - len(input))
endfunction

" {text}, the current line without its first {removed} bytes, before the
" cursor; in Normal mode with the character under it.
function! s:before_cursor(text, removed) abort
  let col = col('.') - 1 - a:removed
  let before = strpart(a:text, 0, col)
  return mode() ==# 'n' && col >= 0
        \ ? before . matchstr(a:text, '.', col) : before
endfunction

" The command line goes on in a new line (a quote not closed, a backslash
" at the end), as in a shell.
function! goda_term#ui#shell#_continue(bufnr) abort
  call appendbufline(a:bufnr, '$', '')
  call setbufvar(a:bufnr, '&modified', 0)
  call goda_term#ui#shell#_move_cursor_last(a:bufnr)
  redraw
endfunction

" The output lines from {lnum} (replaced), with their highlights: [group,
" name, priority, ranges], the ranges [lnum, col, lnum, the col after it].
" There is no undo of the output, nor of what is before it: it would take
" more memory than the output itself. With {ended}, the last one
" ended ("\n"): the cursor goes to an empty line after it, as in a terminal
" (at the end of a long line, the window would scroll to the side). Only the
" last {scrollback} lines of the buffer are kept (0 or less: all): returns
" how many of its first lines it deleted.
function! goda_term#ui#shell#_flush(bufnr, lnum, lines, highlights, ended = v:false, scrollback = 0) abort
  if !bufexists(a:bufnr)
    return 0
  endif
  let end = a:lnum + len(a:lines) - 1
  let follow = s:on_last_line(a:bufnr)
  if has('nvim')
    call nvim_buf_clear_namespace(a:bufnr, s:namespace, a:lnum - 1, end)
  elseif !empty(prop_type_list(#{bufnr: a:bufnr}))
    call prop_clear(a:lnum, min([end, getbufinfo(a:bufnr)[0].linecount]), #{bufnr: a:bufnr})
  endif
  let undolevels = getbufvar(a:bufnr, '&undolevels')
  call setbufvar(a:bufnr, '&undolevels', -1)
  try
    call setbufline(a:bufnr, a:lnum, a:lines)
    if !empty(a:highlights)
      " (As s:highlight() for each, in Lua or Vim9 script: thousands in the
      " colored output of a command.)
      let missing = has('nvim')
            \ ? luaeval("require('goda_term.ui.shell.highlight').add("
            \          .. "_A[1],_A[2],_A[3])",
            \          [a:bufnr, s:namespace, a:highlights])
            \ : goda_term#ui#shell#highlight#Add(a:bufnr, a:highlights)
      for group in missing
        echohl ErrorMsg
        echomsg printf('goda-term: highlight "%s" does not exist', group)
        echohl None
      endfor
    endif
    if a:ended && s:line_count(a:bufnr) <= end
      call appendbufline(a:bufnr, '$', '')
    endif
  finally
    call setbufvar(a:bufnr, '&undolevels', undolevels)
  endtry
  let deleted = s:trim(a:bufnr, a:scrollback)
  call setbufvar(a:bufnr, 'goda_term_ui_shell_prompt', getbufoneline(a:bufnr, '$'))
  call setbufvar(a:bufnr, 'goda_term_ui_shell_prompt_lnum', 0)
  call setbufvar(a:bufnr, '&modified', 0)
  if follow
    call goda_term#ui#shell#_move_cursor_last(a:bufnr)
  endif
  redraw
  return deleted
endfunction

" A command started: a new line under its prompt, as a terminal makes, so
" that it shows that it runs also before it writes anything. Its output
" goes there (and what is typed there goes to it); the next prompt does,
" when it writes nothing. After a command of a list ("a && b"), the empty
" last line out of a prompt is where the terminal is: the next one writes
" there (a list of commands that write nothing leaves no empty lines).
" Returns that line.
function! goda_term#ui#shell#_running(bufnr) abort
  " (The first command of a command line: from any line.)
  let follow = getbufvar(a:bufnr, 'goda_term_ui_shell_prompt_lnum', 0) > 0
        \ || s:on_last_line(a:bufnr)
  if !s:last_empty(a:bufnr)
        \ || getbufvar(a:bufnr, 'goda_term_ui_shell_prompt_lnum', 0) > 0
    call appendbufline(a:bufnr, '$', '')
  endif
  call setbufvar(a:bufnr, 'goda_term_ui_shell_prompt', '')
  call setbufvar(a:bufnr, 'goda_term_ui_shell_prompt_lnum', 0)
  call setbufvar(a:bufnr, '&modified', 0)
  call s:set_status(a:bufnr, #{state: 'working', app: 'goda-term-ui-shell'}, v:false)
  if follow
    call goda_term#ui#shell#_move_cursor_last(a:bufnr)
  endif
  redraw
  return getbufinfo(a:bufnr)[0].linecount
endfunction

" The state of the commands of the buffer {bufnr}, as goda-term-ui-terminal
" keeps the one a program says (OSC 7501): b:goda_term_program_status is
" "working" while they run, then "done" or "error" (with the exit status of
" the last) when it was not shown in the current tab page, until it is
" entered (b:goda_term_program_status_unseen); {} otherwise.
function! s:set_status(bufnr, status, unseen) abort
  let old = getbufvar(a:bufnr, 'goda_term_program_status', {})
  let changed = type(old) != v:t_dict || old != a:status
        \ || getbufvar(a:bufnr, 'goda_term_program_status_unseen', v:false) != a:unseen
  call setbufvar(a:bufnr, 'goda_term_program_status', a:status)
  call setbufvar(a:bufnr, 'goda_term_program_status_unseen', a:unseen)
  if changed
    " goda-term.vim shows it (its source term_tab).
    try
      call goda_term#fi#_status_changed()
    catch /^Vim\%((\a\+)\)\=:E117:/
      " (goda-term.vim older than it.)
    endtry
  endif
endfunction

" The commands of a command line ended, the last with {code}: what a
" command that ran (not a builtin alone) did.
function! goda_term#ui#shell#_finished(bufnr, code) abort
  let status = getbufvar(a:bufnr, 'goda_term_program_status', {})
  if get(status, 'state', '') !=# 'working'
    return
  endif
  if bufwinid(a:bufnr) >= 0
    call s:set_status(a:bufnr, {}, v:false)
    return
  endif
  call s:set_status(a:bufnr, #{state: a:code == 0 ? 'done' : 'error',
        \ app: 'goda-term-ui-shell', code: string(a:code)}, v:true)
endfunction

" The buffer {bufnr} entered: what ended is seen.
" The buffer {bufnr} entered: the state of the program seen, and the user
" prompt evaluated again (what it shows may have changed outside, as the
" branch of git).
function! s:entered(bufnr) abort
  call s:seen(a:bufnr)
  call s:redraw_user_prompt(a:bufnr)
endfunction

function! s:seen(bufnr) abort
  let state = getbufvar(a:bufnr, 'goda_term_program_status', {})->get('state', '')
  if state ==# 'done' || state ==# 'error'
    call s:set_status(a:bufnr, {}, v:false)
  endif
endfunction

" A message after the output: it is the prompt, for the input typed after
" it. On the last line when it is empty (the line of the output of a command
" that wrote nothing on it), as a terminal writes.
function! goda_term#ui#shell#_message(bufnr, msg) abort
  let follow = s:on_last_line(a:bufnr)
  if s:last_empty(a:bufnr)
    call setbufline(a:bufnr, '$', a:msg)
  else
    call appendbufline(a:bufnr, '$', a:msg)
  endif
  call setbufvar(a:bufnr, 'goda_term_ui_shell_prompt', a:msg)
  call setbufvar(a:bufnr, 'goda_term_ui_shell_prompt_lnum', 0)
  if follow
    call goda_term#ui#shell#_move_cursor_last(a:bufnr)
  endif
endfunction

" The output {lines} of a builtin: from the empty last line that a command
" before it in a list left, as _running().
function! goda_term#ui#shell#_append(bufnr, lines) abort
  if s:last_empty(a:bufnr) && getbufvar(a:bufnr, 'goda_term_ui_shell_prompt_lnum', 0) <= 0
    call setbufline(a:bufnr, '$', a:lines)
  else
    call appendbufline(a:bufnr, '$', a:lines)
  endif
endfunction

" The directory {dir} is that of the shell of {bufnr}: of its tab pages (it
" may be left meanwhile: "make && cd build").
function! goda_term#ui#shell#_cd(dir, bufnr = bufnr('%')) abort
  for tabnr in range(1, tabpagenr('$'))
    let current = tabnr == tabpagenr()
    if gettabvar(tabnr, 'goda_term_ui_last_bufnr', -1) != a:bufnr
          \ && !(current && bufnr('%') == a:bufnr)
      continue
    endif
    call settabvar(tabnr, 'goda_term_ui_last_directory', a:dir)
    if current
      call chdir(a:dir)
      doautocmd <nomodeline> DirChanged
    else
      let cwd = getcwd()
      call win_execute(win_getid(tabpagewinnr(tabnr), tabnr),
            \ 'tcd ' . fnameescape(a:dir))
      if getcwd() !=# cwd
        " (Vim stays there.)
        noautocmd call chdir(cwd)
      endif
    endif
  endfor
endfunction

" How the images of the output of {bufnr} are shown, before a command
" starts: {} when they are not; otherwise "cell" (the size of a cell in
" pixels), "format" ("rgba" or "png") and "blankLines" (see
" goda_term#ui#shell#_image()).
function! goda_term#ui#shell#_image_info(bufnr) abort
  return has('nvim')
        \ ? luaeval("require('goda_term.ui.shell.image').info()")
        \ : goda_term#ui#shell#image#Info(a:bufnr)
endfunction

" Shows the image that a command showed (kitty graphics protocol) at the
" column {col} of the line {lnum}: {image} has "data" (in base64),
" "width" and "height" (pixels), "cols" and "rows" (cells), and
" "placeholders" in Neovim. In Vim, data are the pixels (RGBA) at the size
" shown, over the blank lines under the line (blankLines); in Neovim, PNG
" in virtual lines. With "lines", the command wrote its rows (Unicode
" placeholders, as spaces now): it is over those lines in both.
function! goda_term#ui#shell#_image(bufnr, lnum, col, image) abort
  if !bufexists(a:bufnr)
    return
  endif
  if has('nvim')
    call luaeval("require('goda_term.ui.shell.image').show(_A[1], _A[2], _A[3], _A[4])",
          \ [a:bufnr, a:lnum, a:col, a:image])
  else
    call goda_term#ui#shell#image#Show(a:bufnr, a:lnum, a:col, a:image)
  endif
  " (Its lines are not empty lines where the next output goes.)
  call setbufvar(a:bufnr, 'goda_term_ui_shell_image_end',
        \ a:lnum + (has('nvim') && !get(a:image, 'lines', v:false) ? 0 : a:image.rows - 1))
  redraw
endfunction

" The last line of {bufnr} is empty, without an image on it (whose line or
" blank lines are output): what comes next is written there.
function! s:last_empty(bufnr) abort
  return getbufoneline(a:bufnr, '$') ==# ''
        \ && getbufinfo(a:bufnr)[0].linecount
        \    > getbufvar(a:bufnr, 'goda_term_ui_shell_image_end', 0)
endfunction

" The width of the window of {bufnr}, for the size of the terminal.
function! goda_term#ui#shell#_width(bufnr) abort
  let winid = get(win_findbuf(a:bufnr), 0, -1)
  return winid < 0 ? &columns : winwidth(winid)
endfunction

" Keep the cursor after the prompt, and the prompt on the last line.
function! goda_term#ui#shell#_check_prompt() abort
  if !exists('b:goda_term_ui_shell_prompt_pattern')
    return
  endif
  let line = getline('.')
  if line ==# ''
    return
  endif
  if s:prompt_lnum() > 0 && line('.') > s:prompt_lnum()
    " A line of the command line under the prompt.
    return
  endif
  if line('$') == line('.')
    let prompt = get(b:, 'goda_term_ui_shell_prompt', '')
    if prompt ==# '' || stridx(line, prompt) == 0
      return
    endif
    call setline('.', prompt)
    " (The highlight went with the text.)
    call s:highlight_prompt(bufnr('%'))
    startinsert!
    return
  endif
  let pattern = '^' . b:goda_term_ui_shell_prompt_pattern
  if line !~# pattern
    return
  endif
  let end = matchend(line, pattern)
  if col('.') <= end
    call cursor(0, end + 1)
  endif
endfunction

" Highlights the prompt of {bufnr} (promptHighlight), again when it is
" there: the highlight of the prompt deleted does not come back with it.
function! s:highlight_prompt(bufnr) abort
  let lnum = getbufvar(a:bufnr, 'goda_term_ui_shell_prompt_lnum', 0)
  let prompt = getbufvar(a:bufnr, 'goda_term_ui_shell_prompt', '')
  let group = getbufvar(a:bufnr, 'goda_term_ui_shell_prompt_highlight', '')
  if lnum <= 0 || len(prompt) <= 1 || group ==# ''
        \ || stridx(getbufoneline(a:bufnr, lnum), prompt) != 0
    return
  endif
  " (What is left of the previous one.)
  if has('nvim')
    call nvim_buf_clear_namespace(a:bufnr, s:namespace, lnum - 1, lnum)
  elseif !empty(prop_type_get('prompt', #{bufnr: a:bufnr}))
    call prop_remove(#{type: 'prompt', bufnr: a:bufnr, all: v:true}, lnum)
  endif
  " (Without the space after it.)
  call s:highlight(group, 'prompt', 1, a:bufnr, lnum, 1, len(prompt) - 1)
endfunction

function! s:highlight(group, name, priority, bufnr, row, col, length) abort
  if !hlexists(a:group)
    echohl ErrorMsg
    echomsg printf('goda-term: highlight "%s" does not exist', a:group)
    echohl None
    return
  endif
  if !has('nvim') && empty(prop_type_get(a:name, #{bufnr: a:bufnr}))
    call prop_type_add(a:name, #{bufnr: a:bufnr, highlight: a:group,
          \ priority: a:priority, override: v:true})
  endif
  let max_col = len(getbufoneline(a:bufnr, a:row))
  if a:col > max_col
    return
  endif
  let length = a:length == 0 || a:col + a:length > max_col
        \ ? max_col - a:col + 1 : a:length
  if has('nvim')
    call nvim_buf_set_extmark(a:bufnr, s:namespace, a:row - 1, a:col - 1,
          \ #{end_col: a:col - 1 + length, hl_group: a:group, priority: a:priority})
  else
    call prop_add(a:row, a:col, #{length: length, type: a:name, bufnr: a:bufnr})
  endif
endfunction

" The command line being typed in {bufnr} goes to be highlighted (as
" fast-syntax-highlighting does in zsh): the highlight comes back with
" goda_term#ui#shell#_highlight_command_line().
function! s:notify_command_line(bufnr) abort
  let lnum = getbufvar(a:bufnr, 'goda_term_ui_shell_prompt_lnum', 0)
  let name = getbufvar(a:bufnr, 'goda_term_name', '')
  if lnum <= 0 || name ==# '' || !goda#is_running('term')
    return
  endif
  let prompt = getbufvar(a:bufnr, 'goda_term_ui_shell_prompt', '')
  let lines = getbufline(a:bufnr, lnum, '$')
  if empty(lines) || stridx(lines[0], prompt) != 0
    return
  endif
  call goda#notify('term', 'uiAction', name, 'highlightCommandLine',
        \ #{bufnr: a:bufnr, changedtick: getbufvar(a:bufnr, 'changedtick'),
        \ lnum: lnum, col: len(prompt) + 1, lines: lines, path: $PATH})
endfunction

" The highlight of the command line from line {lnum} of {bufnr}: {spans}
" (#{lnum, col, length, group, name, priority}), when it is still that of
" {changedtick}.
function! goda_term#ui#shell#_highlight_command_line(bufnr, changedtick, lnum, spans) abort
  if getbufvar(a:bufnr, 'changedtick') != a:changedtick
    return
  endif
  let last = getbufinfo(a:bufnr)[0].linecount
  if has('nvim')
    call nvim_buf_clear_namespace(a:bufnr, s:cl_namespace, a:lnum - 1, -1)
  else
    for name in getbufvar(a:bufnr, 'goda_term_ui_shell_command_line_types', [])
      call prop_remove(#{type: name, bufnr: a:bufnr, all: v:true}, a:lnum, last)
    endfor
  endif
  for s in a:spans
    if !hlexists(s.group) || s.lnum > last
      continue
    endif
    if has('nvim')
      call nvim_buf_set_extmark(a:bufnr, s:cl_namespace, s.lnum - 1, s.col - 1,
            \ #{end_col: s.col - 1 + s.length, hl_group: s.group, priority: s.priority})
      continue
    endif
    " (A type a group: the group of a kind may be another in the next session.)
    let name = s.name . '_' . s.group
    if empty(prop_type_get(name, #{bufnr: a:bufnr}))
      call prop_type_add(name, #{bufnr: a:bufnr, highlight: s.group,
            \ priority: s.priority, combine: v:true})
      let types = getbufvar(a:bufnr, 'goda_term_ui_shell_command_line_types', [])
      call setbufvar(a:bufnr, 'goda_term_ui_shell_command_line_types', types + [name])
    endif
    call prop_add(s.lnum, s.col, #{length: s.length, type: name, bufnr: a:bufnr})
  endfor
endfunction
