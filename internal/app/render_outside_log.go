package app

import (
	"os"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/diff"
	"github.com/nickooan/ntee-editor/internal/outsidefiles"
	"github.com/nickooan/ntee-editor/internal/store"
)

const (
	// maxOutsideLogDiffRows caps the changed lines one log entry shows.
	maxOutsideLogDiffRows = 12
	// maxOutsideAskPreviewRows caps the changed lines an ask's box shows.
	maxOutsideAskPreviewRows = 8
	outsideAskPreviewWidth   = 72
)

// outsideEditChoice is the box asking the user to allow an agent's edit to
// a file outside the project: what it does, to which file, and a preview of
// the change.
func outsideEditChoice(ask *outsideEditAsk) choiceOverlay {
	change := ask.change
	body := []overlayLine{
		{text: homeShortPath(change.Path), style: overlayLinePath},
		{text: outsideAskByline(ask), style: overlayLineDim},
		{text: ""},
	}
	rows, more := outsideChangedRows(outsideActionOfChange(change), maxOutsideAskPreviewRows)
	for _, row := range rows {
		style := overlayLineAdded
		if row.removed {
			style = overlayLineRemoved
		}
		body = append(body, overlayLine{text: ansi.Truncate(row.marker()+row.text, outsideAskPreviewWidth, "…"), style: style})
	}
	if more > 0 {
		body = append(body, overlayLine{text: "… " + countText(more, "more changed line"), style: overlayLineDim})
	}
	if len(rows) == 0 {
		body = append(body, overlayLine{text: "(no line changes)", style: overlayLineDim})
	}
	body = append(body, overlayLine{text: ""}, overlayLine{text: "Allow writes it now and logs it · Reject leaves the file as it is", style: overlayLineDim})
	return choiceOverlay{
		kind:    choiceOutsideEdit,
		title:   "Agent wants to " + outsideActionIcon(change.Action) + " " + outsideActionBaseVerb(change.Action) + " a file outside the project",
		body:    body,
		choices: []string{"Allow", "Reject"},
	}
}

func outsideAskByline(ask *outsideEditAsk) string {
	parts := []string{}
	if ask.agent != "" {
		parts = append(parts, "agent "+ask.agent)
	}
	if ask.session != "" {
		parts = append(parts, "edit session "+ask.session)
	}
	parts = append(parts, "+"+strconv.Itoa(ask.change.Added)+" −"+strconv.Itoa(ask.change.Removed))
	return strings.Join(parts, " · ")
}

// renderOutsideLogPanel is the ext file edits pane: every logged action in
// order, newest at the bottom, scrolled from the end.
func (m Model) renderOutsideLogPanel(width, height int) string {
	return m.renderOutsideLog(m.outsideLogEntries(), m.outsideEdits.panel.scroll, width, height, "files outside the project · PgUp/PgDn scroll · End follow · Esc close")
}

// renderOutsideLog lays entries out oldest first, the view anchored scroll
// rows back from the end.
func (m Model) renderOutsideLog(entries []store.OutsideAction, scrollFromEnd, width, height int, hint string) string {
	header := []string{panelStrongStyle.Render(truncateRunes("ext file edits · "+strconv.Itoa(len(entries)), width))}
	header = append(header, wrappedHint(hint, width)...)
	if len(entries) == 0 {
		header = append(header, "", panelDimStyle.Render(ansi.Wordwrap("No edits outside the project yet. Agents' edits there show here as they happen.", width, "")))
		return strings.Join(header, "\n")
	}
	var body []string
	for index, action := range entries {
		if index > 0 {
			body = append(body, panelRuleStyle.Render(strings.Repeat("─", width)))
		}
		number := index + 1
		body = append(body, m.outsideEdits.renderCache.lines(action, number, width, func() []string {
			return outsideActionLines(action, number, width)
		})...)
	}
	visible := max(1, height-len(header))
	scroll := clampedOutsideLogScroll(scrollFromEnd, len(body), visible)
	var footer []string
	if scroll > 0 {
		footer = []string{panelWarnStyle.Render(truncateRunes("↓ newer below · End follows the log", width))}
		visible = max(1, visible-1)
		scroll = clampedOutsideLogScroll(scroll, len(body), visible)
	}
	end := len(body) - scroll
	start := max(0, end-visible)
	lines := append(header, body[start:end]...)
	for len(lines) < height-len(footer) {
		lines = append(lines, "")
	}
	return strings.Join(append(lines, footer...), "\n")
}

