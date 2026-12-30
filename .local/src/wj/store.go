package main

import (
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const recentDirLimit = 20

type Entry struct {
	Key        string
	Kind       string
	Dir        string
	Name       string
	Title      string
	Duration   float64
	Position   float64
	Completed  int
	FirstSeen  int64
	LastPlayed int64
	PlayCount  int
	Missing    bool
}

type Dir struct {
	Path       string
	LastOpened int64
	OpenCount  int
	Pinned     int
	Favorite   int
	AddedAt    int64
	Latest     *Entry
	Missing    bool
}

func dbFile() string {
	if v := os.Getenv("WJ_DB"); v != "" {
		return expandUser(v)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Projects", "machine-priv", "watch-journal", "journal.db")
}

func backupFile() string {
	if v := os.Getenv("WJ_BACKUP"); v != "" {
		return expandUser(v)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Drive", "Backups", "watch-journal", "journal.db")
}

func watchLaterDir() string {
	if v := os.Getenv("WJ_WATCH_LATER_DIR"); v != "" {
		return expandUser(v)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "mpv", "watch_later")
}

const schemaEntries = `
CREATE TABLE IF NOT EXISTS entries (
    key         TEXT PRIMARY KEY,
    kind        TEXT NOT NULL CHECK (kind IN ('file', 'url')),
    dir         TEXT,
    name        TEXT NOT NULL,
    title       TEXT NOT NULL DEFAULT '',
    duration    REAL NOT NULL DEFAULT 0,
    position    REAL NOT NULL DEFAULT 0,
    completed   INTEGER NOT NULL DEFAULT 0,
    first_seen  INTEGER NOT NULL,
    last_played INTEGER NOT NULL,
    play_count  INTEGER NOT NULL DEFAULT 0
)`

const schemaDirs = `
CREATE TABLE IF NOT EXISTS dirs (
    path        TEXT PRIMARY KEY,
    last_opened INTEGER NOT NULL DEFAULT 0,
    open_count  INTEGER NOT NULL DEFAULT 0,
    pinned      INTEGER NOT NULL DEFAULT 0,
    favorite    INTEGER NOT NULL DEFAULT 0,
    added_at    INTEGER NOT NULL
)`

const schemaFolderPrefs = `
CREATE TABLE IF NOT EXISTS folder_prefs (
    path      TEXT PRIMARY KEY,
    sort_mode TEXT NOT NULL DEFAULT 'mtime'
)`

// openDB opens the journal, creating/upgrading the schema as needed.
func openDB() (*sql.DB, error) {
	path := dbFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		db.Close()
		return nil, err
	}
	var count int
	err = db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='dirs'").Scan(&count)
	if err != nil {
		db.Close()
		return nil, err
	}
	hadDirs := count > 0
	statements := []string{
		schemaEntries,
		"CREATE INDEX IF NOT EXISTS entries_dir ON entries(dir)",
		"CREATE INDEX IF NOT EXISTS entries_last_played ON entries(last_played)",
		schemaDirs,
		schemaFolderPrefs,
	}
	for _, stmt := range statements {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, err
		}
	}
	if !hadDirs {
		tx, err := db.Begin()
		if err != nil {
			db.Close()
			return nil, err
		}
		_, err = tx.Exec(`
INSERT OR IGNORE INTO dirs (path, last_opened, open_count, added_at)
SELECT dir, MAX(last_played), SUM(play_count), MIN(first_seen)
FROM entries WHERE kind='file' AND dir IS NOT NULL AND dir<>''
GROUP BY dir`)
		if err != nil {
			tx.Rollback()
			db.Close()
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

func touchDir(tx *sql.Tx, directory string, now int64, increment int) error {
	if directory == "" {
		return nil
	}
	_, err := tx.Exec(`
INSERT INTO dirs (path, last_opened, open_count, added_at) VALUES (?, ?, ?, ?)
ON CONFLICT(path) DO UPDATE SET last_opened=excluded.last_opened,
    open_count=open_count + ?`,
		directory, now, increment, now, increment)
	return err
}

// updateDirOpened refreshes last_opened only for folders already in the
// quick-watch list; browsing arbitrary folders must not add them.
func updateDirOpened(directory string) {
	db, err := openDB()
	if err != nil {
		return
	}
	defer db.Close()
	_, _ = db.Exec(`UPDATE dirs SET last_opened=? WHERE path=?`, time.Now().Unix(), directory)
}

func touchDirPath(directory string, increment int) {
	db, err := openDB()
	if err != nil {
		return
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return
	}
	if err := touchDir(tx, directory, time.Now().Unix(), increment); err != nil {
		tx.Rollback()
		return
	}
	_ = tx.Commit()
}

func scanEntry(scanner interface{ Scan(...any) error }) (*Entry, error) {
	var e Entry
	var dir sql.NullString
	err := scanner.Scan(
		&e.Key, &e.Kind, &dir, &e.Name, &e.Title, &e.Duration, &e.Position,
		&e.Completed, &e.FirstSeen, &e.LastPlayed, &e.PlayCount,
	)
	if err != nil {
		return nil, err
	}
	if dir.Valid {
		e.Dir = dir.String
	}
	return &e, nil
}

const entryColumns = `key, kind, dir, name, title, duration, position, completed, first_seen, last_played, play_count`

func recordOpen(raw string, duration float64, title string) (string, error) {
	key, kind := resolveKey(raw)
	now := time.Now().Unix()
	dur := duration
	if dur < 0 {
		dur = 0
	}
	title = strings.TrimSpace(title)
	name := entryName(key, kind, title)
	directory := ""
	var dirValue any
	if kind == "file" {
		directory = filepath.Dir(key)
		dirValue = directory
	}
	db, err := openDB()
	if err != nil {
		return "", err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	hint := ""
	if kind == "file" {
		top, err := scanEntry(tx.QueryRow(`SELECT `+entryColumns+` FROM entries WHERE kind='file' AND dir=? ORDER BY last_played DESC LIMIT 1`, directory))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			tx.Rollback()
			return "", err
		}
		if top != nil && top.Key != key {
			hint = folderHint(top)
		}
	}
	var completed int
	var position float64
	err = tx.QueryRow(`SELECT completed, position FROM entries WHERE key=?`, key).Scan(&completed, &position)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.Exec(`INSERT INTO entries (key, kind, dir, name, title, duration, position, completed, first_seen, last_played, play_count)
VALUES (?, ?, ?, ?, ?, ?, 0, 0, ?, ?, 1)`, key, kind, dirValue, name, title, dur, now, now)
	} else if err == nil {
		if completed != 0 {
			position = 0
		}
		_, err = tx.Exec(`UPDATE entries SET name=?, title=CASE WHEN ?<>'' THEN ? ELSE title END,
duration=CASE WHEN ?>0 THEN ? ELSE duration END, position=?, completed=0,
last_played=?, play_count=play_count+1 WHERE key=?`,
			name, title, title, dur, dur, position, now, key)
	}
	if err != nil {
		tx.Rollback()
		return "", err
	}
	if err := touchDir(tx, directory, now, 1); err != nil {
		tx.Rollback()
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return hint, nil
}

func recordPosition(raw string, position, duration float64) error {
	key, kind := resolveKey(raw)
	now := time.Now().Unix()
	if position < 0 {
		position = 0
	}
	if duration < 0 {
		duration = 0
	}
	if duration > 0 && position > duration {
		position = duration
	}
	directory := ""
	var dirValue any
	if kind == "file" {
		directory = filepath.Dir(key)
		dirValue = directory
	}
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	var existing string
	err = tx.QueryRow(`SELECT key FROM entries WHERE key=?`, key).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.Exec(`INSERT INTO entries (key, kind, dir, name, title, duration, position, completed, first_seen, last_played, play_count)
VALUES (?, ?, ?, ?, '', ?, ?, 0, ?, ?, 0)`, key, kind, dirValue, entryName(key, kind, ""), duration, position, now, now)
	} else if err == nil {
		_, err = tx.Exec(`UPDATE entries SET position=?,
duration=CASE WHEN ?>0 THEN ? ELSE duration END, completed=0, last_played=? WHERE key=?`,
			position, duration, duration, now, key)
	}
	if err != nil {
		tx.Rollback()
		return err
	}
	if err := touchDir(tx, directory, now, 0); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func recordDone(raw string, duration float64) error {
	key, kind := resolveKey(raw)
	now := time.Now().Unix()
	if duration < 0 {
		duration = 0
	}
	directory := ""
	var dirValue any
	if kind == "file" {
		directory = filepath.Dir(key)
		dirValue = directory
	}
	db, err := openDB()
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		db.Close()
		return err
	}
	var existing string
	err = tx.QueryRow(`SELECT key FROM entries WHERE key=?`, key).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.Exec(`INSERT INTO entries (key, kind, dir, name, title, duration, position, completed, first_seen, last_played, play_count)
VALUES (?, ?, ?, ?, '', ?, 0, 1, ?, ?, 0)`, key, kind, dirValue, entryName(key, kind, ""), duration, now, now)
	} else if err == nil {
		_, err = tx.Exec(`UPDATE entries SET position=0, completed=1,
duration=CASE WHEN ?>0 THEN ? ELSE duration END, last_played=? WHERE key=?`,
			duration, duration, now, key)
	}
	if err != nil {
		tx.Rollback()
		db.Close()
		return err
	}
	if err := touchDir(tx, directory, now, 0); err != nil {
		tx.Rollback()
		db.Close()
		return err
	}
	if err := tx.Commit(); err != nil {
		db.Close()
		return err
	}
	db.Close()
	if kind == "file" {
		_ = os.Remove(watchLaterFile(key))
	}
	autoBackup()
	return nil
}

func autoBackup() {
	_, _ = backupTo(backupFile())
}

func samePath(a, b string) bool {
	absA, _ := filepath.Abs(a)
	absB, _ := filepath.Abs(b)
	if ra, err := filepath.EvalSymlinks(absA); err == nil {
		absA = ra
	}
	if rb, err := filepath.EvalSymlinks(absB); err == nil {
		absB = rb
	}
	return absA == absB
}

func backupTo(dest string) (string, error) {
	dest = expandUser(dest)
	src := dbFile()
	if samePath(dest, src) {
		return "", errors.New("backup destination is the live journal")
	}
	destAbs, err := filepath.Abs(dest)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(destAbs), 0o755); err != nil {
		return "", err
	}
	tmp := filepath.Join(filepath.Dir(destAbs), fmt.Sprintf(".%s.tmp.%d", filepath.Base(destAbs), os.Getpid()))
	_ = os.Remove(tmp)
	db, err := openDB()
	if err != nil {
		return "", err
	}
	quoted := strings.ReplaceAll(tmp, "'", "''")
	_, err = db.Exec("VACUUM INTO '" + quoted + "'")
	db.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, destAbs); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return destAbs, nil
}

