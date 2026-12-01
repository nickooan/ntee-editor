package app

import (
	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/store"
)

// commentsPickerState is the Ctrl+T comments section: the thread picked
// and how far its conversation is scrolled.
type commentsPickerState struct {
	focused bool
	index   int
	scroll  int
}

// enterInspectOverReview opens the dashboard over the review (Ctrl+T in
// review mode): the review stays as it is underneath, and a review with
// comments opens on them.
func (m Model) enterInspectOverReview() (tea.Model, tea.Cmd) {
	returnMode := m.inspectPrevMode
	next, cmd := m.enterInspect()
	m = next.(Model)
	m.review.inspectReturnMode = returnMode
	if source, ok := m.reviewThreadSource(); ok && len(m.threadsOf(source)) > 0 {
		m.inspectMenu = inspectMenuComments
		m = m.focusCommentsPicker()
	}
	return m, cmd
}

// inspectThreadSource is the session the comments section shows: the
// review the dashboard was opened over, else the running review session,
// else the newest pending edit session with threads.
func (m Model) inspectThreadSource() (threadSource, bool) {
	if m.inspectPrevMode == modeReview {
		if source, ok := m.reviewThreadSource(); ok {
			return source, true
		}
	}
	if m.reviewSessionRunning() {
		return threadSource{kind: extmsg.SessionReview, session: m.session.id}, true
	}
	for index := len(m.agentEdits.pending) - 1; index >= 0; index-- {
		source := threadSource{kind: extmsg.SessionEdit, session: m.agentEdits.pending[index].Session}
		if len(m.threadsOf(source)) > 0 {
			return source, true
		}
	}
	return threadSource{}, false
}

// inspectThreads are the comments section's threads.
func (m Model) inspectThreads() []store.ReviewThread {
	source, ok := m.inspectThreadSource()
	if !ok {
		return nil
	}
	return m.threadsOf(source)
}

func (m Model) focusCommentsPicker() Model {
	threads := m.inspectThreads()
	if len(threads) == 0 {
		return m
	}
	m.commentsPicker = commentsPickerState{focused: true, index: input.Clamp(m.commentsPicker.index, 0, len(threads)-1)}
	return m
}

// handleCommentsPickerKey drives the focused comments section: ↑/↓ pick a
// thread, PgUp/PgDn scroll its conversation, Enter goes back to the review
// on it, ← or Esc leave the section's focus.
func (m Model) handleCommentsPickerKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	threads := m.inspectThreads()
	picker := m.commentsPicker
	switch msg.String() {
	case "esc", "left":
		m.commentsPicker.focused = false
		return m, nil
	case "up":
		picker.index, picker.scroll = max(0, picker.index-1), 0
	case "down":
		picker.index, picker.scroll = min(max(0, len(threads)-1), picker.index+1), 0
	case "pgdown":
		picker.scroll += max(1, m.bodyHeight()/2)
	case "pgup":
		picker.scroll = max(0, picker.scroll-max(1, m.bodyHeight()/2))
	case "enter":
		if m.inspectPrevMode != modeReview || picker.index >= len(threads) {
			return m, nil
		}
		thread := threads[picker.index]
		m.mode = modeReview
		m.commentsPicker = commentsPickerState{}
		m = m.pauseAutoDrive().landOnThread(thread.Rel, thread.ID)
		return m, m.reviewLoadSelectedCmd()
	}
	m.commentsPicker = picker
	return m, nil
}
