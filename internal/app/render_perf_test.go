package app

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/config"
	"github.com/nickooan/ntee-editor/internal/filetree"
	"github.com/nickooan/ntee-editor/internal/store"
	"github.com/nickooan/ntee-editor/internal/view"
)

func TestRenderSelectableLineHandlesLongAndMultibyteLines(t *testing.T) {
	applyUIPalette(uiPaletteFor("gruvbox"))
	// ASCII cursor at EOL and mid-line, with and without selection & segments.
	line := "func greet(name string) { return \"héllo 世界\" }"
	segs := []view.HighlightSegment{
		{Text: "func", Color: "#fb4934"},
		{Text: " greet(name ", Color: ""},
		{Text: "string", Color: "#fabd2f"},
		{Text: ") { return ", Color: ""},
		{Text: "\"héllo 世界\"", Color: "#b8bb26"},
		{Text: " }", Color: ""},
	}
	for _, cx := range []int{0, 5, 36, len([]rune(line))} {
		out := renderSelectableLine(line, segs, cx, cursorRowBackground, 30, &selRange{start: 5, end: 15}, 4)
		plain := ansi.Strip(out)
		if len([]rune(plain)) == 0 {
			t.Fatalf("empty output for cx=%d", cx)
		}
	}
	// Very long line should slice only the visible window without error.
	longLine := strings.Repeat("abcdefghij", 2000)
	out := renderEditLine(longLine, nil, 15000, 80, nil, 4)
	if got := ansi.Strip(out); len(got) != 80 {
		t.Fatalf("long line width = %d, want 80", len(got))
	}
}

func TestRenderDiffCursorLinePreservesVisibleWindow(t *testing.T) {
	applyUIPalette(uiPaletteFor("gruvbox"))
	line := "héllo\tworld"
	out := renderDiffCursorLine(line, 3, 20, cursorLineStyle, 4)
	plain := ansi.Strip(out)
	if !strings.HasPrefix(plain, "héllo    world") {
		t.Fatalf("unexpected diff cursor line text: %q", plain)
	}
	// Cursor at end of line pads with cursor space.
	atEnd := ansi.Strip(renderDiffCursorLine("abc", 3, 10, cursorLineStyle, 4))
	if atEnd != "abc       " {
		t.Fatalf("atEnd = %q, want 10-cell padded line", atEnd)
	}
}

func TestRenderSearchLineHighlightsMatchesAndSegments(t *testing.T) {
	applyUIPalette(uiPaletteFor("gruvbox"))
	line := "héllo foo bar foo baz"
	matches := []view.LineMatch{
		{SearchMatch: view.SearchMatch{LineIndex: 0, Start: 7, End: 10}, MatchIndex: 0},
		{SearchMatch: view.SearchMatch{LineIndex: 0, Start: 15, End: 18}, MatchIndex: 1},
	}
	segs := []view.HighlightSegment{
		{Text: "héllo ", Color: "#b8bb26"},
		{Text: "foo bar foo baz", Color: "#fabd2f"},
	}
	out := renderSearchLine(line, segs, matches, nil, 0, 0, 25, 4)
	if plain := ansi.Strip(out); !strings.HasPrefix(plain, line) {
		t.Fatalf("search line text = %q, want prefix %q", plain, line)
	}
}

func TestRenderFuzzyRowMatchesPositionsAndPadding(t *testing.T) {
	applyUIPalette(uiPaletteFor("gruvbox"))
	out := renderFuzzyRow("internal/app/render.go", []int{0, 9, 13, 14, 15}, 30, false)
	plain := ansi.Strip(out)
	if plain != " internal/app/render.go       " {
		t.Fatalf("unselected fuzzy row = %q", plain)
	}
	sel := ansi.Strip(renderFuzzyRow("internal/app/", nil, 20, true))
	if sel != " internal/app/      " {
		t.Fatalf("selected fuzzy row = %q", sel)
	}
}

