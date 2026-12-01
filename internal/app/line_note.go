package app

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/input"
)

// lineNoteOverlay is an external open's note, shown in a box next to the line
// it explains. It is non-modal: keys and scrolling keep driving the editor.
type lineNoteOverlay struct {
	rel          string // the file it belongs to (m.openRel)
	line         int    // 0-based buffer line it explains
	text         string
	naturalWidth int // widest source line in cells, sizes the box
	tabWidth     int // the editor-wide tab size when shown
	editRevision int // m.edit.rev when shown — any edit hides the note
	scroll       int // first note row shown when the box is capped
	layout       *lineNoteLayoutCache
	// session is the guided session this note is a step of ("" = a plain
	// note). A step is read-only, so edits never hide it, and it outlives
	// switching to another file.
	session string
}

// lineNoteLayoutCache memoizes the wrapped, styled note for one inner width;
// a pointer so every Model copy shares it.
type lineNoteLayoutCache struct {
	innerWidth int
	lines      []string
}

const (
	lineNoteMargin   = 2  // cells kept clear on each side of the box
	lineNoteMinWidth = 30 // box width floor, when the pane allows it
	// lineNoteSessionMinWidth fits a session step's "enter next · esc end
	// session" hint.
	lineNoteSessionMinWidth = 40
	lineNoteMaxWidth        = 100 // box width cap: prose past this gets hard to read
	// lineNoteMaxBodyRows caps the note's visible rows (a third of the pane
	// at most): a short box can step aside instead of covering the code.
	lineNoteMaxBodyRows = 8
)

func newLineNote(rel string, line int, text string, editRevision, tabWidth int) lineNoteOverlay {
	naturalWidth := 0
	for _, sourceLine := range strings.Split(text, "\n") {
		naturalWidth = max(naturalWidth, ansi.StringWidth(expandTabs(sourceLine, tabWidth)))
	}
	return lineNoteOverlay{
		rel:          rel,
		line:         line,
		text:         text,
		naturalWidth: naturalWidth,
		tabWidth:     tabWidth,
		editRevision: editRevision,
		layout:       &lineNoteLayoutCache{},
	}
}

// lineNoteVisible reports whether the note box is drawn: its file is the one
// being edited and the buffer is unchanged since it was shown.
func (m Model) lineNoteVisible() bool {
	note := m.lineNote
	return note.text != "" && (m.mode == modeEdit || m.mode == modeExec) && m.openFile != nil &&
		m.openRel == note.rel && (note.session != "" || m.edit.rev == note.editRevision)
}

// lines is the note laid out for innerWidth, from the cache when the width
// is unchanged.
func (note lineNoteOverlay) lines(innerWidth int) []string {
	if note.layout == nil {
		return layoutLineNote(note.text, innerWidth, note.tabWidth)
	}
	if note.layout.lines == nil || note.layout.innerWidth != innerWidth {
		note.layout.innerWidth = innerWidth
		note.layout.lines = layoutLineNote(note.text, innerWidth, note.tabWidth)
	}
	return note.layout.lines
}

// lineNoteBox is where the note box sits in the file pane body: columns from
// the pane's left edge, rows from its top (rows outside [0, height) clip).
type lineNoteBox struct {
	left, width int
	top         int // the top border's row
	innerWidth  int
	lines       []string // the whole laid-out note
	bodyRows    int      // note rows shown at once
	scroll      int      // clamped first note row shown
}

func (box lineNoteBox) height() int { return box.bodyRows + 2 }

// geometry places the box in the view's row coordinates (anchorRow
// and cursorRow are viewport rows — buffer lines in the file view, diff rows
// in the diff): right of the gutter with a margin, as wide as the note needs
// up to the pane, below the note's row — or above it when only that fits, or
// when below would hide the cursor. When neither side of the note's row
// keeps the cursor clear, the box steps just below (or above) the cursor.
// ok=false when the pane is too narrow.
func (note lineNoteOverlay) geometry(anchorRow, cursorRow, gutterWidth, contentWidth, height int) (lineNoteBox, bool) {
	return note.geometryClearOf(anchorRow, cursorRow, cursorRow, gutterWidth, contentWidth, height)
}

