package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Test geometry (newTestModel: width=100, height=30, main.go fixture opened):
// sidebarWidth=25 → pane inner content starts at column 26; the 5-line file
// gives gutterWidth=2, so text starts at column 26+5=31. Tabs exist after
// openFileAt → tabRows=2, so text starts at row 2+2=4. contentHeight=23.
const (
	testTextX = 31
	testTextY = 4
)

// click is a real click: a left press and its release on the same cell.
func click(m Model, x, y int) Model {
	return mouseRelease(mousePress(m, x, y), x, y)
}

func mousePress(m Model, x, y int) Model {
	next, _ := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	return next.(Model)
}

func mouseMotion(m Model, x, y int) Model {
	next, _ := m.Update(tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseLeft})
	return next.(Model)
}

func mouseRelease(m Model, x, y int) Model {
	next, _ := m.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	return next.(Model)
}

func rightClick(m Model, x, y int) Model {
	next, _ := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	next, _ = next.(Model).Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseRight})
	return next.(Model)
}

func wheel(m Model, button tea.MouseButton) Model {
	next, _ := m.Update(tea.MouseWheelMsg{X: testTextX, Y: testTextY, Button: button})
	return next.(Model)
}

func ctrlClick(m Model, x, y int) (Model, tea.Cmd) {
	next, cmd := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: tea.ModCtrl})
	return next.(Model), cmd
}

// "package main" — "main" identifier starts at rune column 8 on line 0.
const testIdentX = testTextX + 8

func TestCtrlClickJumpsToDefinition(t *testing.T) {
	m, client := newLSPTestModel(t)
	m = m.openFileAt("main.go")
	client.locs = selfLoc(m, 2) // definition sits at line 2 of main.go

	m, cmd := ctrlClick(m, testIdentX, testTextY) // click "main" on line 0
	if m.edit.cy != 0 || m.edit.cx != 8 {
		t.Fatalf("ctrl+click should move the cursor to the token, got (%d,%d)", m.edit.cy, m.edit.cx)
	}
	if cmd == nil {
		t.Fatal("ctrl+click on an identifier should issue a definition request")
	}
	next, _ := m.Update(cmd()) // drive the async definition response
	m = next.(Model)
	if m.edit.cy != 2 {
		t.Fatalf("definition should jump to line 2, got %d", m.edit.cy)
	}
}

func TestPlainClickDoesNotJump(t *testing.T) {
	m, client := newLSPTestModel(t)
	m = m.openFileAt("main.go")
	client.locs = selfLoc(m, 2)
	next, cmd := m.Update(tea.MouseClickMsg{X: testIdentX, Y: testTextY, Button: tea.MouseLeft})
	m = next.(Model)
	if m.edit.cy != 0 || m.edit.cx != 8 {
		t.Fatalf("plain click should still move the cursor, got (%d,%d)", m.edit.cy, m.edit.cx)
	}
	if cmd != nil {
		t.Fatal("plain click must not issue a definition request")
	}
}

func TestCtrlRightClickJumps(t *testing.T) {
	m, client := newLSPTestModel(t)
	m = m.openFileAt("main.go")
	client.locs = selfLoc(m, 2)
	next, cmd := m.Update(tea.MouseClickMsg{X: testIdentX, Y: testTextY, Button: tea.MouseRight, Mod: tea.ModCtrl})
	m = next.(Model)
	if cmd == nil || m.edit.cy != 0 || m.edit.cx != 8 {
		t.Fatalf("ctrl+right-click should move cursor and jump: (%d,%d) cmd=%v", m.edit.cy, m.edit.cx, cmd)
	}
}

func TestBareRightClickIgnored(t *testing.T) {
	m := mouseFixture(t)
	m.edit.cy, m.edit.cx = 2, 1
	next, cmd := m.Update(tea.MouseClickMsg{X: testIdentX, Y: testTextY, Button: tea.MouseRight})
	m = next.(Model)
	if m.edit.cy != 2 || m.edit.cx != 1 || cmd != nil {
		t.Fatalf("bare right-click should be a no-op: (%d,%d) cmd=%v", m.edit.cy, m.edit.cx, cmd)
	}
}

func TestCtrlClickOutsideContentIgnored(t *testing.T) {
	m, client := newLSPTestModel(t)
	m = m.openFileAt("main.go")
	client.locs = selfLoc(m, 2)
	m.edit.cy, m.edit.cx = 0, 0
	m, cmd := ctrlClick(m, 5, testTextY) // sidebar column
	if m.edit.cy != 0 || m.edit.cx != 0 || cmd != nil {
		t.Fatalf("ctrl+click outside content should do nothing: (%d,%d) cmd=%v", m.edit.cy, m.edit.cx, cmd)
	}
}

func mouseFixture(t *testing.T) Model {
	t.Helper()
	m, _ := newTestModel(t, nil)
	return m.openFileAt("main.go") // "package main\n\nfunc main() {\n}\n"
}

func TestClickMovesCursor(t *testing.T) {
	m := mouseFixture(t)
	m = click(m, testTextX+4, testTextY+2) // line 2 "func main() {", col 4
	if m.edit.cy != 2 || m.edit.cx != 4 {
		t.Fatalf("cursor = (%d,%d), want (2,4)", m.edit.cy, m.edit.cx)
	}
}

func TestClickClampsToLineEnd(t *testing.T) {
	m := mouseFixture(t)
	m = click(m, testTextX+50, testTextY) // far past "package main" (12 runes)
	if m.edit.cy != 0 || m.edit.cx != 12 {
		t.Fatalf("cursor = (%d,%d), want (0,12)", m.edit.cy, m.edit.cx)
	}
}

func TestClickGutterJumpsToColumnZero(t *testing.T) {
	m := mouseFixture(t)
	m.edit.cy, m.edit.cx = 0, 5
	m = click(m, testTextX-3, testTextY+2) // inside the "NN │ " gutter of line 2
	if m.edit.cy != 2 || m.edit.cx != 0 {
		t.Fatalf("cursor = (%d,%d), want (2,0)", m.edit.cy, m.edit.cx)
	}
}

