package main

import (
	"database/sql"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
)

func setupEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("WJ_DB", filepath.Join(dir, "journal.db"))
	t.Setenv("WJ_BACKUP", filepath.Join(dir, "backup.db"))
	t.Setenv("WJ_CACHE", filepath.Join(dir, "cache"))
	t.Setenv("WJ_WATCH_LATER_DIR", filepath.Join(dir, "wl"))
	t.Setenv("WJ_CONFIG", filepath.Join(dir, "none.toml"))
	t.Setenv("WJ_THEME", "")
	t.Setenv("WJ_PICKER", "")
	themeOverride = ""
	return dir
}

func writeDummy(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not really a video"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Create times are not deterministic across filesystems; fix the mtime so
	// tests can rely on natural-name ties unless they set mtimes explicitly.
	fixed := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(path, fixed, fixed); err != nil {
		t.Fatal(err)
	}
}

func setupMedia(t *testing.T, dir string) (string, string) {
	t.Helper()
	a := filepath.Join(dir, "media", "Show A", "Season 1")
	b := filepath.Join(dir, "media", "Show B")
	for n := 1; n <= 3; n++ {
		writeDummy(t, filepath.Join(a, fmt.Sprintf("Show S01E%02d.mp4", n)))
	}
	writeDummy(t, filepath.Join(b, "Show B S01E01.mp4"))
	return a, b
}

func waitFolderIndex(t *testing.T, app *TuiApp) {
	t.Helper()
	s := app.Screen()
	if s.Kind != "folder" || s.Index == nil {
		return
	}
	deadline := time.Now().Add(3 * time.Second)
	for !s.Index.Ready() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !s.Index.Ready() {
		t.Fatal("folder index did not become ready")
	}
	if s.Scanning {
		app.RefreshAsync()
	}
}

func byKey(rows []Row, key string) *Row {
	for i := range rows {
		if rows[i].Key == key {
			return &rows[i]
		}
	}
	return nil
}

func TestExtractGlobalFlags(t *testing.T) {
	flags, rest, err := extractGlobalFlags([]string{"files", "--fzf", "--theme=nord", "--list-themes"})
	if err != nil {
		t.Fatal(err)
	}
	if flags.picker != "fzf" || flags.theme != "nord" || !flags.listTheme || len(rest) != 1 || rest[0] != "files" {
		t.Fatalf("unexpected flags: %+v rest=%v", flags, rest)
	}
	flags, rest, err = extractGlobalFlags([]string{"--picker", "tui", "x", "--theme", "dracula"})
	if err != nil || flags.picker != "tui" || flags.theme != "dracula" || len(rest) != 1 || rest[0] != "x" {
		t.Fatalf("unexpected flags: %+v rest=%v err=%v", flags, rest, err)
	}
	if _, _, err := extractGlobalFlags([]string{"--picker"}); err == nil || !strings.Contains(err.Error(), "missing value for --picker") {
		t.Fatalf("expected missing picker value error, got %v", err)
	}
	if _, _, err := extractGlobalFlags([]string{"--theme"}); err == nil || !strings.Contains(err.Error(), "missing value for --theme") {
		t.Fatalf("expected missing theme value error, got %v", err)
	}
}

func TestFuzzyMatch(t *testing.T) {
	if score, hits, ok := fuzzyMatch("", "anything"); !ok || score != 0 || len(hits) != 0 {
		t.Fatalf("empty query should match everything: %v %v %v", score, hits, ok)
	}
	_, fuzzyHits, ok := fuzzyMatch("ac", "abc")
	if !ok || len(fuzzyHits) != 2 || !fuzzyHits[0] || !fuzzyHits[2] {
		t.Fatalf("fuzzy subsequence hits wrong: %v", fuzzyHits)
	}
	_, subHits, ok := fuzzyMatch("ABC", "xxabc")
	if !ok || !subHits[2] || !subHits[3] || !subHits[4] {
		t.Fatalf("substring hits wrong: %v", subHits)
	}
	fuzzyScore, _, _ := fuzzyMatch("ac", "abc")
	subScore, _, _ := fuzzyMatch("abc", "xxabc")
	if subScore <= fuzzyScore {
		t.Fatalf("contiguous match should outscore fuzzy: %d <= %d", subScore, fuzzyScore)
	}
	text := "S01E08 - Missing Hearts [BD]"
	_, termHits, ok := fuzzyMatch("heart", text)
	start := strings.Index(strings.ToLower(text), "heart")
	if !ok || len(termHits) != 5 {
		t.Fatalf("expected exact word hits, got %v ok=%v", termHits, ok)
	}
	for i := 0; i < 5; i++ {
		if !termHits[start+i] {
			t.Fatalf("missing hit index %d in %v", start+i, termHits)
		}
	}
	if _, _, ok := fuzzyMatch("show e02", "Show S01E02.mp4 · finished"); !ok {
		t.Fatal("space-separated terms should be ANDed")
	}
	if _, _, ok := fuzzyMatch("show zzz", "Show S01E02.mp4"); ok {
		t.Fatal("non-matching term should reject")
	}
	// Rune-indexed highlights for non-ASCII text.
	utext := "café episode"
	_, uhits, ok := fuzzyMatch("é", utext)
	idx := strings.Index(utext, "é")
	runeIdx := utf8.RuneCountInString(utext[:idx])
	if !ok || len(uhits) != 1 || !uhits[runeIdx] {
		t.Fatalf("unicode highlight wrong: %v want rune %d", uhits, runeIdx)
	}
}

func TestFuzzyRankingRegression(t *testing.T) {
	prefix := "[Sav1or] Koukaku Kidoutai Stand Alone Complex (Ghost in the Shell Stand Alone Complex) - "
	names := []string{
		prefix + "S01E04 - Intercepter [BD].mkv",
		prefix + "S01E08 - Missing Hearts [BD].mkv",
		prefix + "S01E11 - Portrait [BD].mkv",
		prefix + "S01E18 - Lost Heritage [BD].mkv",
	}
	entries := make([]*Entry, len(names))
	for i, n := range names {
		entries[i] = &Entry{Key: n, Name: n, Kind: "file"}
	}
	rows := sortRowsByScore(tuiDirRows(entries), "heart")
	if len(rows) != 4 {
		t.Fatalf("expected all 4 fuzzy rows, got %d", len(rows))
	}
	if !strings.Contains(rows[0].Entry.Name, "Missing Hearts") {
		t.Fatalf("Missing Hearts should rank first, got %q", rows[0].Entry.Name)
	}
	if rows[0].Key != entries[1].Key {
		t.Fatalf("unexpected top row: %s", rows[0].Key)
	}
	textRunes := []rune(rows[0].Text)
	idx := strings.Index(strings.ToLower(rows[0].Text), "heart")
	runeIdx := utf8.RuneCountInString(rows[0].Text[:idx])
	if len(rows[0].Hits) != 5 {
		t.Fatalf("expected 5 highlighted chars, got %v", rows[0].Hits)
	}
	for i := 0; i < 5; i++ {
		if !rows[0].Hits[runeIdx+i] {
			t.Fatalf("expected hit at rune %d, got %v", runeIdx+i, rows[0].Hits)
		}
	}
	if runeIdx+5 > len(textRunes) {
		t.Fatal("highlight out of range")
	}
}

