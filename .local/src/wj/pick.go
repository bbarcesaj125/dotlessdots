package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func selfPath() string {
	exe, err := os.Executable()
	if err != nil {
		if len(os.Args) > 0 {
			return os.Args[0]
		}
		return "wj"
	}
	return exe
}

// runFzf shows fzf with display\tkey lines and returns the selected key.
func runFzf(lines []string, header string, pos int, bindExtra string) (string, bool) {
	args := []string{
		"--ansi", "--no-sort", "--delimiter=\t", "--with-nth=1",
		"--height=~50%", "--prompt=watch > ", "--header=" + header,
	}
	binds := []string{"left:abort", "alt-left:abort"}
	if pos > 0 {
		binds = append(binds, fmt.Sprintf("start:pos(%d)", pos))
	}
	if bindExtra != "" {
		binds = append(binds, bindExtra)
	}
	args = append(args, "--bind="+strings.Join(binds, ","))
	payload := ""
	for _, line := range lines {
		payload += line + "\n"
	}
	cmd := exec.Command("fzf", args...)
	cmd.Stdin = strings.NewReader(payload)
	cmd.Stderr = os.Stderr
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	if err != nil {
		var execErr *exec.Error
		if errors.As(err, &execErr) {
			fmt.Fprintln(os.Stderr, "wj: fzf not found")
			return "", false
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code := exitErr.ExitCode()
			if code == 1 || code == 130 {
				return "", false
			}
			fmt.Fprintf(os.Stderr, "wj: fzf exited with status %d\n", code)
			return "", false
		}
		fmt.Fprintln(os.Stderr, "wj: fzf not found")
		return "", false
	}
	selected := strings.TrimRight(out.String(), "\n")
	if selected == "" {
		return "", false
	}
	if idx := strings.LastIndexByte(selected, '\t'); idx >= 0 {
		return selected[idx+1:], true
	}
	return selected, true
}

func dirsToggleBinding(orderFile string) string {
	cmd := shellQuote(selfPath())
	reload := cmd + " _dirs-rows --order " + shellQuote(orderFile)
	return fmt.Sprintf("alt-p:execute-silent(%s _toggle pin {2})+reload(%s),alt-f:execute-silent(%s _toggle favorite {2})+reload(%s)",
		cmd, reload, cmd, reload)
}

func fzfPickDirLoop(rootArg string) *int {
	root := rootArg
	for {
		root = canonicalDir(root)
		touchDirPath(root, 0)
		entries, updatedRoot := listDirEntries(root)
		root = updatedRoot
		if len(entries) == 0 {
			fmt.Fprintf(os.Stderr, "wj: no videos or history in %s\n", shorten(root))
			code := 1
			return &code
		}
		header := fmt.Sprintf("%s · enter: play · ←/esc: back", shorten(root))
		key, ok := runFzf(fzfDirLines(entries), header, defaultIndex(entries), "")
		if !ok {
			return nil
		}
		var entry *Entry
		for _, e := range entries {
			if e.Key == key {
				entry = e
				break
			}
		}
		if entry == nil {
			code := 1
			return &code
		}
		if _, started := runMpv(entry); !started {
			code := 1
			return &code
		}
	}
}

func fzfPickDirsLoop(startDir string) int {
	nextDir := startDir
	for {
		if nextDir != "" {
			res := fzfPickDirLoop(nextDir)
			nextDir = ""
			if res != nil {
				return *res
			}
			continue
		}
		entries := orderedDirs()
		if len(entries) == 0 {
			fmt.Println("wj: no folders yet — play something in mpv or pin one with 'wj pin <dir>'")
			return 0
		}
		f, err := os.CreateTemp("", "wj-dirs-*.json")
		orderFile := ""
		if err == nil {
			orderFile = f.Name()
			keys := make([]string, 0, len(entries))
			for _, d := range entries {
				keys = append(keys, d.Path)
			}
			_ = json.NewEncoder(f).Encode(keys)
			f.Close()
		}
		header := "Quick watch · alt-p: pin · alt-f: favorite · enter: open · ←/esc: quit"
		key, ok := runFzf(fzfDirsLines(entries), header, dirsDefaultIndex(entries), dirsToggleBinding(orderFile))
		if orderFile != "" {
			_ = os.Remove(orderFile)
		}
		if !ok {
			return 0
		}
		if info, err := os.Stat(key); err != nil || !info.IsDir() {
			fmt.Fprintf(os.Stderr, "wj: missing directory: %s\n", key)
			return 1
		}
		nextDir = key
	}
}

func fzfPickFilesLoop() int {
	for {
		entries := recentEntries()
		if len(entries) == 0 {
			fmt.Println("wj: nothing recorded yet — play something in mpv first")
			return 0
		}
		key, ok := runFzf(fzfFileLines(entries), "Recent files · enter: play · ←/esc: quit", 0, "")
		if !ok {
			return 0
		}
		var entry *Entry
		for _, e := range entries {
			if e.Key == key {
				entry = e
				break
			}
		}
		if entry == nil {
			return 1
		}
		if _, started := runMpv(entry); !started {
			return 1
		}
	}
}

func pickDirs(startDir string) int {
	if pickerMode == "fzf" {
		return fzfPickDirsLoop(startDir)
	}
	return tuiRun(startDir, false)
}

func pickFiles() int {
	if pickerMode == "fzf" {
		return fzfPickFilesLoop()
	}
	return tuiRun("", true)
}
