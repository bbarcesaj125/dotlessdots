package main

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
)

type RLayout struct {
	H, W                int
	ListTop, ListHeight int
	ListWidth           int
	ShowPreview         bool
	SepX, PreviewX      int
	PreviewWidth        int
	ImageY, ImageRows   int
	BackX0, BackX1      int

	GridMode        bool
	GridCols        int
	GridRowsVis     int
	GridX0, GridY0  int
	TileW           int
	TileImgRows     int
	TileCaptionRows int
	TileBlockH      int
	TileGapX        int
}

func tuiLayout(stackDepth, height, width int, previewOn bool) RLayout {
	l := RLayout{H: height, W: width, ListTop: 2, ListHeight: max(0, height-3)}
	show := previewOn && width >= 84 && height >= 14 && l.ListHeight >= 6
	previewWidth := 0
	if show {
		previewWidth = min(46, max(32, int(float64(width)*0.34)))
		if width-previewWidth-2 < 40 {
			previewWidth = width - 42
		}
		if previewWidth < 28 {
			show = false
		}
	}
	if show {
		l.ShowPreview = true
		l.SepX = width - previewWidth - 2
		l.ListWidth = l.SepX
		l.PreviewX = l.SepX + 2
		l.PreviewWidth = width - l.PreviewX - 1
		l.ImageY = l.ListTop
		l.ImageRows = max(3, min(l.ListHeight-3, int(float64(l.ListHeight)*0.62)))
	} else {
		l.SepX = -1
		l.ListWidth = width
		l.PreviewX = -1
		l.PreviewWidth = 0
	}
	label := "[← Quit]"
	if stackDepth > 1 {
		label = "[← Back]"
	}
	lw := textCells(label)
	l.BackX0 = max(0, width-lw-1)
	l.BackX1 = min(width-1, l.BackX0+lw-1)
	return l
}

const (
	gridTileW      = 16
	gridTileImgH   = 5
	gridCaptionH   = 3
	gridIndicatorH = 1
	gridGapX       = 2
	gridGapY       = 1
)

// applyGridLayout switches a base layout to the folder grid view.
func applyGridLayout(app *TuiApp, layout RLayout) RLayout {
	if !(app.GridView && app.Screen().Kind == "folder") {
		return layout
	}
	l := layout
	l.GridMode = true
	l.ShowPreview = false
	l.ListWidth = l.W
	l.SepX, l.PreviewX, l.PreviewWidth = -1, -1, 0
	l.TileW = gridTileW
	l.TileImgRows = gridTileImgH
	l.TileCaptionRows = gridCaptionH
	l.TileGapX = gridGapX
	l.TileBlockH = gridIndicatorH + gridTileImgH + gridCaptionH + gridGapY
	l.GridCols = max(1, (l.W+gridGapX)/(gridTileW+gridGapX))
	gridW := l.GridCols*gridTileW + (l.GridCols-1)*gridGapX
	l.GridX0 = max(0, (l.W-gridW)/2)
	l.GridY0 = l.ListTop
	l.GridRowsVis = max(1, (l.ListHeight+gridGapY)/l.TileBlockH)
	return l
}

func tuiGraphicsMode() string {
	if g := os.Getenv("WJ_GRAPHICS"); g == "kitty" || g == "blocks" || g == "none" {
		return g
	}
	if os.Getenv("KITTY_WINDOW_ID") != "" {
		return "kitty"
	}
	return "blocks"
}

type gridKittyPlacement struct {
	key        string
	thumb      string
	x, y       int
	cols, rows int
}

type TuiRenderer struct {
	scr              tcell.Screen
	theme            Theme
	graphics         string
	layout           RLayout
	kittyKey         string
	kittyID          int
	gridKitty        map[int]gridKittyPlacement
	blocksKey        string
	blocksImg        image.Image
	blocksCache      map[string]image.Image
	folderPreview    map[string]string
	lastPreviewFile  string
	lastPreviewReady bool
	onReady          func()
	lastClickTime    time.Time
	lastClickRow     int
}

func newTuiRenderer(scr tcell.Screen, theme Theme) *TuiRenderer {
	return &TuiRenderer{
		scr: scr, theme: theme, graphics: tuiGraphicsMode(),
		layout: tuiLayout(1, 24, 80, true), lastPreviewFile: "\x00",
		gridKitty: map[int]gridKittyPlacement{},
	}
}

