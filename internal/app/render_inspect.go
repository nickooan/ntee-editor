package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/nickooan/ntee-editor/internal/config"
	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/lsp"
	"github.com/nickooan/ntee-editor/internal/store"
	"github.com/nickooan/ntee-editor/internal/view"
)

// renderInspectMain draws the right info pane for the selected menu item.
func (m Model) renderInspectMain(width, height int) string {
	switch m.inspectMenu {
	case inspectMenuLSP:
		return m.renderInspectLSP(width, height)
	case inspectMenuSystem:
		return m.renderInspectSystem(width, height)
	case inspectMenuOpCommands:
		return m.renderInspectOpCommands(width, height)
	case inspectMenuKeybinds:
		return m.renderInspectKeybinds(width, height)
	case inspectMenuCodeStyle:
		return m.renderInspectCodeStyle(width, height)
	case inspectMenuExternal:
		return m.renderInspectExternal(width, height)
	case inspectMenuAgentEdits:
		return m.renderInspectAgentEdits(width, height)
	default:
		return m.renderInspectDB(width, height)
	}
}

var (
	panelGoodStyle    lipgloss.Style
	panelWarnStyle    lipgloss.Style
	panelBadStyle     lipgloss.Style
	panelDimStyle     lipgloss.Style
	panelStrongStyle  lipgloss.Style
	panelCurrentStyle lipgloss.Style
	// The highlighted line of a focused list, on the selection bar.
	panelPickedStyle     lipgloss.Style
	panelPickedNoteStyle lipgloss.Style
)

func rebuildInspectStyles() {
	panelGoodStyle = lipgloss.NewStyle().Foreground(colGreen).Background(colBg)
	panelWarnStyle = lipgloss.NewStyle().Foreground(colYellow).Background(colBg)
	panelBadStyle = lipgloss.NewStyle().Foreground(colRed).Background(colBg)
	panelDimStyle = lipgloss.NewStyle().Foreground(colComment).Background(colBg)
	panelStrongStyle = lipgloss.NewStyle().Bold(true).Foreground(colFg).Background(colBg)
	panelCurrentStyle = lipgloss.NewStyle().Bold(true).Foreground(colYellow).Background(colBg)
	panelPickedStyle = lipgloss.NewStyle().Bold(true).Foreground(colFg).Background(colSelection)
	panelPickedNoteStyle = lipgloss.NewStyle().Foreground(colYellow).Background(colSelection)
}

const usageBarCells = 10

func (m Model) renderInspectSystem(width, height int) string {
	picker := m.stylePicker
	available := panelRow{label: "available", stacked: true}
	focus := max(0, slices.Index(syntaxStyles, m.cfg.Theme.Syntax))
	if picker.focused {
		focus = picker.index
	}
	// The panel's other rows, borders, the preview and the legend take
	// about this many lines; the list scrolls in what is left.
	reserved := 14
	if picker.focused {
		reserved += len(strings.Split(stylePreviewSample, "\n")) + 1
	}
	first, last := styleListWindow(len(syntaxStyles), focus, height-reserved)
	nameWidth := 0
	for _, name := range syntaxStyles {
		nameWidth = max(nameWidth, len(name))
	}
	// The value column (the table's borders and "color style" key take the
	// rest) shows aligned names, the note, and the swatch when they fit;
	// a narrow pane gets just the name and the note.
	const noteWidth, swatchWidth = 9, 13
	withSwatches := panelInnerWidth(width)-len("color style")-7 >= 2+nameWidth+noteWidth+2+swatchWidth
	if first > 0 {
		available.pieces = append(available.pieces, panelDimStyle.Render(fmt.Sprintf("  ▲ %d more", first)))
	}
	for index := first; index < last; index++ {
		name := syntaxStyles[index]
		current := name == m.cfg.Theme.Syntax
		highlighted := picker.focused && index == picker.index
		marker, nameStyle, noteStyle := "  ", panelLabelStyle, panelDimStyle
		switch {
		case highlighted:
			marker, nameStyle, noteStyle = "▸ ", panelPickedStyle, panelPickedNoteStyle
			available.selectedPiece = len(available.pieces) + 1
		case current:
			marker, nameStyle = "● ", panelCurrentStyle
		}
		var piece string
		switch {
		case withSwatches:
			note := strings.Repeat(" ", noteWidth)
			if current {
				note = "  current"
			}
			piece = nameStyle.Render(marker+padRight(name, nameWidth)) + noteStyle.Render(note+"  ") + paletteSwatch(uiPaletteFor(name))
		case current:
			piece = nameStyle.Render(marker+name) + noteStyle.Render("  current")
		default:
			piece = nameStyle.Render(marker + name)
		}
		available.pieces = append(available.pieces, piece)
	}
	if last < len(syntaxStyles) {
		available.pieces = append(available.pieces, panelDimStyle.Render(fmt.Sprintf("  ▼ %d more", len(syntaxStyles)-last)))
	}
	panel := infoPanel{
		title:       "system",
		subtitle:    "Editor build and appearance.",
		keyHeader:   "SETTING",
		valueHeader: "VALUE",
		rows: []panelRow{
			{label: "version", pieces: []string{panelStrongStyle.Render(versionTag())}},
			{label: "color style", pieces: []string{panelCurrentStyle.Render(m.cfg.Theme.Syntax+"  ") + paletteSwatch(activePalette)}},
			available,
		},
		legend: []panelLegendEntry{
			{"syscolor <name>", panelCommandStyle, "switch the editor's color style"},
		},
	}
	if picker.focused {
		panel.rows = append(panel.rows, panelRow{label: "preview", stacked: true, pieces: stylePreviewPieces(picker.preview, uiPaletteFor(syntaxStyles[picker.index]))})
	} else {
		panel.titleHint = "press → to choose a style"
	}
	return panel.render(width, height)
}

