package main

import (
	"os"
	"path/filepath"
	"strings"
)

type Screen struct {
	Kind          string // dirs | folder | files
	Root          string
	Query         string
	Entries       []*Entry
	Dirs          []*Dir
	Rows          []Row
	Cursor        int
	Offset        int
	DefaultCursor int
	Index         *FolderIndex
	Scanning      bool
	GridTop       int
	SortMode      string // effective not-started sort for this folder: mtime|numeric
}

type TuiApp struct {
	Stack             []*Screen
	Running           bool
	ExitCode          int
	Message           string
	PreviewOn         bool
	ShowFolders       bool
	ShowMissing       bool
	GridView          bool
	ListWidth         int
	FolderSortDefault string // config default: mtime|numeric
	onChange          func()
}

func NewTuiApp(startDir string, filesOnly bool, showMissing ...bool) *TuiApp {
	sm := false
	if len(showMissing) > 0 {
		sm = showMissing[0]
	}
	return NewTuiAppWithConfig(startDir, filesOnly, sm, "mtime")
}

func NewTuiAppWithConfig(startDir string, filesOnly, showMissing bool, defaultSort string) *TuiApp {
	app := &TuiApp{
		Running: true, PreviewOn: true, ShowFolders: true, ListWidth: 100,
		ShowMissing: showMissing, FolderSortDefault: normalizeFolderSort(defaultSort),
	}
	if filesOnly {
		app.Stack = append(app.Stack, &Screen{Kind: "files"})
	} else {
		app.Stack = append(app.Stack, &Screen{Kind: "dirs"})
		if startDir != "" {
			root := canonicalDir(startDir)
			if info, err := os.Stat(root); err == nil && info.IsDir() {
				app.Stack = append(app.Stack, &Screen{Kind: "folder", Root: root})
			}
		}
	}
	for _, s := range app.Stack {
		app.load(s, true, true)
	}
	return app
}

func (a *TuiApp) Screen() *Screen {
	return a.Stack[len(a.Stack)-1]
}

func (a *TuiApp) CurrentRow() *Row {
	s := a.Screen()
	if s.Cursor >= 0 && s.Cursor < len(s.Rows) {
		return &s.Rows[s.Cursor]
	}
	return nil
}

func (a *TuiApp) load(s *Screen, initial, useDefault bool) {
	prevKey := ""
	if s.Cursor >= 0 && s.Cursor < len(s.Rows) {
		prevKey = s.Rows[s.Cursor].Key
	}
	var allRows []Row
	hasQuery := strings.TrimSpace(s.Query) != ""
	switch s.Kind {
	case "dirs":
		s.Dirs = orderedDirs()
		allRows = tuiDirsRows(s.Dirs)
		s.DefaultCursor = max(0, dirsDefaultIndex(s.Dirs)-1)
		s.Scanning = false
	case "folder":
		if initial {
			updateDirOpened(s.Root)
		}
		if mode, ok := folderSortPref(s.Root); ok {
			s.SortMode = mode
		} else {
			s.SortMode = normalizeFolderSort(a.FolderSortDefault)
		}
		ensureFolderIndex(s, a.notifyChange)
		s.Scanning = hasQuery && (s.Index == nil || !s.Index.Ready())
		candidates := a.folderCandidates(s, hasQuery)
		allRows = buildFolderRows(candidates, a.ListWidth, hasQuery)
		s.DefaultCursor = 0
	default:
		entries := recentEntries()
		if !a.ShowMissing {
			filtered := entries[:0]
			for _, e := range entries {
				if !e.Missing {
					filtered = append(filtered, e)
				}
			}
			entries = filtered
		}
		s.Entries = entries
		allRows = tuiFileRows(s.Entries)
		s.DefaultCursor = 0
		s.Scanning = false
	}
	rows := sortRowsByScore(allRows, s.Query)
	s.Rows = rows
	if len(rows) == 0 {
		s.Cursor = 0
		s.Offset = 0
		return
	}
	if useDefault && !hasQuery {
		s.Cursor = min(s.DefaultCursor, len(rows)-1)
	} else if prevKey != "" {
		found := -1
		for i := range rows {
			if rows[i].Key == prevKey {
				found = i
				break
			}
		}
		if found >= 0 {
			s.Cursor = found
		} else {
			s.Cursor = min(s.Cursor, len(rows)-1)
		}
	} else {
		s.Cursor = min(s.Cursor, len(rows)-1)
	}
}

