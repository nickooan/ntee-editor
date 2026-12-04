package app

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/config"
)

func TestTextSelectionBoundsAreInReadingOrder(t *testing.T) {
	selection := charwiseSelection(textPosition{row: 2, column: 3})
	from, to := selection.bounds(textPosition{row: 0, column: 5})
	if from != (textPosition{row: 0, column: 5}) || to != (textPosition{row: 2, column: 3}) {
		t.Fatalf("upward: from %+v to %+v", from, to)
	}
	from, to = selection.bounds(textPosition{row: 2, column: 1})
	if from != (textPosition{row: 2, column: 1}) || to != (textPosition{row: 2, column: 3}) {
		t.Fatalf("leftward on one row: from %+v to %+v", from, to)
	}
}

func TestTextSelectionColumnsOnEachRow(t *testing.T) {
	selection := charwiseSelection(textPosition{row: 1, column: 2})
	cursor := textPosition{row: 3, column: 4}
	for _, want := range []struct {
		row     int
		span    selRange
		covered bool
	}{
		{0, selRange{}, false},
		{1, selRange{2, 10}, true}, // first row: from the anchor to the end
		{2, selRange{0, 10}, true}, // between: whole
		{3, selRange{0, 4}, true},  // last row: up to the cursor
		{4, selRange{}, false},
	} {
		span, covered := selection.columnsOn(want.row, 10, cursor)
		if span != want.span || covered != want.covered {
			t.Fatalf("row %d: %+v covered=%v, want %+v %v", want.row, span, covered, want.span, want.covered)
		}
	}
	if span, _ := lineWiseSelection(3).columnsOn(2, 7, textPosition{row: 1, column: 1}); span != (selRange{0, 7}) {
		t.Fatalf("a line-wise selection covers its rows whole: %+v", span)
	}
	if _, covered := (textSelection{}).columnsOn(0, 5, textPosition{}); covered {
		t.Fatal("an inactive selection covers nothing")
	}
}

func TestTextSelectionTextIsExact(t *testing.T) {
	lines := []string{"abcdef", "ghi", "jklmn"}
	rowText := func(row int) string { return lines[row] }
	down := charwiseSelection(textPosition{row: 0, column: 2}).text(textPosition{row: 2, column: 3}, rowText)
	up := charwiseSelection(textPosition{row: 2, column: 3}).text(textPosition{row: 0, column: 2}, rowText)
	if down != "cdef\nghi\njkl" || up != down {
		t.Fatalf("charwise text: down %q up %q", down, up)
	}
	if text := lineWiseSelection(1).text(textPosition{row: 2, column: 0}, rowText); text != "ghi\njklmn\n" {
		t.Fatalf("line-wise text: %q", text)
	}
	if text := (textSelection{}).text(textPosition{}, rowText); text != "" {
		t.Fatalf("inactive text: %q", text)
	}
}

func TestDraggedSelectionBackOnItsAnchorIsNone(t *testing.T) {
	anchor := textPosition{row: 4, column: 2}
	if draggedSelection(anchor, anchor).active {
		t.Fatal("a drag back on its press selects nothing")
	}
	if selection := draggedSelection(anchor, textPosition{row: 5}); !selection.active || selection.lineWise || selection.anchor != anchor {
		t.Fatalf("a drag selects charwise from its press: %+v", selection)
	}
}

func TestRenderSelectionRowPicksTheRowsDrawing(t *testing.T) {
	const width = 12
	tabWidth := config.DefaultTabWidth
	selection := charwiseSelection(textPosition{row: 0, column: 2})
	cursor := textPosition{row: 2, column: 1}

	partly, covered := renderSelectionRow("abcdef", nil, 0, cursor, selection, plainRowBackground, width, tabWidth)
	if !covered || ansi.Strip(partly) != "abcdef"+strings.Repeat(" ", width-6) {
		t.Fatalf("partly selected row: covered=%v %q", covered, ansi.Strip(partly))
	}
	if partly == renderSelectedLine("abcdef", width, tabWidth) {
		t.Fatal("a partly selected row must not be drawn wholly selected")
	}
	whole, _ := renderSelectionRow("ghi", nil, 1, cursor, selection, plainRowBackground, width, tabWidth)
	if whole != renderSelectedLine("ghi", width, tabWidth) {
		t.Fatal("a row between the ends is wholly selected")
	}
	cursorRow, _ := renderSelectionRow("jklmn", nil, 2, cursor, selection, plainRowBackground, width, tabWidth)
	if cursorRow != renderEditLine("jklmn", nil, 1, width, &selRange{0, 1}, tabWidth) {
		t.Fatal("the cursor row draws the cursor with its share of the selection")
	}
	if _, covered := renderSelectionRow("x", nil, 3, cursor, selection, plainRowBackground, width, tabWidth); covered {
		t.Fatal("a row past the selection is not covered")
	}
	if got := ansi.StringWidth(renderPartlySelectedLine("abcdef", nil, selRange{1, 3}, plainRowBackground, width, tabWidth)); got != width {
		t.Fatalf("partly selected line width = %d, want %d", got, width)
	}
}
