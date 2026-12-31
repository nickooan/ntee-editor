package app

import (
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"

	"github.com/nickooan/ntee-editor/internal/filetree"
	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/view"
)

// sidebarSegment is one styled run of a sidebar row. minimumWidth pads text
// before the next run (the outline badge column). The last run fills whatever
// width remains.
type sidebarSegment struct {
	text         string
	style        lipgloss.Style
	ends         runEnds
	minimumWidth int
}

// sidebarRow is one left-pane item. A selected row joins its segments and
// paints them with the selection bar; an unselected row keeps each segment's
// own style.
type sidebarRow struct {
	segments []sidebarSegment
}

// sidebarList is the left pane's content. selectedIndex is -1 when nothing
// is highlighted. Modes fill the rows; they do not scroll or draw the bar.
// A long list can set rowCount and rowAt instead of rows, so a frame builds
// only the rows it shows.
type sidebarList struct {
	rows          []sidebarRow
	rowCount      int
	rowAt         func(index int) sidebarRow
	selectedIndex int
}

func (list sidebarList) count() int {
	if list.rowAt != nil {
		return list.rowCount
	}
	return len(list.rows)
}

func (list sidebarList) row(index int) sidebarRow {
	if list.rowAt != nil {
		return list.rowAt(index)
	}
	return list.rows[index]
}

// sidebarWindowStart is the first visible row. A negative selectedIndex
// starts at 0; otherwise the selected row is centered. Click hit-testing
// uses this same window, so the painted row and the clicked row cannot drift.
func sidebarWindowStart(rowCount, height, selectedIndex int) int {
	if height < 1 || rowCount == 0 {
		return 0
	}
	maxScroll := max(0, rowCount-height)
	if selectedIndex < 0 {
		return 0
	}
	next := selectedIndex - max(1, height)/2
	return min(max(next, 0), maxScroll)
}

// renderSidebarList draws the visible window of a sidebar list.
func renderSidebarList(list sidebarList, width, height int) string {
	return strings.Join(renderSidebarRows(list, width, height), "\n")
}

// renderSidebarRows returns the visible rows of a sidebar list as a slice so
// composeFrame can lay them out without joining and re-splitting per frame.
func renderSidebarRows(list sidebarList, width, height int) []string {
	rowCount := list.count()
	if width < 1 || height < 1 || rowCount == 0 {
		return nil
	}
	start := sidebarWindowStart(rowCount, height, list.selectedIndex)
	end := min(start+height, rowCount)
	lines := make([]string, 0, end-start)
	for index := start; index < end; index++ {
		lines = append(lines, renderSidebarRow(list.row(index), width, index == list.selectedIndex))
	}
	return lines
}

func renderSidebarRow(row sidebarRow, width int, selected bool) string {
	if selected || len(row.segments) <= 1 {
		style := selectedEntryStyle
		var ends runEnds
		if selected {
			ends = cachedRunEnds.selectedEntry
		} else if len(row.segments) == 1 {
			style = row.segments[0].style
			ends = row.segments[0].ends
		}
		var text string
		if len(row.segments) == 1 && row.segments[0].minimumWidth <= 0 {
			text = row.segments[0].text
		} else {
			text = sidebarRowPlain(row)
		}
		chunk, _, taken := sliceRuneWindow(text, 0, width)
		pad := max(0, width-taken)
		if !strings.ContainsAny(chunk, "\t\n\r") {
			if !ends.ok {
				ends = styledRunEnds(style)
			}
			if ends.ok {
				var builder strings.Builder
				builder.Grow(len(ends.open) + len(chunk) + pad + len(ends.close))
				builder.WriteString(ends.open)
				builder.WriteString(chunk)
				writeSpaces(&builder, pad)
				builder.WriteString(ends.close)
				return builder.String()
			}
		}
		return renderStyledRun(style, padTo(chunk, width))
	}
	var built strings.Builder
	built.Grow(width + len(row.segments)*32)
	used := 0
	for index, segment := range row.segments {
		text := sidebarSegmentText(segment)
		if index == len(row.segments)-1 {
			remaining := width - used
			if remaining <= 0 {
				break
			}
			chunk, _, taken := sliceRuneWindow(text, 0, remaining)
			pad := max(0, remaining-taken)
			if !strings.ContainsAny(chunk, "\t\n\r") {
				ends := segment.ends
				if !ends.ok {
					ends = styledRunEnds(segment.style)
				}
				if ends.ok {
					built.WriteString(ends.open)
					built.WriteString(chunk)
					writeSpaces(&built, pad)
					built.WriteString(ends.close)
					break
				}
			}
			writeStyledRun(&built, segment.style, padTo(chunk, remaining))
			break
		}
		if used >= width {
			break
		}
		room := width - used
		chunk, _, taken := sliceRuneWindow(text, 0, room)
		writeStyledRun(&built, segment.style, chunk)
		used += taken
	}
	return built.String()
}

func sidebarRowPlain(row sidebarRow) string {
	var built strings.Builder
	for _, segment := range row.segments {
		built.WriteString(sidebarSegmentText(segment))
	}
	return built.String()
}