func (r *TuiRenderer) resetAfterSuspend() {
	r.closeKitty()
	r.blocksKey = ""
	r.blocksImg = nil
	r.blocksCache = nil
	r.folderPreview = nil
	r.lastPreviewFile = "\x00"
	r.lastPreviewReady = false
}

func (r *TuiRenderer) clearGridKitty() {
	for id := range r.gridKitty {
		_, _ = os.Stdout.WriteString(kittyDeleteSequence(id))
	}
	r.gridKitty = map[int]gridKittyPlacement{}
}

func (r *TuiRenderer) closePreviewKitty() {
	if r.kittyID != 0 {
		_, _ = os.Stdout.WriteString(kittyDeleteSequence(r.kittyID))
		r.kittyID = 0
	}
	r.kittyKey = ""
}

func (r *TuiRenderer) closeKitty() {
	r.closePreviewKitty()
	if len(r.gridKitty) > 0 {
		r.clearGridKitty()
	}
}

func (r *TuiRenderer) style(fgRole, bgRole string, bold, underline bool) tcell.Style {
	fg, ok := r.theme[fgRole]
	if !ok {
		fg = r.theme["fg"]
	}
	bg, ok := r.theme[bgRole]
	if !ok {
		bg = r.theme["bg"]
	}
	st := tcell.StyleDefault.Foreground(fg).Background(bg)
	if bold {
		st = st.Bold(true)
	}
	if underline {
		st = st.Underline(true)
	}
	return st
}

func (r *TuiRenderer) drawText(x, y int, text string, width int, st tcell.Style) {
	if width <= 0 {
		return
	}
	col := 0
	for _, ch := range text {
		w := runewidth.RuneWidth(ch)
		if w == 0 {
			continue
		}
		if col+w > width {
			break
		}
		r.scr.SetContent(x+col, y, ch, nil, st)
		col += w
	}
}

func (r *TuiRenderer) needsRedraw(app *TuiApp) bool {
	if app.GridView && app.Screen().Kind == "folder" {
		return false
	}
	row := app.CurrentRow()
	var target *PreviewTarget
	if row != nil {
		target = previewTarget(app.Screen(), row)
	}
	filePath := ""
	if target != nil {
		filePath = target.File
	}
	ready := false
	if filePath != "" {
		if path, ok := thumbCachePath(filePath); ok && fileExists(path) {
			ready = true
		}
	}
	return filePath != r.lastPreviewFile || ready != r.lastPreviewReady
}

func (r *TuiRenderer) drawRow(y, width int, row *Row, selected bool) {
	bgRole := "bg"
	if selected {
		bgRole = "selected_bg"
	}
	padStyle := r.style("fg", bgRole, false, false)
	if selected {
		padStyle = r.style("selected_fg", bgRole, false, false)
	}
	runes := []rune(row.Text)
	col := 0
	for index, ch := range runes {
		w := runewidth.RuneWidth(ch)
		if w == 0 {
			continue
		}
		if col+w > width {
			break
		}
		role := "fg"
		if index < len(row.Roles) {
			role = row.Roles[index]
		}
		var st tcell.Style
		if row.Hits != nil && row.Hits[index] {
			fgRole := "match"
			if selected {
				fgRole = "selected_fg"
			}
			st = r.style(fgRole, bgRole, true, true)
		} else {
			if selected && (role == "fg" || role == "muted") {
				role = "selected_fg"
			}
			st = r.style(role, bgRole, false, false)
		}
		r.scr.SetContent(col, y, ch, nil, st)
		col += w
	}
	for ; col < width; col++ {
		r.scr.SetContent(col, y, ' ', nil, padStyle)
	}
}