func restoreFrom(src string) error {
	src = expandUser(src)
	if _, err := os.Stat(src); err != nil {
		return err
	}
	probe, err := sql.Open("sqlite", src)
	if err != nil {
		return err
	}
	var count int
	err = probe.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='entries'").Scan(&count)
	probe.Close()
	if err != nil {
		return err
	}
	if count == 0 {
		return errors.New("not a watch journal snapshot")
	}
	dest := dbFile()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(dest), fmt.Sprintf(".%s.restore.%d", filepath.Base(dest), os.Getpid()))
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		in.Close()
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	in.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		_ = os.Remove(dest + suffix)
	}
	return nil
}

// toggleDirFlag flips pinned/favorite for rawPath; ok=false when unknown and
// not an existing directory. anchor is "pin" or "favorite".
func toggleDirFlag(rawPath, anchor string) (int, bool) {
	if anchor != "pin" && anchor != "favorite" {
		return 0, false
	}
	field := "pinned"
	if anchor == "favorite" {
		field = "favorite"
	}
	path := canonicalDir(rawPath)
	now := time.Now().Unix()
	db, err := openDB()
	if err != nil {
		return 0, false
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return 0, false
	}
	var current int
	err = tx.QueryRow("SELECT "+field+" FROM dirs WHERE path=?", path).Scan(&current)
	value := 1
	if errors.Is(err, sql.ErrNoRows) {
		if info, statErr := os.Stat(path); statErr != nil || !info.IsDir() {
			tx.Rollback()
			return 0, false
		}
		pinned, favorite := 0, 0
		if field == "pinned" {
			pinned = 1
		} else {
			favorite = 1
		}
		_, err = tx.Exec(`INSERT INTO dirs (path, last_opened, open_count, pinned, favorite, added_at)
VALUES (?, 0, 0, ?, ?, ?)`, path, pinned, favorite, now)
	} else if err == nil {
		if current != 0 {
			value = 0
		}
		_, err = tx.Exec("UPDATE dirs SET "+field+"=? WHERE path=?", value, path)
	}
	if err != nil {
		tx.Rollback()
		return 0, false
	}
	if err := tx.Commit(); err != nil {
		return 0, false
	}
	autoBackup()
	return value, true
}

