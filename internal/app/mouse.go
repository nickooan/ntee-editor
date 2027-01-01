package app

import (
	"strconv"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/input"
)

// sidebarWidth is the left pane's rendered width in terminal columns — the
// single source of truth shared by View() and the mouse hit-testing, so the
// click math can't drift from the layout.
func (m Model) sidebarWidth() int {
	return input.Clamp(m.width/4, 16, max(16, m.width-24))
}

// statusRowCount is how many rows renderStatusLine produces — only the query
// bar carries a second (hint) row. bodyHeight derives from it, so a new status
// row must land here too (a pinned test guards the agreement).
func (m Model) statusRowCount() int {
	switch {
	case m.mode == modeQuery:
		return 2
	case m.mode == modeReview && m.review.comment.open && !m.review.comment.inPane:
		return 1 + m.reviewCommentBarRows() // the bar's title row, then its text
	}
	return 1
}

// bodyHeight is the panes' row count including their borders: terminal height
// minus the header and status rows. Shared by render() and the hit-testing.
func (m Model) bodyHeight() int {
	return max(3, m.height-1-m.statusRowCount())
}

// sidebarInnerHeight is the number of tree rows the sidebar body shows.
func (m Model) sidebarInnerHeight() int {
	return m.bodyHeight() - 2
}

// overlayOpen reports whether a whole-pane overlay owns the screen — overlays
// run their own navigation, so mouse routing and the tab strip both yield.
func (m Model) overlayOpen() bool {
	return m.topOverlay() != overlayNone
}

// overlayKind names the whole-pane overlays.
type overlayKind int

const (
	overlayNone overlayKind = iota
	overlayQuitConfirm
	overlayChoice
	overlayMessage
	overlayStatusMessage
	overlayFuzzy
	overlayDefinitionPicker
	overlayGrep
	overlayOpCommands
)

// topOverlay is the overlay that owns the screen when several are open, in
// one order for keys, rendering, paste and the mouse — so the overlay drawn
// is always the one the keys reach. A question or a message sits on top of
// the finder that led to it.
func (m Model) topOverlay() overlayKind {
	switch {
	case m.quitConfirm.open():
		return overlayQuitConfirm
	case m.choice.open():
		return overlayChoice
	case m.messageOverlay != "":
		return overlayMessage
	case m.statusMessage.open:
		return overlayStatusMessage
	case m.fuzzyOpen:
		return overlayFuzzy
	case m.defPickOpen:
		return overlayDefinitionPicker
	case m.grep.open:
		return overlayGrep
	case m.opMode.open:
		return overlayOpCommands
	}
	return overlayNone
}

// tabStripVisible mirrors render()'s decision to draw the tab strip.
func (m Model) tabStripVisible() bool {
	return len(m.tabs) > 0 && !m.overlayOpen() && m.mode != modeInspect && !m.inListDetailView()
}

// editRowSpan and editRowCursor are the edit buffer seen as a row view, so
// edit mode's mouse math is the shared row-view math (rowViewCellPosition,
// rowCursor.pressedAt) rather than a mirror of it.
func (m Model) editRowSpan() rowSpan {
	lines := m.edit.lines
	return rowSpan{
		total:    len(lines),
		height:   m.contentHeight() + 1, // rendered file rows in edit mode (single-line status)
		rowWidth: func(row int) int { return utf8.RuneCountInString(lines[row]) },
	}
}

func (m Model) editRowCursor() rowCursor {
	return rowCursor{row: m.edit.cy, column: m.edit.cx, scrollY: m.fileScrollY}
}

// editGutterWidth is renderFile's line-number column width.
func (m Model) editGutterWidth() int {
	span := m.editRowSpan()
	return len(strconv.Itoa(max(span.total, span.height)))
}

// editClickTarget maps a terminal cell (x, y) to a buffer position in edit
// mode. ok=false when the click lands outside the file content area
// (sidebar, chrome, below EOF).
func (m Model) editClickTarget(x, y int) (int, int, bool) {
	return m.rowViewClickTarget(x, y, m.editRowCursor(), m.editRowSpan(), m.editGutterWidth(), m.tabRows())
}

// wheelScrollLines is how many lines one wheel notch moves.
const wheelScrollLines = 3

