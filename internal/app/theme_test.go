package app

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2/styles"

	"github.com/nickooan/ntee-editor/internal/syntax"
)

// restoreDefaultColorStyle puts the package-global syntax style and UI
// palette back to gruvbox when the test ends.
func restoreDefaultColorStyle(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		syntax.SetStyle("gruvbox")
		applyUIPalette(gruvboxPalette)
	})
}

// foregroundEscape and backgroundEscape are the truecolor SGR parameters
// lipgloss writes for a "#rrggbb" color.
func foregroundEscape(hex string) string { return "38;2;" + rgbParameters(hex) }
func backgroundEscape(hex string) string { return "48;2;" + rgbParameters(hex) }

func rgbParameters(hex string) string {
	rgb, _ := parseHexColor(hex)
	return fmt.Sprintf("%d;%d;%d", rgb[0], rgb[1], rgb[2])
}

// TestGruvboxPaletteMatchesTheFixedColors pins the default palette to the
// literals the styles were built from before the palette could change.
func TestGruvboxPaletteMatchesTheFixedColors(t *testing.T) {
	applyUIPalette(gruvboxPalette)
	color := lipgloss.Color
	cases := map[string][2]lipgloss.Style{
		"header":        {headerStyle, lipgloss.NewStyle().Bold(true).Foreground(color("#8ec07c")).Background(color("#1d2021"))},
		"directory":     {dirStyle, lipgloss.NewStyle().Foreground(color("#8ec07c")).Bold(true).Background(color("#282828"))},
		"file":          {fileStyle, lipgloss.NewStyle().Foreground(color("#ebdbb2")).Background(color("#282828"))},
		"uncommitted":   {uncommittedFileStyle, lipgloss.NewStyle().Foreground(color("#fabd2f")).Background(color("#282828"))},
		"diff add":      {diffAddTextStyle, lipgloss.NewStyle().Foreground(color("#ebdbb2")).Background(color("#32361a"))},
		"conflict in":   {conflictInTextStyle, lipgloss.NewStyle().Foreground(color("#ebdbb2")).Background(color("#1d3040"))},
		"completion":    {completionSelStyle, lipgloss.NewStyle().Foreground(color("#282828")).Background(color("#8ec07c"))},
		"search match":  {searchMatchStyle, lipgloss.NewStyle().Foreground(color("#000000")).Background(color("#fabd2f"))},
		"agent editing": {headerAgentEditingStyle, lipgloss.NewStyle().Foreground(color("#d3869b")).Bold(true).Background(color("#1d2021"))},
		"session":       {headerSessionStyle, lipgloss.NewStyle().Foreground(color("#fe8019")).Bold(true).Background(color("#1d2021"))},
	}
	for name, styles := range cases {
		if got, want := styles[0].Render("x"), styles[1].Render("x"); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if _, badge := reviewBadge(reviewModified); badge != "#fabd2f" {
		t.Errorf("modified badge = %s", badge)
	}
	if hexBg != "#282828" || hexInjectGlow != "#4b5a1c" || hexAutoDriveOn != "#b8bb26" {
		t.Errorf("hex vars: %s %s %s", hexBg, hexInjectGlow, hexAutoDriveOn)
	}
}

func TestEveryOfferedStyleHasACompletePalette(t *testing.T) {
	hexColor := regexp.MustCompile(`^#[0-9a-f]{6}$`)
	for _, name := range syntaxStyles {
		palette, ok := uiPalettes[name]
		if !ok {
			t.Fatalf("%s has no palette", name)
		}
		value := reflect.ValueOf(palette)
		for index := range value.NumField() {
			if field := value.Field(index).String(); !hexColor.MatchString(field) {
				t.Errorf("%s.%s = %q", name, value.Type().Field(index).Name, field)
			}
		}
		for _, tint := range []string{palette.diffAddBackground, palette.diffDeleteBackground, palette.conflictIncomingBackground, palette.lineHighlight, palette.selection} {
			if tint == palette.background {
				t.Errorf("%s: a tint equals the background", name)
			}
		}
	}
}

func TestUnknownStyleFallsBackToGruvbox(t *testing.T) {
	for _, name := range []string{"", "terminal16", "no-such-style", "  GRUVBOX "} {
		if uiPaletteFor(name) != gruvboxPalette {
			t.Errorf("%q does not fall back to gruvbox", name)
		}
	}
	if uiPaletteFor(" Dracula ") != uiPalettes["dracula"] {
		t.Error("names are normalized like the syntax style's")
	}
}

// TestSwitchingStyleRethemesTheWholeFrame: after Ctrl+T's switch the file
// tree, the code pane, and the chrome are all drawn in the new palette, and
// nothing in gruvbox's background is left.
func TestSwitchingStyleRethemesTheWholeFrame(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	restoreDefaultColorStyle(t)
	m, root := newTestModel(t, nil)
	must(t, os.MkdirAll(filepath.Join(root, "pkg"), 0o755))
	must(t, os.WriteFile(filepath.Join(root, "pkg", "lib.go"), []byte("package pkg\n"), 0o644))
	m = rebuildCorpusNow(m)
	m = m.openFileAt("main.go")
	m.mode = modeQuery
	m.width, m.height = 120, 30
	if frame := m.render(); !strings.Contains(frame, backgroundEscape("#282828")) {
		t.Fatal("fixture: gruvbox draws first")
	}

	m = m.applySyntaxStyle("dracula")
	if m.errText != "" {
		t.Fatal(m.errText)
	}
	dracula := uiPalettes["dracula"]
	frame := m.render()
	for name, escape := range map[string]string{
		"pane background": backgroundEscape(dracula.background),
		"chrome":          backgroundEscape(dracula.chromeBackground),
		"directory":       foregroundEscape(dracula.aqua),
		"file":            foregroundEscape(dracula.foreground),
	} {
		if !strings.Contains(frame, escape) {
			t.Errorf("the %s is not in dracula (%s)", name, escape)
		}
	}
	if strings.Contains(frame, backgroundEscape("#282828")) {
		t.Error("gruvbox's background is still drawn")
	}
	requireSameFrame(t, "dracula chrome", framePieces{
		header: "header", status: "status", sidebarBody: "a\nb", mainBody: "x",
		sidebarWidth: 12, mainWidth: 20, bodyHeight: 4,
	})
}

func TestSwitchingStyleRethemesTheReviewList(t *testing.T) {
	restoreDefaultColorStyle(t)
	m, _, _ := startedReviewSession(t)
	m.width, m.height = 140, 40
	applyUIPalette(uiPalettes["nord"])
	nord := uiPalettes["nord"]
	frame := m.render()
	if _, badge := reviewBadge(reviewModified); badge != nord.yellow {
		t.Fatalf("the modified badge is %s, want nord's yellow", badge)
	}
	if !strings.Contains(frame, foregroundEscape(nord.yellow)) || !strings.Contains(frame, backgroundEscape(nord.background)) {
		t.Fatal("the review list is not drawn in nord")
	}
	if strings.Contains(frame, foregroundEscape("#fabd2f")) {
		t.Fatal("a gruvbox badge is left in the review list")
	}
}

// TestStyleSwitchReloadsReviewDocumentsInPlace: back in review mode after a
// switch, loaded files reload with the new syntax colors, keeping the
// selection and without a change animation.
func TestStyleSwitchReloadsReviewDocumentsInPlace(t *testing.T) {
	restoreDefaultColorStyle(t)
	m, _, _ := startedReviewSession(t)
	m = settleReviewMotion(m)
	selected := m.review.selection.index
	before := m.review.files[selected].document.highlights

	syntax.SetStyle("dracula")
	applyUIPalette(uiPalettes["dracula"])
	m = m.invalidateHighlightCaches()
	next, cmd := m.Update(highlightKickMsg{})
	m = next.(Model)
	for _, file := range m.review.files {
		if !file.reloading {
			t.Fatalf("%s does not reload", file.workspaceRel)
		}
	}
	if cmd == nil {
		t.Fatal("the reload is started")
	}
	for _, msg := range execCmds(cmd) {
		if loaded, ok := msg.(reviewLoadedMsg); ok {
			m, _ = deliver(m, loaded)
		}
	}
	file := m.review.files[selected]
	if file.reloading || m.review.selection.index != selected {
		t.Fatalf("reload landed in place: reloading=%v selection=%d", file.reloading, m.review.selection.index)
	}
	if reflect.DeepEqual(file.document.highlights, before) {
		t.Fatal("the reloaded document keeps the old syntax colors")
	}
	if m.review.motion.running() {
		t.Fatal("unchanged content must not animate")
	}
	if next, cmd := m.Update(highlightKickMsg{}); cmd != nil && next.(Model).review.files[selected].reloading {
		t.Fatal("one switch reloads once")
	}
}

// TestEveryOfferedStyleIsAChromaStyle: a name chroma does not know would
// silently fall back to gruvbox's code colors under its own UI palette.
func TestEveryOfferedStyleIsAChromaStyle(t *testing.T) {
	for _, name := range syntaxStyles {
		if _, ok := styles.Registry[name]; !ok {
			t.Errorf("chroma has no style %q", name)
		}
	}
}