func (r *TuiRenderer) drawBlocks(thumbPath string, layout RLayout) {
	cols, rows := layout.PreviewWidth, layout.ImageRows
	key := fmt.Sprintf("%s|%d|%d", thumbPath, rows, cols)
	if r.blocksKey != key || r.blocksImg == nil {
		img, ok := fitImage(thumbPath, cols, rows, 1)
		if !ok {
			return
		}
		r.blocksKey = key
		r.blocksImg = img
	}
	img := r.blocksImg
	bounds := img.Bounds()
	for ri := 0; ri < rows; ri++ {
		for ci := 0; ci < cols; ci++ {
			if ci >= bounds.Dx() || ri*2+1 >= bounds.Dy() {
				continue
			}
			top := color.RGBAModel.Convert(img.At(bounds.Min.X+ci, bounds.Min.Y+ri*2)).(color.RGBA)
			bottom := color.RGBAModel.Convert(img.At(bounds.Min.X+ci, bounds.Min.Y+ri*2+1)).(color.RGBA)
			st := tcell.StyleDefault.
				Foreground(tcell.NewRGBColor(int32(top.R), int32(top.G), int32(top.B))).
				Background(tcell.NewRGBColor(int32(bottom.R), int32(bottom.G), int32(bottom.B)))
			r.scr.SetContent(layout.PreviewX+ci, layout.ImageY+ri, '▀', nil, st)
		}
	}
}

func (r *TuiRenderer) drawKitty(thumbPath, filePath string, layout RLayout) {
	key := fmt.Sprintf("%s|%d|%d", thumbPath, layout.ImageRows, layout.PreviewWidth)
	if key == r.kittyKey {
		return
	}
	r.closeKitty()
	cols, rows := layout.PreviewWidth, layout.ImageRows
	if cols < 2 || rows < 1 {
		return
	}
	img, ok := fitImage(thumbPath, cols, rows, kittyPixelScale)
	if !ok {
		return
	}
	pngData := imagePNGBytes(img)
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%s|%dx%d", filePath, thumbPath, cols, rows)))
	id := (int(hexToUint64(hex.EncodeToString(sum[:]))%0x7FFFFFFF) + 1)
	seq := kittyTransmitSequence(pngData, id, cols, rows, layout.ImageY, layout.PreviewX)
	if _, err := os.Stdout.WriteString(seq); err == nil {
		r.kittyKey = key
		r.kittyID = id
	}
}

func hexToUint64(h string) uint64 {
	if len(h) > 16 {
		h = h[:16]
	}
	var v uint64
	for _, c := range h {
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v += uint64(c - '0')
		case c >= 'a' && c <= 'f':
			v += uint64(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v += uint64(c-'A') + 10
		}
	}
	return v
}

func termHits(query, text string) map[int]bool {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return nil
	}
	hits := map[int]bool{}
	for _, term := range terms {
		_, h, ok := fuzzyMatch(term, text)
		if !ok {
			continue
		}
		for k := range h {
			hits[k] = true
		}
	}
	return hits
}

func (r *TuiRenderer) folderPreviewFile(path string) string {
	if r.folderPreview == nil {
		r.folderPreview = map[string]string{}
	}
	if v, ok := r.folderPreview[path]; ok {
		return v
	}
	v := firstVideoInFolder(path)
	r.folderPreview[path] = v
	return v
}

func (r *TuiRenderer) tileTarget(s *Screen, row *Row) (string, bool) {
	if row.FolderPath != "" {
		return r.folderPreviewFile(row.FolderPath), true
	}
	if row.Entry != nil && row.Entry.Kind == "file" && fileExists(row.Entry.Key) {
		return row.Entry.Key, false
	}
	return "", false
}

func (r *TuiRenderer) fittedBlocks(thumb string, cols, rows int) (image.Image, bool) {
	key := fmt.Sprintf("%s|%d|%d", thumb, cols, rows)
	if r.blocksCache != nil {
		if img, ok := r.blocksCache[key]; ok {
			return img, true
		}
	}
	img, ok := fitImage(thumb, cols, rows, 1)
	if !ok {
		return nil, false
	}
	if r.blocksCache == nil {
		r.blocksCache = map[string]image.Image{}
	}
	if len(r.blocksCache) > 400 {
		r.blocksCache = map[string]image.Image{}
	}
	r.blocksCache[key] = img
	return img, true
}

func (r *TuiRenderer) drawBlocksAt(img image.Image, x0, y0, cols, rows int) {
	bounds := img.Bounds()
	for ri := 0; ri < rows; ri++ {
		for ci := 0; ci < cols; ci++ {
			if ci >= bounds.Dx() || ri*2+1 >= bounds.Dy() {
				continue
			}
			top := color.RGBAModel.Convert(img.At(bounds.Min.X+ci, bounds.Min.Y+ri*2)).(color.RGBA)
			bottom := color.RGBAModel.Convert(img.At(bounds.Min.X+ci, bounds.Min.Y+ri*2+1)).(color.RGBA)
			st := tcell.StyleDefault.
				Foreground(tcell.NewRGBColor(int32(top.R), int32(top.G), int32(top.B))).
				Background(tcell.NewRGBColor(int32(bottom.R), int32(bottom.G), int32(bottom.B)))
			r.scr.SetContent(x0+ci, y0+ri, '▀', nil, st)
		}
	}
}

