package app

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The inspect dashboard's panel kit: a heading, a rounded two-column table,
// and a legend. Op-commands and the info panels (ntee-db, lsp, system) all
// draw through it so they read as one design.

// Set from the active uiPalette (theme.go).
var colBlue, colPurple color.Color

var (
	panelBorderStyle   lipgloss.Style
	panelRuleStyle     lipgloss.Style
	panelTitleStyle    lipgloss.Style
	panelSubtitleStyle lipgloss.Style
	panelHeaderStyle   lipgloss.Style
	panelLabelStyle    lipgloss.Style
	panelCommandStyle  lipgloss.Style
)

func rebuildPanelStyles() {
	panelBorderStyle = lipgloss.NewStyle().Foreground(colGutter).Background(colBg)
	panelRuleStyle = lipgloss.NewStyle().Foreground(colSelection).Background(colBg)
	panelTitleStyle = lipgloss.NewStyle().Bold(true).Foreground(colAqua).Background(colBg)
	panelSubtitleStyle = lipgloss.NewStyle().Foreground(colComment).Background(colBg)
	panelHeaderStyle = lipgloss.NewStyle().Bold(true).Foreground(colComment).Background(colBg)
	panelLabelStyle = lipgloss.NewStyle().Foreground(colFg).Background(colBg)
	panelCommandStyle = lipgloss.NewStyle().Bold(true).Foreground(colAqua).Background(colBg)
}

// panelTable holds a table's column widths. A row is
// "│ [m ]key… │ [middle… │ ]value… │": with marker, the key cell gains a
// 2-column gutter for a row marker (▸/✎); middleWidth > 0 adds a third column
// between key and value.
type panelTable struct {
	keyWidth, middleWidth, valueWidth int
	marker                            bool
}

// newPanelTable fits a table into width, the key (and optional middle)
// column sized by the caller and the value column taking the rest.
func newPanelTable(width, keyWidth, middleWidth int, marker bool) panelTable {
	table := panelTable{keyWidth: keyWidth, middleWidth: middleWidth, marker: marker}
	table.valueWidth = max(4, width-keyWidth-middleWidth-table.overhead())
	return table
}

// overhead is the border, padding, and marker columns around the cells.
func (table panelTable) overhead() int {
	overhead := 7
	if table.marker {
		overhead += 2
	}
	if table.middleWidth > 0 {
		overhead += 3
	}
	return overhead
}

func (table panelTable) keySpan() int {
	if table.marker {
		return table.keyWidth + 4
	}
	return table.keyWidth + 2
}

func (table panelTable) contentWidth() int {
	return table.keyWidth + table.middleWidth + table.valueWidth + table.overhead() - 4
}

// spans are the dash runs between the table's junctions.
func (table panelTable) spans() []int {
	spans := []int{table.keySpan()}
	if table.middleWidth > 0 {
		spans = append(spans, table.middleWidth+2)
	}
	return append(spans, table.valueWidth+2)
}

// line joins the column spans with junction, or runs straight across when
// junction is "" (a row spanning the whole table).
func (table panelTable) line(junction string) string {
	spans := table.spans()
	parts := make([]string, len(spans))
	for index, span := range spans {
		parts[index] = strings.Repeat("─", span)
	}
	if junction == "" {
		return strings.Join(parts, "─")
	}
	return strings.Join(parts, junction)
}

func (table panelTable) border(left, middle, right string) string {
	return panelBorderStyle.Render(left + table.line(middle) + right)
}

// rowRule separates two rows: a quieter line than the table's own borders,
// joined to them at the edges.
func (table panelTable) rowRule() string {
	return panelBorderStyle.Render("├") + panelRuleStyle.Render(table.line("┼")) + panelBorderStyle.Render("┤")
}

// row joins an (optional) marker and the cells (key, [middle,] value), each
// already exactly sized; gap paints the spacing in the row's background.
func (table panelTable) row(marker string, cells []string, gap, markerStyle lipgloss.Style) string {
	bar := panelBorderStyle.Render("│")
	line := bar + gap.Render(" ")
	if table.marker {
		line += markerStyle.Render(marker) + gap.Render(" ")
	}
	for index, cell := range cells {
		if index > 0 {
			line += gap.Render(" ") + bar + gap.Render(" ")
		}
		line += cell
	}
	return line + gap.Render(" ") + bar
}

// spanning is a full-width row ignoring the column split; content is already
// rendered and exactly contentWidth() wide.
func (table panelTable) spanning(content string) string {
	bar := panelBorderStyle.Render("│")
	return bar + baseStyle.Render(" ") + content + baseStyle.Render(" ") + bar
}

// header labels the columns, one label per cell.
func (table panelTable) header(labels ...string) string {
	widths := []int{table.keyWidth}
	if table.middleWidth > 0 {
		widths = append(widths, table.middleWidth)
	}
	widths = append(widths, table.valueWidth)
	cells := make([]string, len(labels))
	for index, label := range labels {
		cells[index] = panelHeaderStyle.Render(padTo(label, widths[index]))
	}
	return table.row(" ", cells, baseStyle, baseStyle)
}

