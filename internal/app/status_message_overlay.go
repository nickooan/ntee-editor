package app

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/input"
)

// statusMessageSpanKind classifies a clickable message segment on row 0 of the
// bottom status bar.
type statusMessageSpanKind uint8

const (
	statusSpanNotice statusMessageSpanKind = iota
	statusSpanError
	statusSpanDiagnostic
)

// statusMessageSpan is the terminal-column range [startX, endX) of one rendered
// message segment on the bottom status bar's first row.
type statusMessageSpan struct {
	startX int
	endX   int
	kind   statusMessageSpanKind
}

// statusMessageSeverity sets the visual accent of an entry in the overlay.
type statusMessageSeverity uint8

const (
	statusMessageNotice statusMessageSeverity = iota
	statusMessageError
	statusMessageWarning
)

// statusMessageEntry is one full, untruncated message block inside the status
// message overlay.
type statusMessageEntry struct {
	severity statusMessageSeverity
	label    string
	context  string
	body     string
}

// statusMessageOverlay is the dismissible modal that shows full bottom-bar
// messages, errors, or line diagnostics when clicked.
type statusMessageOverlay struct {
	open    bool
	entries []statusMessageEntry
	scroll  int
	copied  bool
}

var (
	statusMsgCardStyle           lipgloss.Style
	statusMsgBodyStyle           lipgloss.Style
	statusMsgHintStyle           lipgloss.Style
	statusMsgMetaStyle           lipgloss.Style
	statusMsgRuleStyle           lipgloss.Style
	statusMsgCopiedStyle         lipgloss.Style
	statusMsgNoticeBorderStyle   lipgloss.Style
	statusMsgErrorBorderStyle    lipgloss.Style
	statusMsgWarningBorderStyle  lipgloss.Style
	statusMsgNoticePillStyle     lipgloss.Style
	statusMsgErrorPillStyle      lipgloss.Style
	statusMsgWarningPillStyle    lipgloss.Style
	statusMsgNoticeAccentStyle   lipgloss.Style
	statusMsgErrorAccentStyle    lipgloss.Style
	statusMsgWarningAccentStyle  lipgloss.Style
	statusMsgNoticeHeadingStyle  lipgloss.Style
	statusMsgErrorHeadingStyle   lipgloss.Style
	statusMsgWarningHeadingStyle lipgloss.Style
)

func rebuildStatusMessageStyles() {
	statusMsgCardStyle = lipgloss.NewStyle().Background(colBgChrome)
	statusMsgBodyStyle = lipgloss.NewStyle().Foreground(colFg).Background(colBgChrome)
	statusMsgHintStyle = lipgloss.NewStyle().Foreground(colComment).Background(colBgChrome)
	statusMsgMetaStyle = lipgloss.NewStyle().Foreground(colComment).Background(colBgChrome)
	statusMsgRuleStyle = lipgloss.NewStyle().Foreground(colSelection).Background(colBgChrome)
	statusMsgCopiedStyle = lipgloss.NewStyle().Bold(true).Foreground(colGreen).Background(colBgChrome)

	statusMsgNoticeBorderStyle = lipgloss.NewStyle().Foreground(colAqua).Background(colBgChrome)
	statusMsgErrorBorderStyle = lipgloss.NewStyle().Foreground(colRed).Background(colBgChrome)
	statusMsgWarningBorderStyle = lipgloss.NewStyle().Foreground(colYellow).Background(colBgChrome)

	statusMsgNoticePillStyle = lipgloss.NewStyle().Bold(true).Foreground(colBg).Background(colAqua)
	statusMsgErrorPillStyle = lipgloss.NewStyle().Bold(true).Foreground(colBg).Background(colRed)
	statusMsgWarningPillStyle = lipgloss.NewStyle().Bold(true).Foreground(colBg).Background(colYellow)

	statusMsgNoticeAccentStyle = lipgloss.NewStyle().Foreground(colGreen).Background(colBgChrome)
	statusMsgErrorAccentStyle = lipgloss.NewStyle().Foreground(colRed).Background(colBgChrome)
	statusMsgWarningAccentStyle = lipgloss.NewStyle().Foreground(colYellow).Background(colBgChrome)

	statusMsgNoticeHeadingStyle = lipgloss.NewStyle().Bold(true).Foreground(colGreen).Background(colBgChrome)
	statusMsgErrorHeadingStyle = lipgloss.NewStyle().Bold(true).Foreground(colRed).Background(colBgChrome)
	statusMsgWarningHeadingStyle = lipgloss.NewStyle().Bold(true).Foreground(colYellow).Background(colBgChrome)
}