func sidebarSegmentText(segment sidebarSegment) string {
	if segment.minimumWidth > 0 {
		return padTo(segment.text, segment.minimumWidth)
	}
	return segment.text
}

// sidebarListForMode is the left pane for the current mode: the inspection
// menu, a document outline, or the file tree. width is the inner pane width
// the file-tree labels are fitted to.
func (m Model) sidebarListForMode(width int) sidebarList {
	switch m.mode {
	case modeInspect:
		return m.inspectSidebarList()
	case modeOpenAPI, modeGraphQL:
		return m.previewSidebarList()
	case modeReview:
		return m.reviewSidebarList()
	case modeExternalHistory:
		return m.externalHistorySidebarList()
	default:
		return m.fileTreeSidebarList(width)
	}
}

func (m Model) fileTreeSidebarList(width int) sidebarList {
	entries := m.treeEntries()
	if len(entries) == 0 {
		return sidebarList{
			rows:          []sidebarRow{{segments: []sidebarSegment{{text: "(empty)", style: baseStyle}}}},
			selectedIndex: -1,
		}
	}
	// Capture only the fields needed by rowAt so the closure does not escape
	// the entire ~5 KB Model struct to the heap on every frame.
	openRel := m.openRel
	stagedFiles := m.agentEdits.stagedFiles
	rowAt := func(index int) sidebarRow {
		entry := entries[index]
		label := filetree.FormatFileTreeEntryLabel(entry, width)
		style, ends := fileTreeEntryStyleAndEndsFor(entry, openRel)
		if file, staged := stagedFiles[entry.RelativePath]; staged && entry.Type != "directory" {
			return stagedFileTreeRow(label, entry.Depth, style, ends, file.stale)
		}
		return sidebarRow{segments: []sidebarSegment{{text: label, style: style, ends: ends}}}
	}
	return sidebarList{rowCount: len(entries), rowAt: rowAt, selectedIndex: m.highlightedEntryIndex(entries)}
}

// stagedFileTreeRow puts the staged mark in a file row's marker column
// (two spaces for a file, after the indent).
func stagedFileTreeRow(label string, depth int, style lipgloss.Style, ends runEnds, stale bool) sidebarRow {
	markStyle := stagedFileMarkStyle
	if stale {
		markStyle = staleStagedFileMarkStyle
	}
	runes := []rune(label)
	markAt := 2 * depth
	if len(runes) < markAt+2 {
		return sidebarRow{segments: []sidebarSegment{{text: label, style: style, ends: ends}}}
	}
	return sidebarRow{segments: []sidebarSegment{
		{text: string(runes[:markAt]), style: style, ends: ends},
		{text: "✎ ", style: markStyle},
		{text: string(runes[markAt+2:]), style: style, ends: ends},
	}}
}

func (m Model) fileTreeEntryStyle(entry filetree.FileTreeEntry) lipgloss.Style {
	return fileTreeEntryStyleFor(entry, m.openRel)
}

func fileTreeEntryStyleFor(entry filetree.FileTreeEntry, openRel string) lipgloss.Style {
	style, _ := fileTreeEntryStyleAndEndsFor(entry, openRel)
	return style
}

func fileTreeEntryStyleAndEndsFor(entry filetree.FileTreeEntry, openRel string) (lipgloss.Style, runEnds) {
	switch {
	// Uncommitted outranks the open-file green: "yellow instead of green"
	// is the signal that the open file has unsaved-to-git work.
	case entry.Uncommitted && entry.Type == "directory":
		return uncommittedDirStyle, cachedRunEnds.uncommittedDir
	case entry.Uncommitted:
		return uncommittedFileStyle, cachedRunEnds.uncommittedFile
	case entry.RelativePath == openRel && openRel != "":
		return openFileStyle, cachedRunEnds.openFile
	case entry.Dimmed:
		return ignoredFileStyle, cachedRunEnds.ignoredFile
	case entry.Type == "directory":
		return dirStyle, cachedRunEnds.dir
	default:
		return fileStyle, cachedRunEnds.file
	}
}

func (m Model) inspectSidebarList() sidebarList {
	rows := make([]sidebarRow, len(inspectMenuItems))
	for index, item := range inspectMenuItems {
		rows[index] = sidebarRow{segments: []sidebarSegment{{text: " " + item, style: dirStyle}}}
	}
	return sidebarList{rows: rows, selectedIndex: m.inspectMenu}
}

func (m Model) previewSidebarList() sidebarList {
	outline := m.preview.outline
	if len(outline) == 0 {
		return sidebarList{rows: []sidebarRow{sidebarHeaderRow("outline")}, selectedIndex: -1}
	}
	kind := m.previewDesc()
	rows := make([]sidebarRow, len(outline))
	for index, entry := range outline {
		if entry.Depth == 0 {
			rows[index] = sidebarHeaderRow(entry.Label)
			continue
		}
		rows[index] = sidebarBadgeRow("  ", entry.Badge, kind.badgeW, entry.Color, entry.Tail, fileStyle)
	}
	return sidebarList{rows: rows, selectedIndex: m.preview.selection.index}
}