func setDirFlag(rawPath, field string, value int) (string, error) {
	expanded := expandUser(rawPath)
	abs, err := filepath.Abs(expanded)
	if err != nil {
		abs = expanded
	}
	if value == 1 {
		if info, statErr := os.Stat(abs); statErr != nil || !info.IsDir() {
			return "", errors.New("not a directory")
		}
	}
	path := canonicalDir(abs)
	now := time.Now().Unix()
	db, err := openDB()
	if err != nil {
		return path, err
	}
	defer db.Close()
	var existing string
	err = db.QueryRow(`SELECT path FROM dirs WHERE path=?`, path).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		if value == 0 {
			return path, errors.New("not in folder list")
		}
		pinned, favorite := 0, 0
		if field == "pinned" {
			pinned = value
		} else {
			favorite = value
		}
		_, err = db.Exec(`INSERT INTO dirs (path, last_opened, open_count, pinned, favorite, added_at)
VALUES (?, 0, 0, ?, ?, ?)`, path, pinned, favorite, now)
	} else if err == nil {
		_, err = db.Exec("UPDATE dirs SET "+field+"=? WHERE path=?", value, path)
	}
	if err != nil {
		return path, err
	}
	autoBackup()
	return path, nil
}

func folderSortPref(path string) (string, bool) {
	db, err := openDB()
	if err != nil {
		return "", false
	}
	defer db.Close()
	var mode string
	if err := db.QueryRow(`SELECT sort_mode FROM folder_prefs WHERE path=?`, path).Scan(&mode); err != nil {
		return "", false
	}
	mode = normalizeFolderSort(mode)
	return mode, true
}