// outsideActionLines lays one action out: its number, time and kind, the
// file, who did it and how it was decided, then its changed lines, cut to
// the pane with an ellipsis.
func outsideActionLines(action store.OutsideAction, number, width int) []string {
	kind := outsidefiles.Action(action.Action)
	title := panelDimStyle.Render("#"+strconv.Itoa(number)+"  "+action.At.Format("15:04:05")+"  ") +
		outsideActionStyle(kind).Render(outsideActionIcon(kind)+" "+action.Action) +
		panelDimStyle.Render("  ") + panelGoodStyle.Render("+"+strconv.Itoa(action.Added)) +
		panelDimStyle.Render(" ") + panelBadStyle.Render("−"+strconv.Itoa(action.Removed))
	lines := []string{
		"",
		ansi.Truncate(title, width, "…"),
		baseStyle.Render("  " + truncatePathStart(homeShortPath(action.Path), max(4, width-2))),
		ansi.Truncate(outsideDecisionText(action), width, "…"),
	}
	rows, more := outsideChangedRows(action, maxOutsideLogDiffRows)
	for _, row := range rows {
		markerStyle, textStyle := diffMarkAddStyle, diffAddTextStyle
		if row.removed {
			markerStyle, textStyle = diffMarkDelStyle, diffDelTextStyle
		}
		text := ansi.Truncate(row.text, max(1, width-4), "…")
		lines = append(lines, baseStyle.Render("  ")+markerStyle.Render(row.marker())+textStyle.Render(padRight(text, max(0, width-4))))
	}
	if more > 0 {
		lines = append(lines, panelDimStyle.Render(truncateRunes("  … "+countText(more, "more changed line"), width)))
	}
	if action.BeforeTruncated || action.AfterTruncated {
		lines = append(lines, panelDimStyle.Render(truncateRunes("  … content cut at 256 KiB in the log", width)))
	}
	return lines
}

// outsideActionsSummary counts a session's outside actions by kind, and the
// ones not written: "3 · 2 modified, 1 created · 1 rejected".
func outsideActionsSummary(actions []store.OutsideAction) string {
	counts := map[string]int{}
	notWritten := 0
	for _, action := range actions {
		if !action.Applied() {
			notWritten++
			continue
		}
		counts[action.Action]++
	}
	var parts []string
	for _, kind := range []string{store.OutsideActionModified, store.OutsideActionCreated, store.OutsideActionDeleted} {
		if counts[kind] > 0 {
			parts = append(parts, strconv.Itoa(counts[kind])+" "+kind)
		}
	}
	summary := panelStrongStyle.Render(strconv.Itoa(len(actions)))
	if len(parts) > 0 {
		summary += panelDimStyle.Render(" · " + strings.Join(parts, ", "))
	}
	if notWritten > 0 {
		summary += panelBadStyle.Render(" · " + strconv.Itoa(notWritten) + " not written")
	}
	return summary
}

func outsideDecisionText(action store.OutsideAction) string {
	decision := map[string]string{
		store.OutsideDecisionAllowedByUser:    panelGoodStyle.Render("  allowed by you"),
		store.OutsideDecisionAllowedBySetting: panelGoodStyle.Render("  allowed by setting"),
		store.OutsideDecisionRejected:         panelBadStyle.Render("  rejected — not written"),
		store.OutsideDecisionNoAnswer:         panelWarnStyle.Render("  no answer — not written"),
	}[action.Decision]
	if decision == "" {
		decision = panelDimStyle.Render("  " + action.Decision)
	}
	if action.Agent != "" {
		decision += panelDimStyle.Render(" · " + action.Agent)
	}
	return decision
}

type outsideChangedRow struct {
	removed bool
	text    string
}

func (row outsideChangedRow) marker() string {
	if row.removed {
		return "- "
	}
	return "+ "
}

// outsideChangedRows are an action's changed lines, removed before added
// per hunk, at most limit; more counts the rest.
func outsideChangedRows(action store.OutsideAction, limit int) (rows []outsideChangedRow, more int) {
	before, after := splitContentLines(action.Before), splitContentLines(action.After)
	if outsidefiles.Action(action.Action) == outsidefiles.ActionDeleted {
		after = nil
	}
	for _, op := range diff.Lines(before, after) {
		var row outsideChangedRow
		switch op.Kind {
		case diff.Delete:
			row = outsideChangedRow{removed: true, text: before[op.AIdx]}
		case diff.Insert:
			row = outsideChangedRow{text: after[op.BIdx]}
		default:
			continue
		}
		if len(rows) == limit {
			more++
			continue
		}
		row.text = strings.ReplaceAll(row.text, "\t", "    ")
		rows = append(rows, row)
	}
	return rows, more
}

func splitContentLines(content string) []string {
	if content == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}

func outsideActionIcon(action outsidefiles.Action) string {
	switch action {
	case outsidefiles.ActionCreated:
		return "✚"
	case outsidefiles.ActionDeleted:
		return "✖"
	}
	return "✎"
}

func outsideActionBaseVerb(action outsidefiles.Action) string {
	switch action {
	case outsidefiles.ActionCreated:
		return "create"
	case outsidefiles.ActionDeleted:
		return "delete"
	}
	return "modify"
}

func outsideActionStyle(action outsidefiles.Action) lipgloss.Style {
	switch action {
	case outsidefiles.ActionCreated:
		return panelGoodStyle
	case outsidefiles.ActionDeleted:
		return panelBadStyle
	}
	return panelWarnStyle
}

// homeShortPath writes the home folder as ~.
func homeShortPath(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, home+string(os.PathSeparator)); ok {
		return "~/" + rest
	}
	return path
}

// truncatePathStart keeps a path's end — the file name — and cuts its start
// with an ellipsis.
func truncatePathStart(path string, width int) string {
	if ansi.StringWidth(path) <= width {
		return path
	}
	runes := []rune(path)
	keep := max(1, width-1)
	return "…" + string(runes[max(0, len(runes)-keep):])
}
