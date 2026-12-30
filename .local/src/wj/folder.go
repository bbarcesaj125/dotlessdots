package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// --- Recursive folder index -------------------------------------------------

type IndexFile struct {
	Path   string
	Dir    string
	Name   string
	RelDir string // parent folder path relative to the screen root
}

type IndexDir struct {
	Path   string
	Name   string
	RelDir string // parent folder path relative to the screen root
}

type FolderIndex struct {
	mu       sync.RWMutex
	ready    bool
	scanning bool
	files    []IndexFile
	dirs     []IndexDir
}

func (idx *FolderIndex) Ready() bool {
	if idx == nil {
		return false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.ready
}

func (idx *FolderIndex) snapshot() (bool, bool, []IndexFile, []IndexDir) {
	if idx == nil {
		return false, false, nil, nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.ready, idx.scanning, idx.files, idx.dirs
}

func relParent(root, dir string) string {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.ToSlash(rel)
}

func scanFolderTree(root string) ([]IndexFile, []IndexDir) {
	var files []IndexFile
	var dirs []IndexDir
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") {
				return fs.SkipDir
			}
			dirs = append(dirs, IndexDir{
				Path: path, Name: name,
				RelDir: relParent(root, filepath.Dir(path)),
			})
			return nil
		}
		if d.Type().IsRegular() && videoExts[strings.ToLower(filepath.Ext(name))] {
			files = append(files, IndexFile{
				Path: path, Dir: filepath.Dir(path), Name: name,
				RelDir: relParent(root, filepath.Dir(path)),
			})
		}
		return nil
	})
	sort.SliceStable(dirs, func(i, j int) bool {
		return naturalCompare(dirs[i].Path, dirs[j].Path) < 0
	})
	sort.SliceStable(files, func(i, j int) bool {
		return naturalCompare(files[i].Path, files[j].Path) < 0
	})
	return files, dirs
}