func TestClickOutsideContentIgnored(t *testing.T) {
	m := mouseFixture(t)
	m.edit.cy, m.edit.cx = 2, 4
	for name, at := range map[string][2]int{
		"sidebar":    {10, testTextY},
		"header":     {testTextX, 0},
		"tab strip":  {testTextX, 2},
		"below EOF":  {testTextX, testTextY + 10},
		"status row": {testTextX, 29},
	} {
		m = click(m, at[0], at[1])
		if m.edit.cy != 2 || m.edit.cx != 4 {
			t.Fatalf("%s click moved the cursor to (%d,%d)", name, m.edit.cy, m.edit.cx)
		}
	}
}

func TestClickClearsSelection(t *testing.T) {
	m := mouseFixture(t)
	m.edit.cy, m.edit.cx = 0, 0
	m = key(m, ctrlKey('a'))
	if !m.edit.hasSelection() {
		t.Fatal("expected a selection")
	}
	m = click(m, testTextX, testTextY+2)
	if m.edit.hasSelection() {
		t.Fatal("click should clear the selection")
	}
}

func TestClickOnScrolledCursorLine(t *testing.T) {
	m, root := newTestModel(t, nil)
	long := strings.Repeat("abcdefghij", 10) // 100 runes
	must(t, os.WriteFile(filepath.Join(root, "long.txt"), []byte(long+"\nshort\n"), 0o644))
	m = m.openFileAt("long.txt")
	// contentWidth = (mainWidth-4)-gutterWidth-3 = 71-2-3 = 66; cx=90 → the
	// cursor line renders with off = 90-66+1 = 25.
	m.edit.cy, m.edit.cx = 0, 90
	m = click(m, testTextX+10, testTextY) // contentCol 10 → col 25+10
	if m.edit.cy != 0 || m.edit.cx != 35 {
		t.Fatalf("cursor = (%d,%d), want (0,35)", m.edit.cy, m.edit.cx)
	}
	// A non-cursor line has no window: same x on line 1 lands at col 5 (EOL clamp).
	m = click(m, testTextX+10, testTextY+1)
	if m.edit.cy != 1 || m.edit.cx != 5 {
		t.Fatalf("cursor = (%d,%d), want (1,5)", m.edit.cy, m.edit.cx)
	}
}

// tallFixture opens a file of n "line" rows (plus the trailing empty line), tall
// enough to scroll — for viewport-follow tests.
func tallFixture(t *testing.T, n int) Model {
	t.Helper()
	m, root := newTestModel(t, nil)
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString("line\n")
	}
	must(t, os.WriteFile(filepath.Join(root, "tall.txt"), []byte(b.String()), 0o644))
	return m.openFileAt("tall.txt")
}

// Click-driven viewport rules: an ordinary click never scrolls the view; only a
// click on the top visible line pages up (that line re-renders at the bottom
// row) and a click on the bottom visible line pages down (it re-renders at the
// top row).

func TestClickMidPaneDoesNotScroll(t *testing.T) {
	m := tallFixture(t, 100)
	h := m.contentHeight() + 1
	total := len(m.edit.lines)
	// Wheel/arrow navigation moves only the cursor, leaving fileScrollY stale.
	m.edit.cy = 50
	top := fileViewportTop(m.edit.cy, m.fileScrollY, h, total)
	m = click(m, testTextX, testTextY+10)
	if m.edit.cy != top+10 {
		t.Fatalf("cy = %d, want %d (the line visible at the clicked row)", m.edit.cy, top+10)
	}
	if got := fileViewportTop(m.edit.cy, m.fileScrollY, h, total); got != top {
		t.Fatalf("mid-pane click scrolled the view: top %d → %d", top, got)
	}
}

func TestClickTopLinePagesUp(t *testing.T) {
	m := tallFixture(t, 100)
	h := m.contentHeight() + 1
	total := len(m.edit.lines)
	m.edit.cy = 50
	top := fileViewportTop(m.edit.cy, m.fileScrollY, h, total)
	m = click(m, testTextX, testTextY) // top visible row
	if m.edit.cy != top {
		t.Fatalf("cy = %d, want the clicked top line %d", m.edit.cy, top)
	}
	newTop := fileViewportTop(m.edit.cy, m.fileScrollY, h, total)
	if newTop != top-h+1 || m.edit.cy-newTop != h-1 {
		t.Fatalf("top-line click should render it at the bottom row: top %d → %d", top, newTop)
	}
}

func TestClickBottomLinePagesDown(t *testing.T) {
	m := tallFixture(t, 100)
	h := m.contentHeight() + 1
	total := len(m.edit.lines)
	m.edit.cy = 50
	top := fileViewportTop(m.edit.cy, m.fileScrollY, h, total)
	bottom := top + h - 1
	m = click(m, testTextX, testTextY+h-1) // bottom visible row
	if m.edit.cy != bottom {
		t.Fatalf("cy = %d, want the clicked bottom line %d", m.edit.cy, bottom)
	}
	if got := fileViewportTop(m.edit.cy, m.fileScrollY, h, total); got != bottom {
		t.Fatalf("bottom-line click should render it at the top row: top %d → %d", top, got)
	}
}

func TestClickEdgeLinesWithoutRoomDoNotScroll(t *testing.T) {
	m := tallFixture(t, 100)
	h := m.contentHeight() + 1
	total := len(m.edit.lines)

	// Top row while line 0 is already visible → nothing above, no page-up.
	m = click(m, testTextX, testTextY)
	if m.edit.cy != 0 || m.fileScrollY != 0 {
		t.Fatalf("top click at top of file: cy=%d scrollY=%d, want 0,0", m.edit.cy, m.fileScrollY)
	}

	// Bottom row while the last line is already visible → nothing below.
	m.edit.cy, m.fileScrollY = total-1, total-h
	m = click(m, testTextX, testTextY+h-1)
	if m.edit.cy != total-1 || m.fileScrollY != total-h {
		t.Fatalf("bottom click at EOF: cy=%d scrollY=%d, want %d,%d", m.edit.cy, m.fileScrollY, total-1, total-h)
	}
}