func saveFolderSortPref(path, mode string) error {
	mode = normalizeFolderSort(mode)
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`INSERT INTO folder_prefs (path, sort_mode) VALUES (?, ?)
ON CONFLICT(path) DO UPDATE SET sort_mode=excluded.sort_mode`, path, mode)
	return err
}

func watchLaterFile(path string) string {
	sum := md5.Sum([]byte(path))
	return filepath.Join(watchLaterDir(), strings.ToUpper(hex.EncodeToString(sum[:])))
}

func watchLaterBacked(path string) bool {
	data, err := os.ReadFile(watchLaterFile(path))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") {
			return true
		}
	}
	return false
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func recentEntries() []*Entry {
	db, err := openDB()
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query(`SELECT ` + entryColumns + ` FROM entries ORDER BY last_played DESC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []*Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			continue
		}
		e.Missing = e.Kind == "file" && !fileExists(e.Key)
		out = append(out, e)
	}
	return out
}

func allDirs() []*Dir {
	db, err := openDB()
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query(`SELECT path, last_opened, open_count, pinned, favorite, added_at FROM dirs`)
	if err != nil {
		return nil
	}
	var dirs []*Dir
	byPath := map[string]*Dir{}
	for rows.Next() {
		d := &Dir{}
		if err := rows.Scan(&d.Path, &d.LastOpened, &d.OpenCount, &d.Pinned, &d.Favorite, &d.AddedAt); err != nil {
			continue
		}
		dirs = append(dirs, d)
		byPath[d.Path] = d
	}
	rows.Close()
	erows, err := db.Query(`SELECT ` + entryColumns + ` FROM entries WHERE kind='file' AND dir IS NOT NULL ORDER BY last_played DESC`)
	if err == nil {
		for erows.Next() {
			e, err := scanEntry(erows)
			if err != nil {
				continue
			}
			if d, ok := byPath[e.Dir]; ok && d.Latest == nil {
				d.Latest = e
			}
		}
		erows.Close()
	}
	for _, d := range dirs {
		info, err := os.Stat(d.Path)
		d.Missing = err != nil || !info.IsDir()
	}
	return dirs
}

func orderDirs(dirs []*Dir) []*Dir {
	recency := func(a, b *Dir) bool {
		if a.LastOpened != b.LastOpened {
			return a.LastOpened > b.LastOpened
		}
		return a.Path < b.Path
	}
	var pinned, favorites, recent []*Dir
	for _, d := range dirs {
		if d.Pinned != 0 {
			pinned = append(pinned, d)
		} else if d.Favorite != 0 {
			favorites = append(favorites, d)
		} else {
			recent = append(recent, d)
		}
	}
	sort.SliceStable(pinned, func(i, j int) bool { return recency(pinned[i], pinned[j]) })
	sort.SliceStable(favorites, func(i, j int) bool { return recency(favorites[i], favorites[j]) })
	sort.SliceStable(recent, func(i, j int) bool { return recency(recent[i], recent[j]) })
	if len(recent) > recentDirLimit {
		recent = recent[:recentDirLimit]
	}
	out := append([]*Dir{}, pinned...)
	out = append(out, favorites...)
	out = append(out, recent...)
	return out
}

func orderedDirs() []*Dir {
	return orderDirs(allDirs())
}

func dirsDefaultIndex(dirs []*Dir) int {
	if len(dirs) == 0 {
		return 1
	}
	best := 0
	bestVal := int64(0)
	for i, d := range dirs {
		if d.LastOpened > bestVal {
			bestVal = d.LastOpened
			best = i
		}
	}
	if bestVal <= 0 {
		return 1
	}
	return best + 1
}

func listDirEntries(dirArg string) ([]*Entry, string) {
	root := canonicalDir(dirArg)
	db, err := openDB()
	if err != nil {
		return nil, root
	}
	defer db.Close()
	rows, err := db.Query(`SELECT `+entryColumns+` FROM entries WHERE kind='file' AND dir=?`, root)
	byKey := map[string]*Entry{}
	if err == nil {
		for rows.Next() {
			e, scanErr := scanEntry(rows)
			if scanErr == nil {
				byKey[e.Key] = e
			}
		}
		rows.Close()
	}
	if items, readErr := os.ReadDir(root); readErr == nil {
		for _, item := range items {
			name := item.Name()
			ext := strings.ToLower(filepath.Ext(name))
			if !videoExts[ext] {
				continue
			}
			full := filepath.Join(root, name)
			info, statErr := os.Stat(full)
			if statErr != nil || !info.Mode().IsRegular() {
				continue
			}
			key := cleanRealPath(full)
			if _, ok := byKey[key]; ok {
				continue
			}
			byKey[key] = &Entry{Key: key, Kind: "file", Dir: root, Name: name}
		}
	}
	entries := make([]*Entry, 0, len(byKey))
	for _, e := range byKey {
		e.Missing = !fileExists(e.Key)
		entries = append(entries, e)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return naturalCompare(entries[i].Name, entries[j].Name) < 0
	})
	return entries, root
}

func defaultIndex(entries []*Entry) int {
	played := false
	lastIdx := -1
	var lastVal int64
	for i, e := range entries {
		if e.LastPlayed != 0 && (!played || e.LastPlayed > lastVal) {
			played = true
			lastVal = e.LastPlayed
			lastIdx = i
		}
	}
	if !played {
		return 1
	}
	if entries[lastIdx].Completed == 0 {
		return lastIdx + 1
	}
	for i := lastIdx + 1; i < len(entries); i++ {
		if entries[i].Completed == 0 {
			return i + 1
		}
	}
	for i := 0; i < lastIdx; i++ {
		if entries[i].Completed == 0 {
			return i + 1
		}
	}
	return lastIdx + 1
}

func scanDirsForPreview(dir *Dir) []*Entry {
	root := dir.Path
	items, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []*Entry
	for _, item := range items {
		if !videoExts[strings.ToLower(filepath.Ext(item.Name()))] {
			continue
		}
		full := filepath.Join(root, item.Name())
		info, statErr := os.Stat(full)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, &Entry{Key: full, Name: item.Name()})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return naturalCompare(out[i].Name, out[j].Name) < 0
	})
	return out
}

func nowUnix() int64 { return time.Now().Unix() }

func atoiOr(s string, def int) int {
	if v, err := strconv.Atoi(s); err == nil {
		return v
	}
	return def
}