// handleMouse routes mouse input: a left-click press places the cursor, a
// left drag in edit or review mode selects (handleMouseDrag), the vertical
// wheel scrolls (moving the cursor in edit mode, since the viewport follows
// it). Every other event — horizontal wheel, other buttons, motion and
// release with no press of ours behind them — is intentionally ignored so a
// trackpad swipe never moves the cursor or types anything.
func (m Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	// Only the top overlay takes the mouse: fuzzy, grep, and op overlays when
	// nothing is over them, and no clicks through a dialog above them.
	switch m.topOverlay() {
	case overlayNone:
	case overlayStatusMessage:
		return m.handleStatusMessageMouse(msg)
	case overlayFuzzy:
		return m.handleFuzzyMouse(msg)
	case overlayGrep:
		return m.handleGrepMouse(msg)
	case overlayOpCommands:
		return m.handleOpMouse(msg)
	default:
		// Overlays own their own navigation.
		m.drag = mouseDrag{}
		return m, nil
	}
	switch msg := msg.(type) {
	case tea.MouseMotionMsg, tea.MouseReleaseMsg:
		return m.handleMouseDrag(msg), nil
	case tea.MouseClickMsg:
		m.drag = mouseDrag{} // a new press ends a drag whose release never came
		mo := msg.Mouse()
		if _, onNote := m.lineNoteHit(mo.X, mo.Y); onNote {
			return m, nil // the box covers the code under it: no cursor jump there
		}
		if box, onNote := m.reviewNoteHit(mo.X, mo.Y); onNote {
			if mo.Button == tea.MouseLeft {
				if m.reviewNoteBackToAgentHit(box, mo.X, mo.Y) {
					if target, ok := m.activeReviewRexTarget(); ok {
						return m.backToAgentFromReview(target)
					}
				}
				return m.reviewNoteClick(), nil
			}
			return m, nil
		}
		switch mo.Button {
		case tea.MouseLeft, tea.MouseRight:
			ctrl := mo.Mod.Contains(tea.ModCtrl)
			// Bare right-click opens the clear-tabs confirm on the tab strip
			// and is otherwise ignored. Ctrl+right-click falls through as a
			// safety net for terminals that map physical Ctrl+click to the
			// right button while still forwarding the Ctrl modifier.
			if mo.Button == tea.MouseRight && !ctrl {
				if next, handled := m.handleTabStripRightClick(mo.X, mo.Y); handled {
					return next, nil
				}
				return m, nil
			}
			if mo.Y == 0 && mo.Button == tea.MouseLeft && m.headerAgentLabelHit(mo.X) {
				return m.openWorkingAgentEditReview()
			}
			if mo.Button == tea.MouseLeft {
				if next, handled := m.handleStatusBarClick(mo.X, mo.Y); handled {
					return next, nil
				}
			}
			if next, handled := m.handleTabStripClick(mo.X, mo.Y); handled {
				return next, nil
			}
			if next, handled := m.handleSidebarClick(mo.X, mo.Y); handled {
				return next, nil
			}
			if m.mode == modeDiff {
				next, hit := m.handleDiffClick(mo.X, mo.Y)
				if hit && ctrl {
					return next.diffJumpToReference() // Ctrl+click = jump to definition
				}
				return next, nil
			}
			if m.mode == modeReview {
				if mo.Button == tea.MouseLeft {
					if m.outsideLogLinkHit(mo.X, mo.Y) {
						return m.toggleOutsideLogPanel()
					}
					if m.outsideEdits.panel.open && m.threadsPanelWidth() > 0 && mo.X >= m.sidebarWidth()+m.mainPaneWidth() {
						return m, nil
					}
					if next, cmd, handled := m.handleThreadsPanelClick(mo.X, mo.Y); handled {
						return next, cmd
					}
				}
				next, hit := m.handleReviewClick(mo.X, mo.Y)
				if hit && mo.Button == tea.MouseLeft {
					next = next.armDrag(modeReview)
				}
				return next, nil
			}
			if m.mode == modeExternalHistory && mo.X >= m.sidebarWidth() {
				m.externalHistory.detailFocused = len(m.externalHistory.records) > 0
				return m, nil
			}
			if m.mode == modeBlame {
				next, hit := m.handleBlameClick(mo.X, mo.Y)
				if hit && ctrl {
					return next.blameJumpToReference() // Ctrl+click = jump to definition
				}
				return next, nil
			}
			if m.mode == modeConflict {
				// Plain cursor placement only (no Ctrl+click jump): the click
				// math is edit mode's, plus a popup realign for the new line.
				next, hit := m.handleEditClick(mo.X, mo.Y)
				if hit {
					next = next.editEdgePageFlip()
				}
				return next.syncConflictChoice(), nil
			}
			next, hit := m.handleEditClick(mo.X, mo.Y)
			if hit && ctrl {
				return next.editEdgePageFlip().jumpToReference() // Ctrl+click = jump to definition
			}
			if hit {
				next = next.armDrag(modeEdit)
			}
			return next, nil
		}
	case tea.MouseWheelMsg:
		mo := msg.Mouse()
		if box, onNote := m.lineNoteHit(mo.X, mo.Y); onNote {
			switch mo.Button {
			case tea.MouseWheelUp:
				return m.scrollLineNote(box, -wheelScrollLines), nil
			case tea.MouseWheelDown:
				return m.scrollLineNote(box, wheelScrollLines), nil
			}
		}
		if box, onNote := m.reviewNoteHit(mo.X, mo.Y); onNote {
			switch mo.Button {
			case tea.MouseWheelUp:
				return m.scrollReviewNote(box, -wheelScrollLines), nil
			case tea.MouseWheelDown:
				return m.scrollReviewNote(box, wheelScrollLines), nil
			}
		}
		switch mo.Button {
		case tea.MouseWheelUp:
			return m.wheelScroll(-1), nil
		case tea.MouseWheelDown:
			return m.wheelScroll(1), nil
		}
	}
	return m, nil
}

