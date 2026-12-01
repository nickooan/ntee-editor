package app

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/store"
)

// maxConversationCodeLines caps the code quoted above a conversation.
const maxConversationCodeLines = 8

// renderInspectComments draws the comments section: a row per thread of
// the live session, and the picked thread's whole conversation under it —
// the note box beside the code shows only the last message.
func (m Model) renderInspectComments(width, height int) string {
	panel := infoPanel{
		title:       "comments",
		subtitle:    "Your comment threads with the agent of a live review: Enter in the review comments on the selection.",
		keyHeader:   "THREAD",
		valueHeader: "WHERE · STATE · LAST MESSAGE",
		keyLegend:   true,
		legend: []panelLegendEntry{
			{"Ctrl+A · Enter", panelCommandStyle, "in a live review: select lines, then comment on them"},
		},
	}
	source, ok := m.inspectThreadSource()
	threads := m.inspectThreads()
	if !ok || len(threads) == 0 {
		panel.message = []string{"No comment threads in a live session. In a running review session or a pending edit session's review, select lines with Ctrl+A and press Enter to comment; finished sessions keep theirs in the message history and the agent edits details."}
		return panel.render(width, height)
	}
	panel.subtitle = "Your comment threads with the agent of " + sessionKindWord(source.kind) + " session " + source.session + "."
	picker := m.commentsPicker
	if !picker.focused {
		panel.titleHint = "press → to read the threads"
	}
	selected := input.Clamp(picker.index, 0, len(threads)-1)
	for index, thread := range threads {
		row := panelRow{label: thread.ID, pieces: m.threadSummaryPieces(thread)}
		if picker.focused && index == selected {
			row.label, row.selectedPiece = "▸ "+thread.ID, 1
		}
		panel.rows = append(panel.rows, row)
	}
	conversation := conversationLines(threads[selected], max(20, width-4))
	panel.after = append([]string{"", panelStrongStyle.Render("conversation · " + threads[selected].ID)}, conversation[min(picker.scroll, max(0, len(conversation)-1)):]...)
	return panel.render(width, height)
}

func sessionKindWord(kind extmsg.SessionKind) string {
	if kind == extmsg.SessionEdit {
		return "edit"
	}
	return "review"
}

// threadSummaryPieces is a thread's row: where, its state and size, and
// the first line of its last message.
func (m Model) threadSummaryPieces(thread store.ReviewThread) []string {
	stateStyle := panelGoodStyle
	switch {
	case thread.Outdated:
		stateStyle = panelDimStyle
	case thread.State == store.ThreadQueued:
		stateStyle = panelWarnStyle
	}
	pieces := []string{
		panelStrongStyle.Render(thread.Rel + " " + threadLinesLabel(thread)),
		stateStyle.Render(threadStateLabel(thread)),
		panelDimStyle.Render(strconv.Itoa(len(thread.Messages)) + " " + pluralize("message", len(thread.Messages))),
	}
	if last, ok := thread.LastMessage(); ok {
		first, _, _ := strings.Cut(last.Text, "\n")
		pieces = append(pieces, panelDimStyle.Render(threadAuthorLabel(last)+": "+truncateRunes(first, 60)))
	}
	return pieces
}

func threadAuthorLabel(message store.ReviewThreadMessage) string {
	if message.Author == store.ThreadAuthorAgent {
		if message.Agent != "" {
			return "@agent " + message.Agent
		}
		return "@agent"
	}
	return "@you"
}

// conversationLines lays a thread out in full: its quoted code, then each
// message under its author and time, word-wrapped to width.
func conversationLines(thread store.ReviewThread, width int) []string {
	lines := []string{panelDimStyle.Render(thread.Rel + " " + threadLinesLabel(thread) + " · " + threadStateLabel(thread))}
	for index, code := range thread.Code {
		if index == maxConversationCodeLines {
			lines = append(lines, panelDimStyle.Render("  … "+strconv.Itoa(len(thread.Code)-index)+" more lines"))
			break
		}
		lines = append(lines, panelDimStyle.Render("  │ "+truncateRunes(code, width-4)))
	}
	if thread.Selected != "" {
		lines = append(lines, panelDimStyle.Render("  selected: ")+panelStrongStyle.Render(truncateRunes(thread.Selected, width-12)))
	}
	for _, message := range thread.Messages {
		authorStyle := panelCurrentStyle
		if message.Author == store.ThreadAuthorAgent {
			authorStyle = panelGoodStyle
		}
		lines = append(lines, "", authorStyle.Render(threadAuthorLabel(message))+panelDimStyle.Render("  "+message.At.Format("15:04")))
		for _, line := range strings.Split(ansi.Wordwrap(message.Text, max(10, width-2), ""), "\n") {
			lines = append(lines, baseStyle.Render("  "+line))
		}
	}
	return lines
}