// geometryClearOf is geometry keeping rows clearFrom..clearTo clear — the
// cursor, or a review's whole selection. When no place leaves them all
// clear, the box takes the place that covers the fewest, preferring the
// side of its row where less of them lies: it flips up over a selection
// that runs on below, instead of falling back to the bottom.
func (note lineNoteOverlay) geometryClearOf(anchorRow, clearFrom, clearTo, gutterWidth, contentWidth, height int) (lineNoteBox, bool) {
	available := contentWidth - 2*lineNoteMargin
	if available < 12 || height < 4 {
		return lineNoteBox{}, false
	}
	box := lineNoteBox{left: gutterWidth + 3 + lineNoteMargin}
	minimum := lineNoteMinWidth
	if note.session != "" {
		minimum = lineNoteSessionMinWidth // room for the Enter/Esc hint
	}
	box.width = input.Clamp(note.naturalWidth+4, min(minimum, available), min(available, lineNoteMaxWidth))
	box.innerWidth = box.width - 4 // border + one cell of padding per side
	box.lines = note.lines(box.innerWidth)
	box.bodyRows = min(len(box.lines), max(3, min(lineNoteMaxBodyRows, height/3)))
	box.scroll = input.Clamp(note.scroll, 0, len(box.lines)-box.bodyRows)

	boxHeight := box.height()
	belowTop, aboveTop := anchorRow+1, anchorRow-boxHeight
	fits := func(top int) bool { return top >= 0 && top+boxHeight <= height }
	covered := func(top int) int {
		return max(0, min(top+boxHeight-1, clearTo)-max(top, clearFrom)+1)
	}

	// Under the note's row unless only above fits.
	box.top = belowTop
	if !fits(belowTop) && anchorRow > height-belowTop {
		box.top = aboveTop
	}
	if covered(box.top) == 0 {
		return box, true
	}
	// Candidates in order of preference: the other side of the row, then
	// just past the clear rows. A selection running on below the row sends
	// the box up first, over the row or over the selection.
	candidates := []int{aboveTop, belowTop, clearTo + 1, clearFrom - boxHeight}
	if clearTo > clearFrom && clearTo > anchorRow {
		candidates = []int{aboveTop, clearFrom - boxHeight, belowTop, clearTo + 1}
	}
	best, bestCovered := box.top, covered(box.top)
	for _, top := range candidates {
		if fits(top) && covered(top) < bestCovered {
			best, bestCovered = top, covered(top)
		}
	}
	box.top = best
	return box, true
}

// lineNoteVisibleInDiff reports whether a session step's box shows over the
// diff view. Only a session step: a plain note waits for the user to leave
// the diff, since Esc there must still mean "leave".
func (m Model) lineNoteVisibleInDiff() bool {
	note := m.lineNote
	return note.text != "" && note.session != "" && m.mode == modeDiff && m.openFile != nil && m.openRel == note.rel
}

// diffNoteRows places the note in the diff view: its anchor and the cursor
// as viewport rows, and the diff's gutter width. renderDiff and
// lineNoteScreenBox share it so drawing and mouse hits agree. ok=false while
// the diff is loading.
func (m Model) diffNoteRows(height int) (anchorRow, cursorRow, gutterWidth int, ok bool) {
	rows := m.diffDocument.rows
	if m.diffLoading || len(rows) == 0 {
		return 0, 0, 0, false
	}
	start := fileViewportTop(m.diffPosition.row, m.diffPosition.scrollY, height, len(rows))
	gutterWidth = diffGutterWidth(m.liveDiffDocument(), height)
	return diffRowForBufLine(rows, m.lineNote.line) - start, m.diffPosition.row - start, gutterWidth, true
}

// lineNoteScreenBox is the box's geometry for the mouse: renderFile's edit
// mode inputs, as editClickTarget derives them, or the diff view's.
func (m Model) lineNoteScreenBox() (lineNoteBox, bool) {
	height := m.contentHeight() + 1
	mainWidth := max(3, m.width-m.sidebarWidth())
	var anchorRow, cursorRow, gutterWidth int
	switch {
	case m.lineNoteVisibleInDiff():
		var ok bool
		if anchorRow, cursorRow, gutterWidth, ok = m.diffNoteRows(height); !ok {
			return lineNoteBox{}, false
		}
	case m.lineNoteVisible() && len(m.edit.lines) > 0:
		total := len(m.edit.lines)
		start := fileViewportTop(m.edit.cy, m.fileScrollY, height, total)
		anchorRow, cursorRow = m.lineNote.line-start, m.edit.cy-start
		gutterWidth = len(strconv.Itoa(max(total, height)))
	default:
		return lineNoteBox{}, false
	}
	contentWidth := max(1, (mainWidth-4)-gutterWidth-3)
	box, ok := m.lineNote.geometry(anchorRow, cursorRow, gutterWidth, contentWidth, height)
	if !ok {
		return lineNoteBox{}, false
	}
	// Clip to the rows actually drawn.
	if box.top+box.height() <= 0 || box.top >= height {
		return lineNoteBox{}, false
	}
	return box, true
}

// lineNoteHit reports whether terminal cell (x, y) lands on the note box.
func (m Model) lineNoteHit(x, y int) (lineNoteBox, bool) {
	box, ok := m.lineNoteScreenBox()
	if !ok {
		return box, false
	}
	paneRow := y - 2 - m.tabRows()
	paneCol := x - (m.sidebarWidth() + 1)
	height := m.contentHeight() + 1
	inRows := paneRow >= max(0, box.top) && paneRow < min(height, box.top+box.height())
	inColumns := paneCol >= box.left && paneCol < box.left+box.width
	return box, inRows && inColumns
}

// lineNoteScrollableBox is the on-screen box when its note is taller than
// the box, so Shift+↑/↓ have something to scroll.
func (m Model) lineNoteScrollableBox() (lineNoteBox, bool) {
	box, ok := m.lineNoteScreenBox()
	return box, ok && len(box.lines) > box.bodyRows
}

// scrollLineNote moves the note's text by delta rows within its capped box.
func (m Model) scrollLineNote(box lineNoteBox, delta int) Model {
	m.lineNote.scroll = input.Clamp(box.scroll+delta, 0, len(box.lines)-box.bodyRows)
	return m
}

// dismissLineNote closes the note box.
func (m Model) dismissLineNote() Model {
	m.lineNote = lineNoteOverlay{}
	return m
}