// statusBarSingleLine flattens line breaks in a status-bar message so a
// multi-line error never adds extra status rows and shifts bodyHeight.
func statusBarSingleLine(text string) string {
	if !strings.ContainsAny(text, "\r\n") {
		return text
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	parts := strings.Split(normalized, "\n")
	compact := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			compact = append(compact, trimmed)
		}
	}
	return strings.Join(compact, " · ")
}

// appendStatusMessage appends a styled status message (with its leading
// separator) and, when spans is non-nil, records its exact column range on
// row 0 for click hit-testing.
func appendStatusMessage(line, separator, text string, separatorStyle, textStyle lipgloss.Style, kind statusMessageSpanKind, spans *[]statusMessageSpan) string {
	if text == "" {
		return line
	}
	singleLine := statusBarSingleLine(text)
	rendered := textStyle.Render(singleLine)
	if spans != nil {
		startX := ansiStringWidth(line) + ansiStringWidth(separator)
		endX := startX + ansiStringWidth(rendered)
		*spans = append(*spans, statusMessageSpan{startX: startX, endX: endX, kind: kind})
	}
	if separator == "" {
		return line + rendered
	}
	return line + separatorStyle.Render(separator) + rendered
}

// statusBarRowY is the terminal row of the status bar's first line, where
// notices, errors, and inline diagnostics render.
func (m Model) statusBarRowY() int {
	return 1 + m.bodyHeight()
}

// statusMessageSpans computes the clickable message spans on row 0 of the
// current status bar using the same renderer that paints it.
func (m Model) statusMessageSpans() []statusMessageSpan {
	var spans []statusMessageSpan
	_ = m.renderStatusLineWithSpans(&spans)
	return spans
}

// handleStatusBarClick opens the status message overlay when a left click lands
// on a notice, error, or edit-mode diagnostic segment in the bottom status bar.
func (m Model) handleStatusBarClick(x, y int) (Model, bool) {
	if y != m.statusBarRowY() {
		return m, false
	}
	hasDiagnostic := false
	if m.mode == modeEdit {
		_, hasDiagnostic = m.diagAtLine(m.edit.cy)
	}
	if m.notice == "" && m.errText == "" && !hasDiagnostic {
		return m, false
	}
	for _, span := range m.statusMessageSpans() {
		if x >= span.startX && x < span.endX {
			entries := m.statusMessageEntriesFor(span.kind)
			if len(entries) == 0 {
				return m, false
			}
			m.statusMessage = statusMessageOverlay{open: true, entries: entries}
			return m, true
		}
	}
	return m, false
}

// statusMessageEntriesFor builds the overlay entries for a clicked status span.
// Clicking notice or error surfaces both when both are active so an off-screen
// message is never hidden; clicking a line diagnostic shows every diagnostic on
// the cursor line.
func (m Model) statusMessageEntriesFor(kind statusMessageSpanKind) []statusMessageEntry {
	switch kind {
	case statusSpanError:
		var entries []statusMessageEntry
		if m.errText != "" {
			entries = append(entries, statusMessageEntry{
				severity: statusMessageError,
				label:    "Error",
				body:     m.errText,
			})
		}
		if m.notice != "" {
			entries = append(entries, statusMessageEntry{
				severity: statusMessageNotice,
				label:    "Message",
				body:     m.notice,
			})
		}
		return entries
	case statusSpanNotice:
		var entries []statusMessageEntry
		if m.notice != "" {
			entries = append(entries, statusMessageEntry{
				severity: statusMessageNotice,
				label:    "Message",
				body:     m.notice,
			})
		}
		if m.errText != "" {
			entries = append(entries, statusMessageEntry{
				severity: statusMessageError,
				label:    "Error",
				body:     m.errText,
			})
		}
		return entries
	case statusSpanDiagnostic:
		return m.diagnosticEntriesAtLine(m.edit.cy)
	}
	return nil
}

