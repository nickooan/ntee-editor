package app

import (
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/store"
)

// reviewThreadsPanel is the live review's comments pane on the right
// (Ctrl+H): every thread of the session, and one thread's whole
// conversation (detail). While it is open it takes the keys; the review
// beside it follows the picked thread.
type reviewThreadsPanel struct {
	open   bool
	detail bool
	index  int
	scroll int
}

// isThreadsPanelKey is the panel's key: Ctrl+H, which a terminal without
// the enhanced keyboard protocol sends as Backspace — inert in a review
// otherwise, so both open it.
func isThreadsPanelKey(key string) bool { return key == "ctrl+h" || key == "backspace" }

// threadsPanelWidth is the right pane's width, 0 while it is closed.
func (m Model) threadsPanelWidth() int {
	if m.mode != modeReview || !m.review.threadsPanel.open {
		return 0
	}
	return input.Clamp(m.width/3, 28, 56)
}

// mainPaneWidth is the main pane's width between the sidebar and, in a
// review with its comments pane open, that pane.
func (m Model) mainPaneWidth() int {
	return max(3, m.width-m.sidebarWidth()-m.threadsPanelWidth())
}

// openThreadsPanel opens the comments pane on the thread of the active
// note, else the first one.
func (m Model) openThreadsPanel() Model {
	panel := reviewThreadsPanel{open: true}
	if file, ok := m.selectedReviewFile(); ok {
		if note, ok := file.activeReviewNote(); ok && note.thread != "" {
			panel.index = max(0, slices.IndexFunc(reviewThreadsOf(m), func(thread store.ReviewThread) bool { return thread.ID == note.thread }))
		}
	}
	m.review.threadsPanel = panel
	return m
}

func reviewThreadsOf(m Model) []store.ReviewThread {
	source, ok := m.reviewThreadSource()
	if !ok {
		return nil
	}
	return m.threadsOf(source)
}

// handleThreadsPanelKey drives the open comments pane. In the list ↑/↓
// pick a thread and the review beside it lands on it, Enter (or →) opens
// its conversation, Esc closes the pane. In a conversation ↑/↓ and
// PgUp/PgDn scroll, Enter answers it in the comment bar, Esc goes back to
// the list.
func (m Model) handleThreadsPanelKey(key string) (tea.Model, tea.Cmd) {
	threads := reviewThreadsOf(m)
	panel := m.review.threadsPanel
	panel.index = input.Clamp(panel.index, 0, max(0, len(threads)-1))
	if panel.detail && panel.index < len(threads) {
		switch key {
		case "esc", "left", "backspace":
			panel.detail, panel.scroll = false, 0
		case "ctrl+h":
			panel = reviewThreadsPanel{}
		case "up":
			panel.scroll = max(0, panel.scroll-1)
		case "down":
			panel.scroll++
		case "pgup":
			panel.scroll = max(0, panel.scroll-max(1, m.reviewRowsHeight()/2))
		case "pgdown":
			panel.scroll += max(1, m.reviewRowsHeight()/2)
		case "enter":
			m.review.threadsPanel = panel
			return m.openThreadReply(threads[panel.index].ID), nil
		}
		m.review.threadsPanel = panel
		return m, nil
	}
	switch key {
	case "esc", "left", "ctrl+h", "backspace":
		m.review.threadsPanel = reviewThreadsPanel{}
		return m, nil
	case "up", "down":
		if len(threads) == 0 {
			return m, nil
		}
		panel.index = input.Clamp(panel.index+map[string]int{"up": -1, "down": 1}[key], 0, len(threads)-1)
		m.review.threadsPanel = panel
		thread := threads[panel.index]
		m = m.pauseAutoDrive().landOnThread(thread.Rel, thread.ID)
		return m, m.reviewLoadSelectedCmd()
	case "enter", "right":
		if len(threads) == 0 {
			return m, nil
		}
		panel.detail, panel.scroll = true, 0
		m.review.threadsPanel = panel
		thread := threads[panel.index]
		m = m.pauseAutoDrive().landOnThread(thread.Rel, thread.ID)
		return m, m.reviewLoadSelectedCmd()
	}
	return m, nil
}

