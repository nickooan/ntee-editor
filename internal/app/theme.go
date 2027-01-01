package app

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
)

// uiPalette is every color the editor's chrome is drawn in: the panes,
// lists, bars, overlays, and diff tints. The color style picked in Ctrl+T ›
// system selects one per style, so the whole UI matches the code colors.
// Every value is "#rrggbb": blendHex mixes them.
type uiPalette struct {
	background       string // the panes
	chromeBackground string // header, status bar, floating panels
	foreground       string
	lineHighlight    string // the cursor row
	selection        string
	border           string
	gutter           string // line numbers
	comment          string // dimmed text
	aqua             string // directories, titles, prompts
	green            string // added, saved, the open file
	orange           string
	red              string // removed, errors
	yellow           string // uncommitted, modified, warnings
	blue             string
	purple           string
	findBackground   string // a search match
	textOnBright     string // text on the find, focus, and preview backgrounds

	diffAddBackground          string
	diffDeleteBackground       string
	conflictIncomingBackground string
	// The brighter backgrounds rows fade from as they arrive or change.
	diffAddGlow       string
	diffDeleteGlow    string
	contextGlow       string
	injectGlow        string
	autoDriveOnFlash  string
	autoDriveOffFlash string
}

// gruvboxPalette is the editor's original palette, kept exactly.
var gruvboxPalette = uiPalette{
	background:       "#282828",
	chromeBackground: "#1d2021",
	foreground:       "#ebdbb2",
	lineHighlight:    "#3c3836",
	selection:        "#504945",
	border:           "#3c3836",
	gutter:           "#7c6f64",
	comment:          "#928374",
	aqua:             "#8ec07c",
	green:            "#b8bb26",
	orange:           "#fe8019",
	red:              "#fb4934",
	yellow:           "#fabd2f",
	blue:             "#83a598",
	purple:           "#d3869b",
	findBackground:   "#fabd2f",
	textOnBright:     "#000000",

	diffAddBackground:          "#32361a",
	diffDeleteBackground:       "#3c2422",
	conflictIncomingBackground: "#1d3040",
	diffAddGlow:                "#56661e",
	diffDeleteGlow:             "#6a2c26",
	contextGlow:                "#504945",
	injectGlow:                 "#4b5a1c",
	autoDriveOnFlash:           "#eef7a8",
	autoDriveOffFlash:          "#a89984",
}