func (m Model) diagnosticEntriesAtLine(line int) []statusMessageEntry {
	lineContext := fmt.Sprintf("Ln %d", line+1)
	var entries []statusMessageEntry
	for _, diagnostic := range m.diags[m.openRel] {
		if diagnostic.Line != line {
			continue
		}
		severity := statusMessageWarning
		label := "Warning"
		switch diagnostic.Severity {
		case 1:
			severity = statusMessageError
			label = "Error"
		case 3:
			severity = statusMessageNotice
			label = "Info"
		case 4:
			severity = statusMessageNotice
			label = "Hint"
		}
		entries = append(entries, statusMessageEntry{
			severity: severity,
			label:    label,
			context:  lineContext,
			body:     diagnostic.Message,
		})
	}
	return entries
}

// statusMessageLayout holds the geometry shared by renderStatusMessageOverlay,
// handleStatusMessageKey, and handleStatusMessageMouse.
type statusMessageLayout struct {
	boxWidth        int
	boxHeight       int
	innerWidth      int
	verticalPad     int
	visibleBodyRows int
	maxScroll       int
	scroll          int
	bodyRows        []string
	boxLeft         int
	boxTop          int
}

func (m Model) statusMessageLayout(placeWidth, placeHeight int) statusMessageLayout {
	overlay := m.statusMessage
	maxBoxWidth := min(max(24, placeWidth-4), 88)
	if placeWidth-2 < maxBoxWidth {
		maxBoxWidth = max(12, placeWidth-2)
	}
	minBoxWidth := min(44, maxBoxWidth)

	naturalWidth := ansi.StringWidth(" c copy · esc close ") + 4
	titleWidth := ansi.StringWidth(overlay.headerTitle()) + 4
	naturalWidth = max(naturalWidth, titleWidth)
	for _, entry := range overlay.entries {
		if len(overlay.entries) > 1 {
			heading := entry.headingText()
			naturalWidth = max(naturalWidth, ansi.StringWidth(heading))
		}
		for _, sourceLine := range splitNormalizedLines(entry.body) {
			expanded := expandTabs(sourceLine, 4)
			naturalWidth = max(naturalWidth, ansi.StringWidth(expanded)+2)
		}
	}

	boxWidth := input.Clamp(naturalWidth+6, minBoxWidth, maxBoxWidth)
	innerWidth := max(4, boxWidth-2)
	horizPad := 2
	if innerWidth < 12 {
		horizPad = 1
	}
	contentWidth := max(1, innerWidth-horizPad*2)
	textWidth := max(1, contentWidth-2)

	bodyRows := buildStatusMessageBodyRows(overlay.entries, innerWidth, horizPad, contentWidth, textWidth)
	if len(bodyRows) == 0 {
		bodyRows = []string{statusMsgCardStyle.Render(strings.Repeat(" ", innerWidth))}
	}

	verticalPad := 0
	if placeHeight >= 8 {
		verticalPad = 1
	}
	chromeRows := 2 + verticalPad*2
	maxBodyRows := max(1, placeHeight-2-chromeRows)
	visibleBodyRows := min(len(bodyRows), maxBodyRows)
	maxScroll := max(0, len(bodyRows)-visibleBodyRows)
	scroll := input.Clamp(overlay.scroll, 0, maxScroll)

	boxHeight := visibleBodyRows + chromeRows
	boxLeft := m.sidebarWidth() + 1 + max(0, placeWidth-boxWidth)/2
	boxTop := 2 + max(0, placeHeight-boxHeight)/2
	return statusMessageLayout{
		boxWidth:        boxWidth,
		boxHeight:       boxHeight,
		innerWidth:      innerWidth,
		verticalPad:     verticalPad,
		visibleBodyRows: visibleBodyRows,
		maxScroll:       maxScroll,
		scroll:          scroll,
		bodyRows:        bodyRows,
		boxLeft:         boxLeft,
		boxTop:          boxTop,
	}
}

func (o statusMessageOverlay) primarySeverity() statusMessageSeverity {
	worst := statusMessageNotice
	for _, entry := range o.entries {
		if entry.severity == statusMessageError {
			return statusMessageError
		}
		if entry.severity == statusMessageWarning {
			worst = statusMessageWarning
		}
	}
	return worst
}

