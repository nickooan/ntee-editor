package app

import (
	"maps"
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
// conversation (detail) with an input to chat on. While it is open it
// takes the keys; the review beside it follows the picked thread. scroll
// counts rows back from the conversation's end, so the newest message is
// in view.
type reviewThreadsPanel struct {
	open   bool
	detail bool
	index  int
	scroll int
}

// paneChatRows is how many rows the pane's chat input shows at most.
const paneChatRows = 4

// isThreadsPanelKey is the panel's key: Ctrl+H, which a terminal without
// the enhanced keyboard protocol sends as Backspace — inert in a review
// otherwise, so both open it.
func isThreadsPanelKey(key string) bool { return key == "ctrl+h" || key == "backspace" }

// threadsPanelWidth is the right pane's width — the comments pane's, or
// the ext file edits pane's in its place — 0 while both are closed.
func (m Model) threadsPanelWidth() int {
	if m.mode != modeReview || !m.review.threadsPanel.open && !m.outsideEdits.panel.open {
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
	m.outsideEdits.panel.open = false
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

// handleThreadsPanelKey drives the open comments pane's list: ↑/↓ pick a
// thread and the review beside it lands on it, Enter (or →) opens its
// conversation with the chat input (handlePaneChatKey then takes the
// keys), Esc closes the pane.
func (m Model) handleThreadsPanelKey(key string) (tea.Model, tea.Cmd) {
	threads := reviewThreadsOf(m)
	panel := m.review.threadsPanel
	panel.index = input.Clamp(panel.index, 0, max(0, len(threads)-1))
	if panel.detail && panel.index < len(threads) {
		switch key {
		case "esc", "left", "backspace", "ctrl+h":
			panel.detail, panel.scroll = false, 0
		case "up":
			panel.scroll++
		case "down":
			panel.scroll = max(0, panel.scroll-1)
		case "pgup":
			panel.scroll += max(1, m.reviewRowsHeight()/2)
		case "pgdown":
			panel.scroll = max(0, panel.scroll-max(1, m.reviewRowsHeight()/2))
		case "enter":
			m.review.threadsPanel = panel
			return m.openPaneChat(threads[panel.index].ID), nil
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
		thread := threads[panel.index]
		m = m.pauseAutoDrive().landOnThread(thread.Rel, thread.ID).openThreadConversation(thread.ID)
		return m, m.reviewLoadSelectedCmd()
	}
	return m, nil
}

// openThreadConversation opens the comments pane straight on thread id's
// conversation — the list's Enter and a click on the thread's box. A
// conversation being typed in is kept for its own thread first.
func (m Model) openThreadConversation(id string) Model {
	if m.review.comment.inPane {
		m = m.keepPaneDraft()
	}
	index := max(0, slices.IndexFunc(reviewThreadsOf(m), func(thread store.ReviewThread) bool { return thread.ID == id }))
	m.outsideEdits.panel.open = false
	m.review.threadsPanel = reviewThreadsPanel{open: true, index: index}
	return m.openPaneChat(id)
}

// openPaneChat opens a thread's conversation in the pane, its chat input
// focused with the draft kept for the thread, and the newest message in
// view.
func (m Model) openPaneChat(id string) Model {
	m.review.comment = reviewCommentDraft{}
	m = m.openThreadReply(id)
	if !m.review.comment.open {
		return m
	}
	m.review.comment.inPane = true
	m.review.comment.input = m.threadDrafts[id]
	m.review.threadsPanel.detail, m.review.threadsPanel.scroll = true, 0
	return m
}

// keepPaneDraft leaves a conversation: what was typed stays with the thread
// until it is sent or the session ends.
func (m Model) keepPaneDraft() Model {
	draft := m.review.comment
	m.review.comment = reviewCommentDraft{}
	// Only for a live session's thread: an ended one's drafts are gone.
	if _, _, live := m.findThread(draft.thread, extmsg.SessionNone, ""); draft.inPane && draft.thread != "" && live {
		m = m.withThreadDraft(draft.thread, draft.input)
	}
	return m
}

// withThreadDraft keeps (or, empty, forgets) a thread's unsent text. The
// map is replaced, never mutated: Model copies share it.
func (m Model) withThreadDraft(id string, draft multiLineInput) Model {
	if _, had := m.threadDrafts[id]; !had && draft.text == "" {
		return m
	}
	drafts := maps.Clone(m.threadDrafts)
	if drafts == nil {
		drafts = map[string]multiLineInput{}
	}
	if draft.text == "" {
		delete(drafts, id)
	} else {
		drafts[id] = draft
	}
	m.threadDrafts = drafts
	return m
}

// releaseThreadDrafts forgets the unsent drafts of a session's threads:
// the session is over. Drafts are never saved anywhere.
func (m Model) releaseThreadDrafts(threads []store.ReviewThread) Model {
	for _, thread := range threads {
		m = m.withThreadDraft(thread.ID, multiLineInput{})
	}
	return m
}

// handlePaneChatKey takes the conversation's own keys while its chat input
// has focus: Esc or Ctrl+H back to the list, keeping the thread's draft
// (keepPaneDraft),
// PgUp/PgDn scroll, ↑/↓ move in the input and scroll past its first or
// last line. Everything else — typing, newlines, Enter to send — is the
// comment bar's (handled false).
func (m Model) handlePaneChatKey(key string) (Model, bool) {
	page := max(1, m.reviewRowsHeight()/2)
	switch key {
	case "esc", "ctrl+h":
		m = m.keepPaneDraft()
		m.review.threadsPanel.detail, m.review.threadsPanel.scroll = false, 0
	case "pgup":
		m.review.threadsPanel.scroll += page
	case "pgdown":
		m.review.threadsPanel.scroll = max(0, m.review.threadsPanel.scroll-page)
	case "up", "down":
		dy := map[string]int{"up": -1, "down": 1}[key]
		if moved, ok := m.review.comment.input.movedLine(dy); ok {
			m.review.comment.input = moved
			break
		}
		m.review.threadsPanel.scroll = max(0, m.review.threadsPanel.scroll-dy)
	default:
		return m, false
	}
	return m, true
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

func (m Model) threadConversationFooter(thread store.ReviewThread, width int) []string {
	if draft := m.review.comment; draft.open && draft.inPane && draft.thread == thread.ID {
		footer := append([]string{panelRuleStyle.Render(strings.Repeat("─", width))},
			draft.input.rows("› ", "… ", "", paneChatRows, width)...)
		return append(footer, wrappedHint("Enter send · Shift+Enter/Ctrl+J newline · PgUp/PgDn scroll · Esc back", width)...)
	}
	return wrappedHint("Enter answer · PgUp/PgDn scroll · Esc back", width)
}

// renderThreadConversation is one thread in full — its code, then every
// message under its author and time — scrolled from its end, over the chat
// input the user keeps talking in.
func (m Model) renderThreadConversation(thread store.ReviewThread, width, height int) string {
	header := append([]string{
		panelStrongStyle.Render(truncateRunes(thread.ID+" · "+shortPath(thread.Rel)+" "+threadLinesLabel(thread), width)),
	}, m.threadStatusLines(thread, width)...)
	footer := m.threadConversationFooter(thread, width)
	_, canJump := m.activeReviewRexTarget()
	body, _ := m.cachedConversationLines(thread, width, canJump)
	visible := max(1, height-len(header)-len(footer))
	scroll := input.Clamp(m.review.threadsPanel.scroll, 0, max(0, len(body)-visible))
	end := len(body) - scroll
	start := max(0, end-visible)
	lines := append(header, body[start:end]...)
	for len(lines) < height-len(footer) {
		lines = append(lines, "")
	}
	return strings.Join(append(lines, footer...), "\n")
}

// handleThreadsPanelClick maps a left-click in the right-side comments pane to
// clickable actions (such as "↗ Back to agent" on a reply). It returns handled
// true for any click inside the aside pane so clicks never fall through to the
// review diff beside it.
func (m Model) handleThreadsPanelClick(x, y int) (Model, tea.Cmd, bool) {
	asideWidth := m.threadsPanelWidth()
	if asideWidth == 0 {
		return m, nil, false
	}
	asideLeft := m.sidebarWidth() + m.mainPaneWidth()
	if x < asideLeft || x >= asideLeft+asideWidth {
		return m, nil, false
	}
	innerHeight := m.bodyHeight() - 2
	asideRow := y - 2
	asideCol := x - (asideLeft + 1)
	if asideRow < 0 || asideRow >= innerHeight || asideCol < 0 || asideCol >= asideWidth-2 {
		return m, nil, true
	}
	threads := reviewThreadsOf(m)
	panel := m.review.threadsPanel
	if !panel.detail || len(threads) == 0 {
		return m, nil, true
	}
	target, canJump := m.activeReviewRexTarget()
	if !canJump {
		return m, nil, true
	}
	thread := threads[input.Clamp(panel.index, 0, len(threads)-1)]
	width := asideWidth - 4
	headerRows := 1 + len(m.threadStatusLines(thread, width))
	footer := m.threadConversationFooter(thread, width)
	body, linkRows := m.cachedConversationLines(thread, width, true)
	visible := max(1, innerHeight-headerRows-len(footer))
	scroll := input.Clamp(panel.scroll, 0, max(0, len(body)-visible))
	end := len(body) - scroll
	start := max(0, end-visible)
	bodyRow := asideRow - headerRows
	if bodyRow < 0 || bodyRow >= end-start {
		return m, nil, true
	}
	if linkRows[start+bodyRow] && asideCol >= 2 && asideCol < 2+ansi.StringWidth(backToAgentLinkLabel) {
		next, jump := m.backToAgentFromReview(target)
		return next, jump, true
	}
	return m, nil, true
}

func (m Model) cachedConversationLines(thread store.ReviewThread, width int, canJump bool) ([]string, map[int]bool) {
	f := m.frames
	if f == nil {
		return conversationLines(thread, width, canJump)
	}
	lastLen := 0
	var lastAt int64
	if n := len(thread.Messages); n > 0 {
		last := thread.Messages[n-1]
		lastLen = len(last.Text)
		lastAt = last.At.UnixNano()
	}
	if f.convOk &&
		f.convThreadID == thread.ID &&
		f.convWidth == width &&
		f.convStyleEpoch == m.highlightStyleEpoch &&
		f.convCodeCount == len(thread.Code) &&
		f.convSelected == thread.Selected &&
		f.convMsgCount == len(thread.Messages) &&
		f.convLastMsgLen == lastLen &&
		f.convLastMsgAt == lastAt &&
		f.convCanJump == canJump {
		return f.convLines, f.convLinkRows
	}
	lines, linkRows := conversationLines(thread, width, canJump)
	f.convOk = true
	f.convThreadID = thread.ID
	f.convWidth = width
	f.convStyleEpoch = m.highlightStyleEpoch
	f.convCodeCount = len(thread.Code)
	f.convSelected = thread.Selected
	f.convMsgCount = len(thread.Messages)
	f.convLastMsgLen = lastLen
	f.convLastMsgAt = lastAt
	f.convCanJump = canJump
	f.convLines = lines
	f.convLinkRows = linkRows
	return lines, linkRows
}

// conversationLines lays a thread out in full: its quoted code, then each
// message under its author and time, word-wrapped to width, plus the row
// indices of any clickable Back-to-agent links.
func conversationLines(thread store.ReviewThread, width int, canJump bool) ([]string, map[int]bool) {
	lines := []string{""}
	var linkRows map[int]bool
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
		if message.Author == store.ThreadAuthorAgent && message.BackToAgent && canJump {
			if linkRows == nil {
				linkRows = map[int]bool{}
			}
			linkRows[len(lines)] = true
			lines = append(lines, baseStyle.Render("  ")+reviewLinkStyle.Render(truncateRunes(backToAgentLinkLabel, max(1, width-2))))
		}
	}
	return lines, linkRows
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
		return m.threadsRobot()
	case thread.State == store.ThreadDelivered && !thread.Outdated:
		return "agent read it"
	}
	return threadStateLabel(thread)
}

// threadStatusLines are the conversation's status under its title: the
// blinking robot in the text color while the agent works on the comment,
// else dimmed text.
func (m Model) threadStatusLines(thread store.ReviewThread, width int) []string {
	if m.threadThinking(thread) {
		return []string{agentRobotPaneStyle.Render(truncateRunes(m.threadsRobot(), width))}
	}
	return []string{panelDimStyle.Render(truncateRunes(m.threadStatusText(thread), width))}
}

// threadsRobot is the robot blinking, still, while the agent works on a
// comment — unlike the walking one of agents editing a session.
func (m Model) threadsRobot() string {
	return agentThinkingRobot(m.review.threadsFrame)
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