func (a *TuiApp) applyFilter() {
	s := a.Screen()
	a.load(s, false, false)
	s.Cursor = 0
	s.Offset = 0
}

func (a *TuiApp) Move(delta int) {
	s := a.Screen()
	if len(s.Rows) == 0 {
		return
	}
	s.Cursor += delta
	if s.Cursor < 0 {
		s.Cursor = 0
	}
	if s.Cursor >= len(s.Rows) {
		s.Cursor = len(s.Rows) - 1
	}
}

func (a *TuiApp) Page(direction, size int) {
	if size < 1 {
		size = 1
	}
	a.Move(direction * size)
}

func (a *TuiApp) First() { a.Screen().Cursor = 0 }

func (a *TuiApp) Last() {
	s := a.Screen()
	if len(s.Rows) > 0 {
		s.Cursor = len(s.Rows) - 1
	}
}

func (a *TuiApp) AppendQuery(text string) {
	s := a.Screen()
	s.Query += text
	a.applyFilter()
}

func (a *TuiApp) BackspaceQuery() {
	s := a.Screen()
	runes := []rune(s.Query)
	if len(runes) == 0 {
		return
	}
	s.Query = string(runes[:len(runes)-1])
	a.applyFilter()
}

func (a *TuiApp) ClearQuery() {
	s := a.Screen()
	if s.Query == "" {
		return
	}
	s.Query = ""
	a.load(s, false, true)
}

func (a *TuiApp) TogglePreview() { a.PreviewOn = !a.PreviewOn }

func (a *TuiApp) notifyChange() {
	if a.onChange != nil {
		a.onChange()
	}
}

// RefreshAsync reloads the current folder screen when its background index
// has finished and a recursive query was waiting on it.
func (a *TuiApp) RefreshAsync() {
	s := a.Screen()
	if s.Kind == "folder" && s.Scanning {
		a.load(s, false, false)
	}
}

// SetListWidth updates the column layout width after a resize or at startup.
func (a *TuiApp) SetListWidth(width int) {
	if width > 0 && width != a.ListWidth {
		a.ListWidth = width
		a.load(a.Screen(), false, false)
	}
}

func (a *TuiApp) ToggleSort() {
	s := a.Screen()
	if s.Kind != "folder" {
		return
	}
	mode := s.SortMode
	if mode != "numeric" {
		mode = "mtime"
	}
	next := "numeric"
	if mode == "numeric" {
		next = "mtime"
	}
	if err := saveFolderSortPref(s.Root, next); err != nil {
		a.Message = "cannot save folder sort"
		return
	}
	s.SortMode = next
	a.Message = "sort: " + next
	a.load(s, false, false)
}

func (a *TuiApp) ToggleGrid() {
	s := a.Screen()
	if s.Kind != "folder" {
		return
	}
	a.GridView = !a.GridView
	s.GridTop = 0
	if a.GridView {
		a.Message = "grid: on"
	} else {
		a.Message = "grid: off"
	}
}

func (a *TuiApp) ToggleFolders() {
	s := a.Screen()
	if s.Kind != "folder" {
		return
	}
	a.ShowFolders = !a.ShowFolders
	if a.ShowFolders {
		a.Message = "folders: on"
	} else {
		a.Message = "folders: off"
	}
	a.load(s, false, false)
}

func (a *TuiApp) ToggleFlag(anchor string) {
	s := a.Screen()
	if s.Kind != "dirs" {
		return
	}
	row := a.CurrentRow()
	if row == nil {
		return
	}
	value, ok := toggleDirFlag(row.Key, anchor)
	if !ok {
		a.Message = "cannot update folder"
		return
	}
	if anchor == "pin" {
		if value != 0 {
			a.Message = "pinned"
		} else {
			a.Message = "unpinned"
		}
	} else {
		if value != 0 {
			a.Message = "favorited"
		} else {
			a.Message = "unfavorited"
		}
	}
	a.load(s, false, false)
}