func (o statusMessageOverlay) headerTitle() string {
	if len(o.entries) == 0 {
		return " ● Message "
	}
	if len(o.entries) == 1 {
		return " " + o.entries[0].icon() + " " + o.entries[0].label + " "
	}
	hasError, hasNotice, hasWarning := false, false, false
	for _, entry := range o.entries {
		switch entry.severity {
		case statusMessageError:
			hasError = true
		case statusMessageWarning:
			hasWarning = true
		default:
			hasNotice = true
		}
	}
	switch {
	case hasError && hasNotice:
		return " ✗ Error · Message "
	case hasError && hasWarning:
		return " ✗ Diagnostics "
	case hasError:
		return fmt.Sprintf(" ✗ Errors (%d) ", len(o.entries))
	case hasWarning:
		return fmt.Sprintf(" ⚠ Warnings (%d) ", len(o.entries))
	default:
		return fmt.Sprintf(" ● Messages (%d) ", len(o.entries))
	}
}

func (o statusMessageOverlay) headerContext() string {
	if len(o.entries) == 0 {
		return ""
	}
	first := o.entries[0].context
	if first == "" {
		return ""
	}
	for _, entry := range o.entries[1:] {
		if entry.context != first {
			return ""
		}
	}
	return first
}

func (o statusMessageOverlay) copyText() string {
	if len(o.entries) == 1 {
		return o.entries[0].body
	}
	parts := make([]string, 0, len(o.entries))
	for _, entry := range o.entries {
		header := entry.label
		if entry.context != "" {
			header += " (" + entry.context + ")"
		}
		parts = append(parts, header+":\n"+entry.body)
	}
	return strings.Join(parts, "\n\n")
}

func (e statusMessageEntry) icon() string {
	switch e.severity {
	case statusMessageError:
		return "✗"
	case statusMessageWarning:
		return "⚠"
	default:
		return "●"
	}
}

func (e statusMessageEntry) headingText() string {
	text := e.icon() + " " + e.label
	if e.context != "" {
		text += " · " + e.context
	}
	return text
}

func statusMessageSeverityStyles(severity statusMessageSeverity) (border, pill, accent, heading lipgloss.Style) {
	switch severity {
	case statusMessageError:
		return statusMsgErrorBorderStyle, statusMsgErrorPillStyle, statusMsgErrorAccentStyle, statusMsgErrorHeadingStyle
	case statusMessageWarning:
		return statusMsgWarningBorderStyle, statusMsgWarningPillStyle, statusMsgWarningAccentStyle, statusMsgWarningHeadingStyle
	default:
		return statusMsgNoticeBorderStyle, statusMsgNoticePillStyle, statusMsgNoticeAccentStyle, statusMsgNoticeHeadingStyle
	}
}

func buildStatusMessageBodyRows(entries []statusMessageEntry, innerWidth, horizPad, contentWidth, textWidth int) []string {
	blankRow := statusMsgCardStyle.Render(strings.Repeat(" ", innerWidth))
	padSpaces := statusMsgCardStyle.Render(strings.Repeat(" ", horizPad))
	ruleRow := padSpaces + statusMsgRuleStyle.Render(strings.Repeat("─", contentWidth)) + padSpaces

	var rows []string
	showSectionHeadings := len(entries) > 1
	for entryIndex, entry := range entries {
		if entryIndex > 0 {
			rows = append(rows, blankRow, ruleRow, blankRow)
		}
		_, _, accentStyle, headingStyle := statusMessageSeverityStyles(entry.severity)
		if showSectionHeadings {
			heading := ansi.Truncate(entry.headingText(), contentWidth, "…")
			headingPad := max(0, contentWidth-ansi.StringWidth(heading))
			rows = append(rows, padSpaces+headingStyle.Render(heading)+statusMsgCardStyle.Render(strings.Repeat(" ", headingPad))+padSpaces)
		}
		accentBar := accentStyle.Render("▎")
		for _, sourceLine := range splitNormalizedLines(entry.body) {
			expanded := expandTabs(sourceLine, 4)
			if strings.TrimSpace(expanded) == "" {
				rows = append(rows, padSpaces+accentBar+statusMsgCardStyle.Render(strings.Repeat(" ", max(0, contentWidth-1)))+padSpaces)
				continue
			}
			for _, wrapped := range wrapStatusMessageLine(expanded, textWidth) {
				trail := max(0, textWidth-ansi.StringWidth(wrapped))
				rows = append(rows, padSpaces+accentBar+statusMsgCardStyle.Render(" ")+statusMsgBodyStyle.Render(wrapped)+statusMsgCardStyle.Render(strings.Repeat(" ", trail))+padSpaces)
			}
		}
	}
	return rows
}