func TestWheelScrollsCursorInEditMode(t *testing.T) {
	m := tallFixture(t, 30)
	m.edit.cy, m.edit.cx = 10, 0

	m = wheel(m, tea.MouseWheelDown)
	if m.edit.cy != 10+wheelScrollLines {
		t.Fatalf("wheel down: cy = %d, want %d", m.edit.cy, 10+wheelScrollLines)
	}
	m = wheel(m, tea.MouseWheelUp)
	if m.edit.cy != 10 {
		t.Fatalf("wheel up: cy = %d, want 10", m.edit.cy)
	}

	// Clamps at the top and bottom.
	m.edit.cy = 1
	m = wheel(m, tea.MouseWheelUp)
	if m.edit.cy != 0 {
		t.Fatalf("wheel up should clamp at 0, got %d", m.edit.cy)
	}
	last := len(m.edit.lines) - 1
	m.edit.cy = last - 1
	m = wheel(m, tea.MouseWheelDown)
	if m.edit.cy != last {
		t.Fatalf("wheel down should clamp at last line %d, got %d", last, m.edit.cy)
	}
}

func TestHorizontalWheelDoesNothing(t *testing.T) {
	m := mouseFixture(t)
	m.edit.cy, m.edit.cx = 2, 4
	before := m.edit.content()
	for _, btn := range []tea.MouseButton{tea.MouseWheelLeft, tea.MouseWheelRight} {
		m = wheel(m, btn)
		if m.edit.cy != 2 || m.edit.cx != 4 {
			t.Fatalf("horizontal wheel %v moved the cursor to (%d,%d)", btn, m.edit.cy, m.edit.cx)
		}
		if m.edit.content() != before {
			t.Fatalf("horizontal wheel %v changed the buffer", btn)
		}
	}
}

func TestWheelScrollsFileInQueryMode(t *testing.T) {
	m := tallFixture(t, 30)          // opens in edit mode
	m = key(m, keyPress(tea.KeyEsc)) // back to query mode, file still shown
	if m.mode != modeQuery {
		t.Fatalf("expected query mode, got %v", m.mode)
	}
	before := m.edit.cy
	m = wheel(m, tea.MouseWheelDown)
	if m.fileScrollY != wheelScrollLines {
		t.Fatalf("query wheel down: fileScrollY = %d, want %d", m.fileScrollY, wheelScrollLines)
	}
	if m.edit.cy != before {
		t.Fatal("query-mode scroll must not move the edit cursor")
	}
}

func TestWheelIgnoredWithOverlayOrNoFile(t *testing.T) {
	// Overlay open: wheel is a no-op.
	m := mouseFixture(t)
	m.edit.cy = 5
	m.fuzzyOpen = true
	if got := wheel(m, tea.MouseWheelDown); got.edit.cy != 5 {
		t.Fatalf("wheel with overlay open moved cursor to %d", got.edit.cy)
	}

	// Query mode, no open file: no panic, no-op.
	m2, _ := newTestModel(t, nil)
	if got := wheel(m2, tea.MouseWheelDown); got.fileScrollY != 0 {
		t.Fatalf("wheel with no file scrolled to %d", got.fileScrollY)
	}
}

func TestClickIgnoredOutsideEditMode(t *testing.T) {
	m, _ := newTestModel(t, nil) // query mode
	before := m
	m = click(m, testTextX, testTextY)
	if m.mode != before.mode || m.edit.cy != before.edit.cy {
		t.Fatal("click in query mode must be a no-op")
	}
}

func TestNonLeftClickIgnored(t *testing.T) {
	m := mouseFixture(t)
	m.edit.cy, m.edit.cx = 2, 4
	for _, ev := range []tea.Msg{
		tea.MouseClickMsg{X: testTextX, Y: testTextY, Button: tea.MouseRight},
		tea.MouseReleaseMsg{X: testTextX, Y: testTextY, Button: tea.MouseLeft},
		tea.MouseMotionMsg{X: testTextX, Y: testTextY, Button: tea.MouseLeft},
	} {
		next, _ := m.Update(ev)
		m = next.(Model)
		if m.edit.cy != 2 || m.edit.cx != 4 {
			t.Fatalf("event %+v moved the cursor", ev)
		}
	}
}

// sidebarRowOf finds the screen row of a tree entry, mirroring the viewport
// math sidebarListClickIndex uses, so tests stay valid if the fixture's entry
// order changes.
func sidebarRowOf(t *testing.T, m Model, rel string) int {
	t.Helper()
	entries := m.treeEntries()
	start := sidebarWindowStart(len(entries), m.sidebarInnerHeight(), m.highlightedEntryIndex(entries))
	for i := range entries {
		if entries[i].RelativePath == rel {
			return 2 + i - start
		}
	}
	t.Fatalf("no sidebar entry %q", rel)
	return -1
}

func hasEntry(m Model, rel string) bool {
	for _, e := range m.treeEntries() {
		if e.RelativePath == rel {
			return true
		}
	}
	return false
}

func TestSidebarClickOpensFile(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = click(m, 2, sidebarRowOf(t, m, "main.go"))
	if m.mode != modeEdit || m.openRel != "main.go" {
		t.Fatalf("sidebar file click: mode=%v openRel=%q, want edit main.go", m.mode, m.openRel)
	}
	if m.command != "" {
		t.Fatalf("file click should clear the bar, got %q", m.command)
	}
}

func TestSidebarDirClickExpandsWithoutPopup(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = click(m, 2, sidebarRowOf(t, m, "lib"))
	if m.mode != modeQuery {
		t.Fatalf("dir click left query mode: %v", m.mode)
	}
	if m.command != "lib/" || m.selectedCommand != "lib/" {
		t.Fatalf("dir click should confirm lib/: command=%q selected=%q", m.command, m.selectedCommand)
	}
	if !hasEntry(m, "lib/util.ts") {
		t.Fatal("dir click should expand lib in the tree")
	}
	if sugs := m.queryInputSuggestions(m.treeEntries()); len(sugs) != 0 {
		t.Fatalf("popup must stay hidden after a click, got %d suggestions", len(sugs))
	}
	if rows := m.renderQuerySuggestions(40); rows != nil {
		t.Fatalf("popup rows rendered after a click: %v", rows)
	}
}