// handleFuzzyMouse gives the fuzzy overlay (Ctrl+P / Ctrl+U / Ctrl+W / review
// finder) left-click jump on visible rows and mouse-wheel list scrolling.
func (m Model) handleFuzzyMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	m.drag = mouseDrag{}
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		mo := msg.Mouse()
		if mo.Button != tea.MouseLeft {
			return m, nil
		}
		if idx, ok := m.fuzzyOverlayRowAt(mo.X, mo.Y); ok {
			m.fuzzyIndex = idx
			return m.confirmFuzzySelection()
		}
	case tea.MouseWheelMsg:
		switch msg.Mouse().Button {
		case tea.MouseWheelUp:
			m.fuzzyIndex = max(0, m.fuzzyIndex-1)
		case tea.MouseWheelDown:
			m.fuzzyIndex = min(max(0, len(m.fuzzyMatches)-1), m.fuzzyIndex+1)
		}
	}
	return m, nil
}

// handleGrepMouse gives the Ctrl+G overlay left-click jump on visible result
// rows (landing on the matched line and column) and mouse-wheel scrolling.
func (m Model) handleGrepMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	m.drag = mouseDrag{}
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		mo := msg.Mouse()
		if mo.Button != tea.MouseLeft {
			return m, nil
		}
		if idx, ok := m.grepOverlayRowAt(mo.X, mo.Y); ok {
			m.grep.index = idx
			return m.confirmGrepSelection(), nil
		}
	case tea.MouseWheelMsg:
		switch msg.Mouse().Button {
		case tea.MouseWheelUp:
			m.grep.index = max(0, m.grep.index-1)
			return m.refreshGrepPreview()
		case tea.MouseWheelDown:
			m.grep.index = min(max(0, len(m.grep.results)-1), m.grep.index+1)
			return m.refreshGrepPreview()
		}
	}
	return m, nil
}

// handleEditClick moves the edit cursor to a clicked position in the file pane.
// hit=false when the click misses the file content area (or we're not in edit
// mode), so callers can tell a real landing from a no-op.
//
// The window stays where it was rendered (rowCursor.pressedAt); the click's
// edge paging (editEdgePageFlip) is the caller's — on release in edit mode,
// so a drag that starts on an edge row is not yanked.
func (m Model) handleEditClick(x, y int) (Model, bool) {
	if (m.mode != modeEdit && m.mode != modeConflict) || m.openFile == nil {
		return m, false
	}
	line, col, ok := m.editClickTarget(x, y)
	if !ok {
		return m, false
	}
	if line != m.edit.cy {
		m = m.flushBurst() // undo boundary on line change, like moveEditCursor
	}
	m.fileScrollY = m.editRowCursor().pressedAt(line, col, m.editRowSpan()).scrollY
	m.edit.clearSelection()
	m.edit.cy, m.edit.cx = line, col
	m.edit.clampCursor()
	return m.sigCheckCursor(), true
}