// panelCell fits already-styled text to exactly width cells: cut with "…"
// when too wide, padded in the panel background otherwise.
func panelCell(styled string, width int) string {
	return panelCellFill(styled, width, baseStyle)
}

// panelCellFill is panelCell padding with fill — a highlighted line pads in
// its own background so the highlight spans the whole cell.
func panelCellFill(styled string, width int, fill lipgloss.Style) string {
	if lipgloss.Width(styled) > width {
		styled = ansi.Truncate(styled, width, fill.Render("…"))
	}
	if pad := width - lipgloss.Width(styled); pad > 0 {
		styled += fill.Render(strings.Repeat(" ", pad))
	}
	return styled
}

// panelRow is one info-table row: a label and pre-styled value pieces. The
// pieces flow onto continuation lines (empty key cell) when the value column
// is too narrow for them side by side; stacked puts each on its own line.
// selectedPiece (1-based, 0 = none) pads that line in the selection color;
// selected puts the whole row on the selection bar, its label and every
// line, and the caller renders the pieces in panelPicked styles to match.
type panelRow struct {
	label         string
	pieces        []string
	stacked       bool
	selectedPiece int
	selected      bool
}

// panelPicked is style on the selection bar when picked: a selected row's
// text keeps its color but not the panel background.
func panelPicked(style lipgloss.Style, picked bool) lipgloss.Style {
	if picked {
		return style.Background(colSelection)
	}
	return style
}

// lines lays the row's pieces out for a value column of width.
func (row panelRow) lines(width int) []string {
	if row.stacked {
		return row.pieces
	}
	return wrapStyled(row.pieces, baseStyle.Render("  "), width)
}

type panelLegendEntry struct {
	token  string
	style  lipgloss.Style
	detail string
}

// infoPanel describes a read-only inspect panel. Exactly one of rows or
// message fills the table body.
type infoPanel struct {
	title, subtitle        string
	titleHint              string // focus hint after the title ("press → to …")
	keyHeader, valueHeader string
	rows                   []panelRow
	message                []string       // plain text lines spanning the table (loading, unavailable)
	sections               []panelSection // more tables under the first, columns aligned with it
	after                  []string       // pre-styled lines under the tables
	legend                 []panelLegendEntry
	keyLegend              bool // the legend lists keys, not bar commands
}

// panelSection is a titled table drawn under the panel's own.
type panelSection struct {
	title, note            string
	keyHeader, valueHeader string
	rows                   []panelRow
}

// table sizes the panel's tables: the key column fits the longest label of
// any of them, capped at a third of the width.
func (panel infoPanel) table(width int) panelTable {
	keyWidth := len(panel.keyHeader)
	for _, row := range panel.rows {
		keyWidth = max(keyWidth, len([]rune(row.label)))
	}
	for _, section := range panel.sections {
		keyWidth = max(keyWidth, len(section.keyHeader))
		for _, row := range section.rows {
			keyWidth = max(keyWidth, len([]rune(row.label)))
		}
	}
	return newPanelTable(width, min(keyWidth, max(6, width/3)), 0, false)
}

// render draws the panel: heading, table, notes, and the Commands legend.
// When it would be taller than height it sheds the least useful parts first —
// the legend (the status bar shows the keys too), then spacing, then the
// subtitle — and clips what still doesn't fit, so the frame never grows past
// the terminal.
func (panel infoPanel) render(width, height int) string {
	width = panelInnerWidth(width)
	table := panel.table(width)

	heading := panelHeading(panel.title, panel.subtitle, width)
	if panel.titleHint != "" {
		heading[0] += panelSubtitleStyle.Render("  ·  ") + opFocusHintStyle.Render(panel.titleHint)
	}
	body := table.lines(panel.keyHeader, panel.valueHeader, panel.rows, panel.message)
	for _, section := range panel.sections {
		title := panelHeaderStyle.Render(truncateRunes(section.title, width))
		if section.note != "" {
			title += panelSubtitleStyle.Render(truncateRunes("  ·  "+section.note, max(0, width-len([]rune(section.title)))))
		}
		body = append(body, "", title)
		body = append(body, table.lines(section.keyHeader, section.valueHeader, section.rows, nil)...)
	}
	var legend []string
	switch {
	case len(panel.legend) > 0 && panel.keyLegend:
		legend = panelLegend("Keys", "", panel.legend, width)
	case len(panel.legend) > 0:
		legend = panelLegend("Commands", "type them in the @inspection > bar", panel.legend, width)
	}

	fits := func(extra []string) bool {
		spacing := 1 // under the heading
		if len(panel.after) > 0 {
			spacing++
		}
		if len(extra) > 0 {
			spacing++
		}
		return len(heading)+len(body)+len(panel.after)+len(extra)+spacing <= height
	}
	lines := heading
	switch {
	case fits(legend):
		lines = append(lines, "")
		lines = append(lines, body...)
		lines = appendSection(lines, panel.after)
		lines = appendSection(lines, legend)
	case fits(nil):
		lines = append(lines, "")
		lines = append(lines, body...)
		lines = appendSection(lines, panel.after)
	default:
		if len(heading)+len(body)+len(panel.after) > height {
			lines = heading[:1] // the subtitle goes before the table does
		}
		lines = append(lines, body...)
		lines = append(lines, panel.after...)
	}
	if height > 0 && len(lines) > height {
		lines = lines[:height]
	}
	return panelIndent(lines)
}

