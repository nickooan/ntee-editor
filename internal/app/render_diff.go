package app

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"

	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/keymap"
	"github.com/nickooan/ntee-editor/internal/view"
)

// renderDiff draws the diff review view: the edit buffer vs the git base,
// reusing the edit session's highlight cache, with a session step's box on
// its line.
func (m Model) renderDiff(width, height int) string {
	if m.diffLoading {
		return baseStyle.Render("computing diff…")
	}
	body := renderDiffDocument(m.liveDiffDocument(), m.diffPosition, diffSearchOverlay{}, diffRowMarks{}, diffMotionFrame{}, width, height, m.tabWidthFor(m.openRel))
	if !m.lineNoteVisibleInDiff() {
		return body
	}
	anchorRow, cursorRow, gutterWidth, ok := m.diffNoteRows(height)
	if !ok {
		return body
	}
	rows := m.overlayLineNote(strings.Split(body, "\n"), anchorRow, cursorRow, gutterWidth, max(1, width-gutterWidth-3), height)
	return strings.Join(rows, "\n")
}

// diffSearchOverlay carries a document search's matches into the diff
// renderer: matched rows draw through renderSearchLine. Zero = no search.
type diffSearchOverlay struct {
	byLine  map[int][]view.LineMatch
	focused int
}

// renderDiffDocument draws a unified GitHub-style listing of a diff document.
// Gutter numbers are the new side's line numbers — they advance only past
// ctx/add rows; del rows show a blank red gutter. Only the visible window of
// rows is rendered, and ctx/add rows use the document's highlight cache.
// marks carries review mode's extras: rows holding a note or comment not on
// screen (a ◆ takes the +/- marker column) and the comment selection.
// motion draws a frame of a review file's change animation (see
// drawDiffMotionRows); the zero value draws the rows as is.
func renderDiffDocument(document diffDocument, position rowCursor, search diffSearchOverlay, marks diffRowMarks, motion diffMotionFrame, width, height, tabWidth int) string {
	total := len(document.rows)
	if total == 0 {
		return ""
	}

	// Same gutter formula as renderFile, keyed to the new side's line count
	// so the numbers align with what Esc returns to.
	gutterWidth := diffGutterWidth(document, height)
	contentWidth := max(1, width-gutterWidth-3)
	start := fileViewportTop(position.row, position.scrollY, height, total)
	var motionStyles diffMotionStyles
	if motion.active() {
		motionStyles = buildDiffMotionStyles(motion.progress, gutterWidth)
	}
	draw := func(i, glow int) string {
		return renderDiffRow(document, i, position, search, marks, motionStyles, glow, gutterWidth, contentWidth, tabWidth)
	}
	if motion.active() {
		return strings.Join(drawDiffMotionRows(document, position, motion, motionStyles, start, contentWidth, height, tabWidth, draw), "\n")
	}

	out := make([]string, 0, height)
	for i := start; i < start+height; i++ {
		if i >= total {
			out = append(out, "")
			continue
		}
		out = append(out, draw(i, 0))
	}
	return strings.Join(out, "\n")
}

// diffMotionStyles precomputes the per-frame blended glow and ghost styles once
// so drawDiffMotionRows doesn't parse hex strings or build lipgloss.Style values
// on every visible row of a 30ms animation tick.
type diffMotionStyles struct {
	active       bool
	ghostPrefix  string
	ghostText    lipgloss.Style
	addGlowHex   string
	addGlowStyle lipgloss.Style
	delGlowHex   string
	delGlowStyle lipgloss.Style
	ctxGlowHex   string
	ctxGlowStyle lipgloss.Style
}

func buildDiffMotionStyles(progress float64, gutterWidth int) diffMotionStyles {
	eased := easeOut(progress)
	ghostBg := lipgloss.Color(blendHex(hexDiffDelBg, hexBg, eased))
	ghostGutter := lipgloss.NewStyle().Foreground(colGutter).Background(ghostBg)
	ghostMark := diffGhostMarkStyle.Background(ghostBg)
	ghostPrefix := renderStyledRun(ghostGutter, pad("", gutterWidth)) +
		renderStyledRun(ghostMark, "×") +
		renderStyledRun(ghostGutter, "│ ")

	addHex := blendHex(hexDiffAddGlow, hexDiffAddBg, eased)
	delHex := blendHex(hexDiffDelGlow, hexDiffDelBg, eased)
	ctxHex := blendHex(hexCtxGlow, hexBg, eased)
	return diffMotionStyles{
		active:       true,
		ghostPrefix:  ghostPrefix,
		ghostText:    lipgloss.NewStyle().Foreground(colComment).Strikethrough(true).Background(ghostBg),
		addGlowHex:   addHex,
		addGlowStyle: diffAddTextStyle.Background(lipgloss.Color(addHex)),
		delGlowHex:   delHex,
		delGlowStyle: diffDelTextStyle.Background(lipgloss.Color(delHex)),
		ctxGlowHex:   ctxHex,
		ctxGlowStyle: baseStyle.Background(lipgloss.Color(ctxHex)),
	}
}