// editEdgePageFlip is rowCursor.edgePageFlip for the edit view.
func (m Model) editEdgePageFlip() Model {
	m.fileScrollY = m.editRowCursor().edgePageFlip(m.editRowSpan()).scrollY
	return m
}

// mouseDrag is a left press held in a view that selects with the mouse
// (edit, review): the view it went down in, the position it pressed (the
// selection's anchor), the last position the pointer reached, and whether
// it moved at all — a press released where it went down is a click.
type mouseDrag struct {
	active bool
	view   mode
	anchor textPosition
	last   textPosition
	moved  bool
}

// armDrag starts a drag at the view's cursor, where the press just put it.
func (m Model) armDrag(view mode) Model {
	anchor := m.review.position.textPosition()
	if view == modeEdit {
		anchor = m.edit.cursorPosition()
	}
	m.drag = mouseDrag{active: true, view: view, anchor: anchor, last: anchor}
	return m
}

// handleMouseDrag drives an armed drag: motion selects from the press to the
// pointer, release ends the drag and keeps the selection — nothing is
// copied. A release that never moved finishes the click with its edge
// paging. Motion and release with no armed drag are ignored.
func (m Model) handleMouseDrag(msg tea.MouseMsg) Model {
	if !m.drag.active {
		return m
	}
	if m.mode != m.drag.view {
		m.drag = mouseDrag{} // the view changed under the press
		return m
	}
	mo := msg.Mouse()
	if _, released := msg.(tea.MouseReleaseMsg); released {
		drag := m.drag
		m.drag = mouseDrag{}
		if drag.moved {
			return m
		}
		if drag.view == modeEdit {
			return m.editEdgePageFlip()
		}
		m.review.position = m.review.position.edgePageFlip(m.reviewSpan())
		return m
	}
	cursor, ok := m.dragCell(mo.X, mo.Y)
	if !ok || cursor == m.drag.last {
		return m
	}
	m.drag.last, m.drag.moved = cursor, true
	return m.withDragSelection(cursor)
}

// dragCell is the drag view's position under a cell, clamped onto its rows
// so the selection keeps following a pointer that left the pane.
func (m Model) dragCell(x, y int) (textPosition, bool) {
	if m.drag.view == modeEdit {
		if m.openFile == nil {
			return textPosition{}, false
		}
		row, column, _ := m.rowViewCellPosition(x, y, m.editRowCursor(), m.editRowSpan(), m.editGutterWidth(), m.tabRows())
		return textPosition{row: row, column: column}, true
	}
	file, ok := m.selectedReviewFile()
	if !ok {
		return textPosition{}, false
	}
	span := m.reviewSpanFor(file)
	if span.total == 0 {
		return textPosition{}, false
	}
	row, column, _ := m.rowViewCellPosition(x, y, m.review.position, span, diffGutterWidth(file.document, span.height), 1)
	return textPosition{row: row, column: column}, true
}

// withDragSelection moves the drag view's cursor to cursor, the selection
// running from the press to it. The window stays put while the cursor is in
// it and follows it a row at a time past an edge.
func (m Model) withDragSelection(cursor textPosition) Model {
	if m.drag.view == modeEdit {
		span := m.editRowSpan()
		top := m.editRowCursor().viewportTop(span)
		if cursor.row != m.edit.cy {
			m = m.flushBurst() // undo boundary on line change, like moveEditCursor
		}
		m.edit.selectTo(m.drag.anchor, cursor.row, cursor.column)
		m.fileScrollY = fileViewportTop(m.edit.cy, top, span.height, span.total)
		return m.sigCheckCursor()
	}
	span := m.reviewSpan()
	position := m.review.position
	position.scrollY = position.viewportTop(span)
	position.row, position.column = cursor.row, cursor.column
	position.scrollY = position.viewportTop(span)
	m = m.pauseAutoDrive()
	m.review.position = position
	m.review.textSelection = draggedSelection(m.drag.anchor, cursor)
	return m
}

// rowViewClickTarget maps a terminal cell (x, y) to a row and rune column of
// a row view in the main pane; ok=false when the cell is off its rows (the
// chrome, the sidebar, the pane background below the last row).
func (m Model) rowViewClickTarget(x, y int, position rowCursor, span rowSpan, gutterWidth, topRows int) (int, int, bool) {
	row, column, inside := m.rowViewCellPosition(x, y, position, span, gutterWidth, topRows)
	return row, column, inside && span.total > 0
}