func TestSidebarDirReclickKeepsExpansion(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = click(m, 2, sidebarRowOf(t, m, "lib"))
	m = click(m, 2, sidebarRowOf(t, m, "lib"))
	if m.command != "lib/" || !hasEntry(m, "lib/util.ts") {
		t.Fatalf("re-click should keep the expansion: command=%q", m.command)
	}
}

func TestSidebarDirClickThenTypingShowsPopup(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = click(m, 2, sidebarRowOf(t, m, "lib"))
	m = key(m, typeRune('u'))
	if m.command != "lib/u" {
		t.Fatalf("typing should continue the clicked path, got %q", m.command)
	}
	if m.suppressQuerySuggestions {
		t.Fatal("typing must lift the popup suppression")
	}
	if sugs := m.queryInputSuggestions(m.treeEntries()); len(sugs) == 0 {
		t.Fatal("typing after a dir click should surface suggestions again")
	}
}

func TestSuppressionLiftedByBackspace(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = click(m, 2, sidebarRowOf(t, m, "lib"))
	m = key(m, keyPress(tea.KeyBackspace))
	if m.command != "lib" || m.suppressQuerySuggestions {
		t.Fatalf("backspace should edit the text and lift suppression: %q %v", m.command, m.suppressQuerySuggestions)
	}
	if sugs := m.queryInputSuggestions(m.treeEntries()); len(sugs) == 0 {
		t.Fatal("suggestions should return once suppression lifts")
	}
}

func TestSuppressedQueryKeysFallBackToSidebar(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = click(m, 2, sidebarRowOf(t, m, "lib"))
	// With the popup suppressed, shift+down walks the sidebar highlight …
	m = key(m, tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModShift})
	if m.keyboardSelectedCommand == "" || m.inputSuggestIndex != 0 {
		t.Fatalf("shift+down should move the sidebar highlight, not the popup: %q %d",
			m.keyboardSelectedCommand, m.inputSuggestIndex)
	}
	// … and Enter resolves from the highlight (lib/util.ts, the row after lib).
	m = key(m, keyPress(tea.KeyEnter))
	if m.mode != modeEdit || m.openRel != "lib/util.ts" {
		t.Fatalf("enter should open the highlighted entry: mode=%v openRel=%q", m.mode, m.openRel)
	}
}

func TestSidebarClickMissesInert(t *testing.T) {
	m, _ := newTestModel(t, nil)
	lastRow := 2 + len(m.treeEntries()) // first empty row below the tree
	for name, at := range map[string][2]int{
		"left border":  {0, 2},
		"right border": {24, 2},
		"top border":   {2, 1},
		"empty row":    {2, lastRow},
	} {
		m = click(m, at[0], at[1])
		if m.mode != modeQuery || m.command != "" || m.openRel != "" {
			t.Fatalf("%s click changed state: mode=%v command=%q openRel=%q", name, m.mode, m.command, m.openRel)
		}
	}
}

func TestSidebarFileClickFromEditModePreservesDraft(t *testing.T) {
	m, root := newTestModel(t, nil)
	must(t, os.WriteFile(filepath.Join(root, "other.go"), []byte("package other\n"), 0o644))
	m = rebuildCorpusNow(m)
	m = m.openFileAt("main.go")
	m = key(m, typeRune('x'))
	if !m.edit.dirty {
		t.Fatal("fixture should be dirty")
	}
	m = click(m, 2, sidebarRowOf(t, m, "other.go"))
	if m.openRel != "other.go" || m.mode != modeEdit {
		t.Fatalf("edit-mode file click: mode=%v openRel=%q", m.mode, m.openRel)
	}
	if !m.draftSet["main.go"] {
		t.Fatal("the outgoing dirty buffer must be stashed (tab stays red)")
	}
	m = click(m, 2, sidebarRowOf(t, m, "main.go"))
	if m.openRel != "main.go" || !m.edit.dirty {
		t.Fatalf("returning should restore the draft: openRel=%q dirty=%v", m.openRel, m.edit.dirty)
	}
}

func TestSidebarDirClickFromEditModeStashes(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = m.openFileAt("main.go")
	m = key(m, typeRune('x'))
	m = click(m, 2, sidebarRowOf(t, m, "lib"))
	if m.mode != modeQuery {
		t.Fatalf("dir click from edit mode should land in query mode, got %v", m.mode)
	}
	if m.command != "lib/" || !m.suppressQuerySuggestions {
		t.Fatalf("dir click should expand with the popup hidden: %q %v", m.command, m.suppressQuerySuggestions)
	}
	if !m.draftSet["main.go"] {
		t.Fatal("unsaved edits must be stashed, not discarded")
	}
	if m.notice != "" {
		t.Fatalf("no discard notice expected, got %q", m.notice)
	}
}

func TestSidebarClickSelectsInspectMenu(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = key(m, ctrlKey('t'))
	// Rows start at y=2. The second menu row is lsp.
	m = click(m, 2, 3)
	if m.mode != modeInspect || m.inspectMenu != inspectMenuLSP {
		t.Fatalf("inspect click: mode=%v menu=%d, want inspect lsp", m.mode, m.inspectMenu)
	}
}

func TestSidebarClickJumpsPreviewOutline(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.mode = modeOpenAPI
	m.preview.outline = []previewOutlineEntry{
		{Label: "Pets", Depth: 0, LineIdx: 0},
		{Label: "GET /pets", Depth: 1, Badge: "GET", Tail: "/pets", LineIdx: 4},
	}
	m.preview.lines = make([]previewLine, 8)
	m.preview.selection.index = 0
	m.preview.position.row = 0
	m = click(m, 2, 3)
	if m.preview.selection.index != 1 || m.preview.position.row != 4 {
		t.Fatalf("outline click: sel=%d cursor=%d, want 1 and 4", m.preview.selection.index, m.preview.position.row)
	}
}

