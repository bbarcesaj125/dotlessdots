package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
)

var urlRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-]*://`)

var videoExts = map[string]bool{
	".3gp": true, ".asf": true, ".avi": true, ".divx": true, ".flv": true,
	".m2ts": true, ".m4v": true, ".mkv": true, ".mov": true, ".mp4": true,
	".mpeg": true, ".mpg": true, ".mts": true, ".ogm": true, ".ogv": true,
	".rm": true, ".rmvb": true, ".ts": true, ".vob": true, ".webm": true,
	".wmv": true,
}

// ANSI colors used by the fzf backend displays.
const (
	ansiReset  = "\x1b[0m"
	ansiDim    = "\x1b[2m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiRed    = "\x1b[31m"
	ansiCyan   = "\x1b[36m"
)

func expandUser(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func cleanRealPath(path string) string {
	abs, err := filepath.Abs(expandUser(path))
	if err != nil {
		return filepath.Clean(expandUser(path))
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return filepath.Clean(abs)
}

func canonicalDir(path string) string {
	return cleanRealPath(path)
}

func resolveKey(raw string) (string, string) {
	if strings.HasPrefix(raw, "ytdl://") || strings.HasPrefix(raw, "magnet:") || urlRe.MatchString(raw) {
		return raw, "url"
	}
	return cleanRealPath(raw), "file"
}

func sanitize(text string) string {
	var b strings.Builder
	for _, r := range text {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func entryName(key, kind, title string) string {
	if kind == "file" {
		return filepath.Base(key)
	}
	if t := strings.TrimSpace(sanitize(title)); t != "" {
		return t
	}
	return sanitize(key)
}

func fmtTime(seconds float64) string {
	total := int(math.Round(math.Max(0, seconds)))
	hours := total / 3600
	rem := total % 3600
	minutes := rem / 60
	secs := rem % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, secs)
	}
	return fmt.Sprintf("%d:%02d", minutes, secs)
}

func relTime(ts int64) string {
	if ts == 0 {
		return "never"
	}
	diff := time.Now().Unix() - ts
	if diff < 0 {
		diff = 0
	}
	switch {
	case diff < 60:
		return "just now"
	case diff < 3600:
		return fmt.Sprintf("%dm ago", diff/60)
	case diff < 86400:
		return fmt.Sprintf("%dh ago", diff/3600)
	case diff < 7*86400:
		return fmt.Sprintf("%dd ago", diff/86400)
	case diff < 30*86400:
		return fmt.Sprintf("%dw ago", diff/(7*86400))
	default:
		return time.Unix(ts, 0).Local().Format("2006-01-02")
	}
}

func shorten(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == home {
		return "~"
	}
	if strings.HasPrefix(path, home+string(os.PathSeparator)) {
		return "~" + path[len(home):]
	}
	return path
}

func compactDir(path string) string {
	short := shorten(path)
	sep := string(os.PathSeparator)
	parts := strings.Split(short, sep)
	if len(parts) > 4 {
		return parts[0] + sep + "…" + sep + strings.Join(parts[len(parts)-2:], sep)
	}
	return short
}

func entryStatusPlain(e *Entry) string {
	if e.Missing {
		return "! missing"
	}
	if e.Completed != 0 {
		return "✓ finished"
	}
	if e.Position > 0 {
		if e.Duration > 0 {
			percent := int(e.Position * 100 / e.Duration)
			if percent < 0 {
				percent = 0
			}
			if percent > 99 {
				percent = 99
			}
			return fmt.Sprintf("▶ %d%% · %s left", percent, fmtTime(e.Duration-e.Position))
		}
		return fmt.Sprintf("▶ %s", fmtTime(e.Position))
	}
	return "· not started"
}

func entryStatusColored(e *Entry) (plain, colored string) {
	plain = entryStatusPlain(e)
	if e.Missing {
		return plain, ansiRed + plain + ansiReset
	}
	if e.Completed != 0 {
		return plain, ansiGreen + plain + ansiReset
	}
	if e.Position > 0 {
		return plain, ansiYellow + plain + ansiReset
	}
	return plain, ansiDim + plain + ansiReset
}

func statusRole(e *Entry) string {
	if e.Missing {
		return "error"
	}
	if e.Completed != 0 {
		return "finished"
	}
	if e.Position > 0 {
		return "progress"
	}
	return "muted"
}

func folderHint(e *Entry) string {
	return fmt.Sprintf("Last in this folder: %s · %s · %s", sanitize(e.Name), entryStatusPlain(e), relTime(e.LastPlayed))
}

func dirStatusPlain(d *Dir) string {
	if d.Missing {
		return "! missing"
	}
	if d.Latest != nil {
		return entryStatusPlain(d.Latest)
	}
	return "· no plays"
}

func dirStatusRole(d *Dir) string {
	if d.Missing {
		return "error"
	}
	if d.Latest != nil {
		return statusRole(d.Latest)
	}
	return "muted"
}

// --- Terminal cell width helpers ---

func runeWidth(r rune) int {
	w := runewidth.RuneWidth(r)
	if w < 0 {
		return 0
	}
	return w
}

func textCells(text string) int {
	return runewidth.StringWidth(text)
}

func clipCells(text string, width int) (string, int) {
	if width <= 0 {
		return "", 0
	}
	var b strings.Builder
	used := 0
	for _, r := range text {
		w := runeWidth(r)
		if used+w > width {
			break
		}
		b.WriteRune(r)
		used += w
	}
	return b.String(), used
}

func truncateCells(text string, width int) string {
	if width <= 0 {
		return ""
	}
	if textCells(text) <= width {
		return text
	}
	if width == 1 {
		return "…"
	}
	clipped, _ := clipCells(text, width-1)
	return clipped + "…"
}

func padStatus(plain, colored string, width int) string {
	pad := width - textCells(plain)
	if pad < 0 {
		pad = 0
	}
	return colored + strings.Repeat(" ", pad)
}

func cellPad(plain string, width int) string {
	pad := width - textCells(plain)
	if pad < 0 {
		pad = 0
	}
	return plain + strings.Repeat(" ", pad)
}

// --- Natural sort ---

func naturalCompare(a, b string) int {
	as := splitNatural(strings.ToLower(a))
	bs := splitNatural(strings.ToLower(b))
	for i := 0; i < len(as) && i < len(bs); i++ {
		ai, aerr := strconv.Atoi(as[i])
		bi, berr := strconv.Atoi(bs[i])
		if aerr == nil && berr == nil {
			if ai != bi {
				if ai < bi {
					return -1
				}
				return 1
			}
			continue
		}
		if as[i] != bs[i] {
			if as[i] < bs[i] {
				return -1
			}
			return 1
		}
	}
	if len(as) < len(bs) {
		return -1
	}
	if len(as) > len(bs) {
		return 1
	}
	return 0
}

func splitNatural(s string) []string {
	var parts []string
	start := 0
	inDigit := false
	for i := 0; i < len(s); i++ {
		isDigit := s[i] >= '0' && s[i] <= '9'
		if i == start {
			inDigit = isDigit
			continue
		}
		if isDigit != inDigit {
			parts = append(parts, s[start:i])
			start = i
			inDigit = isDigit
		}
	}
	parts = append(parts, s[start:])
	return parts
}

// --- Fuzzy matching with contiguous/word-boundary scoring ---

func isAlnumRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func runesEqual(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// matchTerm scores one query term against text. origin maps each rune index
// of low to a rune index in text; hits use text rune indices.
func matchTerm(text, low []rune, origin []int, term []rune) (int, map[int]bool, bool) {
	length := len(term)
	bestScore := 0
	bestHits := map[int]bool{}
	found := false
	bestBeforeAfter := func(os, oe int) int {
		score := 1000 + length*50
		before := os == 0 || !isAlnumRune(text[os-1])
		after := oe+1 >= len(text) || !isAlnumRune(text[oe+1])
		if before {
			score += 300
		}
		if after {
			score += 80
		}
		if before && after {
			score += 120
		}
		if os < 400 {
			score -= os / 8
		}
		return score
	}
	// 1. Contiguous substring occurrences.
	for start := 0; start+length <= len(low); start++ {
		if !runesEqual(low[start:start+length], term) {
			continue
		}
		os := origin[start]
		oe := origin[start+length-1]
		score := bestBeforeAfter(os, oe)
		hits := map[int]bool{}
		for i := start; i < start+length; i++ {
			hits[origin[i]] = true
		}
		if !found || score > bestScore {
			found = true
			bestScore = score
			bestHits = hits
		}
	}
	if found {
		return bestScore, bestHits, true
	}
	// 2. Fuzzy subsequence: best-scoring alignment.
	capScore := 1000 + length*50 - 1
	for first := 0; first < len(low); first++ {
		if low[first] != term[0] {
			continue
		}
		positions := []int{first}
		pos := first
		ok := true
		for _, ch := range term[1:] {
			foundAt := -1
			for j := pos + 1; j < len(low); j++ {
				if low[j] == ch {
					foundAt = j
					break
				}
			}
			if foundAt < 0 {
				ok = false
				break
			}
			pos = foundAt
			positions = append(positions, pos)
		}
		if !ok {
			continue
		}
		origPositions := make([]int, len(positions))
		for i, p := range positions {
			origPositions[i] = origin[p]
		}
		score := 200 + length*5
		boundaries := 0
		run := 1
		for i, op := range origPositions {
			if op == 0 || !isAlnumRune(text[op-1]) {
				boundaries++
			}
			if i > 0 {
				if origPositions[i] == origPositions[i-1]+1 {
					run++
					score += 25 + run*8
				} else {
					run = 1
				}
			}
		}
		score += boundaries * 25
		span := origPositions[len(origPositions)-1] - origPositions[0] + 1
		gaps := span - len(origPositions)
		score -= gaps * 3
		if origPositions[0] < 400 {
			score -= origPositions[0] / 8
		}
		if score > capScore {
			score = capScore
		}
		hits := map[int]bool{}
		for _, op := range origPositions {
			hits[op] = true
		}
		if !found || score > bestScore {
			found = true
			bestScore = score
			bestHits = hits
		}
	}
	if !found {
		return 0, nil, false
	}
	return bestScore, bestHits, true
}

// fuzzyMatch returns (score, highlighted rune indices in text, matched).
func fuzzyMatch(query, text string) (int, map[int]bool, bool) {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return 0, map[int]bool{}, true
	}
	textRunes := []rune(text)
	var low []rune
	origin := make([]int, 0, len(textRunes))
	for index, r := range textRunes {
		for _, lr := range strings.ToLower(string(r)) {
			low = append(low, lr)
			origin = append(origin, index)
		}
	}
	total := 0
	hits := map[int]bool{}
	for _, term := range terms {
		score, termHits, ok := matchTerm(textRunes, low, origin, []rune(term))
		if !ok {
			return 0, nil, false
		}
		total += score
		for h := range termHits {
			hits[h] = true
		}
	}
	return total, hits, true
}

// --- Row construction ---

type Row struct {
	Key        string
	Text       string
	Roles      []string
	Search     string
	SearchMap  []int // rune index in Search -> rune index in Text (-1 = separator)
	Entry      *Entry
	Dir        *Dir
	FolderPath string // non-empty for folder rows in the folder screen
	RelDir     string // parent subfolder path relative to the current root
	Hits       map[int]bool
	ANSI       string // optional colored display line for fzf
}

type rowPart struct {
	text       string
	role       string
	searchable bool
	searchText string // full text to match when display is truncated
}

func styledRow(key string, parts []rowPart, e *Entry, d *Dir) Row {
	var textB strings.Builder
	var roles []string
	type searchSeg struct {
		text     string
		start    int
		displayN int
	}
	var segments []searchSeg
	offset := 0
	for _, part := range parts {
		if part.text == "" {
			continue
		}
		if part.searchable && strings.TrimSpace(part.text) != "" {
			searchText := part.searchText
			if searchText == "" {
				searchText = part.text
			}
			segments = append(segments, searchSeg{
				text: searchText, start: offset,
				displayN: utf8.RuneCountInString(part.text),
			})
		}
		textB.WriteString(part.text)
		n := utf8.RuneCountInString(part.text)
		for i := 0; i < n; i++ {
			roles = append(roles, part.role)
		}
		offset += n
	}
	text := textB.String()
	var searchB strings.Builder
	var searchMap []int
	if len(segments) == 0 {
		searchB.WriteString(text)
		n := utf8.RuneCountInString(text)
		for i := 0; i < n; i++ {
			searchMap = append(searchMap, i)
		}
	} else {
		for si, seg := range segments {
			if si > 0 {
				searchB.WriteByte(0)
				searchMap = append(searchMap, -1)
			}
			searchB.WriteString(seg.text)
			n := utf8.RuneCountInString(seg.text)
			for i := 0; i < n; i++ {
				if i < seg.displayN {
					searchMap = append(searchMap, seg.start+i)
				} else {
					searchMap = append(searchMap, -1)
				}
			}
		}
	}
	return Row{
		Key: key, Text: text, Roles: roles, Search: searchB.String(),
		SearchMap: searchMap, Entry: e, Dir: d,
	}
}

func rowStatusOf(e *Entry) string {
	return entryStatusPlain(e)
}

// TUI rows for the quick-watch folder screen.
func tuiDirsRows(dirs []*Dir) []Row {
	statuses := make([]string, len(dirs))
	width := 0
	for i, d := range dirs {
		st := dirStatusPlain(d)
		statuses[i] = st
		if w := textCells(st); w > width {
			width = w
		}
	}
	rows := make([]Row, 0, len(dirs))
	for i, d := range dirs {
		st := statuses[i]
		pin := "  "
		pinRole := "fg"
		if d.Pinned != 0 {
			pin = "📌"
			pinRole = "accent"
		}
		star := " "
		starRole := "fg"
		if d.Favorite != 0 {
			star = "★"
			starRole = "favorite"
		}
		when := "never"
		if d.LastOpened != 0 {
			when = relTime(d.LastOpened)
		}
		gap := strings.Repeat(" ", max(0, width-textCells(st)))
		row := styledRow(d.Path, []rowPart{
			{pin, pinRole, false, ""},
			{star, starRole, false, ""},
			{"  ", "fg", false, ""},
			{compactDir(d.Path), "fg", true, ""},
			{"  ", "fg", false, ""},
			{st, dirStatusRole(d), false, ""},
			{gap, "fg", false, ""},
			{"  ", "fg", false, ""},
			{when, "muted", false, ""},
		}, nil, d)
		rows = append(rows, row)
	}
	return rows
}

// TUI rows for one folder's episode list.
func tuiDirRows(entries []*Entry) []Row {
	statuses := make([]string, len(entries))
	width := 0
	for i, e := range entries {
		st := entryStatusPlain(e)
		statuses[i] = st
		if w := textCells(st); w > width {
			width = w
		}
	}
	rows := make([]Row, 0, len(entries))
	for i, e := range entries {
		st := statuses[i]
		when := "never"
		if e.LastPlayed != 0 {
			when = relTime(e.LastPlayed)
		}
		gap := strings.Repeat(" ", max(0, width-textCells(st)))
		row := styledRow(e.Key, []rowPart{
			{st, statusRole(e), false, ""},
			{gap, "fg", false, ""},
			{"  ", "fg", false, ""},
			{sanitize(e.Name), "fg", true, ""},
			{"  ", "fg", false, ""},
			{when, "muted", false, ""},
		}, e, nil)
		rows = append(rows, row)
	}
	return rows
}

// TUI rows for the recent files/URLs screen.
func tuiFileRows(entries []*Entry) []Row {
	statuses := make([]string, len(entries))
	width := 0
	for i, e := range entries {
		st := entryStatusPlain(e)
		statuses[i] = st
		if w := textCells(st); w > width {
			width = w
		}
	}
	rows := make([]Row, 0, len(entries))
	for i, e := range entries {
		st := statuses[i]
		name := truncateCells(sanitize(e.Name), 70)
		where := ""
		if e.Kind == "url" {
			where = urlHost(e.Key)
		} else {
			where = compactDir(e.Dir)
		}
		gap := strings.Repeat(" ", max(0, width-textCells(st)))
		row := styledRow(e.Key, []rowPart{
			{st, statusRole(e), false, ""},
			{gap, "fg", false, ""},
			{"  ", "fg", false, ""},
			{name, "fg", true, ""},
			{"  ", "fg", false, ""},
			{where, "muted", false, ""},
			{"  ", "fg", false, ""},
			{relTime(e.LastPlayed), "muted", false, ""},
		}, e, nil)
		rows = append(rows, row)
	}
	return rows
}

// ANSI-colored lines for the fzf backend.

func fzfDirsLines(dirs []*Dir) []string {
	statuses := make([]struct{ plain, colored string }, len(dirs))
	width := 0
	for i, d := range dirs {
		var plain, colored string
		if d.Missing {
			plain, colored = "! missing", ansiRed+"! missing"+ansiReset
		} else if d.Latest != nil {
			plain, colored = entryStatusColored(d.Latest)
		} else {
			plain, colored = "· no plays", ansiDim+"· no plays"+ansiReset
		}
		statuses[i] = struct{ plain, colored string }{plain, colored}
		if w := textCells(plain); w > width {
			width = w
		}
	}
	out := make([]string, 0, len(dirs))
	for i, d := range dirs {
		pin := "  "
		if d.Pinned != 0 {
			pin = ansiCyan + "📌" + ansiReset
		}
		star := " "
		if d.Favorite != 0 {
			star = ansiYellow + "★" + ansiReset
		}
		when := "never"
		if d.LastOpened != 0 {
			when = relTime(d.LastOpened)
		}
		display := fmt.Sprintf("%s%s  %s  %s  %s%s%s",
			pin, star, compactDir(d.Path),
			padStatus(statuses[i].plain, statuses[i].colored, width),
			ansiDim, when, ansiReset)
		out = append(out, display+"\t"+d.Path)
	}
	return out
}

func fzfDirLines(entries []*Entry) []string {
	statuses := make([]struct{ plain, colored string }, len(entries))
	width := 0
	for i, e := range entries {
		plain, colored := entryStatusColored(e)
		statuses[i] = struct{ plain, colored string }{plain, colored}
		if w := textCells(plain); w > width {
			width = w
		}
	}
	out := make([]string, 0, len(entries))
	for i, e := range entries {
		when := "never"
		if e.LastPlayed != 0 {
			when = relTime(e.LastPlayed)
		}
		display := fmt.Sprintf("%s  %s  %s%s%s",
			padStatus(statuses[i].plain, statuses[i].colored, width),
			sanitize(e.Name), ansiDim, when, ansiReset)
		out = append(out, display+"\t"+e.Key)
	}
	return out
}

func fzfFileLines(entries []*Entry) []string {
	statuses := make([]struct{ plain, colored string }, len(entries))
	width := 0
	for i, e := range entries {
		plain, colored := entryStatusColored(e)
		statuses[i] = struct{ plain, colored string }{plain, colored}
		if w := textCells(plain); w > width {
			width = w
		}
	}
	out := make([]string, 0, len(entries))
	for i, e := range entries {
		name := sanitize(e.Name)
		if textCells(name) > 80 {
			name = truncateCells(name, 80)
		}
		where := compactDir(e.Dir)
		if e.Kind == "url" {
			where = urlHost(e.Key)
		}
		display := fmt.Sprintf("%s  %s  %s%s%s  %s%s%s",
			padStatus(statuses[i].plain, statuses[i].colored, width),
			name, ansiDim, sanitize(where), ansiReset,
			ansiDim, relTime(e.LastPlayed), ansiReset)
		out = append(out, display+"\t"+e.Key)
	}
	return out
}

func urlHost(raw string) string {
	s := raw
	if idx := strings.Index(s, "://"); idx >= 0 {
		s = s[idx+3:]
	}
	if slash := strings.IndexByte(s, '/'); slash >= 0 {
		s = s[:slash]
	}
	return s
}

func sortRowsByScore(rows []Row, query string) []Row {
	if strings.TrimSpace(query) == "" {
		for i := range rows {
			rows[i].Hits = map[int]bool{}
		}
		return rows
	}
	type scored struct {
		neg   int
		order int
		row   Row
	}
	var list []scored
	for order := range rows {
		search := rows[order].Search
		if search == "" {
			search = rows[order].Text
		}
		score, hits, ok := fuzzyMatch(query, search)
		if !ok {
			continue
		}
		mapped := map[int]bool{}
		textRunes := utf8.RuneCountInString(rows[order].Text)
		for h := range hits {
			display := h
			if rows[order].SearchMap != nil {
				if h < 0 || h >= len(rows[order].SearchMap) {
					continue
				}
				display = rows[order].SearchMap[h]
			}
			if display >= 0 && display < textRunes {
				mapped[display] = true
			}
		}
		row := rows[order]
		row.Hits = mapped
		list = append(list, scored{-score, order, row})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].neg != list[j].neg {
			return list[i].neg < list[j].neg
		}
		return list[i].order < list[j].order
	})
	out := make([]Row, len(list))
	for i, s := range list {
		out[i] = s.row
	}
	return out
}