// rowViewCellPosition maps a terminal cell (x, y) to a row and rune column of
// a row view in the main pane, mirroring the renderers: the header and pane
// border, topRows lines (tab strip, view header) above the rows, the sidebar,
// a gutter of gutterWidth+3 columns, and the horizontal window, which applies
// only to the cursor's row. A cell off the rows is clamped onto them — above
// the pane to the row above the window, below it to the row below (the last
// row's end past the end), the gutter to column 0, past a row's end to its
// end — with inside false, so a drag keeps selecting while the pointer
// leaves the pane.
func (m Model) rowViewCellPosition(x, y int, position rowCursor, span rowSpan, gutterWidth, topRows int) (row, column int, inside bool) {
	if span.total == 0 {
		return 0, 0, false
	}
	inside = true
	top := position.viewportTop(span)
	switch paneRow := y - 2 - topRows; {
	case paneRow < 0:
		row, inside = top-1, false
	case paneRow >= span.height:
		row, inside = top+span.height, false
	default:
		row = top + paneRow
	}
	pastEnd := row >= span.total
	if pastEnd {
		inside = false // pane background below the last row
	}
	row = input.Clamp(row, 0, span.total-1)

	mainWidth := m.mainPaneWidth()
	paneCol := x - (m.sidebarWidth() + 1)
	if paneCol < 0 || paneCol >= mainWidth-2 {
		inside = false
	}
	if span.rowWidth == nil {
		return row, 0, inside
	}
	width := span.rowWidth(row)
	if pastEnd {
		return row, width, inside
	}
	contentCol := max(0, paneCol-(gutterWidth+3)) // gutter → column 0

	off := 0
	if row == position.row {
		contentWidth := max(1, (mainWidth-4)-gutterWidth-3)
		if at := input.Clamp(position.column, 0, width); at >= contentWidth {
			off = at - contentWidth + 1
		}
	}
	return row, input.Clamp(off+contentCol, 0, width), inside
}

// pressedAt moves the cursor to a pressed row and column with the window
// frozen where it was rendered, so a press never drags the view along.
func (c rowCursor) pressedAt(row, column int, span rowSpan) rowCursor {
	c.scrollY = c.viewportTop(span)
	c.row, c.column = row, column
	return c
}

// edgePageFlip is a click's paging: clicking the top visible row pages up
// (that row re-renders at the bottom), the bottom visible row pages down (it
// re-renders at the top).
func (c rowCursor) edgePageFlip(span rowSpan) rowCursor {
	top := c.viewportTop(span)
	bottom := min(top+span.height-1, span.total-1)
	switch {
	case c.row == top && top > 0:
		c.scrollY = max(0, c.row-span.height+1)
	case c.row == bottom && bottom < span.total-1:
		c.scrollY = c.row
	}
	return c
}

// clickedAt is a click that cannot become a drag (diff, blame): pressedAt,
// then its edge paging at once.
func (c rowCursor) clickedAt(row, column int, span rowSpan) rowCursor {
	return c.pressedAt(row, column, span).edgePageFlip(span)
}

// handleDiffClick moves the review cursor to a clicked diff row.
func (m Model) handleDiffClick(x, y int) (Model, bool) {
	if m.mode != modeDiff || m.openFile == nil {
		return m, false
	}
	span := m.diffSpan()
	gutterWidth := diffGutterWidth(m.liveDiffDocument(), span.height)
	row, column, ok := m.rowViewClickTarget(x, y, m.diffPosition, span, gutterWidth, m.tabRows())
	if !ok {
		return m, false
	}
	m.diffPosition = m.diffPosition.clickedAt(row, column, span)
	return m, true
}

// handleBlameClick moves the blame cursor to a clicked row; the gutter is the
// author+date annotation instead of line numbers.
func (m Model) handleBlameClick(x, y int) (Model, bool) {
	if m.mode != modeBlame || m.openFile == nil {
		return m, false
	}
	span := m.blameSpan()
	row, column, ok := m.rowViewClickTarget(x, y, m.blamePosition, span, m.blameGutterWidth(), m.tabRows())
	if !ok {
		return m, false
	}
	m.blamePosition = m.blamePosition.clickedAt(row, column, span)
	return m, true
}

