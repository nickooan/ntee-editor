package app

import (
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/keymap"
	"github.com/nickooan/ntee-editor/internal/store"
)

// reviewLineSelection is the review's Ctrl+A selection, the editor's
// progressive select on diff rows: the word under the cursor, then the
// whole row (line mode), which Shift+↑/↓ extend. Only a live review that
// takes comments has one.
type reviewLineSelection struct {
	active    bool
	lineMode  bool
	anchorRow int
	// columnFrom/columnTo: the word on the cursor row (rune columns, end
	// exclusive) before line mode.
	columnFrom, columnTo int
}

// rows is the selection's row range with the cursor at cursorRow.
func (selection reviewLineSelection) rows(cursorRow int) (from, to int) {
	if !selection.lineMode {
		return cursorRow, cursorRow
	}
	return min(selection.anchorRow, cursorRow), max(selection.anchorRow, cursorRow)
}

// diffMarks is the selection as the diff renderer draws it.
func (selection reviewLineSelection) diffMarks(cursorRow int) diffRowSelection {
	if !selection.active {
		return diffRowSelection{}
	}
	from, to := selection.rows(cursorRow)
	return diffRowSelection{active: true, lineMode: selection.lineMode, from: from, to: to, columnFrom: selection.columnFrom, columnTo: selection.columnTo}
}

// expandReviewSelection is Ctrl+A: the first press selects the word under
// the cursor (the whole row when that is all there is), the next the whole
// row, latching line mode.
func (m Model) expandReviewSelection() Model {
	file, ok := m.selectedReviewFile()
	if !ok || !file.loaded() || len(file.document.rows) == 0 {
		return m
	}
	row := m.review.position.row
	text := []rune(file.document.rowText(row))
	if !m.review.lineSelection.active {
		word := wordRange(text, m.review.position.column)
		if word.end > word.start && (word.start > 0 || word.end < len(text)) {
			m.review.lineSelection = reviewLineSelection{active: true, anchorRow: row, columnFrom: word.start, columnTo: word.end}
			m.review.position.column = word.end
			return m
		}
	}
	anchor := row
	if m.review.lineSelection.lineMode {
		anchor = m.review.lineSelection.anchorRow
	}
	m.review.lineSelection = reviewLineSelection{active: true, lineMode: true, anchorRow: anchor}
	return m
}

// extendReviewSelection is Shift+↑/↓ over a line-mode selection: the
// cursor moves and the selection follows it.
func (m Model) extendReviewSelection(dy int) Model {
	m.review.position = m.review.position.moved(dy, m.reviewSpan())
	return m
}

// reviewCommentAnchor is what a new comment is on: the selection, or the
// cursor's row when there is none — new-side lines, the rows' text, and a
// word's span.
type reviewCommentAnchor struct {
	rel                  string
	line, lineTo         int // 1-based new-side lines
	columnFrom, columnTo int // 1-based inclusive, 0 = whole lines
	code                 []string
	selected             string
}

func (anchor reviewCommentAnchor) linesLabel() string {
	return threadLinesLabel(store.ReviewThread{Line: anchor.line, LineTo: anchor.lineTo})
}

