package app

import (
	"strings"

	"github.com/nickooan/ntee-editor/internal/input"
)

// textPosition is a place in a row view: a buffer line in edit mode, a diff
// row in review mode, and a rune column on it.
type textPosition struct {
	row, column int
}

func (position textPosition) before(other textPosition) bool {
	return position.row < other.row || (position.row == other.row && position.column < other.column)
}

// textSelection is the one selection model edit and review share. The
// anchor is the fixed end; the moving end is always the view's own cursor,
// passed into every method, so the cursor and the selection can never
// disagree. Charwise selections run from one position to the other (end
// exclusive); line-wise ones cover the anchor's and the cursor's rows whole.
type textSelection struct {
	active   bool
	lineWise bool
	anchor   textPosition
}

func charwiseSelection(anchor textPosition) textSelection {
	return textSelection{active: true, anchor: anchor}
}

func lineWiseSelection(anchorRow int) textSelection {
	return textSelection{active: true, lineWise: true, anchor: textPosition{row: anchorRow}}
}

// draggedSelection is the charwise selection a mouse drag from anchor to
// cursor makes; none while the pointer is back on the anchor.
func draggedSelection(anchor, cursor textPosition) textSelection {
	if anchor == cursor {
		return textSelection{}
	}
	return charwiseSelection(anchor)
}

// bounds is the selection's ends in reading order.
func (selection textSelection) bounds(cursor textPosition) (from, to textPosition) {
	if cursor.before(selection.anchor) {
		return cursor, selection.anchor
	}
	return selection.anchor, cursor
}

// rows is the selection's row range, inclusive.
func (selection textSelection) rows(cursor textPosition) (from, to int) {
	return min(selection.anchor.row, cursor.row), max(selection.anchor.row, cursor.row)
}

func (selection textSelection) singleRow(cursor textPosition) bool {
	return selection.anchor.row == cursor.row
}

// columnsOn is the highlighted rune columns of row (rowLength runes long):
// the first and last rows of a charwise selection are partial, the rows
// between and every row of a line-wise one whole. covered is false for rows
// outside the selection.
func (selection textSelection) columnsOn(row, rowLength int, cursor textPosition) (span selRange, covered bool) {
	if !selection.active {
		return selRange{}, false
	}
	firstRow, lastRow := selection.rows(cursor)
	if row < firstRow || row > lastRow {
		return selRange{}, false
	}
	if selection.lineWise {
		return selRange{0, rowLength}, true
	}
	from, to := selection.bounds(cursor)
	start, end := 0, rowLength
	if row == from.row {
		start = input.Clamp(from.column, 0, rowLength)
	}
	if row == to.row {
		end = input.Clamp(to.column, 0, rowLength)
	}
	return selRange{start, max(start, end)}, true
}

// text is the selected text over rows read through rowText: the exact
// characters of a charwise selection, rows joined by "\n"; whole rows with a
// trailing newline for a line-wise one.
func (selection textSelection) text(cursor textPosition, rowText func(row int) string) string {
	if !selection.active {
		return ""
	}
	firstRow, lastRow := selection.rows(cursor)
	var builder strings.Builder
	for row := firstRow; row <= lastRow; row++ {
		runes := []rune(rowText(row))
		span, _ := selection.columnsOn(row, len(runes), cursor)
		builder.WriteString(string(runes[span.start:span.end]))
		if row < lastRow || selection.lineWise {
			builder.WriteByte('\n')
		}
	}
	return builder.String()
}
