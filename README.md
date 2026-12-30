# dotlessdots

My Arch Linux dotfiles, managed as a bare Git repository with `$HOME` as the
working tree and the `dotfiles` wrapper as the Git frontend.

## Current setup

| Area | Tools |
| --- | --- |
| Compositor | [Niri](https://github.com/YaLTeR/niri) |
| Bar | Waybar |
| Launcher | Fuzzel |
| Notifications | Mako |
| Terminal | kitty |
| Shell | zsh |
| File manager | Thunar |
| Media | mpv |
| Editor | vim |
| Graphics | GIMP, Synfig, Inkscape |
| Wallpaper | awww |
| Lock / idle | swaylock, swayidle |
| Night light | wlsunset |
| Clipboard | cliphist |
| Audio | PipeWire (`wpctl`), playerctl |
| Brightness | brightnessctl |

## Repository layout

| Path | Purpose |
| --- | --- |
| `.config/niri/config.kdl` | Niri entrypoint; includes `conf.d/` |
| `.config/niri/conf.d/` | Input, outputs, layout, binds, startup, window rules |
| `.config/waybar/` | Waybar configuration and style |
| `.config/xkb/symbols/` | Custom XKB layouts (Arabic transliteration) |
| `.config/systemd/user/` | User units and timers |
| `.local/bin/` | Custom executables |
| `.local/src/wj/` | Go sources for `wj` (built to `.local/bin/wj`) |
| `.local/src/wj-qt/` | Qt Quick (QML) interface for `wj` (`wj-qt`) |
| `.agents/skills/` | Agent skills |
| `AGENTS.md` | Agent instructions |

## Custom scripts

| Script | Purpose |
| --- | --- |
| `power-menu` | Fuzzel power menu: lock, logout, suspend, reboot, shutdown |
| `display-scale` | Per-monitor scale switching and toggling |
| `wallpaper-rotate` | Rotates local and cached online wallpapers with awww |
| `clipboard-menu` | Cliphist picker |
| `waybar-weather` | Waybar weather module |
| `waybar-disk` | Waybar disk usage module |
| `keepass-toggle` | Show / hide the KeePassXC window under niri |
| `keyboard-layout-help` | Keycap overlay for the Arabic transliteration layout |
| `kpx-tidy` | Dedupe and reorganize a KeePassXC database after a LastPass import |
| `pia-toggle` | Toggle a systemd-managed VPN tunnel from waybar or a keybind |
| `gdrive-sync` | Rclone Google Drive sync |
| `rsyncvps` | VPS backup helper |
| `vid-download` | Downloads a clipboard `yt-dlp` command |
| `iptv` | Small command-line IPTV client for public subscriptions |
| `wj` | Watch journal for mpv (Go): custom TUI (thumbnails, themes, quick watch, pins/favorites) plus fzf mode and Drive snapshots |
| `wj-py` | Previous Python implementation of `wj`, kept as an alternative |
| `wj-qt` | Qt Quick (QML) browser for the `wj` watch journal (system theme, external mpv) |
| `img-pdf` | Build a document-like PDF from images |
| `ovh-debian-bootstrap` | Harden a fresh OVH Debian VPS |
| `dotfiles` | Git wrapper for the bare repository |

## Building wj

`wj` is a Go program; its sources live in `.local/src/wj/` and the binary
at `.local/bin/wj` is ignored by Git. Rebuild it with:

```bash
cd ~/.local/src/wj && go build -o ~/.local/bin/wj .
```

The earlier Python implementation is kept as `~/.local/bin/wj-py` (tracked).

## wj-qt

`wj-qt` is a Qt Quick (QML) desktop browser modeled after Dolphin: places
sidebar, recursive search, thumbnail grid/details views, context menus, and
system theme/palette (Fusion). It launches external `mpv` and reuses the Go
`wj _ui` JSON bridge for all journal/search/thumbnail/sort logic.

```bash
wj-qt              # opens Quick Watch
wj-qt <folder>     # opens a folder directly
```

Requires PySide6 (Qt 6 QML runtime); a desktop entry is installed as
`wj-qt.desktop` for fuzzel launchers. The terminal `wj` remains the TUI.

## Local configuration

Machine-specific settings and credentials are kept out of Git. Copy the
example files and fill in your own values:

```bash
cp ~/.config/rsyncvps/config.example ~/.config/rsyncvps/config
cp ~/.config/vid-download/config.example ~/.config/vid-download/config
```

Other local configuration and cache directories are ignored by `.gitignore`.

## Screenshot

![Niri desktop](Screenshot.png)