// reviewCommentAnchorAt is the anchor of the selection over the selected
// file's rows. Removed rows are quoted as removed; the lines are those of
// the rows still in the file (a selection of removed rows only sits on the
// line after them).
func (m Model) reviewCommentAnchorAt() (reviewCommentAnchor, bool) {
	file, ok := m.selectedReviewFile()
	if !ok || !file.loaded() || len(file.document.rows) == 0 {
		return reviewCommentAnchor{}, false
	}
	cursorRow := m.review.position.row
	selection := m.review.lineSelection
	if !selection.active {
		selection = reviewLineSelection{active: true, lineMode: true, anchorRow: cursorRow}
	}
	from, to := selection.rows(cursorRow)
	rows := file.document.rows
	anchor := reviewCommentAnchor{rel: file.workspaceRel}
	for row := from; row <= to && row < len(rows); row++ {
		text := file.document.rowText(row)
		if rows[row].kind == diffDel {
			anchor.code = append(anchor.code, "- "+text)
			continue
		}
		anchor.code = append(anchor.code, "  "+text)
		if anchor.line == 0 {
			anchor.line = rows[row].bufLine + 1
		}
		anchor.lineTo = rows[row].bufLine + 1
	}
	if anchor.line == 0 {
		anchor.line = diffRowBufLine(rows, to) + 1
		anchor.lineTo = anchor.line
	}
	if !selection.lineMode && selection.columnTo > selection.columnFrom {
		runes := []rune(file.document.rowText(cursorRow))
		end := min(selection.columnTo, len(runes))
		start := min(selection.columnFrom, end)
		anchor.columnFrom, anchor.columnTo, anchor.selected = start+1, end, string(runes[start:end])
	}
	return anchor, true
}

// reviewCommentDraft is the comment bar: the text being written, the
// anchor it is on, and the thread it answers ("" = a new one). Esc closes
// the bar but keeps the draft for the same anchor.
type reviewCommentDraft struct {
	open   bool
	input  multiLineInput
	thread string
	anchor reviewCommentAnchor
	// inPane: the draft is written in the comments pane's conversation
	// (review_threads_panel.go) instead of the status bar.
	inPane bool
}

// The comment bar's caps: a comment is a few lines beside the code — a
// longer talk belongs in the agent's terminal.
const (
	maxCommentLines   = 12
	commentBarMaxRows = 5
)

// openReviewComment is Enter in a live review: a new comment on the
// selection (or the cursor's line), or an answer on the thread already on
// that line.
func (m Model) openReviewComment() Model {
	anchor, ok := m.reviewCommentAnchorAt()
	if !ok {
		return m
	}
	thread := ""
	if !m.review.lineSelection.active {
		thread = m.threadOnLine(anchor.rel, anchor.line)
	}
	draft := m.review.comment
	sameDraft := draft.thread == thread && draft.anchor.rel == anchor.rel && draft.anchor.line == anchor.line &&
		draft.anchor.lineTo == anchor.lineTo && draft.anchor.columnFrom == anchor.columnFrom
	if !sameDraft {
		draft = reviewCommentDraft{thread: thread}
	}
	draft.anchor, draft.open = anchor, true
	if thread != "" {
		// The thread keeps its own anchor.
		if source, ok := m.reviewThreadSource(); ok {
			for _, existing := range m.threadsOf(source) {
				if existing.ID == thread {
					draft.anchor = reviewCommentAnchor{rel: existing.Rel, line: existing.Line, lineTo: existing.LineTo, columnFrom: existing.ColumnFrom, columnTo: existing.ColumnTo, code: existing.Code, selected: existing.Selected}
				}
			}
		}
	}
	m.review.comment = draft
	return m
}

// threadOnLine is the open (not outdated) thread whose lines hold line in
// rel, "" for none.
func (m Model) threadOnLine(rel string, line int) string {
	source, ok := m.reviewThreadSource()
	if !ok {
		return ""
	}
	for _, thread := range m.threadsOf(source) {
		if thread.Rel == rel && !thread.Outdated && line >= thread.Line && line <= max(thread.LineTo, thread.Line) {
			return thread.ID
		}
	}
	return ""
}

