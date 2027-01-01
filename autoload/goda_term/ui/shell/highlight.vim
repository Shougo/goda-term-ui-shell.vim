vim9script

# The highlights of the output of a command on Vim, for
# goda_term#ui#shell#_flush() (Neovim has
# lua/goda_term/ui/shell/highlight.lua).

# Add the highlights of the output to bufnr: [group, name, priority, ranges],
# the ranges of a text property as prop_add_list() has them. Returns the
# groups that do not exist (in the order found).
export def Add(bufnr: number, highlights: list<any>): list<string>
  var missing: list<string> = []
  for [group, name, priority, ranges] in highlights
    if !hlexists(group)
      if index(missing, group) < 0
        add(missing, group)
      endif
      continue
    endif
    if empty(prop_type_get(name, {bufnr: bufnr}))
      prop_type_add(name, {bufnr: bufnr, highlight: group,
        priority: priority, override: true})
    endif
    prop_add_list({bufnr: bufnr, type: name}, ranges)
  endfor
  return missing
enddef