// uiPalettes holds a palette per color style offered in Ctrl+T (keyed like
// syntaxStyles), each from that theme's own published colors. The tints are
// mixed from them by withDerivedTints.
var uiPalettes = map[string]uiPalette{
	"gruvbox": gruvboxPalette,
	"monokai": withDerivedTints(uiPalette{
		background: "#272822", chromeBackground: "#1e1f1c", foreground: "#f8f8f2",
		lineHighlight: "#3e3d32", selection: "#49483e", border: "#3e3d32",
		gutter: "#75715e", comment: "#75715e",
		aqua: "#66d9ef", green: "#a6e22e", orange: "#fd971f", red: "#f92672",
		yellow: "#e6db74", blue: "#66d9ef", purple: "#ae81ff",
	}),
	"dracula": withDerivedTints(uiPalette{
		background: "#282a36", chromeBackground: "#21222c", foreground: "#f8f8f2",
		lineHighlight: "#343746", selection: "#44475a", border: "#44475a",
		gutter: "#6272a4", comment: "#6272a4",
		aqua: "#8be9fd", green: "#50fa7b", orange: "#ffb86c", red: "#ff5555",
		yellow: "#f1fa8c", blue: "#bd93f9", purple: "#ff79c6",
	}),
	"nord": withDerivedTints(uiPalette{
		background: "#2e3440", chromeBackground: "#242933", foreground: "#d8dee9",
		lineHighlight: "#3b4252", selection: "#434c5e", border: "#3b4252",
		gutter: "#4c566a", comment: "#616e88",
		aqua: "#88c0d0", green: "#a3be8c", orange: "#d08770", red: "#bf616a",
		yellow: "#ebcb8b", blue: "#81a1c1", purple: "#b48ead",
	}),
	"solarized-dark": withDerivedTints(uiPalette{
		background: "#002b36", chromeBackground: "#00212b", foreground: "#93a1a1",
		lineHighlight: "#073642", selection: "#0a4b5a", border: "#073642",
		gutter: "#586e75", comment: "#586e75",
		aqua: "#2aa198", green: "#859900", orange: "#cb4b16", red: "#dc322f",
		yellow: "#b58900", blue: "#268bd2", purple: "#6c71c4",
	}),
	"github-dark": withDerivedTints(uiPalette{
		background: "#0d1117", chromeBackground: "#010409", foreground: "#e6edf3",
		lineHighlight: "#161b22", selection: "#30363d", border: "#30363d",
		gutter: "#6e7681", comment: "#8b949e",
		aqua: "#56d4dd", green: "#3fb950", orange: "#f0883e", red: "#f85149",
		yellow: "#d29922", blue: "#58a6ff", purple: "#bc8cff",
	}),
	"nordic": withDerivedTints(uiPalette{
		background: "#242933", chromeBackground: "#191d24", foreground: "#bbc3d4",
		lineHighlight: "#2e3440", selection: "#3b4252", border: "#2e3440",
		gutter: "#4c566a", comment: "#60728a",
		aqua: "#8fbcbb", green: "#a3be8c", orange: "#d08770", red: "#bf616a",
		yellow: "#ebcb8b", blue: "#81a1c1", purple: "#b48ead",
	}),
	"onedark": withDerivedTints(uiPalette{
		background: "#282c34", chromeBackground: "#21252b", foreground: "#abb2bf",
		lineHighlight: "#2c313c", selection: "#3e4451", border: "#3e4451",
		gutter: "#4b5263", comment: "#7f848e",
		aqua: "#56b6c2", green: "#98c379", orange: "#d19a66", red: "#e06c75",
		yellow: "#e5c07b", blue: "#61afef", purple: "#c678dd",
	}),
	"doom-one": withDerivedTints(uiPalette{
		background: "#282c34", chromeBackground: "#21242b", foreground: "#bbc2cf",
		lineHighlight: "#2f343d", selection: "#42444a", border: "#3f444a",
		gutter: "#5b6268", comment: "#8a93a5",
		aqua: "#46d9ff", green: "#98be65", orange: "#da8548", red: "#ff6c6b",
		yellow: "#ecbe7b", blue: "#51afef", purple: "#c678dd",
	}),
	"darcula": withDerivedTints(uiPalette{
		background: "#2b2b2b", chromeBackground: "#232525", foreground: "#a9b7c6",
		lineHighlight: "#323232", selection: "#214283", border: "#3c3f41",
		gutter: "#606366", comment: "#808080",
		aqua: "#6897bb", green: "#6a8759", orange: "#cc7832", red: "#ff6b68",
		yellow: "#ffc66d", blue: "#589df6", purple: "#9876aa",
	}),
	"catppuccin-mocha": withDerivedTints(uiPalette{
		background: "#1e1e2e", chromeBackground: "#181825", foreground: "#cdd6f4",
		lineHighlight: "#313244", selection: "#45475a", border: "#313244",
		gutter: "#6c7086", comment: "#7f849c",
		aqua: "#94e2d5", green: "#a6e3a1", orange: "#fab387", red: "#f38ba8",
		yellow: "#f9e2af", blue: "#89b4fa", purple: "#cba6f7",
	}),
	"catppuccin-macchiato": withDerivedTints(uiPalette{
		background: "#24273a", chromeBackground: "#1e2030", foreground: "#cad3f5",
		lineHighlight: "#363a4f", selection: "#494d64", border: "#363a4f",
		gutter: "#6e738d", comment: "#8087a2",
		aqua: "#8bd5ca", green: "#a6da95", orange: "#f5a97f", red: "#ed8796",
		yellow: "#eed49f", blue: "#8aadf4", purple: "#c6a0f6",
	}),
	"catppuccin-frappe": withDerivedTints(uiPalette{
		background: "#303446", chromeBackground: "#292c3c", foreground: "#c6d0f5",
		lineHighlight: "#414559", selection: "#51576d", border: "#414559",
		gutter: "#737994", comment: "#838ba7",
		aqua: "#81c8be", green: "#a6d189", orange: "#ef9f76", red: "#e78284",
		yellow: "#e5c890", blue: "#8caaee", purple: "#ca9ee6",
	}),
	"tokyonight-night": withDerivedTints(uiPalette{
		background: "#1a1b26", chromeBackground: "#16161e", foreground: "#c0caf5",
		lineHighlight: "#292e42", selection: "#283457", border: "#292e42",
		gutter: "#3b4261", comment: "#565f89",
		aqua: "#7dcfff", green: "#9ece6a", orange: "#ff9e64", red: "#f7768e",
		yellow: "#e0af68", blue: "#7aa2f7", purple: "#bb9af7",
	}),
	"tokyonight-storm": withDerivedTints(uiPalette{
		background: "#24283b", chromeBackground: "#1f2335", foreground: "#c0caf5",
		lineHighlight: "#292e42", selection: "#2e3c64", border: "#292e42",
		gutter: "#3b4261", comment: "#565f89",
		aqua: "#7dcfff", green: "#9ece6a", orange: "#ff9e64", red: "#f7768e",
		yellow: "#e0af68", blue: "#7aa2f7", purple: "#bb9af7",
	}),
	"tokyonight-moon": withDerivedTints(uiPalette{
		background: "#222436", chromeBackground: "#1e2030", foreground: "#c8d3f5",
		lineHighlight: "#2f334d", selection: "#2d3f76", border: "#2f334d",
		gutter: "#3b4261", comment: "#636da6",
		aqua: "#86e1fc", green: "#c3e88d", orange: "#ff966c", red: "#ff757f",
		yellow: "#ffc777", blue: "#82aaff", purple: "#c099ff",
	}),
	// Rosé Pine has no green: foam marks additions and iris the titles, as
	// its own git and UI colors do.
	"rose-pine": withDerivedTints(uiPalette{
		background: "#191724", chromeBackground: "#16141f", foreground: "#e0def4",
		lineHighlight: "#21202e", selection: "#403d52", border: "#26233a",
		gutter: "#6e6a86", comment: "#6e6a86",
		aqua: "#c4a7e7", green: "#9ccfd8", orange: "#ebbcba", red: "#eb6f92",
		yellow: "#f6c177", blue: "#31748f", purple: "#c4a7e7",
	}),
	"rose-pine-moon": withDerivedTints(uiPalette{
		background: "#232136", chromeBackground: "#1f1d30", foreground: "#e0def4",
		lineHighlight: "#2a283e", selection: "#44415a", border: "#393552",
		gutter: "#6e6a86", comment: "#6e6a86",
		aqua: "#c4a7e7", green: "#9ccfd8", orange: "#ea9a97", red: "#eb6f92",
		yellow: "#f6c177", blue: "#3e8fb0", purple: "#c4a7e7",
	}),
	"kanagawa-wave": withDerivedTints(uiPalette{
		background: "#1f1f28", chromeBackground: "#16161d", foreground: "#dcd7ba",
		lineHighlight: "#363646", selection: "#223249", border: "#2a2a37",
		gutter: "#54546d", comment: "#727169",
		aqua: "#7aa89f", green: "#98bb6c", orange: "#ffa066", red: "#e46876",
		yellow: "#e6c384", blue: "#7e9cd8", purple: "#957fb8",
	}),
	"kanagawa-dragon": withDerivedTints(uiPalette{
		background: "#181616", chromeBackground: "#0d0c0c", foreground: "#c5c9c5",
		lineHighlight: "#393836", selection: "#2d4f67", border: "#282727",
		gutter: "#625e5a", comment: "#737c73",
		aqua: "#8ea4a2", green: "#8a9a7b", orange: "#b6927b", red: "#c4746e",
		yellow: "#c4b28a", blue: "#8ba4b0", purple: "#8992a7",
	}),
	// Aura draws its titles in its signature purple.
	"aura-theme-dark": withDerivedTints(uiPalette{
		background: "#15141b", chromeBackground: "#110f18", foreground: "#edecee",
		lineHighlight: "#29263c", selection: "#3d375e", border: "#29263c",
		gutter: "#4d4d4d", comment: "#6d6d6d",
		aqua: "#a277ff", green: "#61ffca", orange: "#ffca85", red: "#ff6767",
		yellow: "#ffca85", blue: "#82e2ff", purple: "#f694ff",
	}),
}