// handleReviewCommentKey drives the open comment bar: text editing with
// newlines (Shift+Enter or Ctrl+J), ↑/↓ between its lines, Enter to send
// (after the confirm), Esc to close it keeping the draft.
func (m Model) handleReviewCommentKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	draft := m.review.comment
	if draft.inPane {
		if next, handled := m.handlePaneChatKey(msg.String()); handled {
			return next, nil
		}
	}
	switch key := msg.String(); key {
	case "esc":
		draft.open = false
		m.review.comment = draft
		return m, nil
	case "enter":
		if strings.TrimSpace(draft.input.text) == "" {
			m.errText = "write the comment first — Esc closes the bar"
			return m, nil
		}
		m.choice = m.sendReviewCommentChoice()
		return m, nil
	case "up", "down":
		dy := map[string]int{"up": -1, "down": 1}[key]
		if moved, ok := draft.input.movedLine(dy); ok {
			draft.input = moved
			m.review.comment = draft
		}
		return m, nil
	}
	edited, changed, _ := draft.input.editKey(msg)
	if changed {
		if problem := commentTooLong(edited.text); problem != "" {
			m.errText = problem
			return m, nil
		}
	}
	draft.input = edited
	m.review.comment = draft
	return m, nil
}

// pasteReviewComment lands a paste in the open comment bar, newlines kept.
func (m Model) pasteReviewComment(text string) Model {
	edited := m.review.comment.input.inserted(pastedText(text))
	if problem := commentTooLong(edited.text); problem != "" {
		m.errText = problem
		return m
	}
	m.review.comment.input = edited
	return m
}

// commentTooLong says why a comment is over its caps, "" when it fits.
func commentTooLong(text string) string {
	switch {
	case len(text) > extmsg.MaxCommentBytes:
		return "a comment holds at most " + strconv.Itoa(extmsg.MaxCommentBytes>>10) + " KiB — say more in the agent's terminal"
	case strings.Count(text, "\n")+1 > maxCommentLines:
		return "a comment holds at most " + strconv.Itoa(maxCommentLines) + " lines — say more in the agent's terminal"
	}
	return ""
}

// sendReviewCommentChoice asks before a comment goes to the agent.
func (m Model) sendReviewCommentChoice() choiceOverlay {
	draft := m.review.comment
	source, _ := m.reviewThreadSource()
	target := draft.anchor.rel + " " + draft.anchor.linesLabel()
	if draft.thread != "" {
		target = "comment " + draft.thread + " · " + target
	}
	body := []overlayLine{{text: target, style: overlayLineStrong}}
	lines := strings.Split(strings.TrimSpace(draft.input.text), "\n")
	for index, line := range lines {
		if index == 3 {
			body = append(body, overlayLine{text: "… " + strconv.Itoa(len(lines)-index) + " more lines", style: overlayLineDim})
			break
		}
		body = append(body, overlayLine{text: line, style: overlayLinePlain})
	}
	waiting := false
	switch source.kind {
	case extmsg.SessionReview:
		waiting = len(m.session.waiters) > 0
	case extmsg.SessionEdit:
		waiting = len(m.agentEdits.waiters[source.session]) > 0
	}
	if waiting {
		body = append(body, overlayLine{text: "the agent is waiting — it reads this now", style: overlayLineHighlight})
	} else {
		body = append(body, overlayLine{text: "the agent reads this on its next wait", style: overlayLineHighlight})
	}
	if record, ok := m.agentEditsPendingRecord(source.session); ok && source.kind == extmsg.SessionEdit && record.Phase() == store.PhaseReady {
		body = append(body, overlayLine{text: "edit session " + source.session + " goes back to editing for the agent's follow-ups", style: overlayLineDim})
	}
	return choiceOverlay{kind: choiceSendReviewComment, title: "Send to the agent?", body: body, choices: []string{"Send", "Cancel"}}
}