func TestSidebarClickIgnoredInDiff(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.mode = modeDiff
	openRel := m.openRel
	m = click(m, 2, sidebarRowOf(t, m, "lib"))
	if m.mode != modeDiff || m.openRel != openRel || m.command != "" {
		t.Fatalf("diff sidebar click should be a miss: mode=%v open=%q command=%q", m.mode, m.openRel, m.command)
	}
}

// Tab strip geometry (width=100): cells start at x=26; the fixture labels
// " main.go " and " util.ts " are 9 columns each, so tab 0 spans 26..34 and
// tab 1 spans 35..43.

func TestTabClickSwitchesAndKeepsDirty(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = m.openFileAt("main.go")
	m = m.openFileAt("lib/util.ts")
	m = key(m, typeRune('x'))
	m = click(m, 27, 2)
	if m.openRel != "main.go" || m.mode != modeEdit {
		t.Fatalf("tab click: mode=%v openRel=%q, want edit main.go", m.mode, m.openRel)
	}
	if !m.tabDirty(1) {
		t.Fatal("the switched-away tab must stay red")
	}
	m = click(m, 36, 2)
	if m.openRel != "lib/util.ts" || !m.edit.dirty {
		t.Fatalf("clicking back should restore the draft: openRel=%q dirty=%v", m.openRel, m.edit.dirty)
	}
}

func TestTabClickActiveTabIsNoOp(t *testing.T) {
	m := mouseFixture(t)
	m.edit.cy, m.edit.cx = 2, 1
	m = click(m, 27, 2)
	if m.openRel != "main.go" || m.edit.cy != 2 || m.edit.cx != 1 {
		t.Fatalf("active-tab click should not reopen: openRel=%q cursor=(%d,%d)", m.openRel, m.edit.cy, m.edit.cx)
	}
}

func TestTabClickFillAreaInert(t *testing.T) {
	m := mouseFixture(t)
	m.edit.cy, m.edit.cx = 2, 1
	m = click(m, 90, 2)
	if m.openRel != "main.go" || m.edit.cy != 2 || m.edit.cx != 1 {
		t.Fatalf("fill-area click changed state: openRel=%q cursor=(%d,%d)", m.openRel, m.edit.cy, m.edit.cx)
	}
}

func TestTabClickFromQueryModeEnters(t *testing.T) {
	m := mouseFixture(t)
	m = key(m, keyPress(tea.KeyEsc)) // back to query mode, the tab remains
	m = click(m, 27, 2)
	if m.mode != modeEdit || m.openRel != "main.go" {
		t.Fatalf("tab click from query mode: mode=%v openRel=%q", m.mode, m.openRel)
	}
}

func TestTabStripRightClickOpensConfirmAndClears(t *testing.T) {
	m, root := newTestModel(t, nil)
	must(t, os.WriteFile(filepath.Join(root, "c.go"), []byte("package main\n"), 0o644))
	m = m.openFileAt("main.go")
	m = runes(m, "unsaved")
	m = m.openFileAt("lib/util.ts")
	m = m.openFileAt("c.go") // tabs: main.go(draft), util.ts(clean), c.go(active)

	// Right-click on a tab label opens the clear-tabs confirmation box.
	m = rightClick(m, 27, 2)
	if m.choice.kind != choiceClearTabs || m.topOverlay() != overlayChoice {
		t.Fatalf("right-click should open clear-tabs choice: choice=%+v overlay=%v", m.choice, m.topOverlay())
	}
	rendered := ansi.Strip(m.View().Content)
	for _, want := range []string{"Clear other tabs?", "closes 1 tab, keeping c.go", "1 tab with unsaved edits will be kept", " Clear ", " Cancel "} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("confirm overlay missing %q:\n%s", want, rendered)
		}
	}

	// Confirming with y clears clean non-active tabs and keeps active + unsaved.
	m = key(m, typeRune('y'))
	if m.choice.open() {
		t.Fatalf("choice should close after confirm: %+v", m.choice)
	}
	if len(m.tabs) != 2 || m.tabs[0] != "main.go" || m.tabs[1] != "c.go" || m.tabActive != 1 {
		t.Fatalf("tabs=%v active=%d", m.tabs, m.tabActive)
	}
}

func TestTabStripRightClickOnFillSpaceOpensConfirmAndCancels(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = m.openFileAt("main.go")
	m = m.openFileAt("lib/util.ts")

	// Right-click on the trailing fill space of the tab strip.
	m = rightClick(m, 90, 2)
	if m.choice.kind != choiceClearTabs {
		t.Fatalf("fill-space right-click should open clear-tabs confirm: %+v", m.choice)
	}

	// Dismissing with n leaves tabs unchanged.
	m = key(m, typeRune('n'))
	if m.choice.open() || len(m.tabs) != 2 {
		t.Fatalf("n should cancel without clearing: open=%v tabs=%v", m.choice.open(), m.tabs)
	}

	// Dismissing with Esc also leaves tabs unchanged, and Enter confirms Clear.
	m = rightClick(m, 90, 2)
	m = key(m, keyPress(tea.KeyEsc))
	if m.choice.open() || len(m.tabs) != 2 {
		t.Fatalf("esc should cancel without clearing: open=%v tabs=%v", m.choice.open(), m.tabs)
	}

	m = rightClick(m, 90, 2)
	m = key(m, keyPress(tea.KeyEnter))
	if m.choice.open() || len(m.tabs) != 1 || m.tabs[0] != "lib/util.ts" {
		t.Fatalf("enter should confirm clear: open=%v tabs=%v", m.choice.open(), m.tabs)
	}
}

func TestTabStripRightClickNothingToClearShowsNotice(t *testing.T) {
	m := mouseFixture(t) // only main.go open
	m = rightClick(m, 27, 2)
	if m.choice.open() || m.notice != "no other tabs to clear" {
		t.Fatalf("single tab: choice=%+v notice=%q", m.choice, m.notice)
	}

	m = runes(m, "unsaved")
	m = m.openFileAt("lib/util.ts") // main.go is unsaved, util.ts is active
	m = rightClick(m, 27, 2)
	if m.choice.open() || !strings.Contains(m.notice, "no clean tabs to clear") {
		t.Fatalf("only unsaved other tabs: choice=%+v notice=%q", m.choice, m.notice)
	}
}

