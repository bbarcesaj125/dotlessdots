package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// JSON bridge for non-terminal frontends (currently wj-qt). Everything here
// reuses the same folder/search/sort/thumbnail logic as the TUI.

type uiRow struct {
	Key      string `json:"key"`
	Kind     string `json:"kind"` // file | folder
	Name     string `json:"name"`
	RelDir   string `json:"rel_dir"`
	Status   string `json:"status"`
	State    string `json:"state"` // folder|finished|progress|not_started|missing
	Thumb    string `json:"thumb,omitempty"`
	Missing  bool   `json:"missing"`
	Pinned   bool   `json:"pinned,omitempty"`
	Favorite bool   `json:"favorite,omitempty"`
	When     string `json:"when"`
	NameHits []int  `json:"name_hits,omitempty"`
	RelHits  []int  `json:"rel_hits,omitempty"`
}

type uiFolderResult struct {
	Root        string  `json:"root"`
	Query       string  `json:"query"`
	Sort        string  `json:"sort"`
	ShowFolders bool    `json:"show_folders"`
	ShowMissing bool    `json:"show_missing"`
	Rows        []uiRow `json:"rows"`
}

type uiDir struct {
	Path         string `json:"path"`
	Name         string `json:"name"`
	Group        string `json:"group"` // pinned | favorite | recent
	Pinned       bool   `json:"pinned"`
	Favorite     bool   `json:"favorite"`
	Missing      bool   `json:"missing"`
	LatestName   string `json:"latest_name,omitempty"`
	LatestStatus string `json:"latest_status,omitempty"`
	LatestState  string `json:"latest_state,omitempty"`
	When         string `json:"when"`
}

func stateOfEntry(e *Entry) string {
	if e.Missing {
		return "missing"
	}
	if e.Completed != 0 {
		return "finished"
	}
	if e.Position > 0 {
		return "progress"
	}
	return "not_started"
}

func uiDirList() []uiDir {
	var out []uiDir
	for _, d := range orderedDirs() {
		item := uiDir{
			Path: d.Path, Name: filepath.Base(d.Path),
			Pinned: d.Pinned != 0, Favorite: d.Favorite != 0, Missing: d.Missing,
			When: "never",
		}
		if d.LastOpened != 0 {
			item.When = relTime(d.LastOpened)
		}
		if d.Pinned != 0 {
			item.Group = "pinned"
		} else if d.Favorite != 0 {
			item.Group = "favorite"
		} else {
			item.Group = "recent"
		}
		if d.Latest != nil {
			item.LatestName = sanitize(d.Latest.Name)
			item.LatestStatus = entryStatusPlain(d.Latest)
			item.LatestState = stateOfEntry(d.Latest)
		}
		out = append(out, item)
	}
	return out
}

func sortedHitIndices(query, text string) []int {
	hits := termHits(query, text)
	if len(hits) == 0 {
		return nil
	}
	out := make([]int, 0, len(hits))
	for i := range hits {
		out = append(out, i)
	}
	sort.Ints(out)
	return out
}