// sendReviewComment adds the draft to its thread (or starts one), clears
// the bar, and gets it to the agent: at once to a waiting agent, else on
// its next wait. A ready edit session is asked for changes for it.
func (m Model) sendReviewComment() (Model, tea.Cmd) {
	source, ok := m.reviewThreadSource()
	draft := m.review.comment
	text := strings.TrimSpace(draft.input.text)
	if !ok || text == "" {
		return m, nil
	}
	threads := m.threadsOf(source)
	if err := store.CheckReviewThreadRoom(threads, draft.thread, len(text)+len(strings.Join(draft.anchor.code, "\n"))); err != nil {
		m.errText = err.Error()
		return m, nil
	}
	message := store.ReviewThreadMessage{Author: store.ThreadAuthorUser, Text: text, At: time.Now()}
	threads = slices.Clone(threads)
	id := draft.thread
	if index := slices.IndexFunc(threads, func(thread store.ReviewThread) bool { return thread.ID == id }); id != "" && index >= 0 {
		thread := threads[index]
		thread.Messages = append(slices.Clip(thread.Messages), message)
		thread.State = store.ThreadQueued
		threads[index] = thread
	} else {
		id = m.nextThreadID()
		number, _ := strconv.Atoi(strings.TrimPrefix(id, "c"))
		m.lastThreadNumber = number
		anchor := draft.anchor
		threads = append(threads, store.ReviewThread{
			ID: id, Rel: anchor.rel, Line: anchor.line, LineTo: anchor.lineTo,
			ColumnFrom: anchor.columnFrom, ColumnTo: anchor.columnTo,
			Code: append([]string{}, anchor.code...), Selected: anchor.selected,
			State: store.ThreadQueued, Messages: []store.ReviewThreadMessage{message},
		})
	}
	m.review.comment = reviewCommentDraft{}
	m.review.lineSelection = reviewLineSelection{}
	m, save := m.withThreads(source, threads)
	m = m.activateThreadNote(draft.anchor.rel, id)
	if draft.inPane {
		// The chat goes on in the pane: a fresh input, the newest message in
		// view.
		m = m.openPaneChat(id)
	}

	switch source.kind {
	case extmsg.SessionReview:
		next, deliver, delivered := m.deliverReviewSessionComments(nil)
		m = next
		if delivered {
			m.notice = "💬 comment " + id + " sent — the agent is reading it"
		} else {
			m.notice = "💬 comment " + id + " queued — the agent reads it on its next wait"
		}
		return m, tea.Batch(save, deliver)
	case extmsg.SessionEdit:
		if record, ok := m.agentEditsPendingRecord(source.session); ok && record.Phase() == store.PhaseReady {
			// The session goes back to editing for the comments; the agents
			// hear them once that is saved (handleEditThreadsSaved).
			m, request := m.saveEditThreadsCmd(source.session, m.threadsOf(source), []string{id})
			m.notice = "💬 comment " + id + " — asking the agent…"
			return m, tea.Batch(save, request)
		}
		waiting := len(m.agentEdits.waiters[source.session]) > 0
		m, deliver := m.deliverEditComments(source, nil)
		if waiting {
			m.notice = "💬 comment " + id + " sent — the agent is reading it"
		} else {
			m.notice = "💬 comment " + id + " queued — the agent reads it on its next wait or edit"
		}
		return m, tea.Batch(save, deliver)
	}
	return m, save
}

// handleReviewCommentingKey takes the keys a live review gives to comments
// — Ctrl+A, Shift+↑/↓ over a line selection, Enter, and Esc clearing the
// selection — before the review's own. handled false leaves the key to
// the review; in any other review these keys are never taken here.
func (m Model) handleReviewCommentingKey(key string) (Model, bool) {
	if !m.reviewTakesComments() {
		return m, false
	}
	switch {
	case isThreadsPanelKey(key):
		return m.openThreadsPanel(), true
	case m.keys.Matches(keymap.ExpandSelection, key):
		return m.pauseAutoDrive().expandReviewSelection(), true
	case key == "enter":
		return m.pauseAutoDrive().openReviewComment(), true
	case key == "esc" && m.review.lineSelection.active:
		m.review.lineSelection = reviewLineSelection{}
		return m, true
	case (key == "shift+up" || key == "shift+down") && m.review.lineSelection.lineMode:
		dy := map[string]int{"shift+up": -1, "shift+down": 1}[key]
		return m.pauseAutoDrive().extendReviewSelection(dy), true
	}
	return m, false
}
