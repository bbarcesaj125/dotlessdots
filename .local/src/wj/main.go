package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

var (
	pickerMode    = "tui"
	themeOverride = ""
)

const helpText = `wj - watch journal for mpv

usage:
  wj                      quick watch: pick a folder (pinned, favorites,
                          recent); Enter opens its episode list
  wj files                pick from recent files and URLs, Enter plays in mpv
  wj <dir>                folder view in episode order, cursor on the next
                          unwatched file; Enter plays in mpv
  wj last <dir>           show the last file played in <dir>
  wj last <dir> -o        play that file
  wj last <dir> -p        print only its path
  wj ls [dir]             plain listing, no picker (marks the picker default)
  wj pin <dir>            pin a folder to the top of quick watch
  wj unpin <dir>          remove the pin
  wj fav <dir>            mark a folder as a favorite
  wj unfav <dir>          remove the favorite mark
  wj done <path|url>      mark as finished
  wj undo <path|url>      mark as not finished
  wj rm <path|url>        remove an entry
  wj backup [dest]        write a consistent snapshot (default:
                          ~/Drive/Backups/watch-journal/journal.db)
  wj restore [src]        replace the live journal with a snapshot
                          (close mpv first; default source is the backup)
  wj --list-themes        list built-in TUI themes
  wj -h, --help           this help

picker modes (wj, wj files, wj <dir>):
  default              custom TUI: arrow-key back, clickable [← Back],
                       thumbnail preview, fuzzy filter, alt-p/alt-f/alt-t,
                       mouse support, stays open after mpv closes
  --picker=fzf, --fzf  terminal fzf pickers (previous behavior)
  --picker=tui          force the TUI; WJ_PICKER=tui|fzf sets the default

TUI keys: up/down move, enter plays a file or opens a folder, left arrow/esc
goes back (or quits on the first screen), type to filter, backspace edits the
filter, alt-p pin, alt-f favorite, alt-d toggle folders, alt-s toggle
not-started sort (mtime/numeric, remembered per folder), alt-g toggle grid
view (folder screen, session-only), alt-t preview toggle, ctrl-l redraw,
ctrl-c quit. A click on [← Back] goes back; clicking a row/tile selects it,
double-click plays/opens it. In the folder view, empty search sorts folders
first, then started/watched files by last played descending, then not-started
files by folder_sort from config.toml ("mtime" newest-modified-first default,
or "numeric" ascending S01E01, S01E02, ...); alt-s overrides the choice for
the current folder and persists it. Typing searches subfolders recursively
and matches filenames and folder paths, with folders shown via the 📁 icon
and their subfolder in its own column. Missing files are hidden by default;
set show_missing = true in config.toml to list them. Grid view shows
folder contents as thumbnail tiles (arrow keys move in 2D, Esc/back button
goes back; folders follow the same alt-d toggle).

TUI theme: --theme=<name> (also WJ_THEME=<name>), or ` + "`theme = \"...\"`" + ` in
~/.config/wj/config.toml; default is "terminal" (follows terminal colors).
Run ` + "`wj --list-themes`" + ` for built-ins; [colors] in config.toml overrides any
role with #rrggbb or "default".

mpv records automatically through ~/.config/mpv/scripts/watch-journal.lua.
A snapshot is also written when an mpv session ends and after changes made
through wj. The live database lives in
~/Projects/machine-priv/watch-journal/journal.db; set WJ_DB / WJ_BACKUP to
override the live or backup path.
`

// --- picker / theme argument extraction -------------------------------------

type globalFlags struct {
	picker    string
	theme     string
	listTheme bool
}

func extractGlobalFlags(argv []string) (globalFlags, []string, error) {
	var flags globalFlags
	var rest []string
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		switch {
		case arg == "--fzf":
			flags.picker = "fzf"
		case arg == "--tui":
			flags.picker = "tui"
		case strings.HasPrefix(arg, "--picker="):
			flags.picker = strings.TrimPrefix(arg, "--picker=")
		case arg == "--picker":
			if i+1 >= len(argv) {
				return flags, rest, errors.New("missing value for --picker")
			}
			i++
			flags.picker = argv[i]
		case arg == "--list-themes":
			flags.listTheme = true
		case strings.HasPrefix(arg, "--theme="):
			flags.theme = strings.TrimPrefix(arg, "--theme=")
		case arg == "--theme":
			if i+1 >= len(argv) {
				return flags, rest, errors.New("missing value for --theme")
			}
			i++
			flags.theme = argv[i]
		default:
			rest = append(rest, arg)
		}
	}
	return flags, rest, nil
}

