" The images of the output of a command in Vim (+image_popup): a popup
" with the image in each window of the buffer, at a text property on the
" line of its marker, over the blank lines under it (the cursor moved down
" to its last row, as in a terminal).

" The images of a buffer are b:goda_term_ui_shell_images: {prop id: #{image:
" image id, popups: {window id: popup id}}}.
let s:prop = 'goda_term_ui_shell_image'
let s:next_id = 0

function! goda_term#ui#shell#image#Info(bufnr) abort
  if !has('image_popup') || !exists('*getcellpixels')
        \ || v:imagebackend ==# 'none'
    return {}
  endif
  let cell = getcellpixels()
  if len(cell) != 2 || cell[0] <= 0 || cell[1] <= 0
    return {}
  endif
  return #{cell: cell, format: 'rgba', blankLines: v:true}
endfunction

" Shows {image} (RGBA of goda_term#ui#shell#_image()) at the column {col}
" of the line {lnum} of {bufnr}.
function! goda_term#ui#shell#image#Show(bufnr, lnum, col, image) abort
  if empty(prop_type_get(s:prop, #{bufnr: a:bufnr}))
    call prop_type_add(s:prop, #{bufnr: a:bufnr})
  endif
  let s:next_id += 1
  let id = s:next_id
  let col = min([a:col, len(getbufoneline(a:bufnr, a:lnum)) + 1])
  try
    let image = image_add(#{data: base64_decode(a:image.data),
          \ width: a:image.width, height: a:image.height})
  catch /^Vim\%((\a\+)\)\=:E1585:/
    " No image backend ('imageprotocol').
    return
  endtry
  call prop_add(a:lnum, col, #{type: s:prop, id: id, bufnr: a:bufnr})
  let images = getbufvar(a:bufnr, 'goda_term_ui_shell_images', {})
  let images[id] = #{image: image, popups: {}}
  call setbufvar(a:bufnr, 'goda_term_ui_shell_images', images)
  if len(images) == 1
    execute printf('augroup goda_term_ui_shell_image_%d', a:bufnr)
    autocmd!
    execute printf('autocmd BufWinEnter <buffer=%d> call s:popups(%d)', a:bufnr, a:bufnr)
    execute printf('autocmd BufWipeout <buffer=%d> call s:wipe(%d)', a:bufnr, a:bufnr)
    augroup END
  endif
  call s:popups(a:bufnr)
endfunction

" The popups of the images of {bufnr} in the windows that show it: a
" window closed closes its popups.
function! s:popups(bufnr) abort
  let images = getbufvar(a:bufnr, 'goda_term_ui_shell_images', {})
  for winid in win_findbuf(a:bufnr)
    for [id, img] in items(images)
      let popup = get(img.popups, winid, 0)
      if popup > 0 && !empty(popup_getpos(popup))
        continue
      endif
      if empty(prop_find(#{type: s:prop, id: str2nr(id), bufnr: a:bufnr, lnum: 1, col: 1}))
        " Its line was deleted.
        call remove(images, id)
        call image_discard(img.image)
        continue
      endif
      " Its top-left corner on the line of the text property, at its
      " column; under its transparent pixels the background of the text
      " (not that of popups, Pmenu).
      let img.popups[winid] = popup_create('', #{
            \ textprop: s:prop, textpropid: str2nr(id), textpropwin: winid,
            \ pos: 'topleft', line: -1, col: 0, posinvert: v:false,
            \ clipwindow: v:true, fixed: v:true, wrap: v:false,
            \ padding: [0, 0, 0, 0], border: [0, 0, 0, 0],
            \ image: #{id: img.image}, zindex: 1, highlight: 'Normal',
            \ })
    endfor
  endfor
endfunction

function! s:wipe(bufnr) abort
  for img in values(getbufvar(a:bufnr, 'goda_term_ui_shell_images', {}))
    for popup in values(img.popups)
      call popup_close(popup)
    endfor
    call image_discard(img.image)
  endfor
  execute printf('autocmd! goda_term_ui_shell_image_%d', a:bufnr)
endfunction