// drawDiffMotionRows draws one animation frame of the window from start:
// an inserted block grows a row at a time, paced to what fits the window
// (so a big add is as quick as a small one), with later rows moving up into
// the room it has not taken yet; a removed block collapses from up to
// maxGhostRows rows; new and recolored rows glow and fade to their color.
// The cursor's row always shows.
func drawDiffMotionRows(document diffDocument, position rowCursor, motion diffMotionFrame, motionStyles diffMotionStyles, start, contentWidth, height, tabWidth int, draw func(i, glow int) string) []string {
	rows, total := motion.rows, len(document.rows)
	eased := easeOut(motion.progress)
	inserted := func(i int) bool { return i < len(rows.inserted) && rows.inserted[i] }
	out := make([]string, 0, height)
	blockStart, blockEnd, visible := -1, -1, 0
	for i := start; len(out) < height && i <= total; i++ {
		if ghosts := rows.ghosts[i]; len(ghosts) > 0 {
			shown := int(math.Ceil((1 - eased) * float64(min(len(ghosts), maxGhostRows))))
			for _, text := range ghosts[:shown] {
				if len(out) == height {
					break
				}
				out = append(out, renderGhostRow(text, motionStyles, contentWidth, tabWidth))
			}
		}
		if i == total || len(out) == height {
			break
		}
		if !inserted(i) {
			blockStart = -1
			glow := 0
			if i < len(rows.recolored) && rows.recolored[i] {
				glow = 1
			}
			out = append(out, draw(i, glow))
			continue
		}
		if blockStart < 0 {
			blockStart, blockEnd = i, i
			for blockEnd < total && blockEnd-blockStart < height && inserted(blockEnd) {
				blockEnd++
			}
			visible = max(1, int(math.Ceil(eased*float64(blockEnd-blockStart))))
		}
		if i-blockStart < visible || i == position.row {
			out = append(out, draw(i, 1))
		}
	}
	for len(out) < height {
		out = append(out, "")
	}
	return out
}

var diffGhostMarkStyle lipgloss.Style

func rebuildDiffStyles() {
	diffGhostMarkStyle = lipgloss.NewStyle().Foreground(colRed).Bold(true)
}

// renderGhostRow draws a row the newest load removed, while it collapses
// out: struck through, its red fading into the editor background.
func renderGhostRow(text string, motionStyles diffMotionStyles, contentWidth, tabWidth int) string {
	return motionStyles.ghostPrefix + plainWindowStyled(text, 0, contentWidth, motionStyles.ghostText, tabWidth)
}

// Glow backgrounds a new or recolored row starts from before it fades to
// its own (add / del / context) color.
// Set from the active uiPalette (theme.go).
var hexDiffAddGlow, hexDiffDelGlow, hexCtxGlow string

