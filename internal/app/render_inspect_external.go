package app

import (
	"fmt"
	"strings"

	"github.com/nickooan/ntee-editor/internal/store"
)

// renderInspectExternal draws the external-messages panel: the socket's
// status, the global on/off switch and history limit, and this project's
// saved-message count with the way into the history view.
func (m Model) renderInspectExternal(width, height int) string {
	picker := m.externalPicker
	panel := infoPanel{
		title:       "external",
		subtitle:    "Let other programs (coding agents, scripts) open files and send reviews to this editor.",
		keyHeader:   "SETTING",
		valueHeader: "VALUE",
		legend: []panelLegendEntry{
			{"ntee --msg open <file>#L<n>", panelCommandStyle, "open a file at a line"},
			{"ntee --msg review <files…>", panelCommandStyle, "review changed files (or pipe paths on stdin)"},
			{"ext on|off · ext files ask|allow · ext opcmd ask|allow · ext sessions ask|direct · ext limit <n>", panelCommandStyle, "the same switches from the @inspection > bar"},
		},
	}
	if !picker.focused {
		panel.titleHint = "press → to change"
	}

	socket := panelGoodStyle.Render("● listening") + panelDimStyle.Render("  "+m.external.socketPath)
	if m.external.socketProblem != "" {
		socket = panelBadStyle.Render("● not listening") + panelDimStyle.Render("  "+m.external.socketProblem)
	}

	accept, outsideEdits, opCommands, sessionStart, limit := panelDimStyle.Render("loading…"), panelDimStyle.Render("loading…"), panelDimStyle.Render("loading…"), panelDimStyle.Render("loading…"), panelDimStyle.Render("loading…")
	if m.external.settingsLoaded {
		accept = panelBadStyle.Render("off") + panelDimStyle.Render("  senders are told messages are disabled")
		if m.external.settings.Enabled {
			accept = panelGoodStyle.Render("on") + panelDimStyle.Render("  requests are accepted (and confirmed when you are busy)")
		}
		if m.onlyFile != "" {
			// This window never listens, whatever the global switch says.
			global := "off"
			if m.external.settings.Enabled {
				global = "on"
			}
			accept = panelDimStyle.Render("disabled") + panelDimStyle.Render("  single-file mode — the global switch is "+global+" for folder windows")
		}
		outsideEdits = panelStrongStyle.Render("● ask first") + panelDimStyle.Render("  ○ allow — agents' edits to files outside this project wait for your OK, then are logged")
		if m.external.settings.OutsideEditPolicy == store.OutsideEditPolicyAllow {
			outsideEdits = panelDimStyle.Render("○ ask first  ") + panelStrongStyle.Render("● allow") + panelDimStyle.Render("  — agents' edits to files outside this project are written at once and logged")
		}
		opCommands = panelStrongStyle.Render("● ask first") + panelDimStyle.Render("  ○ allow — agents' changes to Ctrl+R op-commands wait for your OK")
		if m.external.settings.OpCommandPolicy == store.OpCommandPolicyAllow {
			opCommands = panelDimStyle.Render("○ ask first  ") + panelStrongStyle.Render("● allow") + panelDimStyle.Render("  — agents' changes to Ctrl+R op-commands apply at once")
		}
		sessionStart = panelStrongStyle.Render("● ask first") + panelDimStyle.Render("  ○ start directly — a review, tour or staged edits waits for your OK")
		if m.external.settings.SessionAutoStart {
			sessionStart = panelDimStyle.Render("○ ask first  ") + panelStrongStyle.Render("● start directly") + panelDimStyle.Render("  — sessions open at once with a short notice")
		}
		limit = panelStrongStyle.Render(fmt.Sprintf("%d", m.external.settings.HistoryLimit)) +
			panelDimStyle.Render(fmt.Sprintf("  latest messages kept per project (%d–%d)", store.MinExternalHistoryLimit, store.MaxExternalHistoryLimit))
	}
	if picker.editingLimit {
		limit = panelPickedStyle.Render(picker.limitInput+"▏") + panelPickedNoteStyle.Render("  Enter save · Esc cancel")
	}
	history := panelStrongStyle.Render(fmt.Sprintf("%d saved", m.external.savedCount)) + panelDimStyle.Render("  ▸ view history")

	rows := []panelRow{
		{label: "socket", pieces: []string{socket}},
		{label: "accept messages", pieces: []string{accept}},
		{label: "ext file edits", pieces: []string{outsideEdits}},
		{label: "op-commands", pieces: []string{opCommands}},
		{label: "agent sessions", pieces: []string{sessionStart}},
		{label: "history limit", pieces: []string{limit}},
		{label: "this project", pieces: []string{history}},
	}
	if picker.focused && !picker.editingLimit {
		rows[1+picker.index].selectedPiece = 1
		rows[1+picker.index].label = "▸ " + strings.TrimSpace(rows[1+picker.index].label)
	}
	panel.rows = rows
	return panel.render(width, height)
}