func (r *TuiRenderer) drawTilePlaceholder(tx, iy, width, rows int, text, fgRole string, selected bool) {
	display := truncateCells(text, max(1, width-2))
	xx := tx + max(0, (width-textCells(display))/2)
	yy := iy + rows/2
	bgRole := "bg"
	if selected {
		bgRole = "selected_bg"
	}
	r.drawText(xx, yy, display, width, r.style(fgRole, bgRole, false, false))
}

func (r *TuiRenderer) drawCaptionLine(x, y, width int, text, baseRole, bgRole string, selected bool, query string) {
	fillRole := "fg"
	if selected {
		fillRole = "selected_fg"
	}
	fillStyle := r.style(fillRole, bgRole, false, false)
	for i := 0; i < width; i++ {
		r.scr.SetContent(x+i, y, ' ', nil, fillStyle)
	}
	if text == "" {
		return
	}
	full := sanitize(text)
	display := truncateCells(full, width)
	hits := termHits(query, full)
	col := 0
	for i, ch := range []rune(display) {
		w := runewidth.RuneWidth(ch)
		if w == 0 {
			continue
		}
		if col+w > width {
			break
		}
		role := baseRole
		if selected {
			role = "selected_fg"
		}
		hit := hits != nil && hits[i]
		st := r.style(role, bgRole, hit, hit)
		r.scr.SetContent(x+col, y, ch, nil, st)
		col += w
	}
}

func gridKittyID(key string) int {
	sum := sha1.Sum([]byte("grid|" + key))
	return int(hexToUint64(hex.EncodeToString(sum[:]))%2000000000) + 1
}

func (r *TuiRenderer) drawGrid(app *TuiApp, s *Screen, layout RLayout) {
	cols := max(1, layout.GridCols)
	rowsVis := max(1, layout.GridRowsVis)
	if len(s.Rows) == 0 {
		r.drawText(layout.GridX0, layout.ListTop, emptyScreenMessage(s), max(1, layout.W-layout.GridX0), r.style("muted", "bg", false, false))
		return
	}
	totalRows := (len(s.Rows) + cols - 1) / cols
	curRow := s.Cursor / cols
	if curRow < s.GridTop {
		s.GridTop = curRow
	}
	if curRow >= s.GridTop+rowsVis {
		s.GridTop = curRow - rowsVis + 1
	}
	maxTop := max(0, totalRows-rowsVis)
	if s.GridTop > maxTop {
		s.GridTop = maxTop
	}
	if s.GridTop < 0 {
		s.GridTop = 0
	}
	for rr := 0; rr < rowsVis; rr++ {
		for cc := 0; cc < cols; cc++ {
			idx := (s.GridTop+rr)*cols + cc
			if idx >= len(s.Rows) {
				break
			}
			row := &s.Rows[idx]
			tx := layout.GridX0 + cc*(layout.TileW+layout.TileGapX)
			ty := layout.GridY0 + rr*layout.TileBlockH
			r.drawTile(app, s, row, idx == s.Cursor, tx, ty, layout)
		}
	}
}