func ensureFolderIndex(s *Screen, notify func()) {
	if s.Index != nil {
		return
	}
	idx := &FolderIndex{scanning: true}
	s.Index = idx
	root := s.Root
	go func() {
		files, dirs := scanFolderTree(root)
		idx.mu.Lock()
		idx.files = files
		idx.dirs = dirs
		idx.ready = true
		idx.scanning = false
		idx.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()
}

func directFolders(root string) []IndexDir {
	items, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var dirs []IndexDir
	for _, item := range items {
		name := item.Name()
		if !item.IsDir() || strings.HasPrefix(name, ".") || item.Type()&os.ModeSymlink != 0 {
			continue
		}
		dirs = append(dirs, IndexDir{Path: filepath.Join(root, name), Name: name})
	}
	sort.SliceStable(dirs, func(i, j int) bool {
		return naturalCompare(dirs[i].Name, dirs[j].Name) < 0
	})
	return dirs
}

func entriesUnderRoot(root string) map[string]*Entry {
	out := map[string]*Entry{}
	prefix := root + string(os.PathSeparator)
	for _, e := range recentEntries() {
		if e.Kind == "file" && (e.Dir == root || strings.HasPrefix(e.Dir, prefix)) {
			out[e.Key] = e
		}
	}
	return out
}

// --- Folder screen rows -----------------------------------------------------

type folderCandidate struct {
	isFolder bool
	path     string
	name     string
	relDir   string
	entry    *Entry
}

func (a *TuiApp) folderCandidates(s *Screen, queryActive bool) []folderCandidate {
	root := s.Root
	if !queryActive {
		var items []folderCandidate
		if a.ShowFolders {
			for _, d := range directFolders(root) {
				items = append(items, folderCandidate{
					isFolder: true, path: d.Path, name: d.Name,
				})
			}
		}
		entries, _ := listDirEntries(root)
		var active, notStarted []*Entry
		for _, e := range entries {
			if e.Missing && !a.ShowMissing {
				continue
			}
			if !e.Missing && e.Completed == 0 && e.Position <= 0 {
				notStarted = append(notStarted, e)
			} else {
				active = append(active, e)
			}
		}
		// Watched/other files keep the existing last-played ordering.
		sort.SliceStable(active, func(i, j int) bool {
			if active[i].LastPlayed != active[j].LastPlayed {
				return active[i].LastPlayed > active[j].LastPlayed
			}
			return naturalCompare(active[i].Name, active[j].Name) < 0
		})
		// Not-started files use the folder's sort mode: "mtime" (newest
		// modified first, ties natural) or "numeric" (natural ascending).
		if s.SortMode == "numeric" {
			sort.SliceStable(notStarted, func(i, j int) bool {
				return naturalCompare(notStarted[i].Name, notStarted[j].Name) < 0
			})
		} else {
			modTime := func(e *Entry) int64 {
				if info, err := os.Stat(e.Key); err == nil {
					return info.ModTime().UnixNano()
				}
				return 0
			}
			sort.SliceStable(notStarted, func(i, j int) bool {
				mi, mj := modTime(notStarted[i]), modTime(notStarted[j])
				if mi != mj {
					return mi > mj
				}
				return naturalCompare(notStarted[i].Name, notStarted[j].Name) < 0
			})
		}
		for _, e := range active {
			items = append(items, folderCandidate{path: e.Key, name: e.Name, entry: e})
		}
		for _, e := range notStarted {
			items = append(items, folderCandidate{path: e.Key, name: e.Name, entry: e})
		}
		return items
	}
	if s.Index == nil {
		return nil
	}
	ready, scanning, files, dirs := s.Index.snapshot()
	if !ready || scanning {
		return nil
	}
	var items []folderCandidate
	if a.ShowFolders {
		for _, d := range dirs {
			items = append(items, folderCandidate{
				isFolder: true, path: d.Path, name: d.Name, relDir: d.RelDir,
			})
		}
	}
	dbEntries := entriesUnderRoot(root)
	for _, f := range files {
		e := dbEntries[f.Path]
		if e == nil {
			e = &Entry{Key: f.Path, Kind: "file", Dir: f.Dir, Name: f.Name}
		}
		items = append(items, folderCandidate{
			path: f.Path, name: f.Name, relDir: f.RelDir, entry: e,
		})
	}
	return items
}

func buildFolderRows(items []folderCandidate, listWidth int, queryActive bool) []Row {
	if len(items) == 0 {
		return nil
	}
	if listWidth <= 0 {
		listWidth = 100
	}
	hasSub := false
	for _, it := range items {
		if it.relDir != "" {
			hasSub = true
			break
		}
	}
	includeSub := queryActive && hasSub

	type display struct {
		status, statusRole string
		name, rel, when    string
	}
	displays := make([]display, len(items))
	maxStatus, maxName, maxRel, maxWhen := 0, 0, 0, 0
	for i, it := range items {
		var d display
		if it.isFolder {
			d.status, d.statusRole = "📁 folder", "accent"
			d.name = sanitize(it.name)
			d.when = "—"
		} else {
			d.status, d.statusRole = entryStatusPlain(it.entry), statusRole(it.entry)
			d.name = sanitize(it.entry.Name)
			if it.entry.LastPlayed != 0 {
				d.when = relTime(it.entry.LastPlayed)
			} else {
				d.when = "never"
			}
		}
		if includeSub {
			d.rel = sanitize(it.relDir)
		}
		if w := textCells(d.status); w > maxStatus {
			maxStatus = w
		}
		if w := textCells(d.name); w > maxName {
			maxName = w
		}
		if w := textCells(d.rel); w > maxRel {
			maxRel = w
		}
		if w := textCells(d.when); w > maxWhen {
			maxWhen = w
		}
		displays[i] = d
	}
	statusW := maxStatus
	nameW, relW, whenW := 0, 0, 0
	availSub := max(8, listWidth-statusW-4)
	if includeSub {
		relW = min(maxRel, max(8, min(22, availSub/3)))
		if relW > availSub-10 {
			relW = max(4, availSub-10)
		}
		nameW = min(maxName, max(4, availSub-relW))
		leftover := availSub - nameW - relW
		if leftover > 0 {
			add := min(leftover, maxRel-relW)
			relW += add
			leftover -= add
			add = min(leftover, maxName-nameW)
			nameW += add
		}
	} else {
		whenW = maxWhen
		avail := max(8, listWidth-statusW-whenW-4)
		nameW = min(maxName, avail)
		leftover := avail - nameW
		if leftover > 0 {
			add := min(leftover, maxWhen-whenW)
			whenW += add
		}
	}
	if nameW < 1 {
		nameW = 1
	}

	rows := make([]Row, 0, len(items))
	for i, it := range items {
		d := displays[i]
		var parts []rowPart
		appendCell := func(text, fullSearch, role string, width int, searchable bool) {
			content := text
			if textCells(content) > width {
				content = truncateCells(content, width)
			}
			pad := max(0, width-textCells(content))
			st := fullSearch
			if st == "" && searchable {
				st = text
			}
			parts = append(parts, rowPart{text: content, role: role, searchable: searchable, searchText: st})
			if pad > 0 {
				parts = append(parts, rowPart{text: strings.Repeat(" ", pad), role: "fg"})
			}
		}
		appendCell(d.status, "", d.statusRole, statusW, false)
		parts = append(parts, rowPart{text: "  ", role: "fg"})
		nameRole := "fg"
		if it.isFolder {
			nameRole = "accent"
		}
		appendCell(d.name, d.name, nameRole, nameW, true)
		parts = append(parts, rowPart{text: "  ", role: "fg"})
		if includeSub {
			searchable := d.rel != ""
			appendCell(d.rel, d.rel, "muted", relW, searchable)
		} else {
			appendCell(d.when, "", "muted", whenW, false)
		}
		row := styledRow(it.path, parts, it.entry, nil)
		if it.isFolder {
			row.FolderPath = it.path
			row.Entry = nil
		}
		row.RelDir = it.relDir
		rows = append(rows, row)
	}
	return rows
}

// firstVideoInFolder returns the first direct video file (natural order), or
// falls back to the first video found recursively.
func firstVideoInFolder(dir string) string {
	items, err := os.ReadDir(dir)
	if err == nil {
		var names []string
		for _, item := range items {
			if item.IsDir() || !videoExts[strings.ToLower(filepath.Ext(item.Name()))] {
				continue
			}
			info, statErr := os.Stat(filepath.Join(dir, item.Name()))
			if statErr == nil && info.Mode().IsRegular() {
				names = append(names, item.Name())
			}
		}
		sort.SliceStable(names, func(i, j int) bool {
			return naturalCompare(names[i], names[j]) < 0
		})
		if len(names) > 0 {
			return filepath.Join(dir, names[0])
		}
	}
	found := ""
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if path == dir {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && videoExts[strings.ToLower(filepath.Ext(name))] {
			found = path
			return fs.SkipAll
		}
		return nil
	})
	return found
}