// withDerivedTints fills a palette's tints from its base colors, the way
// gruvbox's were picked: diff backgrounds a faint wash of the accent over the
// pane, glows a stronger one.
func withDerivedTints(palette uiPalette) uiPalette {
	palette.findBackground = palette.yellow
	palette.textOnBright = "#000000"
	palette.diffAddBackground = mixHex(palette.background, palette.green, 0.14)
	palette.diffDeleteBackground = mixHex(palette.background, palette.red, 0.14)
	palette.conflictIncomingBackground = mixHex(palette.background, palette.blue, 0.18)
	palette.diffAddGlow = mixHex(palette.background, palette.green, 0.3)
	palette.diffDeleteGlow = mixHex(palette.background, palette.red, 0.3)
	palette.contextGlow = palette.selection
	palette.injectGlow = mixHex(palette.background, palette.green, 0.25)
	palette.autoDriveOnFlash = mixHex(palette.green, "#ffffff", 0.6)
	palette.autoDriveOffFlash = mixHex(palette.selection, palette.foreground, 0.6)
	return palette
}

// mixHex is from moved amount (0..1) of the way to to. Unlike blendHex it
// does not quantize: palettes are mixed once, not per frame.
func mixHex(from, to string, amount float64) string {
	fromRGB, okFrom := parseHexColor(from)
	toRGB, okTo := parseHexColor(to)
	if !okFrom || !okTo {
		return from
	}
	var mixed [3]int
	for channel := range mixed {
		mixed[channel] = fromRGB[channel] + int(float64(toRGB[channel]-fromRGB[channel])*amount+0.5)
	}
	return fmt.Sprintf("#%02x%02x%02x", mixed[0], mixed[1], mixed[2])
}