func (r *TuiRenderer) drawTile(app *TuiApp, s *Screen, row *Row, selected bool, tx, ty int, layout RLayout) {
	bgRole := "bg"
	if selected {
		bgRole = "selected_bg"
	}
	indicatorStyle := r.style("fg", bgRole, false, false)
	for i := 0; i < layout.TileW; i++ {
		r.scr.SetContent(tx+i, ty, ' ', nil, indicatorStyle)
	}
	imgY := ty + gridIndicatorH
	filePath, isFolder := r.tileTarget(s, row)
	thumb := ""
	if filePath != "" {
		thumb = requestThumbnail(filePath, r.onReady)
	}
	switch {
	case thumb != "" && r.graphics == "blocks":
		if img, ok := r.fittedBlocks(thumb, layout.TileW, layout.TileImgRows); ok {
			r.drawBlocksAt(img, tx, imgY, layout.TileW, layout.TileImgRows)
		}
	case thumb != "" && r.graphics == "kitty":
		// Rendered after tcell Show by updateGridKitty.
	case thumb != "" && r.graphics == "none":
		r.drawTilePlaceholder(tx, imgY, layout.TileW, layout.TileImgRows, "preview off", "muted", selected)
	case filePath != "":
		r.drawTilePlaceholder(tx, imgY, layout.TileW, layout.TileImgRows, "loading…", "muted", selected)
	case isFolder:
		r.drawTilePlaceholder(tx, imgY, layout.TileW, layout.TileImgRows, "📁", "accent", selected)
	case row.Entry != nil && row.Entry.Missing:
		r.drawTilePlaceholder(tx, imgY, layout.TileW, layout.TileImgRows, "missing", "error", selected)
	default:
		r.drawTilePlaceholder(tx, imgY, layout.TileW, layout.TileImgRows, "no preview", "muted", selected)
	}
	capY := imgY + layout.TileImgRows
	name := ""
	nameRole := "fg"
	status := ""
	statusRoleName := "muted"
	if row.FolderPath != "" {
		name = filepath.Base(row.FolderPath)
		nameRole = "accent"
		status = "folder"
		statusRoleName = "accent"
	} else if row.Entry != nil {
		name = row.Entry.Name
		status = entryStatusPlain(row.Entry)
		statusRoleName = statusRole(row.Entry)
	}
	r.drawCaptionLine(tx, capY, layout.TileW, name, nameRole, bgRole, selected, s.Query)
	r.drawCaptionLine(tx, capY+1, layout.TileW, status, statusRoleName, bgRole, selected, "")
	r.drawCaptionLine(tx, capY+2, layout.TileW, row.RelDir, "muted", bgRole, selected, s.Query)
}

func (r *TuiRenderer) updateGridKitty(app *TuiApp, s *Screen, layout RLayout) {
	if r.graphics != "kitty" {
		if len(r.gridKitty) > 0 {
			r.clearGridKitty()
		}
		return
	}
	desired := map[int]gridKittyPlacement{}
	cols := max(1, layout.GridCols)
	rowsVis := max(1, layout.GridRowsVis)
	for rr := 0; rr < rowsVis; rr++ {
		for cc := 0; cc < cols; cc++ {
			idx := (s.GridTop+rr)*cols + cc
			if idx >= len(s.Rows) {
				break
			}
			row := &s.Rows[idx]
			filePath, _ := r.tileTarget(s, row)
			if filePath == "" {
				continue
			}
			thumb := requestThumbnail(filePath, r.onReady)
			if thumb == "" {
				continue
			}
			key := fmt.Sprintf("%s|%d|%d", thumb, layout.TileW, layout.TileImgRows)
			id := gridKittyID(key)
			tx := layout.GridX0 + cc*(layout.TileW+layout.TileGapX)
			ty := layout.GridY0 + rr*layout.TileBlockH + gridIndicatorH
			desired[id] = gridKittyPlacement{key: key, thumb: thumb, x: tx, y: ty, cols: layout.TileW, rows: layout.TileImgRows}
		}
	}
	for id, existing := range r.gridKitty {
		d, ok := desired[id]
		if !ok || d != existing {
			_, _ = os.Stdout.WriteString(kittyDeleteSequence(id))
			delete(r.gridKitty, id)
		}
	}
	for id, p := range desired {
		if _, exists := r.gridKitty[id]; exists {
			continue
		}
		img, ok := fitImage(p.thumb, p.cols, p.rows, kittyPixelScale)
		if !ok {
			continue
		}
		seq := kittyTransmitSequence(imagePNGBytes(img), id, p.cols, p.rows, p.y, p.x)
		if _, err := os.Stdout.WriteString(seq); err == nil {
			r.gridKitty[id] = p
		}
	}
}

func emptyScreenMessage(s *Screen) string {
	if s.Kind == "folder" && s.Scanning && strings.TrimSpace(s.Query) != "" {
		return "scanning folders…"
	}
	if strings.TrimSpace(s.Query) != "" {
		return fmt.Sprintf("no matches for “%s”", s.Query)
	}
	switch s.Kind {
	case "dirs":
		return "no folders yet — play something in mpv or pin one with 'wj pin <dir>'"
	case "files":
		return "nothing recorded yet — play something in mpv first"
	default:
		return fmt.Sprintf("no videos or history in %s", shorten(s.Root))
	}
}