// --- mpv ---------------------------------------------------------------------

// runMpv plays entry as a child process and returns its exit status.
// The second result is false when mpv could not be started (missing file or
// player). SIGINT is left for mpv while the parent keeps waiting so closing
// mpv returns to the picker instead of killing wj.
func runMpv(entry *Entry) (int, bool) {
	if entry.Kind == "file" && !fileExists(entry.Key) {
		fmt.Fprintf(os.Stderr, "wj: missing file: %s\n", entry.Key)
		return 0, false
	}
	args := []string{}
	if entry.Kind == "file" && entry.Completed == 0 && entry.Position > 1.0 && !watchLaterBacked(entry.Key) {
		args = append(args, fmt.Sprintf("--start=%.3f", entry.Position))
	}
	args = append(args, "--", entry.Key)
	cmd := exec.Command("mpv", args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "wj: mpv not found")
		return 0, false
	}
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case <-sigCh:
			// mpv receives the same terminal signal; keep waiting for it.
		case err := <-done:
			if err == nil {
				return 0, true
			}
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					return 130, true
				}
				return exitErr.ExitCode(), true
			}
			return 1, true
		}
	}
}

// --- plain commands ----------------------------------------------------------

func cmdLs(args []string) int {
	if len(args) > 0 {
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "usage: wj ls [dir]")
			return 2
		}
		entries, _ := listDirEntries(args[0])
		if len(entries) == 0 {
			fmt.Println("no entries")
			return 0
		}
		statuses := make([]string, len(entries))
		width := 0
		for i, e := range entries {
			statuses[i] = entryStatusPlain(e)
			if w := textCells(statuses[i]); w > width {
				width = w
			}
		}
		pos := defaultIndex(entries)
		for i, e := range entries {
			when := "never"
			if e.LastPlayed != 0 {
				when = relTime(e.LastPlayed)
			}
			mark := " "
			if i == pos-1 {
				mark = ">"
			}
			fmt.Printf("%s %s  %s  %s\n", mark, cellPad(statuses[i], width), sanitize(e.Name), when)
		}
		return 0
	}
	entries := recentEntries()
	if len(entries) == 0 {
		fmt.Println("no entries")
		return 0
	}
	width := 0
	for _, e := range entries {
		if w := textCells(entryStatusPlain(e)); w > width {
			width = w
		}
	}
	for _, e := range entries {
		where := compactDir(e.Dir)
		if e.Kind == "url" {
			where = urlHost(e.Key)
		}
		fmt.Printf("%s  %s  %s  %s\n", cellPad(entryStatusPlain(e), width), sanitize(e.Name), where, relTime(e.LastPlayed))
	}
	return 0
}

func cmdLast(args []string) int {
	pathOnly, openIt := false, false
	target := ""
	for _, arg := range args {
		switch {
		case arg == "-p" || arg == "--path":
			pathOnly = true
		case arg == "-o" || arg == "--open":
			openIt = true
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(os.Stderr, "wj: unknown option for last: %s\n", arg)
			return 2
		case target == "":
			target = arg
		default:
			fmt.Fprintln(os.Stderr, "usage: wj last <dir> [-o|--open] [-p|--path]")
			return 2
		}
	}
	if target == "" {
		fmt.Fprintln(os.Stderr, "usage: wj last <dir> [-o|--open] [-p|--path]")
		return 2
	}
	expanded := expandUser(target)
	if abs, err := filepath.Abs(expanded); err == nil {
		expanded = abs
	}
	if info, err := os.Stat(expanded); err == nil && !info.IsDir() {
		expanded = filepath.Dir(expanded)
	}
	root := canonicalDir(expanded)
	db, err := openDB()
	if err != nil {
		fmt.Fprintf(os.Stderr, "wj: %v\n", err)
		return 1
	}
	defer db.Close()
	row := db.QueryRow(`SELECT `+entryColumns+` FROM entries WHERE kind='file' AND dir=? ORDER BY last_played DESC LIMIT 1`, root)
	entry, err := scanEntry(row)
	if errors.Is(err, sql.ErrNoRows) || entry == nil {
		fmt.Fprintf(os.Stderr, "wj: no history in %s\n", shorten(root))
		return 1
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "wj: %v\n", err)
		return 1
	}
	entry.Missing = !fileExists(entry.Key)
	if pathOnly {
		fmt.Println(entry.Key)
		return 0
	}
	if openIt {
		if status, ok := runMpv(entry); ok {
			return status
		}
		return 1
	}
	fmt.Println(entry.Key)
	fmt.Printf("%s · last played %s\n", entryStatusPlain(entry), relTime(entry.LastPlayed))
	return 0
}