func buildUIFolder(dirArg, query string, showFolders, showMissing bool, sortOverride string) (uiFolderResult, error) {
	root := canonicalDir(dirArg)
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return uiFolderResult{}, fmt.Errorf("not a directory: %s", dirArg)
	}
	cfg, err := loadUIConfig()
	if err != nil {
		return uiFolderResult{}, err
	}
	sortMode := ""
	if sortOverride != "" {
		v := strings.ToLower(strings.TrimSpace(sortOverride))
		if v != "mtime" && v != "numeric" {
			return uiFolderResult{}, errors.New("sort must be mtime or numeric")
		}
		sortMode = v
	} else if pref, ok := folderSortPref(root); ok {
		sortMode = pref
	} else {
		sortMode = normalizeFolderSort(cfg.FolderSort)
	}
	app := &TuiApp{ShowFolders: showFolders, ShowMissing: showMissing}
	screen := &Screen{Kind: "folder", Root: root, SortMode: sortMode}
	queryActive := strings.TrimSpace(query) != ""
	if queryActive {
		files, dirs := scanFolderTree(root)
		screen.Index = &FolderIndex{ready: true, files: files, dirs: dirs}
	}
	candidates := app.folderCandidates(screen, queryActive)
	dirFlags := map[string][2]bool{}
	for _, d := range allDirs() {
		dirFlags[d.Path] = [2]bool{d.Pinned != 0, d.Favorite != 0}
	}

	type scored struct {
		order int
		score int
		cand  folderCandidate
		name  string
		rel   string
	}
	var list []scored
	terms := strings.Fields(strings.ToLower(query))
	for order, cand := range candidates {
		name := ""
		if cand.isFolder {
			name = sanitize(cand.name)
		} else if cand.entry != nil {
			name = sanitize(cand.entry.Name)
		}
		rel := sanitize(cand.relDir)
		score := 0
		if len(terms) > 0 {
			search := name
			if rel != "" {
				search = name + "\x00" + rel
			}
			s, _, ok := fuzzyMatch(query, search)
			if !ok {
				continue
			}
			score = s
		}
		list = append(list, scored{order: order, score: score, cand: cand, name: name, rel: rel})
	}
	if len(terms) > 0 {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].score != list[j].score {
				return list[i].score > list[j].score
			}
			return list[i].order < list[j].order
		})
	}

	rows := make([]uiRow, 0, len(list))
	for _, item := range list {
		cand := item.cand
		row := uiRow{Key: cand.path, RelDir: item.rel}
		if cand.isFolder {
			row.Kind = "folder"
			row.Name = item.name
			row.Status = "folder"
			row.State = "folder"
			row.When = "—"
			if f, ok := dirFlags[cand.path]; ok {
				row.Pinned, row.Favorite = f[0], f[1]
			}
		} else {
			if cand.entry == nil {
				continue
			}
			e := cand.entry
			row.Kind = "file"
			row.Name = item.name
			row.Status = entryStatusPlain(e)
			row.State = stateOfEntry(e)
			row.Missing = e.Missing
			if e.LastPlayed != 0 {
				row.When = relTime(e.LastPlayed)
			} else {
				row.When = "never"
			}
			if !e.Missing && fileExists(e.Key) {
				row.Thumb = e.Key
			}
		}
		if len(terms) > 0 {
			row.NameHits = sortedHitIndices(query, item.name)
			row.RelHits = sortedHitIndices(query, item.rel)
		}
		rows = append(rows, row)
	}
	return uiFolderResult{
		Root: root, Query: query, Sort: sortMode,
		ShowFolders: showFolders, ShowMissing: showMissing, Rows: rows,
	}, nil
}

// --- config updates (comment-preserving top-level key writes) -----------------

func updateConfigValue(key, value string) error {
	var formatted string
	switch key {
	case "show_missing":
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "1", "yes", "on":
			formatted = "true"
		case "false", "0", "no", "off":
			formatted = "false"
		default:
			return errors.New("show_missing must be true or false")
		}
	case "folder_sort":
		v := strings.ToLower(strings.TrimSpace(value))
		if v != "mtime" && v != "numeric" {
			return errors.New("folder_sort must be mtime or numeric")
		}
		formatted = `"` + v + `"`
	default:
		return fmt.Errorf("unknown config key: %s", key)
	}
	path := configPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	text := string(raw)
	lines := strings.Split(text, "\n")
	// Drop the trailing empty element produced by a final newline; re-added below.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	section := ""
	insertAt := -1
	replaced := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if insertAt < 0 {
				insertAt = i
			}
			section = trimmed
			continue
		}
		if section != "" {
			continue
		}
		if eq := strings.Index(line, "="); eq >= 0 {
			if strings.TrimSpace(line[:eq]) == key {
				lines[i] = key + " = " + formatted
				replaced = true
				break
			}
		}
	}
	if !replaced {
		newLine := key + " = " + formatted
		if insertAt < 0 {
			lines = append(lines, newLine)
		} else {
			lines = append(lines, "")
			copy(lines[insertAt+1:], lines[insertAt:])
			lines[insertAt] = newLine
		}
	}
	out := strings.Join(lines, "\n")
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	info, statErr := os.Stat(path)
	mode := os.FileMode(0o644)
	if statErr == nil {
		mode = info.Mode().Perm()
	}
	return os.WriteFile(path, []byte(out), mode)
}

// --- command dispatch --------------------------------------------------------

func parseUIFlags(args []string) (map[string]string, error) {
	out := map[string]string{}
	for _, arg := range args {
		if !strings.HasPrefix(arg, "--") {
			return nil, fmt.Errorf("unexpected argument: %s", arg)
		}
		key, value, ok := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("invalid flag: %s", arg)
		}
		out[key] = value
	}
	return out, nil
}

func uiBool(value string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func uiEmit(v any) int {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return 0
}

func uiFail(err error) int {
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"error": err.Error()})
	return 1
}