func (r *TuiRenderer) drawFooter(app *TuiApp, layout RLayout) {
	footer := app.Message
	footerStyle := r.style("accent", "bg", true, false)
	if footer == "" {
		if layout.GridMode {
			footer = "↑↓←→ move · enter open · esc back · alt-g list · alt-d folders · alt-s sort · ctrl-c quit"
		} else {
			footer = "↑↓ move · enter play · ←/esc back · alt-p pin · alt-f fav · alt-d folders · alt-s sort · alt-g grid · alt-t preview · ctrl-c quit"
		}
		footerStyle = r.style("muted", "bg", false, false)
	}
	r.drawText(0, layout.H-1, footer, layout.W, footerStyle)
}

func (r *TuiRenderer) Draw(app *TuiApp) {
	scr := r.scr
	width, height := scr.Size()
	layout := tuiLayout(len(app.Stack), height, width, app.PreviewOn)
	layout = applyGridLayout(app, layout)
	r.layout = layout
	if !layout.GridMode && len(r.gridKitty) > 0 {
		r.clearGridKitty()
	}
	if layout.GridMode && r.kittyID != 0 {
		r.closePreviewKitty()
	}
	base := r.style("fg", "bg", false, false)
	scr.SetStyle(base)
	scr.Clear()
	if height < 8 || width < 34 {
		r.drawText(0, 0, "wj: terminal too small", width, r.style("error", "bg", true, false))
		scr.Show()
		r.closeKitty()
		return
	}
	s := app.Screen()
	title := "wj · "
	switch s.Kind {
	case "dirs":
		title += "Quick watch"
	case "files":
		title += "Recent files"
	default:
		title += shorten(s.Root)
	}
	label := "[← Quit]"
	if len(app.Stack) > 1 {
		label = "[← Back]"
	}
	r.drawText(0, 0, title, max(0, layout.BackX0-2), r.style("accent", "bg", true, false))
	r.drawText(layout.BackX0, 0, label, layout.W-layout.BackX0, r.style("accent", "selected_bg", true, false))
	// Filter line
	countText := ""
	if len(s.Rows) > 0 {
		countText = fmt.Sprintf("%d/%d", s.Cursor+1, len(s.Rows))
	}
	countWidth := 0
	if countText != "" {
		countWidth = len(countText) + 1
	}
	filterWidth := max(1, width-2-countWidth)
	r.drawText(0, 1, "> ", 2, r.style("accent", "bg", true, false))
	if s.Query != "" {
		r.drawText(2, 1, s.Query+"▏", filterWidth, r.style("fg", "bg", false, false))
	} else {
		r.drawText(2, 1, "type to filter…", filterWidth, r.style("muted", "bg", false, false))
	}
	if countText != "" {
		r.drawText(max(2, width-len(countText)-1), 1, countText, len(countText), r.style("muted", "bg", false, false))
	}
	if layout.GridMode {
		r.drawGrid(app, s, layout)
		r.drawFooter(app, layout)
		scr.Show()
		r.updateGridKitty(app, s, layout)
		return
	}
	// List
	top := layout.ListTop
	listHeight := layout.ListHeight
	listWidth := layout.ListWidth
	if len(s.Rows) == 0 {
		r.drawText(0, top, emptyScreenMessage(s), listWidth, r.style("muted", "bg", false, false))
	} else {
		if s.Cursor < s.Offset {
			s.Offset = s.Cursor
		}
		if s.Cursor >= s.Offset+listHeight {
			s.Offset = s.Cursor - listHeight + 1
		}
		maxOff := max(0, len(s.Rows)-listHeight)
		if s.Offset > maxOff {
			s.Offset = maxOff
		}
		if s.Offset < 0 {
			s.Offset = 0
		}
		for i := 0; i < min(listHeight, len(s.Rows)-s.Offset); i++ {
			row := &s.Rows[s.Offset+i]
			r.drawRow(top+i, listWidth, row, s.Offset+i == s.Cursor)
		}
	}
	// Preview
	row := app.CurrentRow()
	var target *PreviewTarget
	if row != nil {
		target = previewTarget(s, row)
	}
	filePath := ""
	if target != nil {
		filePath = target.File
	}
	thumbPath := ""
	if filePath != "" {
		thumbPath = requestThumbnail(filePath, r.onReady)
	}
	r.lastPreviewFile = filePath
	r.lastPreviewReady = thumbPath != ""
	if layout.ShowPreview {
		for y := 1; y < height-1; y++ {
			scr.SetContent(layout.SepX, y, '│', nil, r.style("border", "bg", false, false))
		}
		if thumbPath != "" && r.graphics == "blocks" {
			r.drawBlocks(thumbPath, layout)
		} else if filePath != "" && thumbPath == "" {
			r.drawText(layout.PreviewX, top+1, "generating preview…", layout.PreviewWidth, r.style("muted", "bg", false, false))
		} else if filePath == "" {
			r.drawText(layout.PreviewX, top+1, "no thumbnail", layout.PreviewWidth, r.style("muted", "bg", false, false))
		}
		info := []string{"no selection"}
		if target != nil {
			info = target.Info
		}
		infoY := top + layout.ImageRows + 1
		for j, line := range info {
			if infoY+j >= height-1 {
				break
			}
			st := r.style("muted", "bg", false, false)
			if j == 0 {
				st = r.style("fg", "bg", true, false)
			}
			r.drawText(layout.PreviewX, infoY+j, line, layout.PreviewWidth, st)
		}
		if thumbPath != "" && r.graphics == "none" {
			r.drawText(layout.PreviewX, top+1, "preview image off", layout.PreviewWidth, r.style("muted", "bg", false, false))
		}
	}
	r.drawFooter(app, layout)
	scr.Show()
	if layout.ShowPreview && thumbPath != "" && filePath != "" && r.graphics == "kitty" {
		r.drawKitty(thumbPath, filePath, layout)
	} else {
		r.closeKitty()
	}
}