// uiPaletteFor is the palette of a color style name, normalized like the
// syntax package resolves it; any name without one falls back to gruvbox,
// as the syntax colors do.
func uiPaletteFor(styleName string) uiPalette {
	if palette, ok := uiPalettes[strings.ToLower(strings.TrimSpace(styleName))]; ok {
		return palette
	}
	return gruvboxPalette
}

// activePalette is the palette the styles were last built from.
var activePalette uiPalette

func init() { applyUIPalette(gruvboxPalette) }

// applyUIPalette is the one place the UI's colors change: it sets the
// palette vars, rebuilds every package-level style from them, and drops the
// caches that captured the old colors. Styles are package vars read by
// View and Update on the UI goroutine, which is also where this runs.
func applyUIPalette(palette uiPalette) {
	activePalette = palette

	hexBg = palette.background
	hexDiffAddBg = palette.diffAddBackground
	hexDiffDelBg = palette.diffDeleteBackground
	hexConflictInBg = palette.conflictIncomingBackground
	hexLineHl = palette.lineHighlight
	hexSelection = palette.selection
	hexDiffAddGlow = palette.diffAddGlow
	hexDiffDelGlow = palette.diffDeleteGlow
	hexCtxGlow = palette.contextGlow
	hexInjectGlow = palette.injectGlow
	hexAutoDriveOn = palette.green
	hexAutoDriveOnFlash = palette.autoDriveOnFlash
	hexAutoDriveOff = palette.selection
	hexAutoDriveOffFlash = palette.autoDriveOffFlash

	colBg = lipgloss.Color(palette.background)
	colBgChrome = lipgloss.Color(palette.chromeBackground)
	colFg = lipgloss.Color(palette.foreground)
	colLineHl = lipgloss.Color(palette.lineHighlight)
	colSelection = lipgloss.Color(palette.selection)
	colBorder = lipgloss.Color(palette.border)
	colGutter = lipgloss.Color(palette.gutter)
	colComment = lipgloss.Color(palette.comment)
	colAqua = lipgloss.Color(palette.aqua)
	colGreen = lipgloss.Color(palette.green)
	colOrange = lipgloss.Color(palette.orange)
	colRed = lipgloss.Color(palette.red)
	colYellow = lipgloss.Color(palette.yellow)
	colBlue = lipgloss.Color(palette.blue)
	colPurple = lipgloss.Color(palette.purple)
	colFindBg = lipgloss.Color(palette.findBackground)
	colTextOnBright = lipgloss.Color(palette.textOnBright)
	colDiffAddBg = lipgloss.Color(palette.diffAddBackground)
	colDiffDelBg = lipgloss.Color(palette.diffDeleteBackground)
	colConflictInBg = lipgloss.Color(palette.conflictIncomingBackground)

	// Sources before the styles derived from them.
	rebuildCoreStyles()
	rebuildRowBackgrounds()
	rebuildPanelStyles()
	rebuildInspectStyles()
	rebuildConnectionStyles()
	rebuildOpCommandStyles()
	rebuildOpModeStyles()
	rebuildOverlayStyles()
	rebuildStatusMessageStyles()
	rebuildChoiceStyles()
	rebuildFloatPanelStyles()
	rebuildLineNoteStyles()
	rebuildReviewStyles()
	rebuildDiffStyles()
	rebuildAutoDriveStyles()

	resetPaneChrome()
	clear(segStyles)
	clear(segRunEnds)
	clearStyleRunEnds()
	rebuildCoreRunEnds()
}