func TestTabStripRightClickOutsideStripIgnored(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = m.openFileAt("main.go")
	m = m.openFileAt("lib/util.ts")

	for _, cell := range [][2]int{
		{5, 2},  // sidebar at y=2
		{25, 2}, // main pane left border
		{99, 2}, // main pane right border
		{30, 1}, // top border above tab strip
		{30, 3}, // divider row below tab strip
		{30, 4}, // file content
	} {
		m = rightClick(m, cell[0], cell[1])
		if m.choice.open() {
			t.Fatalf("right-click at (%d,%d) should not open confirm", cell[0], cell[1])
		}
	}

	// Hidden tab strip (inspect mode) ignores right-click on y=2.
	m.mode = modeInspect
	m = rightClick(m, 30, 2)
	if m.choice.open() {
		t.Fatal("right-click with hidden tab strip should not open confirm")
	}
}

func TestTabStripCtrlRightClickSwitchesTab(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = m.openFileAt("main.go")
	m = m.openFileAt("lib/util.ts")

	next, _ := m.Update(tea.MouseClickMsg{X: 27, Y: 2, Button: tea.MouseRight, Mod: tea.ModCtrl})
	m = next.(Model)
	if m.choice.open() || m.openRel != "main.go" {
		t.Fatalf("ctrl+right-click on tab should switch tab: choice=%+v openRel=%q", m.choice, m.openRel)
	}
}

func TestTabStripWindowSlidesToActive(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.tabs = []string{"aaaa.go", "bbbb.go", "cccc.go"} // cells are 9 columns each
	m.tabActive = 2
	start, widths := m.tabStripWindow(20)
	if start != 1 {
		t.Fatalf("window should slide right until the active tab fits: start=%d", start)
	}
	for i, w := range widths {
		if w != 9 {
			t.Fatalf("width[%d] = %d, want 9", i, w)
		}
	}
	m.tabActive = 0
	if start, _ = m.tabStripWindow(20); start != 0 {
		t.Fatalf("active first tab needs no slide: start=%d", start)
	}
	// The hit test honors the window. At width=45 the strip is 25 columns
	// (sidebarWidth=16, cells from x=17) — two 9-column cells fit, so with the
	// last tab active the window starts at tab 1 and the first visible cell
	// resolves to it.
	m.width, m.tabActive = 45, 2
	if i, ok := m.tabClickTarget(17, 2); !ok || i != 1 {
		t.Fatalf("first visible cell should be tab 1: %d %v", i, ok)
	}
}

// statusRowCount must agree with what renderStatusLine actually emits — the
// body/sidebar hit-testing heights are derived from it.
func TestStatusRowCountMatchesRenderStatusLine(t *testing.T) {
	m, _ := newTestModel(t, nil)
	check := func(name string, m Model) {
		t.Helper()
		if rows := strings.Count(m.renderStatusLine(), "\n") + 1; rows != m.statusRowCount() {
			t.Fatalf("%s: renderStatusLine has %d rows, statusRowCount says %d", name, rows, m.statusRowCount())
		}
	}
	check("query", m)
	edit := m.openFileAt("main.go")
	check("edit", edit)
	for name, md := range map[string]mode{"search": modeSearch, "exec": modeExec, "command": modeCommand} {
		alt := edit
		alt.mode = md
		check(name, alt)
	}
}

func TestTheOverlayDrawnIsTheOneTheKeysReach(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m, _ = m.openFuzzy()
	m.messageOverlay = "main.bin looks like a binary file."
	if m.topOverlay() != overlayMessage {
		t.Fatalf("a message sits on top of the finder: %v", m.topOverlay())
	}
	if view := ansi.Strip(m.View().Content); !strings.Contains(view, "looks like a binary file") {
		t.Fatalf("the message is what is drawn:\n%s", view)
	}
	m = key(m, keyPress(tea.KeyEnter))
	if m.messageOverlay != "" || !m.fuzzyOpen {
		t.Fatal("Enter closes the message it shows, and the finder is back")
	}
}

func TestDragSelectsAcrossLines(t *testing.T) {
	m := mouseFixture(t) // "package main\n\nfunc main() {\n}\n"
	m = mousePress(m, testTextX+2, testTextY)
	m = mouseMotion(m, testTextX+3, testTextY+1)
	m = mouseMotion(m, testTextX+4, testTextY+2)
	if !m.edit.hasSelection() || m.edit.cy != 2 || m.edit.cx != 4 {
		t.Fatalf("drag: cursor (%d,%d) selection %+v", m.edit.cy, m.edit.cx, m.edit.selection)
	}
	if text := m.edit.selectionText(); text != "ckage main\n\nfunc" {
		t.Fatalf("drag selected %q", text)
	}
	m = mouseRelease(m, testTextX+4, testTextY+2)
	if !m.edit.hasSelection() || m.drag.active {
		t.Fatal("release ends the drag and keeps the selection")
	}
	if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "package main") {
		t.Fatalf("the selection renders its rows:\n%s", plain)
	}
	m = click(m, testTextX, testTextY+3)
	if m.edit.hasSelection() {
		t.Fatal("the next click clears the selection")
	}
}

func TestDragWithinOneLineAndBackToItsPress(t *testing.T) {
	m := mouseFixture(t)
	m = mousePress(m, testTextX, testTextY)
	m = mouseMotion(m, testTextX+7, testTextY)
	if m.edit.selectedText() != "package" {
		t.Fatalf("one-line drag selected %q", m.edit.selectedText())
	}
	m = mouseMotion(m, testTextX, testTextY)
	if m.edit.hasSelection() {
		t.Fatal("a drag back on its press selects nothing")
	}
}