// HandleMouse processes a tcell mouse event. It returns an entry to play when
// a double-click lands on a row.
func (r *TuiRenderer) HandleMouse(app *TuiApp, mx, my int, buttons tcell.ButtonMask, mods tcell.ModMask) (*Entry, bool) {
	wheelStep := 3
	if r.layout.GridMode {
		wheelStep = max(1, r.layout.GridCols)
	}
	if buttons&tcell.WheelUp != 0 {
		app.Move(-wheelStep)
		return nil, false
	}
	if buttons&tcell.WheelDown != 0 {
		app.Move(wheelStep)
		return nil, false
	}
	if buttons&tcell.Button1 != 0 {
		if my == 0 && mx >= r.layout.BackX0 && mx <= r.layout.BackX1 {
			app.GoBack()
			return nil, false
		}
		if r.layout.GridMode {
			s := app.Screen()
			top := r.layout.GridY0
			localY := my - top
			if localY >= 0 && my < top+r.layout.ListHeight {
				rowIdx := localY / r.layout.TileBlockH
				withinY := localY % r.layout.TileBlockH
				// The last row of each tile block is spacing.
				if rowIdx < r.layout.GridRowsVis && withinY < r.layout.TileBlockH-1 {
					localX := mx - r.layout.GridX0
					if localX >= 0 {
						colIdx := localX / (r.layout.TileW + r.layout.TileGapX)
						withinX := localX % (r.layout.TileW + r.layout.TileGapX)
						if withinX < r.layout.TileW && colIdx < r.layout.GridCols {
							index := (s.GridTop+rowIdx)*r.layout.GridCols + colIdx
							if index >= 0 && index < len(s.Rows) {
								s.Cursor = index
								now := time.Now()
								if r.lastClickRow == index && now.Sub(r.lastClickTime) < 400*time.Millisecond {
									r.lastClickRow = -1
									return app.Activate()
								}
								r.lastClickTime = now
								r.lastClickRow = index
							}
						}
					}
				}
			}
			return nil, false
		}
		top := r.layout.ListTop
		if my >= top && my < top+r.layout.ListHeight {
			s := app.Screen()
			index := s.Offset + (my - top)
			if index >= 0 && index < len(s.Rows) {
				s.Cursor = index
				now := time.Now()
				if r.lastClickRow == index && now.Sub(r.lastClickTime) < 400*time.Millisecond {
					r.lastClickRow = -1
					return app.Activate()
				}
				r.lastClickTime = now
				r.lastClickRow = index
			}
		}
	}
	return nil, false
}

// keep unicode import for alt-key handling helpers in tui_run.go
var _ = unicode.ToLower