func TestComposeFrameRowsMatchesJoinedBodies(t *testing.T) {
	applyUIPalette(uiPaletteFor("gruvbox"))
	sidebar := []string{" a.go   ", " b.go   "}
	main := []string{"1 │ package main", "2 │ func main() {}"}
	fromStrings := composeFrame(framePieces{
		header: "header", status: "status",
		sidebarBody: strings.Join(sidebar, "\n"), mainBody: strings.Join(main, "\n"),
		sidebarWidth: 16, mainWidth: 40, bodyHeight: 10,
	})
	fromRows := composeFrame(framePieces{
		header: "header", status: "status",
		sidebarRows: sidebar, mainRows: main,
		sidebarWidth: 16, mainWidth: 40, bodyHeight: 10,
	})
	if fromRows != fromStrings {
		t.Fatalf("composeFrame row slice path diverged from string body path")
	}
}

func TestRenderShortTerminalWithTabsDoesNotPanic(t *testing.T) {
	root := t.TempDir()
	m := New(config.Default(), store.NewMemory(), root, "", nil)
	m.width, m.height, m.ready = 80, 4, true
	m.splash = false
	m = m.showOpenedFile("main.go", filetree.OpenViewFile{
		FileName: "main.go",
		Path:     root + "/main.go",
		Content:  "package main\n",
	})
	_ = m.render()
}

func TestShowFileDraftHighlightsAndQueryTabPreservesDraft(t *testing.T) {
	root := t.TempDir()
	db := store.NewMemory()
	if err := db.SaveDraft(store.Draft{
		Path:    "a.go",
		Content: "package main\n// draft line\n",
		Steps:   []store.DraftStep{{Kind: "edit", Content: "package main\n// draft line\n"}},
	}); err != nil {
		t.Fatal(err)
	}
	m := New(config.Default(), db, root, "", nil)
	m.width, m.height, m.ready = 80, 24, true
	m.splash = false
	m.mode = modeQuery
	m = m.showOpenedFile("a.go", filetree.OpenViewFile{
		FileName: "a.go",
		Path:     root + "/a.go",
		Content:  "package main\n// disk line\n",
	})
	if got := m.edit.contentJoined(); got != "package main\n// draft line\n" {
		t.Fatalf("restored buffer = %q", got)
	}
	if len(m.hlLines) < 2 {
		t.Fatalf("expected highlights for restored draft, got %d lines", len(m.hlLines))
	}
	var line1 strings.Builder
	for _, seg := range m.hlLines[1] {
		line1.WriteString(seg.Text)
	}
	if line1.String() != "// draft line" {
		t.Fatalf("highlighted line 1 = %q, want draft line", line1.String())
	}

	// Switching to query mode (like relaunching with a draft) and pressing Tab
	// must keep the draft and undo history intact.
	m.mode = modeQuery
	m = key(m, keyPress(tea.KeyTab))
	if m.mode != modeEdit {
		t.Fatalf("mode = %v, want modeEdit", m.mode)
	}
	if !m.edit.dirty || m.edit.contentJoined() != "package main\n// draft line\n" {
		t.Fatalf("Tab in query mode wiped draft: dirty=%v content=%q", m.edit.dirty, m.edit.contentJoined())
	}
}

func BenchmarkRenderEditFrame(b *testing.B) {
	root := b.TempDir()
	var src strings.Builder
	for i := range 200 {
		fmt.Fprintf(&src, "func handler%d(w http.ResponseWriter, r *http.Request) {\n\tvalue := compute(%d, \"text\") // comment\n}\n", i, i)
	}
	content := src.String()
	m := New(config.Default(), store.NewMemory(), root, "", nil)
	m.width, m.height, m.ready = 160, 48, true
	m.splash = false
	m = m.showOpenedFile("main.go", filetree.OpenViewFile{
		FileName: "main.go",
		Path:     root + "/main.go",
		Content:  content,
	})
	m.edit.cy = 12
	m.edit.cx = 10
	b.ResetTimer()
	for b.Loop() {
		_ = m.render()
	}
}