func TestMotionAndReleaseWithoutAPressAreIgnored(t *testing.T) {
	m := mouseFixture(t)
	m.edit.cy, m.edit.cx = 2, 4
	m = mouseMotion(m, testTextX, testTextY)
	m = mouseRelease(m, testTextX, testTextY)
	if m.edit.cy != 2 || m.edit.cx != 4 || m.edit.hasSelection() {
		t.Fatal("motion without a press must not move the cursor or select")
	}
}

func TestDragPastThePaneEdgeScrollsAndExtends(t *testing.T) {
	m := tallFixture(t, 100)
	h := m.contentHeight() + 1
	total := len(m.edit.lines)
	m = mousePress(m, testTextX, testTextY+1) // line 1
	below := testTextY + h + 3
	m = mouseMotion(m, testTextX, below)
	if m.edit.cy != h || fileViewportTop(m.edit.cy, m.fileScrollY, h, total) != 1 {
		t.Fatalf("past the bottom: cy=%d top=%d", m.edit.cy, fileViewportTop(m.edit.cy, m.fileScrollY, h, total))
	}
	m = mouseMotion(m, testTextX+1, below)
	if m.edit.cy != h+1 {
		t.Fatalf("each motion past the edge follows one more row: cy=%d", m.edit.cy)
	}
	if from, to := m.edit.selection.rows(m.edit.cursorPosition()); from != 1 || to != h+1 {
		t.Fatalf("selection rows %d..%d", from, to)
	}
	m = mouseMotion(m, 5, testTextY+1) // into the sidebar: column 0 of the row under it
	if m.edit.cx != 0 || !m.edit.hasSelection() {
		t.Fatalf("left of the text clamps to column 0: cx=%d", m.edit.cx)
	}
}

func TestDragFromAnEdgeRowDoesNotPage(t *testing.T) {
	m := tallFixture(t, 100)
	h := m.contentHeight() + 1
	total := len(m.edit.lines)
	m.edit.cy = 50
	top := fileViewportTop(m.edit.cy, m.fileScrollY, h, total)
	m = mousePress(m, testTextX, testTextY) // the top visible row would page on a click
	m = mouseMotion(m, testTextX+2, testTextY+1)
	m = mouseRelease(m, testTextX+2, testTextY+1)
	if got := fileViewportTop(m.edit.cy, m.fileScrollY, h, total); got != top || m.edit.cy != top+1 {
		t.Fatalf("a drag keeps the window: top %d → %d, cy=%d", top, got, m.edit.cy)
	}
}

func TestCtrlClickAndOverlaysNeverDrag(t *testing.T) {
	m := mouseFixture(t)
	m, _ = ctrlClick(m, testTextX, testTextY)
	m = mouseMotion(m, testTextX+4, testTextY+2)
	if m.edit.hasSelection() || m.drag.active {
		t.Fatal("Ctrl+click never arms a drag")
	}

	m = mouseFixture(t)
	m = mousePress(m, testTextX, testTextY)
	m.messageOverlay = "busy"
	m = mouseMotion(m, testTextX+4, testTextY+2)
	m.messageOverlay = ""
	m = mouseMotion(m, testTextX+4, testTextY+2)
	if m.edit.hasSelection() || m.drag.active {
		t.Fatal("an overlay ends the drag under it")
	}
}

func TestDragSelectionSurvivesCtrlEAndCopiesExactly(t *testing.T) {
	m := mouseFixture(t)
	var captured string
	m.copyClipboard = func(text string) error { captured = text; return nil }
	m = mousePress(m, testTextX+8, testTextY)
	m = mouseMotion(m, testTextX+4, testTextY+2)
	m = mouseRelease(m, testTextX+4, testTextY+2)
	m = key(m, ctrlKey('e'))
	if m.mode != modeExec || !m.edit.hasSelection() {
		t.Fatal("Ctrl+E keeps the selection")
	}
	m = runes(m, "copy")
	m = key(m, keyPress(tea.KeyEnter))
	if captured != "main\n\nfunc" {
		t.Fatalf("copy took %q", captured)
	}
	if !m.edit.hasSelection() {
		t.Fatal("copying keeps the selection")
	}
}

func TestTypingOverADragSelectionKeepsHighlightRowsAligned(t *testing.T) {
	m := mouseFixture(t)
	m = mousePress(m, testTextX+2, testTextY)
	m = mouseMotion(m, testTextX+4, testTextY+2)
	m = mouseRelease(m, testTextX+4, testTextY+2)
	m = key(m, typeRune('X'))
	if got := strings.Join(m.edit.lines, "\n"); got != "paX main() {\n}\n" {
		t.Fatalf("typing replaced the selection with: %q", got)
	}
	if len(m.hlLines) != len(m.edit.lines) {
		t.Fatalf("hlLines %d rows for %d lines", len(m.hlLines), len(m.edit.lines))
	}
	m = mousePress(m, testTextX, testTextY)
	m = mouseMotion(m, testTextX, testTextY+1)
	m = mouseRelease(m, testTextX, testTextY+1)
	m = key(m, keyPress(tea.KeyBackspace))
	if got := strings.Join(m.edit.lines, "\n"); got != "}\n" {
		t.Fatalf("backspace over a drag removed only the selection: %q", got)
	}
}

// findMainPaneCell returns the terminal (x, y) of the first occurrence of
// needle inside the main pane of m.View().Content (stripping ANSI codes).
func findMainPaneCell(t *testing.T, m Model, needle string) (int, int) {
	t.Helper()
	plain := ansi.Strip(m.View().Content)
	lines := strings.Split(plain, "\n")
	mainLeft := m.sidebarWidth() + 1
	for y, line := range lines {
		runes := []rune(line)
		if len(runes) <= mainLeft {
			continue
		}
		tail := string(runes[mainLeft:])
		if idx := strings.Index(tail, needle); idx >= 0 {
			x := mainLeft + len([]rune(tail[:idx]))
			return x, y
		}
	}
	t.Fatalf("could not find %q in main pane:\n%s", needle, plain)
	return 0, 0
}