// renderDiffRow draws row i of a diff document. glow > 0 lights the row's
// background for the motion frame, fading to its resting color.
func renderDiffRow(document diffDocument, i int, position rowCursor, search diffSearchOverlay, marks diffRowMarks, motionStyles diffMotionStyles, glow, gutterWidth, contentWidth, tabWidth int) string {
	row := document.rows[i]
	text := document.rowText(i)
	noteMark := marks.notes[i]

	// The +/- marker sits in the spacer column after the number ("117+│ "),
	// keeping the gutter exactly gutterWidth+3 columns like renderFile.
	var number string
	switch row.kind {
	case diffAdd:
		mark := renderStyledRun(diffMarkAddStyle, "+")
		if noteMark != diffNoteMarkNone {
			mark = renderStyledRun(noteMarkStyle(noteMark).Background(colDiffAddBg), "◆")
		}
		number = renderStyledRun(diffGutterAddStyle, pad(strconv.Itoa(row.bufLine+1), gutterWidth)) + mark + renderStyledRun(diffGutterAddStyle, "│ ")
	case diffDel:
		mark := renderStyledRun(diffMarkDelStyle, "-")
		if noteMark != diffNoteMarkNone {
			mark = renderStyledRun(noteMarkStyle(noteMark).Background(colDiffDelBg), "◆")
		}
		number = renderStyledRun(diffGutterDelStyle, pad("", gutterWidth)) + mark + renderStyledRun(diffGutterDelStyle, "│ ")
	default:
		if noteMark != diffNoteMarkNone {
			number = renderStyledRun(gutterStyle, pad(strconv.Itoa(row.bufLine+1), gutterWidth)) + renderStyledRun(noteMarkStyle(noteMark), "◆") + renderStyledRun(gutterStyle, "│ ")
		} else {
			number = renderStyledRun(gutterStyle, pad(strconv.Itoa(row.bufLine+1), gutterWidth)+" │ ")
		}
	}

	if selected, covered := renderSelectionRow(text, document.rowHighlights(i), i, position.textPosition(), marks.selection, diffRowBackground(row.kind), contentWidth, tabWidth); covered {
		return number + selected
	}
	if matches := search.byLine[i]; len(matches) > 0 {
		return number + renderSearchLine(text, document.rowHighlights(i), matches, nil, search.focused, 0, contentWidth, tabWidth)
	}
	if i == position.row {
		return number + renderDiffCursorLine(text, position.column, contentWidth, diffCursorRowStyle(row.kind), tabWidth)
	}
	background, style := hexBg, baseStyle
	switch row.kind {
	case diffAdd:
		background, style = hexDiffAddBg, diffAddTextStyle
	case diffDel:
		background, style = hexDiffDelBg, diffDelTextStyle
	}
	if glow > 0 && motionStyles.active {
		switch row.kind {
		case diffAdd:
			background, style = motionStyles.addGlowHex, motionStyles.addGlowStyle
		case diffDel:
			background, style = motionStyles.delGlowHex, motionStyles.delGlowStyle
		default:
			background, style = motionStyles.ctxGlowHex, motionStyles.ctxGlowStyle
		}
	}
	if row.kind == diffDel {
		return number + plainWindowStyled(text, 0, contentWidth, style, tabWidth)
	}
	return number + renderHighlightedLine(document.highlights, row.bufLine, text, contentWidth, background, style, tabWidth)
}

// diffRowMarks are review mode's marks over a diff: the gutter ◆ of notes
// and comments not on screen, and the selection (its moving end the
// review cursor).
type diffRowMarks struct {
	notes     map[int]diffNoteMark
	selection textSelection
}

// diffRowBackground is a diff row's resting fill, under the unselected
// part of a partly selected row.
func diffRowBackground(kind diffRowKind) rowBackground {
	switch kind {
	case diffAdd:
		return rowBackground{style: diffAddTextStyle, hex: hexDiffAddBg}
	case diffDel:
		return rowBackground{style: diffDelTextStyle, hex: hexDiffDelBg}
	}
	return plainRowBackground
}

// noteMarkStyle colors a gutter ◆: aqua for an agent's note, orange for a
// comment thread, gray for an outdated one.
func noteMarkStyle(mark diffNoteMark) lipgloss.Style {
	switch mark {
	case diffNoteMarkComment:
		return diffCommentMarkStyle
	case diffNoteMarkOutdated:
		return diffOutdatedMarkStyle
	}
	return diffNoteMarkStyle
}

// diffGutterWidth is the line-number column width of a diff document drawn
// in height rows — shared with click hit-testing so both agree.
func diffGutterWidth(document diffDocument, height int) int {
	return len(strconv.Itoa(max(len(document.lines), height)))
}

// renderDiffBufLine draws a buffer line from the edit session's highlight
// cache (valid in the views that sit on the live edit session and block
// edits), plain in the row's background otherwise.
func (m Model) renderDiffBufLine(bufLine int, text string, width int, bg string, style lipgloss.Style) string {
	return renderHighlightedLine(m.hlLines, bufLine, text, width, bg, style, m.tabWidthFor(m.openRel))
}

// renderHighlightedLine draws line bufLine from a highlight cache when it has
// a cached row, plain in the row's background otherwise.
func renderHighlightedLine(highlights [][]view.HighlightSegment, bufLine int, text string, width int, bg string, style lipgloss.Style, tabWidth int) string {
	if highlights != nil && bufLine >= 0 && bufLine < len(highlights) && highlights[bufLine] != nil {
		return renderSegmentsBg(highlights[bufLine], 0, width, bg, style, tabWidth)
	}
	return plainWindowStyled(text, 0, width, style, tabWidth)
}

