package app

import (
	"fmt"
	"strings"

	"github.com/nickooan/ntee-editor/internal/keymap"
)

// blameDateWidth is the fixed date column width ("2006-01-02").
const blameDateWidth = 10

// blameGutterWidth is the annotation gutter's column count, before the same
// 3-column " │ " spacer every file view uses: author column + space + date.
func (m Model) blameGutterWidth() int {
	return m.blameAuthorW + 1 + blameDateWidth
}

// renderBlame draws the blame view: the edit buffer with a per-line
// author+date gutter — no line numbers. Rows map 1:1 to buffer lines and
// reuse the edit session's highlight cache; uncommitted lines (unsaved edits,
// new files) carry a dimmed placeholder instead of an author.
func (m Model) renderBlame(width, height int) string {
	if m.blameLoading {
		return baseStyle.Render("computing blame…")
	}
	total := len(m.blameRows)
	if total == 0 {
		return ""
	}

	gutterWidth := m.blameGutterWidth()
	contentWidth := max(1, width-gutterWidth-3)
	start := fileViewportTop(m.blamePosition.row, m.blamePosition.scrollY, height, total)

	out := make([]string, 0, height)
	for i := start; i < start+height; i++ {
		if i >= total {
			out = append(out, "")
			continue
		}
		row := m.blameRows[i]
		text := m.blameRowText(i)

		var annot string
		if row.uncommitted {
			annot = renderStyledRun(blameDimStyle, padTo(blameUncommittedLabel, gutterWidth)) +
				renderStyledRun(gutterStyle, " │ ")
		} else {
			annot = renderStyledRun(blameAuthorStyle, padTo(truncateRunes(row.author, m.blameAuthorW), m.blameAuthorW)) +
				renderStyledRun(blameDateStyle, " "+padTo(row.date, blameDateWidth)) +
				renderStyledRun(gutterStyle, " │ ")
		}

		var content string
		if i == m.blamePosition.row {
			content = renderDiffCursorLine(text, m.blamePosition.column, contentWidth, cursorLineStyle, m.tabWidthFor(m.openRel))
		} else {
			content = m.renderDiffBufLine(i, text, contentWidth, hexBg, baseStyle)
		}
		out = append(out, annot+content)
	}
	return strings.Join(out, "\n")
}

// renderBlameStatus is the single-line status row for blame mode: file,
// position, transient feedback, and key hints.
func (m Model) renderBlameStatus(spans *[]statusMessageSpan) string {
	name := ""
	if m.openFile != nil {
		name = m.openFile.FileName
	}
	line := promptStyle.Render("@blame") + statusTextStyle.Render(" "+name)
	if m.blameNewFile {
		line += statusTextStyle.Render("   ") + noticeStyle.Render("new file")
	}
	if m.blameLoading {
		line += statusTextStyle.Render("   ") + editingStyle.Render("computing…")
	} else {
		line += statusTextStyle.Render(fmt.Sprintf("   Ln %d/%d", m.blamePosition.row+1, len(m.blameRows)))
	}
	if m.notice != "" {
		line = appendStatusMessage(line, "   ", m.notice, statusTextStyle, noticeStyle, statusSpanNotice, spans)
	}
	if m.errText != "" {
		line = appendStatusMessage(line, "   ", m.errText, statusTextStyle, errStyle, statusSpanError, spans)
	}
	return line + statusTextStyle.Render("   ") +
		hintStyle.Render("↑/↓ move · Shift+↑/↓ commit · PgUp/PgDn page · "+m.actionHints(
			hintFor("def", keymap.JumpToReference), hintFor("back", keymap.JumpBack))+" · Esc exit")
}