func cmdDirFlag(args []string, cmdname, field string, value int) int {
	if len(args) != 1 {
		fmt.Fprintf(os.Stderr, "usage: wj %s <dir>\n", cmdname)
		return 2
	}
	raw := args[0]
	if value == 1 {
		expanded := expandUser(raw)
		if abs, err := filepath.Abs(expanded); err == nil {
			expanded = abs
		}
		if info, err := os.Stat(expanded); err != nil || !info.IsDir() {
			fmt.Fprintf(os.Stderr, "wj: not a directory: %s\n", raw)
			return 1
		}
	}
	path, err := setDirFlag(raw, field, value)
	if err != nil {
		if err.Error() == "not in folder list" {
			fmt.Fprintf(os.Stderr, "wj: not in folder list: %s\n", path)
		} else {
			fmt.Fprintf(os.Stderr, "wj: %v\n", err)
		}
		return 1
	}
	fmt.Printf("%s: %s\n", cmdname, path)
	return 0
}

func entryExists(key string) bool {
	db, err := openDB()
	if err != nil {
		return false
	}
	defer db.Close()
	var k string
	return db.QueryRow(`SELECT key FROM entries WHERE key=?`, key).Scan(&k) == nil
}

func cmdMark(args []string, action string) int {
	if len(args) != 1 {
		fmt.Fprintf(os.Stderr, "usage: wj %s <path|url>\n", action)
		return 2
	}
	raw := args[0]
	key, _ := resolveKey(raw)
	if action == "done" {
		if err := recordDone(raw, 0); err != nil {
			fmt.Fprintf(os.Stderr, "wj: %v\n", err)
			return 1
		}
		fmt.Printf("marked done: %s\n", key)
		return 0
	}
	exists := entryExists(key)
	if action == "rm" {
		if !exists {
			fmt.Fprintf(os.Stderr, "wj: not in journal: %s\n", key)
			return 1
		}
		db, err := openDB()
		if err != nil {
			fmt.Fprintf(os.Stderr, "wj: %v\n", err)
			return 1
		}
		_, err = db.Exec(`DELETE FROM entries WHERE key=?`, key)
		db.Close()
		if err != nil {
			fmt.Fprintf(os.Stderr, "wj: %v\n", err)
			return 1
		}
		autoBackup()
		fmt.Printf("removed: %s\n", key)
		return 0
	}
	if action == "undo" {
		if !exists {
			fmt.Fprintf(os.Stderr, "wj: not in journal: %s\n", key)
			return 1
		}
		db, err := openDB()
		if err != nil {
			fmt.Fprintf(os.Stderr, "wj: %v\n", err)
			return 1
		}
		_, err = db.Exec(`UPDATE entries SET completed=0, position=0, last_played=? WHERE key=?`, nowUnix(), key)
		db.Close()
		if err != nil {
			fmt.Fprintf(os.Stderr, "wj: %v\n", err)
			return 1
		}
		autoBackup()
		fmt.Printf("marked undo: %s\n", key)
		return 0
	}
	return 2
}

func cmdBackup(args []string) int {
	if len(args) > 1 {
		fmt.Fprintln(os.Stderr, "usage: wj backup [dest]")
		return 2
	}
	dest := backupFile()
	if len(args) == 1 {
		dest = args[0]
	}
	written, err := backupTo(dest)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wj: backup failed: %v\n", err)
		return 1
	}
	fmt.Printf("backed up: %s\n", written)
	return 0
}

func cmdRestore(args []string) int {
	if len(args) > 1 {
		fmt.Fprintln(os.Stderr, "usage: wj restore [src]")
		return 2
	}
	src := backupFile()
	if len(args) == 1 {
		src = args[0]
	}
	if err := restoreFrom(src); err != nil {
		fmt.Fprintf(os.Stderr, "wj: restore failed: %v\n", err)
		return 1
	}
	fmt.Printf("restored from: %s\n", expandUser(src))
	return 0
}

