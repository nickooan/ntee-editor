package app

import (
	"math"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// floatPanel is a small bordered box floated over a pane's right side: a
// title on the top border and key → label rows (a row with no key is plain
// text, one with segments is drawn as styled, a rule divides sections). Any
// mode can float one over its content with floatPanelPlacement and
// spliceFloatPanel.
type floatPanel struct {
	title      string
	titleStyle lipgloss.Style
	rows       []floatPanelRow
	// minimumWidth keeps the box from resizing when its rows change between
	// states (0 = fit the rows).
	minimumWidth int
	// topTrack, when set, draws the top border after the title instead of
	// plain line: given the cells left, it returns exactly that many, styled
	// (the swimming robot).
	topTrack func(length int) string
}

type floatPanelRow struct {
	key, label string
	segments   []floatPanelSegment
	rule       bool
	// link marks a clickable row (drawn with segments); floatPanelLinkRow
	// finds it under a click.
	link bool
}

// floatPanelSegment is a run of a styled row; its style sets its own
// background.
type floatPanelSegment struct {
	text  string
	style lipgloss.Style
}

func (row floatPanelRow) segmentsWidth() int {
	width := 0
	for _, segment := range row.segments {
		width += ansi.StringWidth(segment.text)
	}
	return width
}

var (
	floatPanelBorderStyle lipgloss.Style
	floatPanelTitleStyle  lipgloss.Style
	floatPanelKeyStyle    lipgloss.Style
	floatPanelLabelStyle  lipgloss.Style
	floatPanelTextStyle   lipgloss.Style
	floatPanelLinkStyle   lipgloss.Style
)

func rebuildFloatPanelStyles() {
	floatPanelBorderStyle = lipgloss.NewStyle().Foreground(colComment).Background(colBgChrome)
	floatPanelTitleStyle = lipgloss.NewStyle().Foreground(colAqua).Bold(true).Background(colBgChrome)
	floatPanelKeyStyle = lipgloss.NewStyle().Foreground(colYellow).Bold(true).Background(colBgChrome)
	floatPanelLabelStyle = lipgloss.NewStyle().Foreground(colFg).Background(colBgChrome)
	floatPanelTextStyle = lipgloss.NewStyle().Foreground(colComment).Background(colBgChrome)
	floatPanelLinkStyle = lipgloss.NewStyle().Foreground(colAqua).Underline(true).Background(colBgChrome)
}

const (
	floatPanelRightMargin = 2
	floatPanelEdgeMargin  = 1 // rows kept clear above (at the top) or below (at the bottom)
	// The room inside the border: cells each side, a blank row above and below.
	floatPanelPaddingX = 2
	floatPanelPaddingY = 1
	// floatPanelFlipAt is where in the pane the cursor sends the panel from
	// the bottom to the top, so it never sits on the code being read.
	floatPanelFlipAt = 0.65
)

// keyWidth is the widest key column, so the labels line up.
func (panel floatPanel) keyWidth() int {
	width := 0
	for _, row := range panel.rows {
		width = max(width, ansi.StringWidth(row.key))
	}
	return width
}

// width is the box's width in cells, borders included.
func (panel floatPanel) width() int {
	keys := panel.keyWidth()
	inner := ansi.StringWidth(panel.title) + 2
	for _, row := range panel.rows {
		rowWidth := ansi.StringWidth(row.label)
		switch {
		case row.segments != nil:
			rowWidth = row.segmentsWidth()
		case row.key != "":
			rowWidth += keys + 2
		}
		inner = max(inner, rowWidth+2*floatPanelPaddingX)
	}
	return max(inner+2, panel.minimumWidth)
}

func (panel floatPanel) height() int { return len(panel.rows) + 2*floatPanelPaddingY + 2 }

// render draws the box, every row exactly panel.width() cells.
func (panel floatPanel) render() []string {
	width, keys := panel.width(), panel.keyWidth()
	horizontal := width - 2
	title := renderStyledRun(panel.titleStyle, panel.title)
	lines := make([]string, 0, panel.height())
	rest := max(0, horizontal-1-ansiStringWidth(panel.title))
	topRest := renderStyledRun(floatPanelBorderStyle, strings.Repeat("─", rest)+"╮")
	if panel.topTrack != nil {
		topRest = panel.topTrack(rest) + renderStyledRun(floatPanelBorderStyle, "╮")
	}
	lines = append(lines, renderStyledRun(floatPanelBorderStyle, "╭─")+title+topRest)
	side := renderStyledRun(floatPanelBorderStyle, "│")
	padding := renderStyledRun(floatPanelLabelStyle, strings.Repeat(" ", floatPanelPaddingX))
	blank := side + renderStyledRun(floatPanelLabelStyle, strings.Repeat(" ", horizontal)) + side
	for range floatPanelPaddingY {
		lines = append(lines, blank)
	}
	for _, row := range panel.rows {
		if row.rule {
			lines = append(lines, renderStyledRun(floatPanelBorderStyle, "├"+strings.Repeat("─", horizontal)+"┤"))
			continue
		}
		var body string
		used := 0
		if row.segments != nil {
			var built strings.Builder
			for _, segment := range row.segments {
				writeStyledRun(&built, segment.style, segment.text)
			}
			body = built.String()
			used = row.segmentsWidth()
		} else if row.key != "" {
			body = renderStyledRun(floatPanelKeyStyle, padTo(row.key, keys)) + renderStyledRun(floatPanelLabelStyle, "  "+row.label)
			used = keys + 2 + ansiStringWidth(row.label)
		} else {
			body = renderStyledRun(floatPanelTextStyle, row.label)
			used = ansiStringWidth(row.label)
		}
		fill := renderStyledRun(floatPanelLabelStyle, strings.Repeat(" ", max(0, horizontal-2*floatPanelPaddingX-used)))
		lines = append(lines, side+padding+body+fill+padding+side)
	}
	for range floatPanelPaddingY {
		lines = append(lines, blank)
	}
	lines = append(lines, renderStyledRun(floatPanelBorderStyle, "╰"+strings.Repeat("─", horizontal)+"╯"))
	return lines
}

// floatPanelPlacement places a panel of panelWidth × panelHeight over a
// pane: at its right edge with a margin, at the bottom — or at the top once
// cursorRow (a pane row) is at or below floatPanelFlipAt of the pane, so the
// panel never covers the line under review. ok=false when the pane is too
// small to float it and still read the code beside it.
func floatPanelPlacement(paneWidth, paneHeight, cursorRow, panelWidth, panelHeight int) (top, left int, ok bool) {
	if paneWidth < panelWidth+floatPanelRightMargin+12 || paneHeight < panelHeight+2*floatPanelEdgeMargin+2 {
		return 0, 0, false
	}
	left = paneWidth - panelWidth - floatPanelRightMargin
	if cursorRow >= int(math.Ceil(floatPanelFlipAt*float64(paneHeight))) {
		return floatPanelEdgeMargin, left, true
	}
	return paneHeight - panelHeight - floatPanelEdgeMargin, left, true
}

// floatPanelLinkRow is the link row a click at (paneRow, paneColumn) —
// pane cells, as top and left are — lands on, else ok=false.
func floatPanelLinkRow(panel floatPanel, top, left, paneRow, paneColumn int) (row floatPanelRow, ok bool) {
	if paneColumn < left || paneColumn >= left+panel.width() {
		return floatPanelRow{}, false
	}
	index := paneRow - top - 1 - floatPanelPaddingY
	if index < 0 || index >= len(panel.rows) || !panel.rows[index].link {
		return floatPanelRow{}, false
	}
	return panel.rows[index], true
}

// spliceFloatPanel draws the panel's rows over rows (a pane's rendered
// lines) at top/left.
func spliceFloatPanel(rows []string, panel floatPanel, top, left int) []string {
	width := panel.width()
	for index, line := range panel.render() {
		if row := top + index; row >= 0 && row < len(rows) {
			rows[row] = spliceOverlay(rows[row], left, width, line)
		}
	}
	return rows
}