// wheelScroll handles a vertical wheel notch (dir = -1 up, +1 down). In edit
// and diff-review modes it moves the cursor (the viewport follows via
// fileViewportTop); in the query/command file view it nudges the scroll
// offset. Other modes are inert.
func (m Model) wheelScroll(dir int) Model {
	switch {
	case m.mode == modeEdit && m.openFile != nil:
		return m.moveEditCursor(0, dir*wheelScrollLines)
	case m.mode == modeDiff && m.openFile != nil:
		m.diffPosition = m.diffPosition.moved(dir*wheelScrollLines, m.diffSpan())
	case m.mode == modeBlame && m.openFile != nil:
		m.blamePosition = m.blamePosition.moved(dir*wheelScrollLines, m.blameSpan())
	case (m.mode == modeOpenAPI || m.mode == modeGraphQL) && m.openFile != nil:
		m.preview.position = m.preview.position.moved(dir*wheelScrollLines, m.previewSpan())
		return m.syncPreviewSel()
	case m.mode == modeReview && m.outsideEdits.panel.open:
		return m.scrollOutsideLogPanel(-dir * wheelScrollLines)
	case m.mode == modeReview:
		m = m.pauseAutoDrive()
		m.review.position = m.review.position.moved(dir*wheelScrollLines, m.reviewSpan())
	case m.mode == modeExternalHistory && m.externalHistory.detailFocused:
		m.externalHistory.detail = m.externalHistory.detail.scrolledBy(dir*wheelScrollLines, m.externalDetailSpan())
	case m.mode == modeExternalHistory:
		m = m.moveExternalSelection(dir)
	case m.mode == modeConflict && m.openFile != nil:
		return m.moveConflictCursor(0, dir*wheelScrollLines)
	case (m.mode == modeQuery || m.mode == modeCommand) && m.openFile != nil:
		m.fileScrollY = input.Clamp(m.fileScrollY+dir*wheelScrollLines, 0, max(0, len(m.fileLines)-1))
	}
	return m
}

// handleSidebarClick resolves a click to a sidebar row and activates it.
// A miss (including modes that draw the file tree but do not act on it)
// falls through so the main pane can handle the click.
func (m Model) handleSidebarClick(x, y int) (Model, bool) {
	rowIndex, ok := m.sidebarListClickIndex(x, y)
	if !ok {
		return m, false
	}
	return m.activateSidebarRow(rowIndex)
}

func (m Model) isTabStripCell(x, y int) bool {
	if !m.tabStripVisible() || y != 2 {
		return false
	}
	paneColumn := x - (m.sidebarWidth() + 1)
	return paneColumn >= 0 && paneColumn < m.mainPaneWidth()-2
}

// tabClickTarget maps a cell on the tab-strip row to a tab index, mirroring
// renderTabStrip via tabStripWindow: strip row y=2, cells left to right from
// the window start; the trailing fill and never-drawn overflow are misses.
func (m Model) tabClickTarget(x, y int) (int, bool) {
	if !m.isTabStripCell(x, y) {
		return 0, false
	}
	width := m.mainPaneWidth() - 4
	col := x - (m.sidebarWidth() + 1)
	if col < 0 || col >= width {
		return 0, false
	}
	start, widths := m.tabStripWindow(width)
	used := 0
	for i := start; i < len(m.tabs); i++ {
		if used+widths[i] > width {
			break
		}
		if col < used+widths[i] {
			return i, true
		}
		used += widths[i]
	}
	return 0, false
}

// handleTabStripClick switches to a clicked tab. activateTab stashes the
// outgoing buffer's draft and restores the incoming one, so an unsaved tab
// stays red and its edits survive the switch.
func (m Model) handleTabStripClick(x, y int) (Model, bool) {
	i, ok := m.tabClickTarget(x, y)
	if !ok {
		return m, false
	}
	// Already editing the clicked tab: swallow the click rather than churn
	// through a stash/restore round trip (and a redundant LSP DidOpen).
	if i == m.tabActive && m.tabs[i] == m.openRel && m.mode == modeEdit {
		return m, true
	}
	return m.activateTab(i), true
}

func (m Model) handleTabStripRightClick(x, y int) (Model, bool) {
	if !m.isTabStripCell(x, y) {
		return m, false
	}
	return m.askClearOtherTabs(), true
}