func TestRowSearchScopeAndRoles(t *testing.T) {
	setupEnv(t)
	entries := []*Entry{
		{Key: "/x/Show S01E01.mp4", Kind: "file", Name: "Show S01E01.mp4", Dir: "/x", Completed: 1},
		{Key: "/x/Show S01E02.mp4", Kind: "file", Name: "Show S01E02.mp4", Dir: "/x", Position: 12, Duration: 60, LastPlayed: time.Now().Unix()},
		{Key: "/x/Show S01E03.mp4", Kind: "file", Name: "Show S01E03.mp4", Dir: "/x"},
	}
	rows := tuiDirRows(entries)
	for _, row := range rows {
		if utf8.RuneCountInString(row.Text) != len(row.Roles) {
			t.Fatalf("roles do not align with runes for %q", row.Text)
		}
	}
	finished := byKey(rows, entries[0].Key)
	idx := strings.Index(finished.Text, "✓")
	if idx < 0 || finished.Roles[utf8.RuneCountInString(finished.Text[:idx])] != "finished" {
		t.Fatalf("finished role missing: %q", finished.Text)
	}
	if got := sortRowsByScore(rows, "started"); len(got) != 0 {
		t.Fatalf("status text should not be searchable, got %d rows", len(got))
	}
	if got := sortRowsByScore(rows, "x"); len(got) != 0 {
		// folder path is not part of the folder-list search chunk
		t.Fatalf("directory path should not match folder rows, got %d rows", len(got))
	}
	found := sortRowsByScore(rows, "s01e02")
	if len(found) != 1 || found[0].Key != entries[1].Key || len(found[0].Hits) != 6 {
		t.Fatalf("filename search wrong: %+v", found)
	}
	inside := strings.Index(found[0].Text, "S01E02")
	runeStart := utf8.RuneCountInString(found[0].Text[:inside])
	for i := 0; i < 6; i++ {
		if !found[0].Hits[runeStart+i] {
			t.Fatalf("highlight indices not mapped to filename: %v start=%d", found[0].Hits, runeStart)
		}
	}
	// Missing row gets error role, progress row gets progress role.
	entries[0].Missing = true
	rows = tuiDirRows(entries)
	if r := byKey(rows, entries[0].Key); r.Roles[0] != "error" {
		t.Fatalf("missing row should start with error role, got %q", r.Roles[0])
	}
	if r := byKey(rows, entries[1].Key); r.Roles[0] != "progress" {
		t.Fatalf("in-progress row should start with progress role, got %q", r.Roles[0])
	}
}

func TestDirsRowsSearchAndMarkers(t *testing.T) {
	setupEnv(t)
	now := time.Now().Unix()
	dirs := []*Dir{
		{Path: "/media/Show A/Season 1", LastOpened: now, Pinned: 1, Favorite: 1, Latest: &Entry{Completed: 1}},
		{Path: "/media/Show B", LastOpened: now - 10},
	}
	rows := tuiDirsRows(dirs)
	if rows[0].Search != compactDir(dirs[0].Path) {
		t.Fatalf("dir search chunk should be compact path, got %q", rows[0].Search)
	}
	pinIdx := strings.Index(rows[0].Text, "📌")
	starIdx := strings.Index(rows[0].Text, "★")
	pinRune := utf8.RuneCountInString(rows[0].Text[:pinIdx])
	starRune := utf8.RuneCountInString(rows[0].Text[:starIdx])
	if rows[0].Roles[pinRune] != "accent" || rows[0].Roles[starRune] != "favorite" {
		t.Fatalf("marker roles wrong: %q", rows[0].Roles)
	}
	if got := sortRowsByScore(rows, "finished"); len(got) != 0 {
		t.Fatalf("dir status should not be searchable, got %d", len(got))
	}
	if got := sortRowsByScore(rows, "show season"); len(got) != 1 || got[0].Key != dirs[0].Path {
		t.Fatalf("dir path search failed: %+v", got)
	}
}

