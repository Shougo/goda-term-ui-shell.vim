-- The images of the output of a command in Neovim: kitty's Unicode
-- placeholders (U+10EEEE with diacritics, the image id in the foreground
-- color) that the terminal draws as the image, in virtual text at the line
-- of its marker. They move, scroll and are clipped with the text. The image
-- goes to the terminal with nvim_ui_send() as a virtual placement (U=1).
-- It needs a terminal that draws placeholders (kitty, Ghostty, ng), and
-- 'termguicolors' in a terminal (the id is a 24-bit color).

local M = {}

local ns = vim.api.nvim_create_namespace('goda_term_ui_shell_image')

-- The size of a cell in pixels, from the answer to CSI 16t ({width,
-- height}); nil until then.
local cell = nil
local querying = false

-- The ids of the images of each buffer, deleted from the terminal when it
-- is wiped out.
local images = {}
local count = 0

local function has_tty()
  for _, ui in ipairs(vim.api.nvim_list_uis()) do
    if ui.stdout_tty then
      return true
    end
  end
  return false
end

--- Asks the terminal the size of a cell (CSI 16t), once: the answer comes
-- later.
function M.query()
  if cell or querying or not has_tty() or not (vim.tty and vim.tty.request) then
    return
  end
  querying = true
  vim.tty.request('\27[16t', {
    timeout = 1000,
    on_timeout = function()
      querying = false
    end,
  }, function(resp)
    local h, w = resp:match('^\27%[6;(%d+);(%d+)t$')
    if not h then
      return false
    end
    cell = { tonumber(w), tonumber(h) }
    querying = false
    return true
  end)
end

--- How images are shown (goda_term#ui#shell#_image_info()): nothing (an
-- empty dict) without a terminal to draw them; the size of a cell is 10x20
-- until the terminal tells it.
function M.info()
  if not has_tty() then
    return vim.empty_dict()
  end
  M.query()
  return { cell = cell or { 10, 20 }, format = 'png', blankLines = false }
end

-- A new image id of 24 bits: the first bit set, 10 of the process (two
-- Neovim in one terminal), 13 of a count.
local function new_id()
  count = (count + 1) % 0x2000
  local pid = bit.band(vim.fn.getpid(), 0x3FF)
  return bit.bor(0x800000, bit.lshift(pid, 13), count)
end

-- Sends the PNG data (base64) of the image id to the terminal, for cols x
-- rows cells of placeholders.
local function transmit(id, data, cols, rows)
  local chunk = 4096
  for i = 1, #data, chunk do
    local more = (i + chunk <= #data) and 1 or 0
    local ctrl = i == 1
        and ('a=T,f=100,t=d,U=1,i=%d,c=%d,r=%d,q=2,m=%d'):format(id, cols, rows, more)
      or ('m=%d'):format(more)
    vim.api.nvim_ui_send('\27_G' .. ctrl .. ';' .. data:sub(i, i + chunk - 1) .. '\27\\')
  end
end

local function wipe(bufnr)
  for _, id in ipairs(images[bufnr] or {}) do
    vim.api.nvim_ui_send(('\27_Ga=d,d=I,i=%d,q=2\27\\'):format(id))
  end
  images[bufnr] = nil
end

--- Shows the image (goda_term#ui#shell#_image()) at the column col (in
-- bytes, from 1) of the line lnum of bufnr: its first row on the line when
-- nothing is after it there, the others in virtual lines under it; over
-- the lines of its rows when the command wrote them (image.lines).
function M.show(bufnr, lnum, col, image)
  local id = new_id()
  transmit(id, image.data, image.cols, image.rows)
  local group = ('GodaTermUiShellImage%d'):format(id)
  vim.api.nvim_set_hl(0, group, { fg = id })

  if image.lines then
    -- The command wrote its rows (as spaces now): over them.
    for r, row in ipairs(image.placeholders) do
      local l = vim.api.nvim_buf_get_lines(bufnr, lnum + r - 2, lnum + r - 1, false)[1]
      if l == nil then
        break
      end
      vim.api.nvim_buf_set_extmark(bufnr, ns, lnum + r - 2, math.min(col - 1, #l), {
        virt_text = { { row, group } },
        virt_text_pos = 'overlay',
      })
    end
    return M.track(bufnr, id)
  end

  local line = vim.api.nvim_buf_get_lines(bufnr, lnum - 1, lnum, false)[1] or ''
  col = math.min(col, #line + 1)
  local indent = (' '):rep(vim.fn.strdisplaywidth(line:sub(1, col - 1)))
  local rows = image.placeholders
  local opts = {}
  local first = 1
  if col > #line then
    opts.virt_text = { { rows[1], group } }
    opts.virt_text_pos = 'overlay'
    first = 2
  end
  local virt_lines = {}
  for r = first, #rows do
    local l = { { rows[r], group } }
    if indent ~= '' then
      table.insert(l, 1, { indent })
    end
    virt_lines[#virt_lines + 1] = l
  end
  if #virt_lines > 0 then
    opts.virt_lines = virt_lines
  end
  vim.api.nvim_buf_set_extmark(bufnr, ns, lnum - 1, col - 1, opts)
  M.track(bufnr, id)
end

--- Keeps the image id of bufnr, to delete it from the terminal when bufnr
-- is wiped out.
function M.track(bufnr, id)
  if not images[bufnr] then
    images[bufnr] = {}
    vim.api.nvim_create_autocmd('BufWipeout', {
      buffer = bufnr,
      once = true,
      callback = function()
        wipe(bufnr)
      end,
    })
  end
  table.insert(images[bufnr], id)
end

return M