// openThreadReply opens the comment bar as an answer on thread id, keeping
// a draft already written for it.
func (m Model) openThreadReply(id string) Model {
	for _, thread := range reviewThreadsOf(m) {
		if thread.ID != id {
			continue
		}
		draft := m.review.comment
		if draft.thread != id {
			draft = reviewCommentDraft{thread: id}
		}
		draft.open = true
		draft.anchor = reviewCommentAnchor{rel: thread.Rel, line: thread.Line, lineTo: thread.LineTo, columnFrom: thread.ColumnFrom, columnTo: thread.ColumnTo, code: thread.Code, selected: thread.Selected}
		m.review.comment = draft
	}
	return m
}

// renderThreadsPanel draws the comments pane: the thread list, or the
// picked thread's conversation.
func (m Model) renderThreadsPanel(width, height int) string {
	threads := reviewThreadsOf(m)
	panel := m.review.threadsPanel
	if len(threads) == 0 {
		lines := []string{panelStrongStyle.Render("comments"), "", panelDimStyle.Render(ansi.Wordwrap("No comments yet. Select lines with Ctrl+A and press Enter to write to the agent.", width, ""))}
		return strings.Join(lines, "\n")
	}
	selected := input.Clamp(panel.index, 0, len(threads)-1)
	if panel.detail {
		return m.renderThreadConversation(threads[selected], width, height)
	}
	lines := append([]string{panelStrongStyle.Render(truncateRunes("comments · "+strconv.Itoa(len(threads)), width))}, wrappedHint("↑/↓ pick · Enter open · Esc close", width)...)
	const rowsPerThread = 3
	_, start, end := listWindow(len(threads), selected, max(1, (height-len(lines))/rowsPerThread))
	for index := start; index < end; index++ {
		thread := threads[index]
		title := thread.ID + " · " + shortPath(thread.Rel) + " " + threadLinesLabel(thread)
		summary := m.threadStatusText(thread)
		if last, ok := thread.LastMessage(); ok {
			first, _, _ := strings.Cut(last.Text, "\n")
			summary += " · " + threadAuthorLabel(last) + ": " + first
		}
		titleStyle, summaryStyle := panelStrongStyle, panelDimStyle
		if thread.Outdated {
			titleStyle = panelDimStyle
		}
		if index == selected {
			titleStyle, summaryStyle = panelPickedStyle, panelPickedNoteStyle
		}
		lines = append(lines, "",
			titleStyle.Render(padRight(truncateRunes(title, width), width)),
			summaryStyle.Render(padRight(truncateRunes("  "+summary, width), width)))
	}
	return strings.Join(lines, "\n")
}

// renderThreadConversation is one thread in full, scrolled: its code, then
// every message under its author and time.
func (m Model) renderThreadConversation(thread store.ReviewThread, width, height int) string {
	header := append([]string{
		panelStrongStyle.Render(truncateRunes(thread.ID+" · "+shortPath(thread.Rel)+" "+threadLinesLabel(thread), width)),
		panelDimStyle.Render(truncateRunes(m.threadStatusText(thread), width)),
	}, wrappedHint("↑/↓ scroll · Enter answer · Esc back", width)...)
	body := conversationLines(thread, width)
	visible := max(1, height-len(header))
	scroll := input.Clamp(m.review.threadsPanel.scroll, 0, max(0, len(body)-visible))
	end := min(len(body), scroll+visible)
	return strings.Join(append(header, body[scroll:end]...), "\n")
}

// conversationLines lays a thread out in full: its quoted code, then each
// message under its author and time, word-wrapped to width.
func conversationLines(thread store.ReviewThread, width int) []string {
	lines := []string{""}
	for index, code := range thread.Code {
		if index == maxConversationCodeLines {
			lines = append(lines, panelDimStyle.Render("│ … "+strconv.Itoa(len(thread.Code)-index)+" more lines"))
			break
		}
		lines = append(lines, panelDimStyle.Render(truncateRunes("│"+code, width)))
	}
	if thread.Selected != "" {
		lines = append(lines, panelDimStyle.Render(truncateRunes("selected: "+thread.Selected, width)))
	}
	for _, message := range thread.Messages {
		authorStyle := panelCurrentStyle
		if message.Author == store.ThreadAuthorAgent {
			authorStyle = panelGoodStyle
		}
		lines = append(lines, "", authorStyle.Render(threadAuthorLabel(message))+panelDimStyle.Render("  "+message.At.Format("15:04")))
		for _, line := range strings.Split(ansi.Wordwrap(message.Text, max(10, width-2), ""), "\n") {
			lines = append(lines, baseStyle.Render(truncateRunes("  "+line, width)))
		}
	}
	return lines
}