func cmdRecord(args []string) int {
	if len(args) < 2 {
		return 2
	}
	event, raw := args[0], args[1]
	parseFloat := func(idx int) float64 {
		if idx >= len(args) {
			return 0
		}
		v, err := strconv.ParseFloat(args[idx], 64)
		if err != nil {
			return 0
		}
		return v
	}
	var err error
	switch event {
	case "open":
		duration := parseFloat(2)
		title := ""
		if len(args) > 3 {
			title = args[3]
		}
		var hint string
		hint, err = recordOpen(raw, duration, title)
		if err == nil && hint != "" {
			fmt.Println(hint)
		}
	case "pos":
		position := parseFloat(2)
		duration := parseFloat(3)
		err = recordPosition(raw, position, duration)
	case "done":
		duration := parseFloat(2)
		err = recordDone(raw, duration)
	default:
		return 2
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "wj _record: %v\n", err)
		return 1
	}
	return 0
}

func cmdToggle(args []string) int {
	if len(args) != 2 || (args[0] != "pin" && args[0] != "favorite") {
		return 2
	}
	if _, ok := toggleDirFlag(args[1], args[0]); !ok {
		return 1
	}
	return 0
}

func cmdDirsRows(args []string) int {
	orderFile := ""
	if len(args) > 0 {
		if len(args) == 2 && args[0] == "--order" {
			orderFile = args[1]
		} else {
			return 2
		}
	}
	dirs := allDirs()
	if orderFile != "" {
		if data, err := os.ReadFile(orderFile); err == nil {
			var keys []string
			if json.Unmarshal(data, &keys) == nil {
				byPath := map[string]*Dir{}
				for _, d := range dirs {
					byPath[d.Path] = d
				}
				var ordered []*Dir
				for _, key := range keys {
					if d, ok := byPath[key]; ok {
						ordered = append(ordered, d)
					}
				}
				dirs = ordered
			} else {
				dirs = orderDirs(dirs)
			}
		} else {
			dirs = orderDirs(dirs)
		}
	} else {
		dirs = orderDirs(dirs)
	}
	for _, line := range fzfDirsLines(dirs) {
		fmt.Println(line)
	}
	return 0
}

// --- main --------------------------------------------------------------------

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(argv []string) int {
	flags, argv, err := extractGlobalFlags(argv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wj: %v\n", err)
		return 2
	}
	if flags.listTheme {
		printThemes()
		return 0
	}
	themeOverride = flags.theme
	mode := flags.picker
	if mode == "" {
		mode = os.Getenv("WJ_PICKER")
	}
	if mode == "" {
		mode = "tui"
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "tui" && mode != "fzf" {
		fmt.Fprintf(os.Stderr, "wj: unknown picker mode '%s' (use tui or fzf)\n", mode)
		return 2
	}
	pickerMode = mode
	if len(argv) == 0 {
		return pickDirs("")
	}
	cmd := argv[0]
	switch cmd {
	case "-h", "--help", "help":
		fmt.Print(helpText)
		return 0
	case "dirs", "d":
		if len(argv) > 1 {
			fmt.Fprintln(os.Stderr, "usage: wj")
			return 2
		}
		return pickDirs("")
	case "files":
		if len(argv) > 1 {
			fmt.Fprintln(os.Stderr, "usage: wj files")
			return 2
		}
		return pickFiles()
	case "pin":
		return cmdDirFlag(argv[1:], "pin", "pinned", 1)
	case "unpin":
		return cmdDirFlag(argv[1:], "unpin", "pinned", 0)
	case "fav":
		return cmdDirFlag(argv[1:], "fav", "favorite", 1)
	case "unfav":
		return cmdDirFlag(argv[1:], "unfav", "favorite", 0)
	case "ls":
		return cmdLs(argv[1:])
	case "last":
		return cmdLast(argv[1:])
	case "done", "undo", "rm":
		return cmdMark(argv[1:], cmd)
	case "backup":
		return cmdBackup(argv[1:])
	case "restore":
		return cmdRestore(argv[1:])
	case "_record":
		return cmdRecord(argv[1:])
	case "_toggle":
		return cmdToggle(argv[1:])
	case "_dirs-rows":
		return cmdDirsRows(argv[1:])
	case "_ui":
		return cmdUI(argv[1:])
	}
	if strings.HasPrefix(cmd, "-") {
		fmt.Fprintf(os.Stderr, "wj: unknown option: %s\nTry 'wj --help'.\n", cmd)
		return 2
	}
	expanded := expandUser(cmd)
	if info, err := os.Stat(expanded); err == nil && info.IsDir() {
		if len(argv) > 1 {
			fmt.Fprintln(os.Stderr, "usage: wj [dir]")
			return 2
		}
		return pickDirs(cmd)
	}
	fmt.Fprintf(os.Stderr, "wj: not a directory or known command: %s\nTry 'wj --help'.\n", cmd)
	return 2
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
