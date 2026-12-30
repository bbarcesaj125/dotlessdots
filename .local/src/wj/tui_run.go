package main

import (
	"fmt"
	"os"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"golang.org/x/term"
)

func handleTuiKey(app *TuiApp, r *TuiRenderer, ev *tcell.EventKey) (*Entry, bool) {
	app.Message = ""
	key := ev.Key()
	mods := ev.Modifiers()
	grid := app.GridView && app.Screen().Kind == "folder"
	cols := max(1, r.layout.GridCols)
	rowsVis := max(1, r.layout.GridRowsVis)
	switch key {
	case tcell.KeyEnter:
		return app.Activate()
	case tcell.KeyUp:
		if grid {
			app.Move(-cols)
		} else {
			app.Move(-1)
		}
	case tcell.KeyDown:
		if grid {
			app.Move(cols)
		} else {
			app.Move(1)
		}
	case tcell.KeyLeft:
		if grid {
			app.Move(-1)
		} else {
			app.GoBack()
		}
	case tcell.KeyRight:
		if grid {
			app.Move(1)
		}
	case tcell.KeyEsc:
		app.GoBack()
	case tcell.KeyPgUp:
		if grid {
			app.Move(-cols * rowsVis)
		} else {
			app.Page(-1, max(1, r.layout.ListHeight-1))
		}
	case tcell.KeyPgDn:
		if grid {
			app.Move(cols * rowsVis)
		} else {
			app.Page(1, max(1, r.layout.ListHeight-1))
		}
	case tcell.KeyHome:
		app.First()
	case tcell.KeyEnd:
		app.Last()
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		app.BackspaceQuery()
	case tcell.KeyCtrlU:
		app.ClearQuery()
	case tcell.KeyCtrlL:
		r.closeKitty()
		r.resetAfterSuspend()
		r.scr.Sync()
	case tcell.KeyCtrlC:
		app.Running = false
		app.ExitCode = 130
	case tcell.KeyRune:
		if mods&tcell.ModAlt != 0 {
			switch unicode.ToLower(ev.Rune()) {
			case 'p':
				app.ToggleFlag("pin")
			case 'f':
				app.ToggleFlag("favorite")
			case 't':
				app.TogglePreview()
			case 'd':
				app.ToggleFolders()
			case 'g':
				app.ToggleGrid()
			case 's':
				app.ToggleSort()
			}
		} else if unicode.IsPrint(ev.Rune()) {
			app.AppendQuery(string(ev.Rune()))
		}
	}
	return nil, false
}

func tuiRun(startDir string, filesOnly bool) int {
	theme, err := loadTheme(themeOverride)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wj: theme: %v\n", err)
		return 2
	}
	uiCfg, err := loadUIConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "wj: config: %v\n", err)
		return 2
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		fmt.Fprintln(os.Stderr, "wj: the TUI picker needs a terminal; use --picker=fzf (or WJ_PICKER=fzf) instead.")
		return 1
	}
	scr, err := tcell.NewScreen()
	if err != nil {
		fmt.Fprintf(os.Stderr, "wj: cannot start the TUI: %v\n", err)
		return 1
	}
	if err := scr.Init(); err != nil {
		fmt.Fprintf(os.Stderr, "wj: cannot start the TUI: %v\n", err)
		return 1
	}
	defer scr.Fini()
	scr.EnableMouse()
	renderer := newTuiRenderer(scr, theme)
	renderer.onReady = func() {
		_ = scr.PostEvent(tcell.NewEventInterrupt(nil))
	}
	app := NewTuiAppWithConfig(startDir, filesOnly, uiCfg.ShowMissing, uiCfg.FolderSort)
	app.onChange = renderer.onReady
	{
		w, h := scr.Size()
		app.SetListWidth(tuiLayout(len(app.Stack), h, w, app.PreviewOn).ListWidth)
	}
	playEntry := func(entry *Entry) {
		renderer.closeKitty()
		if err := scr.Suspend(); err != nil {
			app.Message = "cannot suspend the TUI"
			return
		}
		_, started := runMpv(entry)
		_ = scr.Resume()
		scr.EnableMouse()
		renderer.resetAfterSuspend()
		if !started {
			app.Message = "mpv could not start"
			app.Running = false
			app.ExitCode = 1
			return
		}
		app.AfterMpv()
	}
	dirty := true
	for app.Running {
		if dirty || renderer.needsRedraw(app) {
			renderer.Draw(app)
			dirty = false
		}
		ev := scr.PollEvent()
		if ev == nil {
			break
		}
		dirty = true
		switch ev := ev.(type) {
		case *tcell.EventResize:
			renderer.closeKitty()
			renderer.resetAfterSuspend()
			scr.Sync()
			w, h := scr.Size()
			app.SetListWidth(tuiLayout(len(app.Stack), h, w, app.PreviewOn).ListWidth)
		case *tcell.EventInterrupt:
			// Thumbnail or folder index became ready.
			if app.Screen().Scanning {
				app.RefreshAsync()
			}
		case *tcell.EventKey:
			entry, play := handleTuiKey(app, renderer, ev)
			if play && entry != nil {
				playEntry(entry)
			}
		case *tcell.EventMouse:
			mx, my := ev.Position()
			entry, play := renderer.HandleMouse(app, mx, my, ev.Buttons(), ev.Modifiers())
			if play && entry != nil {
				playEntry(entry)
			}
		}
	}
	renderer.closeKitty()
	return app.ExitCode
}
