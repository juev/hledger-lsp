-- Opt-in edited-line diagnostics for Neovim 0.12+.
local group = vim.api.nvim_create_augroup('HledgerEditingDiagnostics', { clear = true })
local active = {}
local method = 'hledger/didChangeEditingLine'

local function report(client, buf, line)
  local sent = client:notify(method, {
    textDocument = { uri = vim.uri_from_bufnr(buf), version = vim.lsp.util.buf_versions[buf] },
    line = line == nil and vim.NIL or line,
  }, buf)
  active[buf] = sent and line ~= nil and { client = client, line = line } or nil
end

vim.api.nvim_create_autocmd('LspNotify', {
  group = group,
  callback = function(ev)
    local name = ev.data.method
    if name ~= 'textDocument/didChange' and name ~= 'textDocument/didSave' then
      return
    end
    local client = vim.lsp.get_client_by_id(ev.data.client_id)
    local experimental = client and client.server_capabilities.experimental
    if type(experimental) ~= 'table' or not (experimental.hledgerDiagnostics or {}).editingLine then
      return
    end

    local line
    if name == 'textDocument/didChange' then
      local params = ev.data.params
      if params.textDocument.version ~= vim.lsp.util.buf_versions[ev.buf] then
        return -- A newer edit will send its own notification.
      end
      if ev.buf == vim.api.nvim_get_current_buf() then
        line = vim.api.nvim_win_get_cursor(0)[1] - 1
        -- Only defer for single-line edits still under the cursor, not paste,
        -- whole-buffer format, or edits in a different buffer.
        for _, change in ipairs(params.contentChanges) do
          local range = change.range
          if not range or range.start.line ~= line or range['end'].line ~= line or change.text:find('\n', 1, true) then
            line = nil
            break
          end
        end
      end
    end
    if line ~= nil or active[ev.buf] then
      report(client, ev.buf, line)
    end
  end,
})

vim.api.nvim_create_autocmd({ 'CursorMoved', 'CursorMovedI', 'WinLeave', 'BufLeave', 'FocusLost' }, {
  group = group,
  callback = function(ev)
    local edit = active[ev.buf]
    if not edit then
      return
    end
    if ev.event ~= 'CursorMoved' and ev.event ~= 'CursorMovedI' or vim.api.nvim_win_get_cursor(0)[1] - 1 ~= edit.line then
      report(edit.client, ev.buf, nil)
    end
  end,
})

vim.api.nvim_create_autocmd('LspDetach', {
  group = group,
  callback = function(ev)
    local edit = active[ev.buf]
    if edit and edit.client.id == ev.data.client_id then
      active[ev.buf] = nil
    end
  end,
})
