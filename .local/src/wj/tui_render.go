package main

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"os"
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

func tuiGraphicsMode() string {
	if g := os.Getenv("WJ_GRAPHICS"); g == "kitty" || g == "blocks" || g == "none" {
		return g
	}
	if os.Getenv("KITTY_WINDOW_ID") != "" {
		return "kitty"
	}
	return "blocks"
}

type TuiRenderer struct {
	scr              tcell.Screen
	theme            Theme
	graphics         string
	layout           RLayout
	kittyKey         string
	kittyID          int
	blocksKey        string
	blocksImg        image.Image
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
	}
}

func (r *TuiRenderer) resetAfterSuspend() {
	r.kittyKey = ""
	r.kittyID = 0
	r.blocksKey = ""
	r.blocksImg = nil
	r.lastPreviewFile = "\x00"
	r.lastPreviewReady = false
}

func (r *TuiRenderer) closeKitty() {
	if r.kittyID != 0 {
		_, _ = os.Stdout.WriteString(kittyDeleteSequence(r.kittyID))
		r.kittyID = 0
	}
	r.kittyKey = ""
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

func (r *TuiRenderer) Draw(app *TuiApp) {
	scr := r.scr
	width, height := scr.Size()
	layout := tuiLayout(len(app.Stack), height, width, app.PreviewOn)
	r.layout = layout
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
	// List
	top := layout.ListTop
	listHeight := layout.ListHeight
	listWidth := layout.ListWidth
	if len(s.Rows) == 0 {
		var empty string
		if s.Kind == "folder" && s.Scanning && strings.TrimSpace(s.Query) != "" {
			empty = "scanning folders…"
		} else if strings.TrimSpace(s.Query) != "" {
			empty = fmt.Sprintf("no matches for “%s”", s.Query)
		} else if s.Kind == "dirs" {
			empty = "no folders yet — play something in mpv or pin one with 'wj pin <dir>'"
		} else if s.Kind == "files" {
			empty = "nothing recorded yet — play something in mpv first"
		} else {
			empty = fmt.Sprintf("no videos or history in %s", shorten(s.Root))
		}
		r.drawText(0, top, empty, listWidth, r.style("muted", "bg", false, false))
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
	footer := app.Message
	footerStyle := r.style("accent", "bg", true, false)
	if footer == "" {
		footer = "↑↓ move · enter play · ←/esc back · alt-p pin · alt-f fav · alt-d folders · alt-t preview · ctrl-c quit"
		footerStyle = r.style("muted", "bg", false, false)
	}
	r.drawText(0, height-1, footer, width, footerStyle)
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
	if buttons&tcell.WheelUp != 0 {
		app.Move(-3)
		return nil, false
	}
	if buttons&tcell.WheelDown != 0 {
		app.Move(3)
		return nil, false
	}
	if buttons&tcell.Button1 != 0 {
		if my == 0 && mx >= r.layout.BackX0 && mx <= r.layout.BackX1 {
			app.GoBack()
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