func splitNormalizedLines(text string) []string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	return strings.Split(normalized, "\n")
}

// wrapStatusMessageLine word-wraps one line of plain text to width cells,
// keeping leading indentation on the first wrapped row and hard-breaking any
// single token wider than width so long paths or URLs never overflow.
func wrapStatusMessageLine(line string, width int) []string {
	width = max(1, width)
	if ansi.StringWidth(line) <= width {
		return []string{line}
	}
	indentLen := len(line) - len(strings.TrimLeft(line, " "))
	indent := line[:indentLen]
	if ansi.StringWidth(indent) >= width/2 {
		indent = ""
	}
	words := strings.Fields(line)
	if len(words) == 0 {
		return []string{""}
	}

	var out []string
	current := indent
	currentWidth := ansi.StringWidth(current)
	flush := func() {
		out = append(out, current)
		current = ""
		currentWidth = 0
	}
	for _, word := range words {
		wordWidth := ansi.StringWidth(word)
		if currentWidth > 0 && current != indent && currentWidth+1+wordWidth > width {
			flush()
		}
		if currentWidth > 0 && current != indent {
			current += " "
			currentWidth++
		}
		if currentWidth+wordWidth <= width {
			current += word
			currentWidth += wordWidth
			continue
		}
		if currentWidth > 0 {
			flush()
		}
		for remaining := word; remaining != ""; {
			var head string
			var headWidth int
			head, remaining, headWidth = takeCells(remaining, width)
			if remaining == "" {
				current = head
				currentWidth = headWidth
			} else {
				out = append(out, head)
			}
		}
	}
	if current != "" || len(out) == 0 {
		out = append(out, current)
	}
	return out
}

// renderStatusMessageOverlay draws the centered status message modal card.
func (m Model) renderStatusMessageOverlay(width, height int) string {
	layout := m.statusMessageLayout(width, height)
	borderStyle, pillStyle, _, _ := statusMessageSeverityStyles(m.statusMessage.primarySeverity())
	available := max(0, layout.boxWidth-4)

	titleText := ansi.Truncate(m.statusMessage.headerTitle(), available, "")
	titleWidth := ansi.StringWidth(titleText)
	remaining := available - titleWidth

	rightRendered := ""
	rightWidth := 0
	switch {
	case m.statusMessage.copied:
		label := " ✓ copied "
		if w := ansi.StringWidth(label); w+2 <= remaining {
			rightRendered = statusMsgCopiedStyle.Render(label)
			rightWidth = w
		}
	case m.statusMessage.headerContext() != "":
		label := " " + m.statusMessage.headerContext() + " "
		if w := ansi.StringWidth(label); w+2 <= remaining {
			rightRendered = statusMsgMetaStyle.Render(label)
			rightWidth = w
		}
	}

	topBorder := borderStyle.Render("╭─") +
		pillStyle.Render(titleText) +
		borderStyle.Render(strings.Repeat("─", max(0, remaining-rightWidth))) +
		rightRendered +
		borderStyle.Render("─╮")

	footerHint := ""
	for _, candidate := range statusMessageFooterHints(layout) {
		if ansi.StringWidth(candidate) <= available {
			footerHint = candidate
			break
		}
	}
	footerHintWidth := ansi.StringWidth(footerHint)
	bottomBorder := borderStyle.Render("╰─"+strings.Repeat("─", max(0, available-footerHintWidth))) +
		statusMsgHintStyle.Render(footerHint) +
		borderStyle.Render("─╯")

	side := borderStyle.Render("│")
	blankRow := side + statusMsgCardStyle.Render(strings.Repeat(" ", layout.innerWidth)) + side

	boxRows := make([]string, 0, layout.boxHeight)
	boxRows = append(boxRows, topBorder)
	if layout.verticalPad > 0 {
		boxRows = append(boxRows, blankRow)
	}
	for _, row := range layout.bodyRows[layout.scroll : layout.scroll+layout.visibleBodyRows] {
		boxRows = append(boxRows, side+row+side)
	}
	if layout.verticalPad > 0 {
		boxRows = append(boxRows, blankRow)
	}
	boxRows = append(boxRows, bottomBorder)

	box := strings.Join(boxRows, "\n")
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box,
		lipgloss.WithWhitespaceStyle(whitespaceStyle))
}