// styleListWindow is the [first, last) slice of a count-long list shown in
// room rows, keeping focus in view and leaving a row for each "more" marker
// it needs. room never drops below a usable few.
func styleListWindow(count, focus, room int) (first, last int) {
	room = max(room, 5)
	if count <= room {
		return 0, count
	}
	visible := room - 2 // a marker above and below
	first = input.Clamp(focus-visible/2, 0, count-visible)
	last = first + visible
	// At either end a marker is not needed: give its row to the list.
	if first == 0 {
		last++
	} else if last == count {
		first--
	}
	return first, last
}

// paletteSwatch is a small strip of a palette: its accents as dots on its
// own background, so the list shows what each style looks like.
func paletteSwatch(palette uiPalette) string {
	background := lipgloss.Color(palette.background)
	var builder strings.Builder
	builder.WriteString(lipgloss.NewStyle().Background(background).Render(" "))
	for _, accent := range []string{palette.aqua, palette.green, palette.yellow, palette.orange, palette.red, palette.purple} {
		builder.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(accent)).Background(background).Render("● "))
	}
	return builder.String()
}

// stylePreviewPieces draws the sample on the previewed style's own
// background and foreground, as one block, so the preview looks like the
// editor would.
func stylePreviewPieces(preview [][]view.HighlightSegment, palette uiPalette) []string {
	lines := strings.Split(stylePreviewSample, "\n")
	blockWidth := 0
	for _, line := range lines {
		blockWidth = max(blockWidth, len([]rune(line)))
	}
	blockWidth += 2 // a cell of margin on each side
	fill := lipgloss.NewStyle().Foreground(lipgloss.Color(palette.foreground)).Background(lipgloss.Color(palette.background))
	pieces := make([]string, 0, len(lines))
	for index, line := range lines {
		body := fill.Render(padRight(line, blockWidth-2))
		if index < len(preview) && preview[index] != nil {
			body = renderSegmentsBg(preview[index], 0, blockWidth-2, palette.background, fill, config.DefaultTabWidth)
		}
		pieces = append(pieces, fill.Render(" ")+body+fill.Render(" "))
	}
	return pieces
}

func (m Model) renderInspectDB(width, height int) string {
	panel := infoPanel{
		title:       "ntee-db",
		subtitle:    "This project's store: recent files, undo history, drafts and session.",
		keyHeader:   "METRIC",
		valueHeader: "VALUE",
		sections:    []panelSection{connectionsSection(m.dbConnections(), time.Now())},
		legend: []panelLegendEntry{
			{"db compact", panelCommandStyle, "drop dead records from the main log"},
			{"db relieve", panelCommandStyle, "also rewrite blobs, releasing orphaned ones"},
		},
	}
	switch {
	case m.inspectLoading:
		panel.message = []string{"Gathering store statistics…"}
		return panel.render(width, height)
	case errors.Is(m.inspectInfoErr, store.ErrNoStats):
		panel.message = []string{"In-memory store (persistence disabled) — no statistics."}
		return panel.render(width, height)
	}

	info := m.inspectInfo
	blobs := usageSummary(info.BlobTotalBytes, info.BlobLiveBytes, "orphaned")
	if m.inspectInfoErr != nil {
		blobs = []string{panelBadStyle.Render("blob scan failed: " + m.inspectInfoErr.Error())}
	}
	generations := panelStrongStyle.Render(fmt.Sprintf("%d", info.Generations))
	if info.Generations > 1 {
		generations += panelBadStyle.Render("  stray file — run db relieve")
	}
	panel.rows = []panelRow{
		{label: "records", pieces: []string{panelStrongStyle.Render(fmt.Sprintf("%d", info.Records))}},
		{label: "main log", pieces: usageSummary(info.MainBytes, info.LiveBytes, "dead")},
		{label: "blobs", pieces: blobs},
		{label: "generations", pieces: []string{generations}},
	}
	if m.inspectBusy != "" {
		panel.after = []string{panelWarnStyle.Render("db " + m.inspectBusy + " running…")}
	}
	return panel.render(width, height)
}