// diffCursorRowStyle picks the cursor row's fill: changed rows keep their
// red/green tint (the review context must stay visible under the cursor);
// unchanged rows get the regular current-line highlight.
func diffCursorRowStyle(kind diffRowKind) lipgloss.Style {
	switch kind {
	case diffAdd:
		return diffAddTextStyle
	case diffDel:
		return diffDelTextStyle
	default:
		return cursorLineStyle
	}
}

// renderDiffCursorLine draws the review cursor's row: renderEditLine's
// horizontal-window walk, minus selections, with the row's diff background
// instead of an unconditional cursor-line repaint.
func renderDiffCursorLine(line string, cx, width int, lineStyle lipgloss.Style, tabWidth int) string {
	if width < 1 {
		width = 1
	}
	lineRunes := utf8.RuneCountInString(line)
	at := input.Clamp(cx, 0, lineRunes)

	off := 0
	if at >= width {
		off = at - width + 1 // keep the cursor at the right edge once past it
	}
	curCol := at - off
	chunk, _, taken := sliceRuneWindow(line, off, width)
	lineEnds := styledRunEnds(lineStyle)

	var builder strings.Builder
	builder.Grow(len(chunk) + width + 96)

	// Locate the byte range of curCol within chunk without decoding the whole line.
	curStartByte, curEndByte := len(chunk), len(chunk)
	if curCol < taken {
		if len(chunk) == taken {
			curStartByte, curEndByte = curCol, curCol+1
		} else {
			bytePos := 0
			for col := 0; col < curCol; col++ {
				_, size := utf8.DecodeRuneInString(chunk[bytePos:])
				bytePos += size
			}
			curStartByte = bytePos
			_, size := utf8.DecodeRuneInString(chunk[bytePos:])
			curEndByte = bytePos + size
		}
	}

	if curCol > 0 {
		prefixText := chunk[:curStartByte]
		prefixSpaces := max(0, curCol-taken)
		writeRunEndsTextAndSpaces(&builder, lineEnds, lineStyle, prefixText, prefixSpaces, tabWidth)
	}
	if curCol < taken {
		writeRunEndsTextAndSpaces(&builder, cachedRunEnds.cursor, cursorStyle, chunk[curStartByte:curEndByte], 0, tabWidth)
	} else {
		writeRunEndsSpaces(&builder, cachedRunEnds.cursor, cursorStyle, 1)
	}
	if curCol+1 < width {
		suffixText := ""
		if curEndByte < len(chunk) {
			suffixText = chunk[curEndByte:]
		}
		suffixSpaces := width - max(taken, curCol+1)
		writeRunEndsTextAndSpaces(&builder, lineEnds, lineStyle, suffixText, suffixSpaces, tabWidth)
	}
	return builder.String()
}

// renderDiffStatus is the single-line status row for diff review mode:
// file, base, add/del counts, position, transient feedback, and key hints.
func (m Model) renderDiffStatus(spans *[]statusMessageSpan) string {
	name := ""
	if m.openFile != nil {
		name = m.openFile.FileName
	}
	base := m.diffBase
	if base == "" {
		base = "HEAD"
	}
	line := promptStyle.Render("@diff") + statusTextStyle.Render(" "+name+"   base "+base)
	if m.diffDocument.newFile {
		line += statusTextStyle.Render("   ") + noticeStyle.Render("new file")
	}
	if m.diffLoading {
		line += statusTextStyle.Render("   ") + editingStyle.Render("computing…")
	} else {
		line += statusTextStyle.Render("   ") +
			noticeStyle.Render(fmt.Sprintf("+%d", m.diffDocument.adds)) + statusTextStyle.Render(" ") +
			errStyle.Render(fmt.Sprintf("-%d", m.diffDocument.dels)) +
			statusTextStyle.Render(fmt.Sprintf("   Ln %d/%d", m.diffPosition.row+1, len(m.diffDocument.rows)))
	}
	if m.notice != "" {
		line = appendStatusMessage(line, "   ", m.notice, statusTextStyle, noticeStyle, statusSpanNotice, spans)
	}
	if m.errText != "" {
		line = appendStatusMessage(line, "   ", m.errText, statusTextStyle, errStyle, statusSpanError, spans)
	}
	if m.sessionStepVisible() {
		return line + statusTextStyle.Render("   ") + hintStyle.Render("↑/↓ review · Shift+↑/↓ hunk · PgUp/PgDn page · Esc end session")
	}
	return line + statusTextStyle.Render("   ") +
		hintStyle.Render("↑/↓ review · Shift+↑/↓ hunk · PgUp/PgDn page · "+m.actionHints(
			hintFor("def", keymap.JumpToReference), hintFor("back", keymap.JumpBack))+" · Esc exit")
}