// lines draws one table: the header, then the rows, or the message spanning
// the table when there are none.
func (table panelTable) lines(keyHeader, valueHeader string, rows []panelRow, message []string) []string {
	body := []string{table.border("╭", "┬", "╮"), table.header(keyHeader, valueHeader)}
	if len(rows) == 0 {
		body = append(body, table.border("├", "┴", "┤"))
		for _, text := range message {
			for _, line := range wrapWords(text, table.contentWidth()) {
				body = append(body, table.spanning(panelSubtitleStyle.Render(padTo(line, table.contentWidth()))))
			}
		}
		return append(body, table.border("╰", "", "╯"))
	}
	body = append(body, table.border("├", "┼", "┤"))
	for index, row := range rows {
		if index > 0 {
			body = append(body, table.rowRule())
		}
		for valueIndex, value := range row.lines(table.valueWidth) {
			label := ""
			if valueIndex == 0 {
				label = row.label
			}
			fill, labelStyle, labelFill, gap := baseStyle, panelLabelStyle, baseStyle, baseStyle
			if row.selected {
				fill, labelStyle, labelFill, gap = selectedEntryStyle, panelPickedStyle, selectedEntryStyle, selectedEntryStyle
			}
			if valueIndex+1 == row.selectedPiece {
				fill = selectedEntryStyle
			}
			body = append(body, table.row("", []string{panelCellFill(labelStyle.Render(label), table.keyWidth, labelFill),
				panelCellFill(value, table.valueWidth, fill)}, gap, baseStyle))
		}
	}
	return append(body, table.border("╰", "┴", "╯"))
}

// appendSection adds a blank-line-separated block when it has any lines.
func appendSection(lines, section []string) []string {
	if len(section) == 0 {
		return lines
	}
	lines = append(lines, "")
	return append(lines, section...)
}

func panelHeading(title, subtitle string, width int) []string {
	lines := []string{panelTitleStyle.Render(truncateRunes(title, width))}
	for _, line := range wrapWords(subtitle, width) {
		lines = append(lines, panelSubtitleStyle.Render(line))
	}
	return lines
}

// panelLegend lists tokens (commands, placeholders) with a description; the
// token column fits the longest token.
func panelLegend(heading, note string, entries []panelLegendEntry, width int) []string {
	tokenWidth := 0
	for _, entry := range entries {
		tokenWidth = max(tokenWidth, len([]rune(entry.token)))
	}
	tokenWidth += 3
	title := panelHeaderStyle.Render(heading)
	if note != "" {
		title += panelSubtitleStyle.Render(truncateRunes("  ·  "+note, max(0, width-len(heading))))
	}
	lines := []string{title}
	for _, entry := range entries {
		// Descriptions wrap under themselves, keeping the token column clear.
		for index, detail := range wrapWords(entry.detail, max(8, width-tokenWidth-2)) {
			token := strings.Repeat(" ", tokenWidth)
			if index == 0 {
				token = padTo(entry.token, tokenWidth)
			}
			lines = append(lines, baseStyle.Render("  ")+entry.style.Render(token)+panelSubtitleStyle.Render(detail))
		}
	}
	return lines
}

// panelInnerWidth is what a panel draws into once panelIndent's margin is
// taken out of the width it was given.
func panelInnerWidth(width int) int { return max(1, width-1) }

// panelIndent gives the panel a one-column left margin inside the pane.
func panelIndent(lines []string) string {
	margin := baseStyle.Render(" ")
	for index := range lines {
		lines[index] = margin + lines[index]
	}
	return strings.Join(lines, "\n")
}

// wrapWords word-wraps plain text to width, hard-breaking words that alone
// exceed it.
func wrapWords(text string, width int) []string {
	width = max(1, width)
	var lines []string
	current := ""
	for _, word := range strings.Fields(text) {
		for len([]rune(word)) > width {
			if current != "" {
				lines = append(lines, current)
				current = ""
			}
			runes := []rune(word)
			lines = append(lines, string(runes[:width]))
			word = string(runes[width:])
		}
		switch {
		case current == "":
			current = word
		case len([]rune(current))+1+len([]rune(word)) <= width:
			current += " " + word
		default:
			lines = append(lines, current)
			current = word
		}
	}
	if current != "" || len(lines) == 0 {
		lines = append(lines, current)
	}
	return lines
}

// wrapStyled packs pre-styled items into lines of at most width cells,
// separated by sep.
func wrapStyled(items []string, sep string, width int) []string {
	var lines []string
	current := ""
	for _, item := range items {
		switch {
		case current == "":
			current = item
		case lipgloss.Width(current)+lipgloss.Width(sep)+lipgloss.Width(item) <= width:
			current += sep + item
		default:
			lines = append(lines, current)
			current = item
		}
	}
	if current != "" || len(lines) == 0 {
		lines = append(lines, current)
	}
	return lines
}
