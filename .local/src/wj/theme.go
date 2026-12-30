package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/gdamore/tcell/v2"
)

var themeRoles = []string{
	"bg", "fg", "muted", "accent", "border", "selected_bg", "selected_fg",
	"match", "finished", "progress", "error", "favorite",
}

const defaultTheme = "terminal"

var themeNames = []string{
	"terminal", "opencode", "tokyo-night", "catppuccin-mocha",
	"gruvbox-dark", "monokai", "nord", "dracula", "solarized-dark",
	"solarized-light",
}

// Theme specs: int values are ANSI palette slots (-1 = terminal default),
// strings are hex colors. terminal uses ANSI/default; others are truecolor.
var themeSpecs = map[string]map[string]any{
	"terminal": {
		"bg": -1, "fg": -1, "muted": 8, "accent": 6, "border": 8,
		"selected_bg": 4, "selected_fg": 7, "match": 6, "finished": 2,
		"progress": 3, "error": 1, "favorite": 3,
	},
	"opencode": {
		"bg": "#0f0f0f", "fg": "#eeeeee", "muted": "#7a7a7a",
		"accent": "#fab283", "border": "#3a3a3a", "selected_bg": "#242424",
		"selected_fg": "#ffffff", "match": "#fab283", "finished": "#7fd88f",
		"progress": "#f5a742", "error": "#e06c75", "favorite": "#f5c542",
	},
	"tokyo-night": {
		"bg": "#1a1b26", "fg": "#c0caf5", "muted": "#565f89",
		"accent": "#7aa2f7", "border": "#3b4261", "selected_bg": "#283457",
		"selected_fg": "#c0caf5", "match": "#7dcfff", "finished": "#9ece6a",
		"progress": "#e0af68", "error": "#f7768e", "favorite": "#e0af68",
	},
	"catppuccin-mocha": {
		"bg": "#1e1e2e", "fg": "#cdd6f4", "muted": "#6c7086",
		"accent": "#89b4fa", "border": "#45475a", "selected_bg": "#313244",
		"selected_fg": "#cdd6f4", "match": "#94e2d5", "finished": "#a6e3a1",
		"progress": "#f9e2af", "error": "#f38ba8", "favorite": "#f9e2af",
	},
	"gruvbox-dark": {
		"bg": "#282828", "fg": "#ebdbb2", "muted": "#928374",
		"accent": "#fabd2f", "border": "#504945", "selected_bg": "#3c3836",
		"selected_fg": "#ebdbb2", "match": "#83a598", "finished": "#b8bb26",
		"progress": "#fabd2f", "error": "#fb4934", "favorite": "#fabd2f",
	},
	"monokai": {
		"bg": "#272822", "fg": "#f8f8f2", "muted": "#75715e",
		"accent": "#a6e22e", "border": "#3e3d32", "selected_bg": "#3e3d32",
		"selected_fg": "#f8f8f2", "match": "#66d9ef", "finished": "#a6e22e",
		"progress": "#e6db74", "error": "#f92672", "favorite": "#e6db74",
	},
	"nord": {
		"bg": "#2e3440", "fg": "#d8dee9", "muted": "#4c566a",
		"accent": "#88c0d0", "border": "#3b4252", "selected_bg": "#434c5e",
		"selected_fg": "#eceff4", "match": "#8fbcbb", "finished": "#a3be8c",
		"progress": "#ebcb8b", "error": "#bf616a", "favorite": "#ebcb8b",
	},
	"dracula": {
		"bg": "#282a36", "fg": "#f8f8f2", "muted": "#6272a4",
		"accent": "#bd93f9", "border": "#44475a", "selected_bg": "#44475a",
		"selected_fg": "#f8f8f2", "match": "#50fa7b", "finished": "#50fa7b",
		"progress": "#f1fa8c", "error": "#ff5555", "favorite": "#ffb86c",
	},
	"solarized-dark": {
		"bg": "#002b36", "fg": "#839496", "muted": "#586e75",
		"accent": "#268bd2", "border": "#073642", "selected_bg": "#073642",
		"selected_fg": "#93a1a1", "match": "#2aa198", "finished": "#859900",
		"progress": "#b58900", "error": "#dc322f", "favorite": "#b58900",
	},
	"solarized-light": {
		"bg": "#fdf6e3", "fg": "#657b83", "muted": "#93a1a1",
		"accent": "#268bd2", "border": "#eee8d5", "selected_bg": "#eee8d5",
		"selected_fg": "#586e75", "match": "#2aa198", "finished": "#859900",
		"progress": "#b58900", "error": "#dc322f", "favorite": "#b58900",
	},
}

type Theme map[string]tcell.Color

func parseHexColor(value string) (int, int, int, bool) {
	if !strings.HasPrefix(value, "#") {
		return 0, 0, 0, false
	}
	digits := value[1:]
	if len(digits) == 3 {
		digits = string([]byte{digits[0], digits[0], digits[1], digits[1], digits[2], digits[2]})
	}
	if len(digits) != 6 {
		return 0, 0, 0, false
	}
	var r, g, b int
	_, err := fmt.Sscanf(digits, "%02x%02x%02x", &r, &g, &b)
	if err != nil {
		return 0, 0, 0, false
	}
	return r, g, b, true
}