func statusMessageFooterHints(layout statusMessageLayout) []string {
	if layout.maxScroll == 0 {
		return []string{
			" c copy · esc close ",
			" c · esc ",
			" esc ",
		}
	}
	var position []string
	if layout.scroll > 0 {
		position = append(position, fmt.Sprintf("↑ %d", layout.scroll))
	}
	if below := layout.maxScroll - layout.scroll; below > 0 {
		position = append(position, fmt.Sprintf("↓ %d more", below))
	}
	where := strings.Join(position, " · ")
	return []string{
		" " + where + " · ↑/↓ scroll · c copy · esc close ",
		" " + where + " · ↑/↓ · c copy · esc ",
		" " + where + " · esc close ",
		" " + where + " ",
		" esc ",
	}
}

// handleStatusMessageKey handles keys while the status message overlay is open:
// Esc (or Enter) closes, arrow/page keys scroll long messages, and c copies the
// full message to the system clipboard.
func (m Model) handleStatusMessageKey(key string) (tea.Model, tea.Cmd) {
	layout := m.statusMessageLayout(m.mainPaneWidth()-4, m.bodyHeight()-2)
	pageStep := max(1, layout.visibleBodyRows-1)
	switch key {
	case "esc", "enter":
		m.statusMessage = statusMessageOverlay{}
	case "up", "k":
		m.statusMessage.scroll = input.Clamp(layout.scroll-1, 0, layout.maxScroll)
	case "down", "j":
		m.statusMessage.scroll = input.Clamp(layout.scroll+1, 0, layout.maxScroll)
	case "pgup", "ctrl+u", "b":
		m.statusMessage.scroll = input.Clamp(layout.scroll-pageStep, 0, layout.maxScroll)
	case "pgdown", "ctrl+d", " ":
		m.statusMessage.scroll = input.Clamp(layout.scroll+pageStep, 0, layout.maxScroll)
	case "home", "g":
		m.statusMessage.scroll = 0
	case "end", "G":
		m.statusMessage.scroll = layout.maxScroll
	case "c":
		if m.copyClipboard != nil {
			if err := m.copyClipboard(m.statusMessage.copyText()); err != nil {
				m.statusMessage.copied = false
				m.errText = "copy failed: " + err.Error()
			} else {
				m.statusMessage.copied = true
			}
		}
	}
	return m, nil
}

// handleStatusMessageMouse scrolls on mouse wheel and closes the overlay on a
// left click outside the modal box.
func (m Model) handleStatusMessageMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	m.drag = mouseDrag{}
	layout := m.statusMessageLayout(m.mainPaneWidth()-4, m.bodyHeight()-2)
	switch msg := msg.(type) {
	case tea.MouseWheelMsg:
		switch msg.Mouse().Button {
		case tea.MouseWheelUp:
			m.statusMessage.scroll = input.Clamp(layout.scroll-wheelScrollLines, 0, layout.maxScroll)
		case tea.MouseWheelDown:
			m.statusMessage.scroll = input.Clamp(layout.scroll+wheelScrollLines, 0, layout.maxScroll)
		}
	case tea.MouseClickMsg:
		mo := msg.Mouse()
		if mo.Button != tea.MouseLeft {
			return m, nil
		}
		insideBox := mo.X >= layout.boxLeft && mo.X < layout.boxLeft+layout.boxWidth &&
			mo.Y >= layout.boxTop && mo.Y < layout.boxTop+layout.boxHeight
		if !insideBox {
			m.statusMessage = statusMessageOverlay{}
		}
	}
	return m, nil
}