func TestThemesAndConfig(t *testing.T) {
	dir := setupEnv(t)
	for _, name := range themeNames {
		spec, ok := themeSpecs[name]
		if !ok {
			t.Fatalf("theme %s missing from themeSpecs", name)
		}
		theme, err := resolveThemePalette(spec)
		if err != nil || len(theme) != len(themeRoles) {
			t.Fatalf("theme %s resolve failed: %v", name, err)
		}
	}
	term, err := loadTheme("")
	if err != nil {
		t.Fatal(err)
	}
	if term["bg"] != tcell.ColorDefault || term["fg"] != tcell.ColorDefault {
		t.Fatalf("terminal theme should use default fg/bg, got %v %v", term["bg"], term["fg"])
	}
	cfg := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfg, []byte("theme = \"tokyo-night\"\n[colors]\naccent = \"#ff9e64\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WJ_CONFIG", cfg)
	theme, err := loadTheme("")
	if err != nil {
		t.Fatal(err)
	}
	if theme["bg"] != tcell.NewRGBColor(0x1a, 0x1b, 0x26) {
		t.Fatalf("config theme not applied: %v", theme["bg"])
	}
	if theme["accent"] != tcell.NewRGBColor(255, 158, 100) {
		t.Fatalf("accent override not applied: %v", theme["accent"])
	}
	t.Setenv("WJ_THEME", "nord")
	theme, err = loadTheme("")
	if err != nil || theme["bg"] != tcell.NewRGBColor(0x2e, 0x34, 0x40) {
		t.Fatalf("WJ_THEME should beat config: %v %v", theme["bg"], err)
	}
	theme, err = loadTheme("dracula")
	if err != nil || theme["bg"] != tcell.NewRGBColor(0x28, 0x2a, 0x36) {
		t.Fatalf("CLI theme should beat env/config: %v %v", theme["bg"], err)
	}
	// Invalid configs.
	badCases := []struct{ content, needle string }{
		{"theme = \"nope\"\n", "unknown theme"},
		{"theme = \"nord\"\n[colors]\naccent = \"#zzzzzz\"\n", "invalid color"},
		{"theme = \"nord\"\n[colors]\nwat = \"#ffffff\"\n", "unknown color role"},
		{"theme = 123\n", "must be a string"},
		{"theme = \"nord\"\n[colors\n", ""},
	}
	for _, tc := range badCases {
		if err := os.WriteFile(cfg, []byte(tc.content), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("WJ_CONFIG", cfg)
		t.Setenv("WJ_THEME", "")
		_, err := loadTheme("")
		if err == nil || !strings.Contains(err.Error(), tc.needle) {
			t.Fatalf("bad config %q: expected error containing %q, got %v", tc.content, tc.needle, err)
		}
	}
}

func TestTuiAppFlow(t *testing.T) {
	dir := setupEnv(t)
	a, b := setupMedia(t, dir)
	e1 := filepath.Join(a, "Show S01E01.mp4")
	e2 := filepath.Join(a, "Show S01E02.mp4")
	b1 := filepath.Join(b, "Show B S01E01.mp4")
	if _, err := recordOpen(e1, 60, ""); err != nil {
		t.Fatal(err)
	}
	if err := recordPosition(e1, 5, 60); err != nil {
		t.Fatal(err)
	}
	if _, err := recordOpen(b1, 30, ""); err != nil {
		t.Fatal(err)
	}
	db, _ := openDB()
	_, _ = db.Exec(`UPDATE dirs SET last_opened = last_opened + 20 WHERE path=?`, b)
	db.Close()
	app := NewTuiApp("", false)
	s := app.Screen()
	if s.Kind != "dirs" || len(s.Rows) != 2 || s.Rows[0].Key != b || s.Rows[1].Key != a {
		t.Fatalf("dirs ordering wrong: %+v", s.Rows)
	}
	if s.Cursor != 0 {
		t.Fatalf("cursor should default to most recent folder, got %d", s.Cursor)
	}
	app.AppendQuery("show season")
	if len(s.Rows) != 1 || s.Rows[0].Key != a || s.Cursor != 0 {
		t.Fatalf("filter dirs wrong: %+v", s.Rows)
	}
	app.ToggleFlag("pin")
	if app.Message != "pinned" {
		t.Fatalf("expected pinned message, got %q", app.Message)
	}
	app.ToggleFlag("favorite")
	if app.Message != "favorited" {
		t.Fatalf("expected favorited message, got %q", app.Message)
	}
	app.ClearQuery()
	if len(s.Rows) != 2 || s.Rows[0].Key != a || s.Rows[1].Key != b || s.Cursor != 1 {
		t.Fatalf("after clear query, pinned A should be first and cursor on recent B: rows=%v cursor=%d", keysOf(s.Rows), s.Cursor)
	}
	rowA := s.Rows[0]
	if !strings.Contains(rowA.Text, "📌") || !strings.Contains(rowA.Text, "★") {
		t.Fatalf("pinned+favorite row missing markers: %q", rowA.Text)
	}
	app.AppendQuery("show season")
	if entry, play := app.Activate(); play || entry != nil || app.Screen().Kind != "folder" || len(app.Stack) != 2 {
		t.Fatalf("Enter should open folder without playing")
	}
	folder := app.Screen()
	waitFolderIndex(t, app)
	if len(folder.Rows) != 3 || folder.Rows[0].Entry.Name != "Show S01E01.mp4" || folder.Rows[2].Entry.Name != "Show S01E03.mp4" {
		t.Fatalf("folder rows wrong: %v", keysOf(folder.Rows))
	}
	if folder.Cursor != 0 {
		t.Fatalf("folder cursor should be at the top (last opened E01), got %d", folder.Cursor)
	}
	app.AppendQuery("started")
	if len(app.Screen().Rows) != 0 {
		t.Fatalf("status words must not match: %v", keysOf(app.Screen().Rows))
	}
	app.AppendQuery(" season")
	if len(app.Screen().Rows) != 0 {
		t.Fatalf("folder name must not match folder rows: %v", keysOf(app.Screen().Rows))
	}
	app.ClearQuery()
	app.AppendQuery("s01e02")
	m := app.Screen().Rows
	if len(m) != 1 || m[0].Key != e2 || app.Screen().Cursor != 0 {
		t.Fatalf("filename filter wrong: %v", keysOf(m))
	}
	idx := strings.Index(m[0].Text, "S01E02")
	runeStart := utf8.RuneCountInString(m[0].Text[:idx])
	for i := 0; i < 6; i++ {
		if !m[0].Hits[runeStart+i] {
			t.Fatalf("filename highlight mapping wrong: %v start=%d", m[0].Hits, runeStart)
		}
	}
	app.ClearQuery()
	target := previewTarget(app.Screen(), app.CurrentRow())
	if target == nil || target.File != e1 || !strings.Contains(target.Info[1], "▶") {
		t.Fatalf("preview target wrong: %+v", target)
	}
	entry, play := app.Activate()
	if !play || entry == nil || entry.Key != e1 {
		t.Fatalf("expected play E01, got %+v play=%v", entry, play)
	}
	if err := recordDone(e1, 60); err != nil {
		t.Fatal(err)
	}
	app.AfterMpv()
	// Empty query now sorts watched files by last played desc: E01 is newest
	// and stays at the top, with the cursor on the top row.
	if app.Screen().Cursor != 0 || app.Screen().Rows[0].Key != e1 || app.Screen().Rows[1].Key != e2 {
		t.Fatalf("after mpv top row/cursor should be the last-played E01: cursor=%d rows=%v", app.Screen().Cursor, keysOf(app.Screen().Rows))
	}
	if !strings.Contains(app.Screen().Rows[0].Text, "✓ finished") {
		t.Fatalf("E01 should show finished: %q", app.Screen().Rows[0].Text)
	}
	app.AppendQuery("finished")
	if len(app.Screen().Rows) != 0 {
		t.Fatalf("finished status must not match: %v", keysOf(app.Screen().Rows))
	}
	app.ClearQuery()
	app.GoBack()
	if len(app.Stack) != 1 || app.Screen().Kind != "dirs" || app.Screen().Cursor != 0 || app.Screen().Rows[0].Key != a {
		t.Fatalf("back should return to quick watch with A recent: stack=%d rows=%v cursor=%d", len(app.Stack), keysOf(app.Screen().Rows), app.Screen().Cursor)
	}
	app.GoBack()
	if app.Running {
		t.Fatal("back on quick watch should exit")
	}
	// Start directly in a folder; back lands on quick watch.
	app2 := NewTuiApp(a, false)
	if len(app2.Stack) != 2 || app2.Screen().Kind != "folder" || app2.Screen().Cursor != 0 {
		t.Fatalf("start_dir stack wrong: depth=%d cursor=%d", len(app2.Stack), app2.Screen().Cursor)
	}
	app2.GoBack()
	if app2.Screen().Kind != "dirs" || !app2.Running {
		t.Fatal("back from direct folder should land on quick watch")
	}
	app2.GoBack()
	if app2.Running {
		t.Fatal("second back should exit")
	}
	// Files screen with URL.
	url := "https://example.com/watch?v=abc"
	if _, err := recordOpen(url, 120, "Example Clip"); err != nil {
		t.Fatal(err)
	}
	if err := recordPosition(url, 30, 120); err != nil {
		t.Fatal(err)
	}
	appf := NewTuiApp("", true)
	if appf.Screen().Kind != "files" || len(appf.Screen().Rows) == 0 || appf.Screen().Rows[0].Key != url {
		t.Fatalf("files screen wrong: %v", keysOf(appf.Screen().Rows))
	}
	pt := previewTarget(appf.Screen(), appf.CurrentRow())
	if pt == nil || pt.File != "" || !strings.Contains(pt.Info[0], "Example Clip") || !strings.Contains(pt.Info[1], "▶ 25%") {
		t.Fatalf("URL preview wrong: %+v", pt)
	}
	// Missing file shows an error instead of playing.
	mfile := filepath.Join(dir, "media", "Missing", "ep.mp4")
	writeDummy(t, mfile)
	if _, err := recordOpen(mfile, 10, ""); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(mfile)
	apph := NewTuiApp(filepath.Dir(mfile), false)
	if len(apph.Screen().Rows) != 0 {
		t.Fatalf("missing file should be hidden by default: %v", folderLabels(apph.Screen().Rows))
	}
	appm := NewTuiApp(filepath.Dir(mfile), false, true)
	if entry, play := appm.Activate(); play || entry != nil || !strings.HasPrefix(appm.Message, "missing file") {
		t.Fatalf("missing file should not play; message=%q", appm.Message)
	}
	// Never-played folder preview falls back to its first video.
	c := filepath.Join(dir, "media", "Show C")
	writeDummy(t, filepath.Join(c, "c1.mp4"))
	if v, ok := toggleDirFlag(c, "pin"); !ok || v != 1 {
		t.Fatalf("toggle dir pin failed")
	}
	if v, ok := toggleDirFlag(c, "pin"); !ok || v != 0 {
		t.Fatalf("toggle dir unpin failed")
	}
	appc := NewTuiApp("", false)
	appc.AppendQuery("show c")
	if len(appc.Screen().Rows) != 1 {
		t.Fatalf("expected C row, got %v", keysOf(appc.Screen().Rows))
	}
	appc.Activate()
	ptc := previewTarget(appc.Screen(), appc.CurrentRow())
	if appc.Screen().Kind != "folder" || ptc == nil || ptc.File != filepath.Join(c, "c1.mp4") {
		t.Fatalf("never-played preview wrong: %+v", ptc)
	}
}

func keysOf(rows []Row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Key
	}
	return out
}