// maxConversationCodeLines caps the code quoted above a conversation.
const maxConversationCodeLines = 8

func threadAuthorLabel(message store.ReviewThreadMessage) string {
	if message.Author == store.ThreadAuthorAgent {
		if message.Agent != "" {
			return "@agent " + message.Agent
		}
		return "@agent"
	}
	return "@you"
}

// wrappedHint is a key hint word-wrapped to the pane, dimmed.
func wrappedHint(hint string, width int) []string {
	var lines []string
	for _, line := range strings.Split(ansi.Wordwrap(hint, max(10, width), ""), "\n") {
		lines = append(lines, panelDimStyle.Render(truncateRunes(line, width)))
	}
	return lines
}

func shortPath(rel string) string {
	if index := strings.LastIndexByte(rel, '/'); index >= 0 {
		return rel[index+1:]
	}
	return rel
}

func padRight(text string, width int) string {
	if pad := width - ansi.StringWidth(text); pad > 0 {
		return text + strings.Repeat(" ", pad)
	}
	return text
}

// threadThinkingIdle is how long after hearing a comment an agent counts
// as working on it; past it the thread stops animating (a gone agent must
// not tick the editor forever).
const threadThinkingIdle = 10 * time.Minute

// threadsTickInterval paces the "agent thinking" spinner.
const threadsTickInterval = 150 * time.Millisecond

// threadThinking reports whether the agent is working on a thread: it heard
// it, has not answered, and is not back in wait — so the user sees the
// agent at work without switching to its terminal.
func (m Model) threadThinking(thread store.ReviewThread) bool {
	source, ok := m.reviewThreadSource()
	return ok && thread.State == store.ThreadDelivered && !thread.Outdated && !m.agentWaitingOn(source) &&
		!thread.DeliveredAt.IsZero() && time.Since(thread.DeliveredAt) < threadThinkingIdle
}

// agentWaitingOn reports whether an agent of the session is parked in wait.
func (m Model) agentWaitingOn(source threadSource) bool {
	if source.kind == extmsg.SessionEdit {
		return len(m.agentEdits.waiters[source.session]) > 0
	}
	return m.session.id == source.session && len(m.session.waiters) > 0
}

// threadStatusText is where a thread stands, as the pane and the status line
// say it: the spinner while the agent works on it.
func (m Model) threadStatusText(thread store.ReviewThread) string {
	switch {
	case m.threadThinking(thread):
		return m.threadsSpinner() + " agent thinking…"
	case thread.State == store.ThreadDelivered && !thread.Outdated:
		return "agent read it"
	}
	return threadStateLabel(thread)
}

func (m Model) threadsSpinner() string {
	return splashSpinner[m.review.threadsFrame%len(splashSpinner)]
}

// thinkingThread is the first thread the agent is working on; false for
// none.
func (m Model) thinkingThread() (store.ReviewThread, bool) {
	if m.mode != modeReview {
		return store.ReviewThread{}, false
	}
	for _, thread := range reviewThreadsOf(m) {
		if m.threadThinking(thread) {
			return thread, true
		}
	}
	return store.ReviewThread{}, false
}

// threadsTickMsg advances the spinner; gen drops a tick of an earlier
// review.
type threadsTickMsg struct{ gen int }

// withThreadsTick starts the spinner's tick chain when an agent starts
// working on a comment; an idle review never ticks.
func withThreadsTick(model tea.Model, cmd tea.Cmd) (tea.Model, tea.Cmd) {
	m, ok := model.(Model)
	if !ok || m.review.threadsTicking {
		return model, cmd
	}
	if _, thinking := m.thinkingThread(); !thinking {
		return model, cmd
	}
	m.review.threadsTicking = true
	return m, tea.Batch(cmd, threadsTick(m.review.gen))
}

func threadsTick(gen int) tea.Cmd {
	return tea.Tick(threadsTickInterval, func(time.Time) tea.Msg { return threadsTickMsg{gen: gen} })
}

// handleThreadsTick advances the spinner and ends the chain once no agent
// works on a comment.
func (m Model) handleThreadsTick(msg threadsTickMsg) (tea.Model, tea.Cmd) {
	if msg.gen != m.review.gen {
		return m, nil
	}
	m.review.threadsTicking = false
	if _, thinking := m.thinkingThread(); !thinking {
		return m, nil
	}
	m.review.threadsFrame++
	m.review.threadsTicking = true
	return m, threadsTick(m.review.gen)
}