func (a *TuiApp) GoBack() {
	if len(a.Stack) <= 1 {
		a.Running = false
		return
	}
	popped := a.Screen()
	a.Stack = a.Stack[:len(a.Stack)-1]
	top := a.Screen()
	if top.Kind == "folder" {
		a.load(top, false, false)
		found := -1
		for i := range top.Rows {
			if top.Rows[i].FolderPath == popped.Root {
				found = i
				break
			}
		}
		if found >= 0 {
			top.Cursor = found
		} else if strings.TrimSpace(top.Query) == "" {
			top.Cursor = 0
		}
		return
	}
	a.load(top, false, strings.TrimSpace(top.Query) == "")
}

// Activate returns (entry, true) when mpv should be launched.
func (a *TuiApp) Activate() (*Entry, bool) {
	s := a.Screen()
	row := a.CurrentRow()
	if row == nil {
		return nil, false
	}
	if s.Kind == "dirs" {
		path := row.Key
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			a.Message = "missing folder: " + compactDir(path)
			return nil, false
		}
		folder := &Screen{Kind: "folder", Root: path}
		a.Stack = append(a.Stack, folder)
		a.load(folder, true, true)
		a.Message = ""
		return nil, false
	}
	if s.Kind == "folder" && row.FolderPath != "" {
		path := row.FolderPath
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			a.Message = "missing folder: " + compactDir(path)
			return nil, false
		}
		folder := &Screen{Kind: "folder", Root: path}
		a.Stack = append(a.Stack, folder)
		a.load(folder, true, true)
		a.Message = ""
		return nil, false
	}
	if row.Entry == nil {
		return nil, false
	}
	if row.Entry.Kind == "file" && !fileExists(row.Entry.Key) {
		a.Message = "missing file: " + sanitize(row.Entry.Name)
		return nil, false
	}
	return row.Entry, true
}

func (a *TuiApp) AfterMpv() {
	a.Message = ""
	a.load(a.Screen(), false, strings.TrimSpace(a.Screen().Query) == "")
}

type PreviewTarget struct {
	File string
	Info []string
}

func previewTarget(s *Screen, row *Row) *PreviewTarget {
	if row == nil {
		return nil
	}
	if s.Kind == "folder" && row.FolderPath != "" {
		path := row.FolderPath
		info := []string{sanitize(filepath.Base(path)), "folder"}
		if row.RelDir != "" {
			info = append(info, "in: "+sanitize(row.RelDir))
		}
		info = append(info, compactDir(path))
		return &PreviewTarget{File: firstVideoInFolder(path), Info: info}
	}
	if s.Kind == "dirs" {
		d := row.Dir
		if d == nil {
			return nil
		}
		filePath := ""
		if d.Latest != nil && d.Latest.Kind == "file" && fileExists(d.Latest.Key) {
			filePath = d.Latest.Key
		} else if !d.Missing {
			if first := scanDirsForPreview(d); len(first) > 0 {
				// scanDirsForPreview is sorted naturally.
				// Resolve the real path like listDirEntries would.
				filePath = cleanRealPath(first[0].Key)
			}
		}
		status := dirStatusPlain(d)
		opened := "never"
		if d.LastOpened != 0 {
			opened = relTime(d.LastOpened)
		}
		info := []string{compactDir(d.Path), status, "last opened " + opened}
		if d.Latest != nil {
			info = append(info, "latest: "+sanitize(d.Latest.Name))
		}
		return &PreviewTarget{File: filePath, Info: info}
	}
	e := row.Entry
	if e == nil {
		return nil
	}
	filePath := ""
	if e.Kind == "file" && fileExists(e.Key) {
		filePath = e.Key
	}
	when := relTime(e.LastPlayed)
	if s.Kind == "folder" {
		return &PreviewTarget{
			File: filePath,
			Info: []string{
				sanitize(e.Name),
				entryStatusPlain(e),
				"last played " + when,
				compactDir(s.Root),
			},
		}
	}
	if e.Kind == "url" {
		return &PreviewTarget{
			File: "",
			Info: []string{sanitize(e.Name), entryStatusPlain(e), "last played " + when, e.Key},
		}
	}
	return &PreviewTarget{
		File: filePath,
		Info: []string{
			sanitize(e.Name),
			entryStatusPlain(e),
			"last played " + when,
			compactDir(e.Dir),
		},
	}
}

// scanDirsForPreviewFile is a helper for tests.
func scanDirsForPreviewFile(dir string) string { return filepath.Clean(dir) }