func cmdUI(args []string) int {
	if len(args) == 0 {
		return 2
	}
	method := args[0]
	flags, err := parseUIFlags(args[1:])
	if err != nil {
		return uiFail(err)
	}
	switch method {
	case "config":
		cfg, err := loadUIConfig()
		if err != nil {
			return uiFail(err)
		}
		return uiEmit(map[string]any{"show_missing": cfg.ShowMissing, "folder_sort": cfg.FolderSort})
	case "dirs":
		return uiEmit(map[string]any{"folders": uiDirList()})
	case "folder":
		dir := flags["dir"]
		if dir == "" {
			return uiFail(errors.New("missing --dir"))
		}
		cfg, err := loadUIConfig()
		if err != nil {
			return uiFail(err)
		}
		showFolders := true
		if v, ok := flags["show-folders"]; ok {
			showFolders = uiBool(v, true)
		}
		showMissing := cfg.ShowMissing
		if v, ok := flags["show-missing"]; ok {
			showMissing = uiBool(v, showMissing)
		}
		res, err := buildUIFolder(dir, flags["query"], showFolders, showMissing, flags["sort"])
		if err != nil {
			return uiFail(err)
		}
		return uiEmit(res)
	case "thumb":
		file := flags["file"]
		if file == "" {
			return uiFail(errors.New("missing --file"))
		}
		path, err := ensureThumb(file)
		if err != nil {
			return uiFail(err)
		}
		return uiEmit(map[string]any{"path": path})
	case "play":
		file := flags["file"]
		if file == "" {
			return uiFail(errors.New("missing --file"))
		}
		key, kind := resolveKey(file)
		if kind != "file" {
			return uiFail(errors.New("only local files can be played"))
		}
		if !fileExists(key) {
			return uiFail(fmt.Errorf("missing file: %s", key))
		}
		entry := &Entry{Key: key, Kind: "file", Name: filepath.Base(key)}
		if db, dbErr := openDB(); dbErr == nil {
			if e, scanErr := scanEntry(db.QueryRow(`SELECT `+entryColumns+` FROM entries WHERE key=?`, key)); scanErr == nil && e != nil {
				entry = e
			}
			db.Close()
		}
		status, started := runMpv(entry)
		if !started {
			return uiFail(errors.New("could not start mpv"))
		}
		return uiEmit(map[string]any{"ok": true, "status": status})
	case "set-sort":
		dir, mode := flags["dir"], strings.ToLower(strings.TrimSpace(flags["mode"]))
		if dir == "" || (mode != "mtime" && mode != "numeric") {
			return uiFail(errors.New("set-sort requires --dir and --mode=mtime|numeric"))
		}
		if err := saveFolderSortPref(canonicalDir(dir), mode); err != nil {
			return uiFail(err)
		}
		return uiEmit(map[string]any{"ok": true, "sort": mode})
	case "set-config":
		if err := updateConfigValue(flags["key"], flags["value"]); err != nil {
			return uiFail(err)
		}
		return uiEmit(map[string]any{"ok": true})
	case "toggle":
		field, dir := flags["field"], flags["dir"]
		if (field != "pin" && field != "favorite") || dir == "" {
			return uiFail(errors.New("toggle requires --field=pin|favorite and --dir"))
		}
		value, ok := toggleDirFlag(dir, field)
		if !ok {
			return uiFail(errors.New("cannot toggle folder"))
		}
		return uiEmit(map[string]any{"ok": true, "value": value})
	case "done":
		file := flags["file"]
		if file == "" {
			return uiFail(errors.New("missing --file"))
		}
		if err := recordDone(file, 0); err != nil {
			return uiFail(err)
		}
		return uiEmit(map[string]any{"ok": true})
	case "undo":
		file := flags["file"]
		if file == "" {
			return uiFail(errors.New("missing --file"))
		}
		key, _ := resolveKey(file)
		db, err := openDB()
		if err != nil {
			return uiFail(err)
		}
		res, err := db.Exec(`UPDATE entries SET completed=0, position=0, last_played=? WHERE key=?`, time.Now().Unix(), key)
		db.Close()
		if err != nil {
			return uiFail(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return uiFail(fmt.Errorf("not in journal: %s", key))
		}
		autoBackup()
		return uiEmit(map[string]any{"ok": true})
	case "backup":
		written, err := backupTo(backupFile())
		if err != nil {
			return uiFail(err)
		}
		return uiEmit(map[string]any{"ok": true, "path": written})
	default:
		return uiFail(fmt.Errorf("unknown _ui method: %s", method))
	}
}

var _ = sql.ErrNoRows
