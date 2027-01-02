-- watch-journal.lua — record mpv playback in wajo's watch journal.
--
-- The journal itself is owned by `wajo` (in ~/.local/bin); this script only
-- forwards opens, progress, and completion as short-lived subprocess calls.
--
-- Notes on mpv behaviour this relies on:
--   * keep-open pauses at EOF instead of unloading the file, so completion is
--     detected from eof-reached rather than from end-file.
--   * time-pos updates arrive just after a seek, so seeks are saved after a
--     short debounce instead of reading the old position immediately.
--   * end-file fires for every transition (including quit), which makes it
--     the single place that flushes the final position of a file.
--   * shutdown writes a consistent snapshot of the journal for Drive sync.

local mp = require 'mp'
local utils = require 'mp.utils'
local msg = require 'mp.msg'
local options = require 'mp.options'

-- =============================================================================
-- Options (override with --script-opts=watch-journal-<name>=<value>)
-- =============================================================================

local opts = {
    wajo_path = (os.getenv('HOME') or '') .. '/.local/bin/wajo',
    tick = 10,            -- seconds between progress writes while playing
    hint = true,          -- OSD reminder of the last file in the same folder
    hint_duration = 6,    -- seconds the reminder stays on screen
    seek_delay = 0.3,     -- seconds to wait after a seek before saving
}
options.read_options(opts, 'watch-journal')

-- =============================================================================
-- State
-- =============================================================================

local cur = {
    path = nil,
    title = '',
    duration = 0,
    pos = nil,
    completed = false,
    seek_timer = nil,
}

local function fmt(value)
    return string.format('%.3f', value or 0)
end

local function call_wajo(args, capture)
    local argv = { opts.wajo_path }
    for i = 1, #args do
        argv[#argv + 1] = args[i]
    end
    local res = utils.subprocess({
        args = argv,
        capture_stdout = capture or false,
        playback_only = false,
        cancellable = false,
    })
    if res.error then
        msg.warn('wajo failed: ' .. tostring(res.error))
        return nil
    end
    if res.status ~= 0 then
        msg.warn('wajo exited with status ' .. tostring(res.status))
        return nil
    end
    return res.stdout
end

local function send_open()
    local out = call_wajo({
        '_record', 'open', cur.path, fmt(cur.duration), cur.title or '',
    }, true)
    if out and opts.hint then
        out = out:match('^%s*(.-)%s*$')
        if out ~= '' then
            msg.info('hint: ' .. out)
            mp.osd_message(out, opts.hint_duration)
        end
    end
end

local function send_pos()
    if not cur.path or cur.completed or cur.pos == nil then
        return
    end
    call_wajo({'_record', 'pos', cur.path, fmt(cur.pos), fmt(cur.duration)})
end

local function send_done()
    if not cur.path or cur.completed then
        return
    end
    cur.completed = true
    call_wajo({'_record', 'done', cur.path, fmt(cur.duration)})
end

local function send_done_again()
    if not cur.path then
        return
    end
    call_wajo({'_record', 'done', cur.path, fmt(cur.duration)})
end

-- =============================================================================
-- Playback tracking
-- =============================================================================

mp.register_event('file-loaded', function()
    if cur.seek_timer then
        cur.seek_timer:kill()
        cur.seek_timer = nil
    end
    cur.path = mp.get_property('path')
    cur.title = mp.get_property('media-title') or ''
    cur.duration = mp.get_property_number('duration') or 0
    cur.pos = nil
    cur.completed = false
    if cur.path then
        send_open()
    end
end)

mp.observe_property('time-pos', 'number', function(_, value)
    if value ~= nil then
        cur.pos = value
    end
end)

mp.observe_property('duration', 'number', function(_, value)
    if value ~= nil then
        cur.duration = value
    end
end)

mp.observe_property('eof-reached', 'bool', function(_, value)
    if value == true and cur.path and not cur.completed then
        send_done()
    end
end)

mp.observe_property('pause', 'bool', function(_, paused)
    if paused and cur.path and not cur.completed then
        send_pos()
    end
end)

mp.register_event('seek', function()
    if not cur.path or cur.completed then
        return
    end
    if cur.seek_timer then
        cur.seek_timer:kill()
    end
    -- time-pos still holds the pre-seek value at this point.
    cur.seek_timer = mp.add_timeout(opts.seek_delay, function()
        cur.seek_timer = nil
        send_pos()
    end)
end)

mp.register_event('end-file', function(event)
    if not cur.path then
        return
    end
    if cur.completed then
        -- Writes done again to drop the watch_later entry mpv may have just
        -- saved at EOF (keep-open keeps the end position instead of clearing).
        send_done_again()
    elseif event.reason == 'eof' then
        send_done()
    else
        send_pos()
    end
    cur.path = nil
end)

mp.register_event('shutdown', function()
    if cur.path then
        if cur.completed then
            -- mpv saves watch_later during quit before this handler runs; make
            -- sure a completed file does not keep a resume point at the credits.
            send_done_again()
        else
            send_pos()
        end
    end
    -- Snapshot to ~/Drive after the final position is in the live journal.
    -- wajo exits non-zero if it cannot, which only logs a warning in mpv.
    call_wajo({'backup'})
end)

mp.add_periodic_timer(tonumber(opts.tick) or 10, function()
    if not cur.path or cur.completed or cur.pos == nil then
        return
    end
    if mp.get_property_bool('pause', false) then
        return
    end
    if mp.get_property_bool('eof-reached', false) then
        return
    end
    send_pos()
end)