// usageSummary is "<total>  ██████░░░░" and "<live> live · <waste>
// <wasteLabel> (<pct>)" as two row pieces: the bar shows the live share, and
// the waste percentage turns yellow at 30% and red at 60% — the point where
// compacting pays off.
func usageSummary(total, live int64, wasteLabel string) []string {
	waste := max(0, total-live)
	filled := 0
	if total > 0 {
		filled = int((live*usageBarCells + total/2) / total)
	}
	wasteStyle := panelDimStyle
	switch share := percentValue(waste, total); {
	case share >= 60:
		wasteStyle = panelBadStyle
	case share >= 30:
		wasteStyle = panelWarnStyle
	}
	return []string{
		panelStrongStyle.Render(padTo(humanBytes(total), 8)) +
			panelGoodStyle.Render(strings.Repeat("█", filled)) +
			panelDimStyle.Render(strings.Repeat("░", usageBarCells-filled)),
		panelGoodStyle.Render(humanBytes(live)+" live") + panelDimStyle.Render(" · ") +
			wasteStyle.Render(fmt.Sprintf("%s %s (%s)", humanBytes(waste), wasteLabel, percent(waste, total))),
	}
}

func (m Model) renderInspectLSP(width, height int) string {
	panel := infoPanel{
		title:       "lsp",
		subtitle:    "Language servers start on demand when a matching file opens.",
		keyHeader:   "LANGUAGE",
		valueHeader: "STATUS",
		legend: []panelLegendEntry{
			{"lsp start|stop|restart <lang|all>", panelCommandStyle, "this session only — the config is unchanged (a stopped server starts again when a file needs it)"},
			{"lsp enable <lang|all>", panelCommandStyle, "start now and save enable: true to your config"},
			{"lsp disable <lang|all>", panelCommandStyle, "stop and save enable: false"},
		},
	}
	statuses := m.lsp.Statuses()
	if len(statuses) == 0 {
		panel.message = []string{"LSP is disabled globally (lsp.enabled: false). `lsp enable all` writes the config; restart ntee to apply."}
		return panel.render(width, height)
	}
	picker := m.lspPicker
	if !picker.focused {
		panel.titleHint = "press → to start, stop, enable or disable a server"
	}
	selected := input.Clamp(picker.index, 0, len(statuses)-1)
	for index, status := range statuses {
		highlighted := picker.focused && index == selected
		row := panelRow{label: status.Lang, pieces: []string{renderLSPState(status, highlighted && !picker.menuOpen)}}
		if highlighted {
			row.stacked = true
			if picker.menuOpen {
				actions := lspActionsFor(status.State)
				action := input.Clamp(picker.action, 0, len(actions)-1)
				row.pieces = append(row.pieces, renderLSPActions(actions, action)...)
				row.selectedPiece = 2 + action
			} else {
				row.selectedPiece = 1
			}
		}
		panel.rows = append(panel.rows, row)
	}
	return panel.render(width, height)
}

// renderLSPState is a language's status line; picked draws it as the
// highlighted line of the focused list.
func renderLSPState(status lsp.LangStatus, picked bool) string {
	marker := ""
	if picked {
		marker = "▸ "
	}
	var text string
	style := panelDimStyle
	switch status.State {
	case lsp.LangRunning:
		text, style = marker+"● running", panelGoodStyle
	case lsp.LangStopped:
		text, style = marker+"○ stopped", panelWarnStyle
	default:
		text = marker + "⊘ disabled"
		if status.Reason != "" {
			text += " — " + status.Reason
		}
	}
	if picked {
		style = style.Background(colSelection).Bold(true)
	}
	return style.Render(text)
}

// renderLSPActions is the action dropdown under the picked language.
func renderLSPActions(actions []lspAction, highlighted int) []string {
	labelWidth := 0
	for _, action := range actions {
		labelWidth = max(labelWidth, len([]rune(action.label))+2)
	}
	lines := make([]string, len(actions))
	for index, action := range actions {
		marker, labelStyle, detailStyle := "  ", panelDimStyle, panelDimStyle
		if index == highlighted {
			marker, labelStyle, detailStyle = "▸ ", panelPickedStyle, panelPickedNoteStyle
		}
		lines[index] = labelStyle.Render(marker+padTo(action.label, labelWidth)) + detailStyle.Render(action.detail)
	}
	return lines
}

// humanBytes formats a byte count for the inspection pane (B/KB/MB/GB).
func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fGB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

// percent renders part/total as "N%", guarding the empty store.
func percent(part, total int64) string {
	return fmt.Sprintf("%d%%", percentValue(part, total))
}

func percentValue(part, total int64) int64 {
	if total <= 0 {
		return 0
	}
	return part * 100 / total
}