func setEntryState(t *testing.T, key string, lastPlayed int64, position, duration float64, completed int) {
	t.Helper()
	db, err := openDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE entries SET last_played=?, position=?, duration=?, completed=? WHERE key=?`,
		lastPlayed, position, duration, completed, key); err != nil {
		t.Fatal(err)
	}
}

func TestFolderRecursiveSearchColumnsAndToggle(t *testing.T) {
	dir := setupEnv(t)
	root := filepath.Join(dir, "media", "Library")
	writeDummy(t, filepath.Join(root, "Show S01E01.mp4"))
	writeDummy(t, filepath.Join(root, "Show S01E02.mp4"))
	writeDummy(t, filepath.Join(root, "Show S01E03.mp4"))
	writeDummy(t, filepath.Join(root, "Show S01E10.mp4"))
	writeDummy(t, filepath.Join(root, "notes.txt"))
	s2 := filepath.Join(root, "Season 2")
	s201 := filepath.Join(s2, "Show S02E01.mp4")
	writeDummy(t, s201)
	writeDummy(t, filepath.Join(s2, "Show S02E02.mp4"))
	bonus := filepath.Join(s2, "Extras", "Bonus Clip.mp4")
	writeDummy(t, bonus)
	longName := "[Group] A Very Long Release Name With Many Prefix Words Before The Actual Needle S02E03.mkv"
	writeDummy(t, filepath.Join(s2, "Extras", longName))
	trailer := filepath.Join(root, "Extras", "trailer.mp4")
	writeDummy(t, trailer)
	writeDummy(t, filepath.Join(root, ".hidden", "zebra-unique.mp4"))

	e1 := filepath.Join(root, "Show S01E01.mp4")
	e2 := filepath.Join(root, "Show S01E02.mp4")
	for _, key := range []string{e1, e2, s201} {
		if _, err := recordOpen(key, 100, ""); err != nil {
			t.Fatal(err)
		}
	}
	setEntryState(t, e1, 100, 30, 100, 0)
	setEntryState(t, e2, 300, 0, 100, 1)
	setEntryState(t, s201, 200, 10, 100, 0)

	app := NewTuiApp(root, false)
	app.ListWidth = 90
	s := app.Screen()
	waitFolderIndex(t, app)
	// Default (empty query): folders natural, then watched files by last
	// played desc, then unwatched files natural.
	wantDefault := []string{"Extras", "Season 2", "Show S01E02.mp4", "Show S01E01.mp4", "Show S01E03.mp4", "Show S01E10.mp4"}
	var gotDefault []string
	for _, r := range s.Rows {
		if r.FolderPath != "" {
			gotDefault = append(gotDefault, filepath.Base(r.FolderPath))
		} else {
			gotDefault = append(gotDefault, r.Entry.Name)
		}
	}
	if strings.Join(gotDefault, "|") != strings.Join(wantDefault, "|") {
		t.Fatalf("default order wrong:\n got %v\nwant %v", gotDefault, wantDefault)
	}
	if s.Cursor != 0 {
		t.Fatalf("cursor should start at top row, got %d", s.Cursor)
	}
	if s.Rows[0].FolderPath == "" || s.Rows[0].Roles[0] != "accent" || !strings.Contains(s.Rows[0].Text, "📁 folder") {
		t.Fatalf("folder row should be marked with icon/accent: %q roles=%v", s.Rows[0].Text, s.Rows[0].Roles)
	}
	if strings.Contains(strings.Join(gotDefault, "|"), ".hidden") || strings.Contains(strings.Join(gotDefault, "|"), "notes.txt") {
		t.Fatal("hidden dir or non-video file leaked into default rows")
	}
	pt := previewTarget(s, &s.Rows[0])
	if pt == nil || pt.File != trailer || len(pt.Info) < 2 || pt.Info[1] != "folder" {
		t.Fatalf("folder preview wrong: %+v", pt)
	}
	ptS2 := previewTarget(s, &s.Rows[1])
	if ptS2 == nil || ptS2.File != s201 {
		t.Fatalf("Season 2 preview should use its first direct video, got %+v", ptS2)
	}

	// Toggle folders out of the default view.
	app.ToggleFolders()
	if app.ShowFolders || app.Message != "folders: off" {
		t.Fatalf("folders toggle off failed: %v %q", app.ShowFolders, app.Message)
	}
	for _, r := range app.Screen().Rows {
		if r.FolderPath != "" {
			t.Fatalf("folder row present after toggling off: %s", r.Text)
		}
	}
	if len(app.Screen().Rows) != 4 {
		t.Fatalf("expected 4 direct files with folders off, got %d", len(app.Screen().Rows))
	}
	app.ToggleFolders()
	if !app.ShowFolders || app.Message != "folders: on" {
		t.Fatalf("folders toggle on failed")
	}

	// Recursive search: each term may match filename and/or subfolder path.
	app.AppendQuery("season 2")
	rows := app.Screen().Rows
	if len(rows) == 0 || rows[0].FolderPath != s2 {
		t.Fatalf("folder Season 2 should rank first for 'season 2': first=%+v", rows[0].Text)
	}
	var fileS201, fileNeedle *Row
	for i := range rows {
		switch rows[i].Key {
		case s201:
			fileS201 = &rows[i]
		default:
			if strings.Contains(rows[i].Key, "Needle") {
				fileNeedle = &rows[i]
			}
		}
	}
	if fileS201 == nil || fileS201.RelDir != "Season 2" || !strings.Contains(fileS201.Text, "Season 2") {
		t.Fatalf("nested file missing subfolder column: %+v", fileS201)
	}
	subIdx := strings.Index(fileS201.Text, "Season 2")
	subRune := utf8.RuneCountInString(fileS201.Text[:subIdx])
	if !fileS201.Hits[subRune] {
		t.Fatalf("query hit should highlight subfolder column: hits=%v start=%d text=%q", fileS201.Hits, subRune, fileS201.Text)
	}
	if fileNeedle == nil {
		t.Fatal("long nested filename should match via filename search even when truncated")
	}

	app.ClearQuery()
	app.AppendQuery("bonus")
	rows = app.Screen().Rows
	if len(rows) != 1 || rows[0].Key != bonus || rows[0].RelDir != "Season 2/Extras" ||
		!strings.Contains(rows[0].Text, "Season 2/Extras") {
		t.Fatalf("nested bonus search/subfolder column wrong: %+v", rows)
	}
	bonusIdx := strings.Index(rows[0].Text, "Bonus")
	bonusRune := utf8.RuneCountInString(rows[0].Text[:bonusIdx])
	if !rows[0].Hits[bonusRune] {
		t.Fatalf("filename hit not mapped for bonus row: %v text=%q", rows[0].Hits, rows[0].Text)
	}

	app.ClearQuery()
	app.AppendQuery("season 2 s02e01")
	rows = app.Screen().Rows
	if len(rows) != 1 || rows[0].Key != s201 {
		t.Fatalf("terms should AND across subfolder and filename: %+v", rows)
	}

	app.ClearQuery()
	app.AppendQuery("zebra")
	if len(app.Screen().Rows) != 0 {
		t.Fatalf("files in hidden dirs must not be indexed: %v", keysOf(app.Screen().Rows))
	}

	// Toggle folders off during search keeps file results reachable via path.
	app.ClearQuery()
	app.AppendQuery("season 2")
	if len(app.Screen().Rows) == 0 || app.Screen().Rows[0].FolderPath != s2 {
		t.Fatal("folder row should be present before toggling off")
	}
	app.ToggleFolders()
	for _, r := range app.Screen().Rows {
		if r.FolderPath != "" {
			t.Fatalf("folder row returned while folders are off: %s", r.Text)
		}
	}
	if len(app.Screen().Rows) == 0 {
		t.Fatal("files under Season 2 should still match via subfolder path with folders off")
	}
	app.ToggleFolders()

	// Clicking/activating a folder result pushes into it; back returns to the
	// same search and selects that folder again.
	app.ClearQuery()
	app.AppendQuery("season 2")
	rows = app.Screen().Rows
	folderIdx := -1
	for i := range rows {
		if rows[i].FolderPath == s2 {
			folderIdx = i
			break
		}
	}
	if folderIdx < 0 {
		t.Fatal("Season 2 folder row not found")
	}
	app.Screen().Cursor = folderIdx
	if entry, play := app.Activate(); play || entry != nil {
		t.Fatal("activating folder should not play anything")
	}
	if len(app.Stack) != 3 || app.Screen().Kind != "folder" || app.Screen().Root != s2 || app.Screen().Query != "" {
		t.Fatalf("folder activation should push Season 2 with cleared query: depth=%d root=%s query=%q",
			len(app.Stack), app.Screen().Root, app.Screen().Query)
	}
	inner := app.Screen()
	if len(inner.Rows) != 3 || inner.Rows[0].FolderPath != filepath.Join(s2, "Extras") ||
		inner.Rows[1].Key != s201 || inner.Rows[2].Entry.Name != "Show S02E02.mp4" {
		t.Fatalf("folder inside view wrong: %v", folderLabels(inner.Rows))
	}
	if inner.Cursor != 0 {
		t.Fatalf("inner folder cursor should be top, got %d", inner.Cursor)
	}
	// Play the watched file inside the subfolder.
	inner.Cursor = 1
	entry, play := app.Activate()
	if !play || entry == nil || entry.Key != s201 {
		t.Fatalf("expected to play nested S02E01, got %+v play=%v", entry, play)
	}
	app.GoBack()
	if len(app.Stack) != 2 || app.Screen().Root != root || app.Screen().Query != "season 2" {
		t.Fatalf("back should restore parent search: depth=%d query=%q", len(app.Stack), app.Screen().Query)
	}
	cur := app.CurrentRow()
	if cur == nil || cur.FolderPath != s2 {
		t.Fatalf("back should select the folder just exited, got %+v", cur)
	}
	app.ClearQuery()
	app.GoBack()
	if len(app.Stack) != 1 || app.Screen().Kind != "dirs" || !app.Running {
		t.Fatalf("back from root folder should land on quick watch: depth=%d kind=%s", len(app.Stack), app.Screen().Kind)
	}
}

func TestFolderSortModesAndPerFolderPersistence(t *testing.T) {
	dir := setupEnv(t)
	root := filepath.Join(dir, "media", "Order")
	os.MkdirAll(filepath.Join(root, "Subfolder"), 0o755)
	names := []string{
		"Show S01E01.mp4", "Show S01E02.mp4", "Show S01E10.mp4", "Show S01E03.mp4",
		"Show S01E04.mp4", "Show S01E05.mp4",
	}
	for _, n := range names {
		writeDummy(t, filepath.Join(root, n))
	}
	setMtime := func(name string, sec int64) {
		t.Helper()
		p := filepath.Join(root, name)
		tm := time.Unix(sec, 0)
		if err := os.Chtimes(p, tm, tm); err != nil {
			t.Fatal(err)
		}
	}
	setMtime("Show S01E01.mp4", 4000)
	setMtime("Show S01E02.mp4", 1000)
	setMtime("Show S01E10.mp4", 3000)
	setMtime("Show S01E05.mp4", 5000)
	setMtime("Show S01E03.mp4", 100)
	setMtime("Show S01E04.mp4", 9000)

	for _, name := range []string{"Show S01E03.mp4", "Show S01E04.mp4", "Show S01E05.mp4"} {
		if _, err := recordOpen(filepath.Join(root, name), 100, ""); err != nil {
			t.Fatal(err)
		}
	}
	// E05 was opened but still shows "not started"; it stays in the
	// not-started group.
	setEntryState(t, filepath.Join(root, "Show S01E05.mp4"), 999, 0, 100, 0)
	// Started files keep the existing last-played-descending order.
	setEntryState(t, filepath.Join(root, "Show S01E03.mp4"), 100, 40, 100, 0)
	setEntryState(t, filepath.Join(root, "Show S01E04.mp4"), 500, 0, 100, 1)

	labels := func(app *TuiApp) []string {
		var out []string
		for _, r := range app.Screen().Rows {
			if r.FolderPath != "" {
				out = append(out, "dir:"+filepath.Base(r.FolderPath))
			} else {
				out = append(out, r.Entry.Name)
			}
		}
		return out
	}
	// mtime desc for not-started files: E05(5000), E01(4000), E10(3000), E02(1000).
	mtimeWant := []string{
		"dir:Subfolder",
		"Show S01E04.mp4", "Show S01E03.mp4",
		"Show S01E05.mp4", "Show S01E01.mp4", "Show S01E10.mp4", "Show S01E02.mp4",
	}
	numericWant := []string{
		"dir:Subfolder",
		"Show S01E04.mp4", "Show S01E03.mp4",
		"Show S01E01.mp4", "Show S01E02.mp4", "Show S01E05.mp4", "Show S01E10.mp4",
	}
	// Default config (mtime) sorts not-started files by newest mtime first.
	app := NewTuiApp(root, false)
	if app.Screen().SortMode != "mtime" || strings.Join(labels(app), "|") != strings.Join(mtimeWant, "|") {
		t.Fatalf("default mtime sort wrong (mode=%s): got %v want %v", app.Screen().SortMode, labels(app), mtimeWant)
	}
	// Config default numeric applies to folders without a per-folder override.
	appNum := NewTuiAppWithConfig(root, false, false, "numeric")
	if appNum.Screen().SortMode != "numeric" || strings.Join(labels(appNum), "|") != strings.Join(numericWant, "|") {
		t.Fatalf("config numeric sort wrong (mode=%s): got %v want %v", appNum.Screen().SortMode, labels(appNum), numericWant)
	}

	// Alt-S toggles and persists the sort for this folder only.
	app.Screen().Cursor = 1 // E04
	renderer := &TuiRenderer{}
	handleTuiKey(app, renderer, tcell.NewEventKey(tcell.KeyRune, 's', tcell.ModAlt))
	if app.Screen().SortMode != "numeric" || app.Message != "sort: numeric" {
		t.Fatalf("Alt-S should switch to numeric: mode=%s msg=%q", app.Screen().SortMode, app.Message)
	}
	if strings.Join(labels(app), "|") != strings.Join(numericWant, "|") {
		t.Fatalf("after Alt-S numeric rows wrong: %v", labels(app))
	}
	if app.Screen().Cursor != 1 || app.CurrentRow().Entry.Name != "Show S01E04.mp4" {
		t.Fatalf("sort toggle should keep the selected item: cursor=%d", app.Screen().Cursor)
	}
	if mode, ok := folderSortPref(root); !ok || mode != "numeric" {
		t.Fatalf("per-folder numeric pref not saved: %q %v", mode, ok)
	}
	// A new app with the mtime config default still uses the folder override.
	appAfter := NewTuiAppWithConfig(root, false, false, "mtime")
	if appAfter.Screen().SortMode != "numeric" || strings.Join(labels(appAfter), "|") != strings.Join(numericWant, "|") {
		t.Fatalf("per-folder pref should override config default: mode=%s rows=%v", appAfter.Screen().SortMode, labels(appAfter))
	}
	// Grid uses the same stored sort.
	appAfter.ToggleGrid()
	if strings.Join(labels(appAfter), "|") != strings.Join(numericWant, "|") {
		t.Fatalf("grid should reuse the per-folder numeric sort: %v", labels(appAfter))
	}
	// Toggle back to mtime for this folder; a numeric config default is overridden.
	handleTuiKey(appAfter, renderer, tcell.NewEventKey(tcell.KeyRune, 's', tcell.ModAlt))
	if appAfter.Screen().SortMode != "mtime" || appAfter.Message != "sort: mtime" {
		t.Fatalf("second Alt-S should switch to mtime: mode=%s msg=%q", appAfter.Screen().SortMode, appAfter.Message)
	}
	if strings.Join(labels(appAfter), "|") != strings.Join(mtimeWant, "|") {
		t.Fatalf("after second Alt-S mtime rows wrong: %v", labels(appAfter))
	}
	appAfterNum := NewTuiAppWithConfig(root, false, false, "numeric")
	if appAfterNum.Screen().SortMode != "mtime" || strings.Join(labels(appAfterNum), "|") != strings.Join(mtimeWant, "|") {
		t.Fatalf("mtime per-folder pref should override numeric default: mode=%s rows=%v", appAfterNum.Screen().SortMode, labels(appAfterNum))
	}
	// Another folder without an override follows the config default.
	other := filepath.Join(dir, "media", "Other")
	os.MkdirAll(other, 0o755)
	writeDummy(t, filepath.Join(other, "b.mp4"))
	writeDummy(t, filepath.Join(other, "a.mp4"))
	appOther := NewTuiAppWithConfig(other, false, false, "numeric")
	if appOther.Screen().SortMode != "numeric" {
		t.Fatalf("unconfigured folder should follow config default: %s", appOther.Screen().SortMode)
	}
	// The per-folder preference table is included in backup snapshots.
	if err := saveFolderSortPref(root, "numeric"); err != nil {
		t.Fatal(err)
	}
	bpath := filepath.Join(dir, "sort-pref-backup.db")
	if _, err := backupTo(bpath); err != nil {
		t.Fatal(err)
	}
	if err := saveFolderSortPref(root, "mtime"); err != nil {
		t.Fatal(err)
	}
	if err := restoreFrom(bpath); err != nil {
		t.Fatal(err)
	}
	if mode, ok := folderSortPref(root); !ok || mode != "numeric" {
		t.Fatalf("restore should bring back folder sort prefs: %q %v", mode, ok)
	}
}

func TestMissingFilesHiddenByConfig(t *testing.T) {
	dir := setupEnv(t)
	root := filepath.Join(dir, "media", "MissingTest")
	os.MkdirAll(root, 0o755)
	existing := filepath.Join(root, "existing.mp4")
	gone := filepath.Join(root, "gone.mp4")
	writeDummy(t, existing)
	writeDummy(t, gone)
	for _, key := range []string{existing, gone} {
		if _, err := recordOpen(key, 100, ""); err != nil {
			t.Fatal(err)
		}
	}
	setEntryState(t, existing, 300, 30, 100, 0)
	setEntryState(t, gone, 200, 50, 100, 0)
	_ = os.Remove(gone)

	hidden := NewTuiApp(root, false)
	var hiddenNames []string
	for _, r := range hidden.Screen().Rows {
		if r.Entry != nil {
			hiddenNames = append(hiddenNames, r.Entry.Name)
		}
	}
	if strings.Join(hiddenNames, "|") != "existing.mp4" {
		t.Fatalf("missing files should be hidden by default, got %v", hiddenNames)
	}
	shown := NewTuiApp(root, false, true)
	foundMissing := false
	for _, r := range shown.Screen().Rows {
		if r.Entry != nil && r.Entry.Name == "gone.mp4" {
			foundMissing = true
			if entryStatusPlain(r.Entry) != "! missing" {
				t.Fatalf("missing row status wrong: %q", r.Text)
			}
		}
	}
	if !foundMissing {
		t.Fatalf("show_missing=true should include missing files: %v", folderLabels(shown.Screen().Rows))
	}
	// wj files screen follows the same setting.
	hiddenFiles := NewTuiApp("", true)
	for _, r := range hiddenFiles.Screen().Rows {
		if r.Entry != nil && r.Entry.Name == "gone.mp4" {
			t.Fatal("files screen should hide missing entries by default")
		}
	}
	shownFiles := NewTuiApp("", true, true)
	shownMissing := false
	for _, r := range shownFiles.Screen().Rows {
		if r.Entry != nil && r.Entry.Name == "gone.mp4" {
			shownMissing = true
		}
	}
	if !shownMissing {
		t.Fatal("files screen with show_missing=true should include missing entries")
	}
	// Grid view reuses the filtered rows.
	hidden.ToggleGrid()
	for _, r := range hidden.Screen().Rows {
		if r.Entry != nil && r.Entry.Name == "gone.mp4" {
			t.Fatal("grid should not show hidden missing files")
		}
	}

	// Config parsing.
	cfgDir := filepath.Join(dir, "cfg")
	os.MkdirAll(cfgDir, 0o755)
	write := func(content string) {
		t.Helper()
		p := filepath.Join(cfgDir, "config.toml")
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("WJ_CONFIG", p)
	}
	write("theme = \"terminal\"\n")
	if cfg, err := loadUIConfig(); err != nil || cfg.ShowMissing || cfg.FolderSort != "mtime" {
		t.Fatalf("defaults should be show_missing=false folder_sort=mtime: %+v %v", cfg, err)
	}
	write("show_missing = true\n")
	if cfg, err := loadUIConfig(); err != nil || !cfg.ShowMissing {
		t.Fatalf("show_missing = true should parse: %+v %v", cfg, err)
	}
	write("show_missing = \"yes\"\n")
	if _, err := loadUIConfig(); err == nil || !strings.Contains(err.Error(), "must be a boolean") {
		t.Fatalf("invalid show_missing should error, got %v", err)
	}
	write("folder_sort = \"numeric\"\n")
	if cfg, err := loadUIConfig(); err != nil || cfg.FolderSort != "numeric" {
		t.Fatalf("folder_sort = numeric should parse: %+v %v", cfg, err)
	}
	write("folder_sort = \"MTime\"\n")
	if cfg, err := loadUIConfig(); err != nil || cfg.FolderSort != "mtime" {
		t.Fatalf("folder_sort = MTime should normalize to mtime: %+v %v", cfg, err)
	}
	write("folder_sort = \"size\"\n")
	if _, err := loadUIConfig(); err == nil || !strings.Contains(err.Error(), "folder_sort") {
		t.Fatalf("invalid folder_sort should error, got %v", err)
	}
	write("folder_sort = 1\n")
	if _, err := loadUIConfig(); err == nil || !strings.Contains(err.Error(), "folder_sort") {
		t.Fatalf("non-string folder_sort should error, got %v", err)
	}
}

func folderLabels(rows []Row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		if r.FolderPath != "" {
			out[i] = "dir:" + filepath.Base(r.FolderPath)
		} else if r.Entry != nil {
			out[i] = r.Entry.Name
		} else {
			out[i] = r.Key
		}
	}
	return out
}

func TestGridViewNavigationAndMouse(t *testing.T) {
	dir := setupEnv(t)
	root := filepath.Join(dir, "media", "Grid")
	for n := 1; n <= 12; n++ {
		writeDummy(t, filepath.Join(root, fmt.Sprintf("Clip %02d.mp4", n)))
	}
	app := NewTuiApp(root, false)
	app.ListWidth = 140
	renderer := &TuiRenderer{layout: applyGridLayout(app, tuiLayout(2, 35, 140, true)), gridKitty: map[int]gridKittyPlacement{}, lastClickRow: -1}
	// Alt-G toggles grid only in the folder screen.
	handleTuiKey(app, renderer, tcell.NewEventKey(tcell.KeyRune, 'g', tcell.ModAlt))
	if !app.GridView || app.Message != "grid: on" {
		t.Fatalf("Alt-G should enable grid: view=%v msg=%q", app.GridView, app.Message)
	}
	layout := applyGridLayout(app, tuiLayout(len(app.Stack), 35, 140, true))
	if !layout.GridMode || layout.ShowPreview || layout.GridCols != 7 || layout.GridRowsVis != 3 ||
		layout.TileW != 16 || layout.TileImgRows != 5 || layout.TileBlockH != 10 {
		t.Fatalf("grid layout wrong: %+v", layout)
	}
	renderer.layout = layout
	// 2D navigation: Right/Left move by one, Down/Up by a grid row.
	handleTuiKey(app, renderer, tcell.NewEventKey(tcell.KeyRight, 0, tcell.ModNone))
	if app.Screen().Cursor != 1 {
		t.Fatalf("Right should move to tile 1, got %d", app.Screen().Cursor)
	}
	handleTuiKey(app, renderer, tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone))
	if app.Screen().Cursor != 8 {
		t.Fatalf("Down should move a row (+7), got %d", app.Screen().Cursor)
	}
	handleTuiKey(app, renderer, tcell.NewEventKey(tcell.KeyLeft, 0, tcell.ModNone))
	if app.Screen().Cursor != 7 {
		t.Fatalf("Left should move to tile 7, got %d", app.Screen().Cursor)
	}
	handleTuiKey(app, renderer, tcell.NewEventKey(tcell.KeyUp, 0, tcell.ModNone))
	if app.Screen().Cursor != 0 {
		t.Fatalf("Up should move back a row, got %d", app.Screen().Cursor)
	}
	if !app.Running || len(app.Stack) != 2 {
		t.Fatal("Left arrow in grid must not go back")
	}
	// Esc goes back one screen in grid.
	handleTuiKey(app, renderer, tcell.NewEventKey(tcell.KeyEsc, 0, tcell.ModNone))
	if len(app.Stack) != 1 || app.Screen().Kind != "dirs" {
		t.Fatalf("Esc should go back in grid, depth=%d kind=%s", len(app.Stack), app.Screen().Kind)
	}
	handleTuiKey(app, renderer, tcell.NewEventKey(tcell.KeyRune, 'g', tcell.ModAlt))
	if !app.GridView || app.Message == "grid: off" {
		t.Fatal("Alt-G on quick watch must not toggle the grid setting")
	}

	// Mouse selection and double-click play in grid.
	app2 := NewTuiApp(root, false)
	app2.ListWidth = 140
	app2.ToggleGrid()
	layout2 := applyGridLayout(app2, tuiLayout(len(app2.Stack), 35, 140, true))
	r2 := &TuiRenderer{layout: layout2, gridKitty: map[int]gridKittyPlacement{}, lastClickRow: -1}
	x := layout2.GridX0 + 2*(layout2.TileW+layout2.TileGapX) + 5
	y := layout2.GridY0 + 1*layout2.TileBlockH + 3
	if _, play := r2.HandleMouse(app2, x, y, tcell.Button1, tcell.ModNone); play || app2.Screen().Cursor != 9 {
		t.Fatalf("click should select tile index 9, cursor=%d play=%v", app2.Screen().Cursor, play)
	}
	entry, play := r2.HandleMouse(app2, x, y, tcell.Button1, tcell.ModNone)
	if !play || entry == nil || entry.Name != "Clip 10.mp4" {
		t.Fatalf("double click should activate tile 10, got %+v play=%v", entry, play)
	}
	// Wheel scrolls by a grid row.
	r2.HandleMouse(app2, 5, 5, tcell.WheelUp, tcell.ModNone)
	if app2.Screen().Cursor != 2 {
		t.Fatalf("wheel up should move a row up to 2, got %d", app2.Screen().Cursor)
	}
	// Back button still works in grid.
	r2.HandleMouse(app2, layout2.BackX0, 0, tcell.Button1, tcell.ModNone)
	if len(app2.Stack) != 1 || app2.Screen().Kind != "dirs" {
		t.Fatal("back button should leave folder in grid")
	}
	// Folder toggle keeps working in grid (rows change; grid uses the same rows).
	app3 := NewTuiApp(root, false)
	app3.ToggleGrid()
	app3.ToggleFolders()
	if app3.ShowFolders || app3.Message != "folders: off" {
		t.Fatal("folder toggle should work in grid")
	}
	// Alt-G turns grid back off; layout reverts to list/preview.
	app4 := NewTuiApp(root, false)
	app4.ListWidth = 140
	r4 := &TuiRenderer{layout: applyGridLayout(app4, tuiLayout(2, 35, 140, true)), gridKitty: map[int]gridKittyPlacement{}, lastClickRow: -1}
	handleTuiKey(app4, r4, tcell.NewEventKey(tcell.KeyRune, 'g', tcell.ModAlt))
	handleTuiKey(app4, r4, tcell.NewEventKey(tcell.KeyRune, 'g', tcell.ModAlt))
	if app4.GridView || app4.Message != "grid: off" {
		t.Fatalf("second Alt-G should turn grid off: %v %q", app4.GridView, app4.Message)
	}
	offLayout := applyGridLayout(app4, tuiLayout(2, 35, 140, true))
	if offLayout.GridMode || !offLayout.ShowPreview {
		t.Fatalf("list layout should be restored: %+v", offLayout)
	}
}

func TestUIBackendAndConfig(t *testing.T) {
	dir := setupEnv(t)
	root := filepath.Join(dir, "media", "UIRoot")
	os.MkdirAll(filepath.Join(root, "Season 2", "Extras"), 0o755)
	writeDummy(t, filepath.Join(root, "Show S01E01.mp4"))
	writeDummy(t, filepath.Join(root, "Show S01E02.mp4"))
	writeDummy(t, filepath.Join(root, "Show S01E03.mp4"))
	bonus := filepath.Join(root, "Season 2", "Extras", "Bonus Clip.mp4")
	writeDummy(t, bonus)
	s201 := filepath.Join(root, "Season 2", "Show S02E01.mp4")
	writeDummy(t, s201)
	gone := filepath.Join(root, "gone.mp4")
	writeDummy(t, gone)
	setMtime := func(p string, sec int64) {
		t.Helper()
		tm := time.Unix(sec, 0)
		if err := os.Chtimes(p, tm, tm); err != nil {
			t.Fatal(err)
		}
	}
	e1 := filepath.Join(root, "Show S01E01.mp4")
	e2 := filepath.Join(root, "Show S01E02.mp4")
	setMtime(e1, 1000)
	setMtime(e2, 5000)
	setMtime(bonus, 3000)
	for _, key := range []string{e1, e2, s201, gone} {
		if _, err := recordOpen(key, 100, ""); err != nil {
			t.Fatal(err)
		}
	}
	setEntryState(t, e1, 200, 40, 100, 0) // in progress
	setEntryState(t, e2, 100, 0, 100, 1)  // finished
	setEntryState(t, s201, 300, 10, 100, 0)
	_ = os.Remove(gone)

	// Default folder view: folder first, watched by last played, then
	// not-started by mtime desc; missing hidden unless requested.
	res, err := buildUIFolder(root, "", true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Sort != "mtime" || !res.ShowFolders || res.ShowMissing {
		t.Fatalf("default metadata wrong: %+v", res)
	}
	var names []string
	for _, r := range res.Rows {
		names = append(names, r.Kind+":"+r.Name)
	}
	want := []string{"folder:Season 2", "file:Show S01E01.mp4", "file:Show S01E02.mp4", "file:Show S01E03.mp4"}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Fatalf("UI default order wrong:\n got %v\nwant %v", names, want)
	}
	if res.Rows[0].Thumb != "" || res.Rows[0].State != "folder" {
		t.Fatalf("folder row shape wrong: %+v", res.Rows[0])
	}
	if res.Rows[1].State != "progress" || res.Rows[1].Thumb != e1 || res.Rows[1].Status != "▶ 40% · 1:00 left" {
		t.Fatalf("progress file row wrong: %+v", res.Rows[1])
	}
	if res.Rows[2].State != "finished" || res.Rows[2].Thumb != e2 || res.Rows[2].Status != "✓ finished" {
		t.Fatalf("finished file row wrong: %+v", res.Rows[2])
	}

	// Missing hidden by default, included with showMissing.
	resShow, err := buildUIFolder(root, "", true, true, "")
	if err != nil {
		t.Fatal(err)
	}
	foundMissing := false
	for _, r := range resShow.Rows {
		if r.Name == "gone.mp4" {
			foundMissing = true
			if r.State != "missing" || r.Thumb != "" || r.Status != "! missing" {
				t.Fatalf("missing row shape wrong: %+v", r)
			}
		}
	}
	if !foundMissing {
		t.Fatalf("showMissing should include gone.mp4: %v", names)
	}

	// Numeric override / per-folder pref affects only not-started order.
	resNum, err := buildUIFolder(root, "", true, false, "numeric")
	if err != nil || resNum.Sort != "numeric" {
		t.Fatalf("numeric override failed: %+v %v", resNum, err)
	}
	if _, err := buildUIFolder(root, "", true, false, "bogus"); err == nil {
		t.Fatal("invalid sort override should fail")
	}
	if err := saveFolderSortPref(root, "numeric"); err != nil {
		t.Fatal(err)
	}
	resPref, err := buildUIFolder(root, "", true, false, "")
	if err != nil || resPref.Sort != "numeric" {
		t.Fatalf("folder pref should override config: %+v %v", resPref, err)
	}

	// Recursive search: subfolder match, hits, and folder toggle.
	resQ, err := buildUIFolder(root, "season 2 bonus", true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(resQ.Rows) != 1 || resQ.Rows[0].Key != bonus || resQ.Rows[0].RelDir != "Season 2/Extras" {
		t.Fatalf("recursive UI query wrong: %+v", resQ.Rows)
	}
	if len(resQ.Rows[0].NameHits) != len("Bonus") || len(resQ.Rows[0].RelHits) == 0 {
		t.Fatalf("UI query hits wrong: %+v", resQ.Rows[0])
	}
	resNoFolders, err := buildUIFolder(root, "season 2", false, false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range resNoFolders.Rows {
		if r.Kind == "folder" {
			t.Fatalf("showFolders=false returned folder row: %+v", r)
		}
	}
	if len(resNoFolders.Rows) == 0 {
		t.Fatal("showFolders=false should still return files under Season 2")
	}

	// Sidebar dirs + pin/fav groups through the same backend.
	if v, ok := toggleDirFlag(root, "favorite"); !ok || v != 1 {
		t.Fatal("toggle favorite failed")
	}
	sub := filepath.Join(root, "Season 2")
	if v, ok := toggleDirFlag(sub, "pin"); !ok || v != 1 {
		t.Fatal("toggle pin failed")
	}
	dirs := uiDirList()
	if len(dirs) != 2 || dirs[0].Path != sub || dirs[0].Group != "pinned" ||
		dirs[1].Path != root || dirs[1].Group != "favorite" {
		t.Fatalf("uiDirList grouping wrong: %+v", dirs)
	}

	// Config update preserves comments and sections; loadUIConfig sees it.
	cfgPath := filepath.Join(dir, "ui-config.toml")
	original := "# top comment\ntheme = \"opencode\"\nshow_missing = false\nfolder_sort = \"mtime\"\n\n# colors comment\n[colors]\naccent = \"#fab283\"\n"
	if err := os.WriteFile(cfgPath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WJ_CONFIG", cfgPath)
	if err := updateConfigValue("show_missing", "true"); err != nil {
		t.Fatal(err)
	}
	if err := updateConfigValue("folder_sort", "numeric"); err != nil {
		t.Fatal(err)
	}
	updated, _ := os.ReadFile(cfgPath)
	text := string(updated)
	if !strings.Contains(text, "# top comment") || !strings.Contains(text, "# colors comment") || !strings.Contains(text, "[colors]") ||
		!strings.Contains(text, "show_missing = true") || !strings.Contains(text, "folder_sort = \"numeric\"") {
		t.Fatalf("config update lost structure:\n%s", text)
	}
	cfg, err := loadUIConfig()
	if err != nil || !cfg.ShowMissing || cfg.FolderSort != "numeric" {
		t.Fatalf("updated config parse wrong: %+v %v", cfg, err)
	}
	if err := updateConfigValue("show_missing", "maybe"); err == nil {
		t.Fatal("invalid config value should fail")
	}
	if err := updateConfigValue("unknown_key", "x"); err == nil {
		t.Fatal("unknown config key should fail")
	}
}

func TestLayoutAndMouse(t *testing.T) {
	layout := tuiLayout(2, 24, 100, true)
	if !layout.ShowPreview || layout.ListWidth < 40 || layout.ImageRows < 3 || layout.PreviewX+layout.PreviewWidth >= 100 {
		t.Fatalf("wide layout wrong: %+v", layout)
	}
	if tuiLayout(1, 24, 70, true).ShowPreview {
		t.Fatal("narrow layout should hide preview")
	}
	setupEnv(t)
	dir := t.TempDir()
	a, _ := setupMedia(t, dir)
	e3 := filepath.Join(a, "Show S01E03.mp4")
	r := &TuiRenderer{layout: tuiLayout(2, 24, 100, true), lastClickRow: -1}
	app := NewTuiApp(a, false)
	backLayout := r.layout
	r.HandleMouse(app, backLayout.BackX0, 0, tcell.Button1, tcell.ModNone)
	if len(app.Stack) != 1 || app.Screen().Kind != "dirs" {
		t.Fatalf("clicking Back should go back, stack=%d kind=%s", len(app.Stack), app.Screen().Kind)
	}
	app = NewTuiApp(a, false)
	r.layout = tuiLayout(2, 24, 100, true)
	y := r.layout.ListTop + 2
	if _, play := r.HandleMouse(app, 5, y, tcell.Button1, tcell.ModNone); play || app.Screen().Cursor != 2 {
		t.Fatalf("single click should select row 2, cursor=%d play=%v", app.Screen().Cursor, play)
	}
	entry, play := r.HandleMouse(app, 5, y, tcell.Button1, tcell.ModNone)
	if !play || entry == nil || entry.Key != e3 {
		t.Fatalf("double click should play E03, got %+v play=%v", entry, play)
	}
	r.HandleMouse(app, 5, y, tcell.WheelUp, tcell.ModNone)
	if app.Screen().Cursor != 0 {
		t.Fatalf("wheel up should move cursor up, got %d", app.Screen().Cursor)
	}
	app.TogglePreview()
	if app.PreviewOn {
		t.Fatal("preview toggle failed")
	}
}

func TestThumbnails(t *testing.T) {
	if _, err := exec.LookPath("ffmpegthumbnailer"); err != nil {
		t.Skip("ffmpegthumbnailer not installed")
	}
	dir := setupEnv(t)
	video := filepath.Join(dir, "clip.mp4")
	// Prefer the test sample if present; otherwise synthesise one with ffmpeg.
	sample := "/tmp/opencode/wj-test/sample.mp4"
	if data, err := os.ReadFile(sample); err == nil {
		_ = os.WriteFile(video, data, 0o644)
	} else {
		cmd := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=duration=2:size=160x120:rate=10", "-c:v", "libx264", "-pix_fmt", "yuv420p", video)
		if err := cmd.Run(); err != nil {
			t.Skip("cannot create test video")
		}
	}
	if p, ok := thumbCachePath(video); !ok || fileExists(p) {
		t.Fatal("cache should start empty")
	}
	done := make(chan struct{}, 1)
	first := requestThumbnail(video, func() { done <- struct{}{} })
	if first != "" {
		t.Fatalf("first request should schedule generation, got cached %q", first)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("thumbnail generation timed out")
	}
	second := requestThumbnail(video, nil)
	if second == "" || !fileExists(second) {
		t.Fatalf("second request should return cached path, got %q", second)
	}
	f, err := os.Open(second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.DecodeConfig(f); err != nil {
		t.Fatalf("cached thumbnail is not a valid PNG: %v", err)
	}
	f.Close()
	fit, ok := fitImage(second, 20, 5, 1)
	if !ok || fit.Bounds().Dx() != 20 || fit.Bounds().Dy() != 10 {
		t.Fatalf("fitImage scale 1 size wrong: %v %v", fit, ok)
	}
	fitHi, ok := fitImage(second, 20, 5, 10)
	if !ok || fitHi.Bounds().Dx() != 200 || fitHi.Bounds().Dy() != 100 {
		t.Fatalf("fitImage scale 10 size wrong: %v %v", fitHi, ok)
	}
	pngData := imagePNGBytes(fit)
	if len(pngData) < 8 || string(pngData[1:4]) != "PNG" {
		t.Fatal("PNG encoding failed")
	}
	seq := kittyTransmitSequence(pngData, 777, 20, 5, 2, 10)
	if !strings.HasPrefix(seq, "\x1b[3;11H") || !strings.Contains(seq, "f=100") || !strings.Contains(seq, "i=777") ||
		!strings.Contains(seq, "c=20") || !strings.Contains(seq, "r=5") || !strings.Contains(seq, "a=T") {
		t.Fatalf("kitty sequence malformed: %q", seq)
	}
	big := make([]byte, 5000)
	seq2 := kittyTransmitSequence(big, 778, 20, 5, 0, 0)
	if strings.Count(seq2, "\x1b_G") < 2 || !strings.Contains(seq2, "m=1") || !strings.Contains(seq2, "m=0") {
		t.Fatalf("large kitty payload should chunk with m=1/m=0: %q", seq2)
	}
	if !strings.Contains(kittyDeleteSequence(0), "a=d,d=A") || !strings.Contains(kittyDeleteSequence(778), "i=778") {
		t.Fatal("kitty delete sequence wrong")
	}
	old := second
	future := time.Now().Add(100 * time.Second)
	_ = os.Chtimes(video, future, future)
	if p2, _ := thumbCachePath(video); p2 == old {
		t.Fatal("cache key should change after mtime changes")
	}
}

func TestDatabaseMigration(t *testing.T) {
	dir := setupEnv(t)
	dbPath := filepath.Join(dir, "old.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
CREATE TABLE entries (
    key TEXT PRIMARY KEY, kind TEXT NOT NULL, dir TEXT, name TEXT NOT NULL,
    title TEXT NOT NULL DEFAULT '', duration REAL NOT NULL DEFAULT 0,
    position REAL NOT NULL DEFAULT 0, completed INTEGER NOT NULL DEFAULT 0,
    first_seen INTEGER NOT NULL, last_played INTEGER NOT NULL,
    play_count INTEGER NOT NULL DEFAULT 0);
INSERT INTO entries VALUES ('/x/Old1/e1.mkv','file','/x/Old1','e1.mkv','',600,10,0,100,300,2);
INSERT INTO entries VALUES ('/x/Old2/e2.mkv','file','/x/Old2','e2.mkv','',600,0,1,150,200,3);
INSERT INTO entries VALUES ('https://u/v','url',NULL,'v','',60,5,0,50,400,1);`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WJ_DB", dbPath)
	dirs := allDirs()
	if len(dirs) != 2 {
		t.Fatalf("expected 2 migrated dirs, got %d", len(dirs))
	}
	byPath := map[string]*Dir{}
	for _, d := range dirs {
		byPath[d.Path] = d
	}
	if byPath["/x/Old1"].LastOpened != 300 || byPath["/x/Old2"].LastOpened != 200 {
		t.Fatalf("migration last_opened wrong: %+v", byPath)
	}
	if byPath["/x/Old1"].OpenCount != 2 || byPath["/x/Old2"].OpenCount != 3 {
		t.Fatalf("migration open_count wrong: %+v", byPath)
	}
	ordered := orderDirs(dirs)
	if len(ordered) != 2 || ordered[0].Path != "/x/Old1" {
		t.Fatalf("migrated order wrong: %v", ordered)
	}
}