// sidebarHeaderRow is a group header of a two-pane view's left list (an
// outline section, a review repo).
func sidebarHeaderRow(label string) sidebarRow {
	return sidebarRow{segments: []sidebarSegment{{text: " " + label, style: dirStyle}}}
}

// sidebarBadgeRow is an entry of a two-pane view's left list: prefix (a
// tree indent), a bold colored badge padded to columnWidth — callers size it
// to leave a gap after their widest badge — then the tail filling the rest.
func sidebarBadgeRow(prefix, badge string, columnWidth int, color, tail string, tailStyle lipgloss.Style) sidebarRow {
	badgeStyle := segStyleFor(view.HighlightSegment{Color: color, Bold: true})
	return sidebarRow{segments: []sidebarSegment{
		{text: prefix + padTo(badge, columnWidth), style: badgeStyle, minimumWidth: utf8.RuneCountInString(prefix) + columnWidth},
		{text: tail, style: tailStyle},
	}}
}

// listSelection is the highlighted row of a two-pane view's left list — the
// preview outline, the review file list, the message history.
type listSelection struct {
	index int
}

// moved moves the selection by dy within count rows (inert when empty).
func (s listSelection) moved(dy, count int) listSelection {
	if count > 0 {
		s.index = input.Clamp(s.index+dy, 0, count-1)
	}
	return s
}

// sidebarListClickIndex maps a terminal cell to a row of the current sidebar
// list. Rows start at y=2 (header plus the pane's top border) with no
// tab-strip offset — the strip lives in the main pane only — and inner
// columns 1..sidebarWidth-2.
func (m Model) sidebarListClickIndex(x, y int) (int, bool) {
	if x < 1 || x > m.sidebarWidth()-2 {
		return 0, false
	}
	row := y - 2
	height := m.sidebarInnerHeight()
	if row < 0 || row >= height {
		return 0, false
	}
	list := m.sidebarListForMode(m.sidebarWidth() - 4)
	index := sidebarWindowStart(list.count(), height, list.selectedIndex) + row
	if index < 0 || index >= list.count() {
		return 0, false
	}
	return index, true
}

// activateSidebarRow applies a click on a sidebar row. Query and edit open or
// expand the file-tree entry. Inspection selects that menu row. A document
// preview jumps to the outline entry. Other modes draw the file tree but
// leave the click untouched.
func (m Model) activateSidebarRow(rowIndex int) (Model, bool) {
	switch m.mode {
	case modeInspect:
		if rowIndex < 0 || rowIndex >= len(inspectMenuItems) {
			return m, false
		}
		m.inspectMenu = rowIndex
		// A click is a focus change: an open table edit is discarded like Esc.
		m.opTable.focused, m.opTable.editing, m.opTable.confirmDelete = false, false, ""
		m.stylePicker.focused = false
		m.lspPicker = lspPickerState{}
		m.keybindPicker = keybindPickerState{}
		m.codeStylePicker = codeStylePickerState{}
		m.externalPicker = externalPickerState{}
		return m, true
	case modeOpenAPI, modeGraphQL:
		if rowIndex < 0 || rowIndex >= len(m.preview.outline) {
			return m, false
		}
		m.preview.selection.index = rowIndex
		return m.jumpPreviewOutline(), true
	case modeReview:
		return m.activateReviewRow(rowIndex)
	case modeExternalHistory:
		return m.activateExternalHistoryRow(rowIndex)
	case modeQuery, modeEdit:
		return m.activateFileTreeRow(rowIndex)
	default:
		return m, false
	}
}

// activateFileTreeRow opens a clicked file or expands a clicked directory,
// mirroring submitQuery's two branches — except that a click is not typing,
// so the directory case keeps the completion popup hidden.
func (m Model) activateFileTreeRow(rowIndex int) (Model, bool) {
	entries := m.treeEntries()
	if rowIndex < 0 || rowIndex >= len(entries) {
		return m, false
	}
	entry := entries[rowIndex]
	m.commandPreview = ""
	m.keyboardSelectedCommand = ""
	m.inputSuggestIndex = 0

	if entry.Type == "directory" {
		if m.mode == modeEdit {
			// Leaving edit mode by mouse keeps the unsaved work (unlike Esc,
			// which deliberately discards): stash exactly like a tab switch.
			m = m.recordCursor()
			m = m.flushBurst()
			m = m.stashDraftIfDirty()
			m = m.closeCompletion()
			m = m.sigUnpin()
			m.jumpStack = nil
			m.mode = modeQuery
			m = m.refreshFileHighlights()
		}
		m.selectedCommand = entry.CommandValue
		m.command = entry.CommandValue
		m.qCursor = len([]rune(m.command))
		m.suppressQuerySuggestions = true
		return m, true
	}

	m.suppressQuerySuggestions = false
	m.command, m.qCursor = "", 0
	if m.mode == modeEdit {
		m = m.closeCompletion()
	}
	return m.openFileAt(entry.RelativePath), true
}