func resolveThemeColor(spec any, role string) (tcell.Color, error) {
	switch v := spec.(type) {
	case int:
		if v == -1 {
			return tcell.ColorDefault, nil
		}
		if v >= 0 && v <= 255 {
			return tcell.PaletteColor(v), nil
		}
	case int64:
		return resolveThemeColor(int(v), role)
	case string:
		trimmed := strings.TrimSpace(v)
		if strings.EqualFold(trimmed, "default") {
			return tcell.ColorDefault, nil
		}
		if r, g, b, ok := parseHexColor(trimmed); ok {
			return tcell.NewRGBColor(int32(r), int32(g), int32(b)), nil
		}
	}
	return tcell.ColorDefault, fmt.Errorf("invalid color for %s: %v (use #rrggbb or 'default')", role, spec)
}

func resolveThemePalette(colors map[string]any) (Theme, error) {
	for _, role := range themeRoles {
		if _, ok := colors[role]; !ok {
			return nil, fmt.Errorf("theme is missing colors: %s", strings.Join(missingRoles(colors), ", "))
		}
	}
	theme := Theme{}
	for _, role := range themeRoles {
		c, err := resolveThemeColor(colors[role], role)
		if err != nil {
			return nil, err
		}
		theme[role] = c
	}
	return theme, nil
}

func missingRoles(colors map[string]any) []string {
	var missing []string
	for _, role := range themeRoles {
		if _, ok := colors[role]; !ok {
			missing = append(missing, role)
		}
	}
	return missing
}

func validThemeRole(role string) bool {
	for _, r := range themeRoles {
		if r == role {
			return true
		}
	}
	return false
}

func configPath() string {
	if v := os.Getenv("WJ_CONFIG"); v != "" {
		return expandUser(v)
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "wj", "config.toml")
}

func readConfig() (map[string]any, error) {
	path := configPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{}, nil
		}
		return nil, fmt.Errorf("cannot read %s: %v", path, err)
	}
	var parsed map[string]any
	if _, err := toml.Decode(string(data), &parsed); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if parsed == nil {
		parsed = map[string]any{}
	}
	return parsed, nil
}

type uiConfig struct {
	ShowMissing bool
	FolderSort  string // "mtime" (default) or "numeric"
}

func normalizeFolderSort(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "numeric":
		return "numeric"
	default:
		return "mtime"
	}
}

func loadUIConfig() (uiConfig, error) {
	cfg := uiConfig{FolderSort: "mtime"}
	config, err := readConfig()
	if err != nil {
		return cfg, err
	}
	if raw, ok := config["show_missing"]; ok {
		value, ok := raw.(bool)
		if !ok {
			return cfg, errors.New("config: 'show_missing' must be a boolean")
		}
		cfg.ShowMissing = value
	}
	if raw, ok := config["folder_sort"]; ok {
		value, ok := raw.(string)
		if !ok {
			return cfg, errors.New("config: 'folder_sort' must be \"mtime\" or \"numeric\"")
		}
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "mtime" && value != "numeric" {
			return cfg, errors.New("config: 'folder_sort' must be \"mtime\" or \"numeric\"")
		}
		cfg.FolderSort = value
	}
	return cfg, nil
}

func loadTheme(cliOverride string) (Theme, error) {
	config, err := readConfig()
	if err != nil {
		return nil, err
	}
	configured := ""
	if raw, ok := config["theme"]; ok {
		s, ok := raw.(string)
		if !ok {
			return nil, errors.New("config: 'theme' must be a string")
		}
		configured = s
	}
	name := cliOverride
	if name == "" {
		name = os.Getenv("WJ_THEME")
	}
	if name == "" {
		name = configured
	}
	if name == "" {
		name = defaultTheme
	}
	name = strings.ToLower(strings.TrimSpace(name))
	spec, ok := themeSpecs[name]
	if !ok {
		return nil, fmt.Errorf("unknown theme '%s' (built-ins: %s)", name, strings.Join(themeNames, ", "))
	}
	palette := map[string]any{}
	for k, v := range spec {
		palette[k] = v
	}
	if rawColors, ok := config["colors"]; ok {
		overrides, ok := rawColors.(map[string]any)
		if !ok {
			return nil, errors.New("config: [colors] must be a table")
		}
		for role, value := range overrides {
			if !validThemeRole(role) {
				return nil, fmt.Errorf("config: unknown color role '%s' (allowed: %s)", role, strings.Join(themeRoles, ", "))
			}
			palette[role] = value
		}
	}
	return resolveThemePalette(palette)
}

func printThemes() {
	for _, name := range themeNames {
		suffix := ""
		if name == defaultTheme {
			suffix = " (default)"
		}
		fmt.Println(name + suffix)
	}
}
