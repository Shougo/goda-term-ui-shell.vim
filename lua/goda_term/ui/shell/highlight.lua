-- The highlights of the output of a command on Neovim, for
-- goda_term#ui#shell#_flush(): the loop over them in Lua (Vim has
-- autoload/goda_term/ui/shell/highlight.vim).

local M = {}

--- Add the highlights of the lines of the output.
--
-- @param bufnr      buffer
-- @param ns         namespace of goda-term-ui-shell
-- @param highlights list of {group, name, priority, ranges}, the ranges
--                   {lnum, col, lnum, the col after it} (as Vim has them)
-- @return list of the groups that do not exist (in the order found)
function M.add(bufnr, ns, highlights)
  local missing = {}
  local set_extmark = vim.api.nvim_buf_set_extmark
  for _, h in ipairs(highlights) do
    local group = h[1]
    if vim.fn.hlexists(group) == 1 then
      local opts = { hl_group = group, priority = h[3], strict = false }
      for _, r in ipairs(h[4]) do
        opts.end_col = r[4] - 1
        set_extmark(bufnr, ns, r[1] - 1, r[2] - 1, opts)
      end
    elseif not vim.tbl_contains(missing, group) then
      missing[#missing + 1] = group
    end
  end
  return missing
end

return M
