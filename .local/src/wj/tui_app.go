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
}

type TuiApp struct {
	Stack     []*Screen
	Running   bool
	ExitCode  int
	Message   string
	PreviewOn bool
}

func NewTuiApp(startDir string, filesOnly bool) *TuiApp {
	app := &TuiApp{Running: true, PreviewOn: true}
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
	switch s.Kind {
	case "dirs":
		s.Dirs = orderedDirs()
		allRows = tuiDirsRows(s.Dirs)
		s.DefaultCursor = max(0, dirsDefaultIndex(s.Dirs)-1)
	case "folder":
		if initial {
			touchDirPath(s.Root, 0)
		}
		entries, root := listDirEntries(s.Root)
		s.Root = root
		s.Entries = entries
		allRows = tuiDirRows(entries)
		s.DefaultCursor = max(0, defaultIndex(entries)-1)
	default:
		s.Entries = recentEntries()
		allRows = tuiFileRows(s.Entries)
		s.DefaultCursor = 0
	}
	hasQuery := strings.TrimSpace(s.Query) != ""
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
	a.Stack = a.Stack[:len(a.Stack)-1]
	top := a.Screen()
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