func TestFuzzyOverlayClickOpensFileDrillsDirAndScrolls(t *testing.T) {
	for _, size := range [][2]int{{100, 30}, {101, 31}, {113, 35}} {
		m, _ := newTestModel(t, nil)
		m.width, m.height = size[0], size[1]
		m = m.openFileAt("main.go")
		m.edit.cy = 2

		// Open Ctrl+P and click lib/util.ts by locating its rendered cell.
		m = key(m, ctrlKey('p'))
		if !m.fuzzyOpen {
			t.Fatal("Ctrl+P must open fuzzy overlay")
		}
		// Clicking outside the box and on the prompt row must do nothing.
		outside := click(m, m.sidebarWidth()+1, 2)
		if !outside.fuzzyOpen {
			t.Fatalf("size %v: clicking outside fuzzy box closed it", size)
		}
		promptX, promptY := findMainPaneCell(t, m, "goto ")
		onPrompt := click(m, promptX, promptY)
		if !onPrompt.fuzzyOpen {
			t.Fatalf("size %v: clicking fuzzy prompt row closed it", size)
		}

		// Wheel down/up scrolls fuzzyIndex without moving edit.cy.
		m = wheel(m, tea.MouseWheelDown)
		if m.fuzzyIndex != 1 || m.edit.cy != 2 {
			t.Fatalf("size %v: wheel down got fuzzyIndex=%d edit.cy=%d, want 1 and 2", size, m.fuzzyIndex, m.edit.cy)
		}
		m = wheel(m, tea.MouseWheelUp)
		if m.fuzzyIndex != 0 {
			t.Fatalf("size %v: wheel up got fuzzyIndex=%d, want 0", size, m.fuzzyIndex)
		}

		// Click lib/ directory row: drills down inside the finder.
		dirX, dirY := findMainPaneCell(t, m, " lib/ ")
		m = click(m, dirX, dirY)
		if !m.fuzzyOpen || m.fuzzyQuery != "lib/" {
			t.Fatalf("size %v: clicking dir row got open=%v query=%q, want open=true query=%q", size, m.fuzzyOpen, m.fuzzyQuery, "lib/")
		}

		// Click lib/util.ts with a #L2 anchor: opens file on line 2 (0-based 1).
		m = runes(m, "#L2")
		fileX, fileY := findMainPaneCell(t, m, "lib/util.ts")
		m = click(m, fileX, fileY)
		if m.fuzzyOpen || m.openRel != "lib/util.ts" || m.mode != modeEdit || m.edit.cy != 1 {
			t.Fatalf("size %v: clicking file row got open=%v rel=%q mode=%v cy=%d", size, m.fuzzyOpen, m.openRel, m.mode, m.edit.cy)
		}
	}
}

func TestUncommittedOverlayClickOpensFile(t *testing.T) {
	m := uncommittedFixture(t)
	m.width, m.height = 101, 31
	m = key(m, ctrlKey('u'))
	if !m.fuzzyOpen || m.fuzzyPrompt != fuzzyPromptUncommitted {
		t.Fatalf("Ctrl+U must open uncommitted overlay: open=%v prompt=%q", m.fuzzyOpen, m.fuzzyPrompt)
	}
	x, y := findMainPaneCell(t, m, "lib/util.ts")
	m = click(m, x, y)
	if m.fuzzyOpen || m.openRel != "lib/util.ts" || m.mode != modeEdit {
		t.Fatalf("clicking uncommitted row got open=%v rel=%q mode=%v", m.fuzzyOpen, m.openRel, m.mode)
	}
}

func TestGrepOverlayClickOpensFileAtMatchColumnAndScrolls(t *testing.T) {
	for _, size := range [][2]int{{100, 30}, {101, 31}, {113, 35}} {
		m, root := newTestModel(t, nil)
		m.width, m.height = size[0], size[1]
		targetLine := "const msg = \"héllo\" + findMeToken + \" tail\""
		must(t, os.WriteFile(filepath.Join(root, "lib", "target.ts"), []byte("line0\n"+targetLine+"\n"), 0o644))
		must(t, os.WriteFile(filepath.Join(root, "lib", "other.ts"), []byte("other findMeToken here\n"), 0o644))
		m.corpus = append(m.corpus, "lib/other.ts", "lib/target.ts")

		m = key(m, ctrlKey('g'))
		m = grepLoad(t, m)
		m = runes(m, "findMeToken")
		m = grepSettle(t, m)
		if len(m.grep.results) < 2 {
			t.Fatalf("size %v: expected >= 2 grep hits, got %+v", size, m.grep.results)
		}

		// Clicking outside the result list (on preview or border) must do nothing.
		outside := click(m, m.sidebarWidth()+1, 2)
		if !outside.grep.open {
			t.Fatalf("size %v: clicking outside grep box closed it", size)
		}
		previewX, previewY := findMainPaneCell(t, m, "│")
		onPreview := click(m, previewX, previewY)
		if !onPreview.grep.open {
			t.Fatalf("size %v: clicking grep preview closed it", size)
		}

		// Wheel down/up scrolls grep.index.
		m = wheel(m, tea.MouseWheelDown)
		if m.grep.index != 1 {
			t.Fatalf("size %v: wheel down got grep.index=%d, want 1", size, m.grep.index)
		}
		m = wheel(m, tea.MouseWheelUp)
		if m.grep.index != 0 {
			t.Fatalf("size %v: wheel up got grep.index=%d, want 0", size, m.grep.index)
		}

		// Click target.ts:2 result row directly from its rendered cell.
		rowX, rowY := findMainPaneCell(t, m, "target.ts:2")
		m = click(m, rowX, rowY)
		wantCol := len([]rune("const msg = \"héllo\" + "))
		if m.grep.open || m.openRel != "lib/target.ts" || m.mode != modeEdit || m.edit.cy != 1 || m.edit.cx != wantCol {
			t.Fatalf("size %v: grep click got open=%v rel=%q mode=%v pos=(%d,%d), want (1,%d)",
				size, m.grep.open, m.openRel, m.mode, m.edit.cy, m.edit.cx, wantCol)
		}
	}
}
