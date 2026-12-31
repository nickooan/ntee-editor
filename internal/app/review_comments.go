package app

import (
	"cmp"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/diff"
	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/store"
)

// threadSource is the live session a review's comment threads belong to:
// a review session (walkthrough) or an agent edit session.
type threadSource struct {
	kind    extmsg.SessionKind // SessionReview or SessionEdit
	session string
}

// reviewThreadSource is the session the review on screen (or under the
// Ctrl+T dashboard) sends comments to: a running review session the user
// started, or a pending edit session's live review. A plain review, a
// replay from the history and a finished session's trace have none.
func (m Model) reviewThreadSource() (threadSource, bool) {
	switch {
	case m.review.session != "" && m.session.id == m.review.session && m.reviewSessionRunning():
		return threadSource{kind: extmsg.SessionReview, session: m.review.session}, true
	case m.review.agentEdits != "" && !m.review.agentEditsTrace:
		if _, ok := m.agentEditsPendingRecord(m.review.agentEdits); ok {
			return threadSource{kind: extmsg.SessionEdit, session: m.review.agentEdits}, true
		}
	}
	return threadSource{}, false
}

// reviewTakesComments reports whether Ctrl+A and Enter comment in the
// review on screen. Anywhere else they stay inert, as they always were.
func (m Model) reviewTakesComments() bool {
	if m.mode != modeReview {
		return false
	}
	_, ok := m.reviewThreadSource()
	return ok
}

// threadsOf is a session's comment threads. An edit session's come from
// its record until the editor changes them (a restart keeps them).
func (m Model) threadsOf(source threadSource) []store.ReviewThread {
	switch source.kind {
	case extmsg.SessionReview:
		if m.session.id == source.session {
			return m.session.threads
		}
	case extmsg.SessionEdit:
		if threads, ok := m.agentEdits.threads[source.session]; ok {
			return threads
		}
		if record, ok := m.agentEditsPendingRecord(source.session); ok {
			return record.Threads
		}
	}
	return nil
}

// liveThreadSources are every session that holds threads now: the running
// review session, then the pending edit sessions.
func (m Model) liveThreadSources() []threadSource {
	var sources []threadSource
	if m.session.kind == extmsg.SessionReview && m.session.id != "" {
		sources = append(sources, threadSource{kind: extmsg.SessionReview, session: m.session.id})
	}
	for _, record := range m.agentEdits.pending {
		sources = append(sources, threadSource{kind: extmsg.SessionEdit, session: record.Session})
	}
	return sources
}

// findThread finds a thread by id among the live sessions; kind and
// session narrow it when the sender named its session.
func (m Model) findThread(id string, kind extmsg.SessionKind, session string) (threadSource, int, bool) {
	for _, source := range m.liveThreadSources() {
		if kind != extmsg.SessionNone && (source.kind != kind || source.session != session) {
			continue
		}
		if index := slices.IndexFunc(m.threadsOf(source), func(thread store.ReviewThread) bool { return thread.ID == id }); index >= 0 {
			return source, index, true
		}
	}
	return threadSource{}, -1, false
}

// nextThreadID is a thread id no live session uses: ids stay unique per
// editor, so an agent's reply names its thread alone. An edit session kept
// over a restart brings its ids back, hence the scan.
func (m Model) nextThreadID() string {
	highest := 0
	for _, source := range m.liveThreadSources() {
		for _, thread := range m.threadsOf(source) {
			if number, err := strconv.Atoi(strings.TrimPrefix(thread.ID, "c")); err == nil {
				highest = max(highest, number)
			}
		}
	}
	return "c" + strconv.Itoa(max(highest, m.lastThreadNumber)+1)
}

// withThreads sets a session's threads — a new slice, never the shared one
// mutated — lays the review's thread notes out again, and saves them off
// the UI goroutine.
func (m Model) withThreads(source threadSource, threads []store.ReviewThread) (Model, tea.Cmd) {
	var save tea.Cmd
	switch source.kind {
	case extmsg.SessionReview:
		if m.session.id != source.session {
			return m, nil
		}
		m.session.threads = threads
		m, save = m.writeReviewSessionRecord()
	case extmsg.SessionEdit:
		all := maps.Clone(m.agentEdits.threads)
		if all == nil {
			all = map[string][]store.ReviewThread{}
		}
		all[source.session] = threads
		m.agentEdits.threads = all
		m, save = m.saveEditThreadsCmd(source.session, threads)
	}
	return m.syncReviewThreadNotes(), save
}

// withThreadNotes lays the review's thread notes out again after a message
// that (re)built its files' notes: a file joining or reloading gets the
// threads on it back.
func withThreadNotes(model tea.Model, cmd tea.Cmd) (tea.Model, tea.Cmd) {
	m, ok := model.(Model)
	if !ok || m.mode != modeReview {
		return model, cmd
	}
	return m.syncReviewThreadNotes(), cmd
}

// threadSaveGate orders a session's saves: they run on tea.Cmd goroutines,
// and an older snapshot landing after a newer one would undo it. A save
// whose generation is not newer than the last one written is skipped.
type threadSaveGate struct {
	mu    sync.Mutex
	saved map[string]int
}

// maxThreadSaveKeys bounds the gate's memory over a long editor run.
const maxThreadSaveKeys = 64

func (gate *threadSaveGate) run(key string, generation int, save func() error) error {
	if gate == nil {
		return save()
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if generation <= gate.saved[key] {
		return nil
	}
	if err := save(); err != nil {
		return err
	}
	if gate.saved == nil || len(gate.saved) >= maxThreadSaveKeys {
		gate.saved = map[string]int{}
	}
	gate.saved[key] = generation
	return nil
}

// editThreadsSavedMsg lands an edit session's thread save.
type editThreadsSavedMsg struct {
	session string
	deliver bool
	err     error
}

// saveEditThreadsCmd stores an edit session's threads in its record.
func (m Model) saveEditThreadsCmd(session string, threads []store.ReviewThread) (Model, tea.Cmd) {
	return m.saveEditThreadsCmdWithDeliver(session, threads, false)
}

func (m Model) saveEditThreadsCmdWithDeliver(session string, threads []store.ReviewThread, deliver bool) (Model, tea.Cmd) {
	registry := m.agentEdits.registry
	if registry == nil {
		return m, nil
	}
	m.threadSaveGeneration++
	generation, gate := m.threadSaveGeneration, m.threadSaves
	return m, func() tea.Msg {
		saved := editThreadsSavedMsg{session: session, deliver: deliver}
		saved.err = gate.run("edit:"+session, generation, func() error {
			_, err := registry.SaveThreads(session, threads)
			return err
		})
		return saved
	}
}

// handleEditThreadsSaved surfaces a failed save and delivers queued comments
// once the registry record holds the new thread.
func (m Model) handleEditThreadsSaved(msg editThreadsSavedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.errText = "edit session " + msg.session + ": " + msg.err.Error()
		return m.refreshAgentEditsPending(), nil
	}
	if msg.deliver {
		return m.deliverEditComments(threadSource{kind: extmsg.SessionEdit, session: msg.session}, nil)
	}
	return m, nil
}

// writeReviewSessionRecord writes the review session's one history record
// as it stands, its threads included: under one key for the whole session
// (an overwrite never evicts), with status running until the session is
// saved for good. SaveExternalRecord keeps the history cap either way.
func (m Model) writeReviewSessionRecord() (Model, tea.Cmd) {
	historyStore, settingsStore := m.external.historyStore, m.external.settingsStore
	if m.session.kind != extmsg.SessionReview || len(m.session.reviews) == 0 || historyStore == nil {
		return m, nil
	}
	if m.session.recordedAt.IsZero() {
		m.session.recordedAt = time.Now()
	}
	status, note := m.session.recordStatus, m.session.recordNote
	if !m.session.saved {
		status, note = store.ExternalRunning, "the review session is running"
	}
	record := m.reviewSessionRecord(status, note, m.session.recordedAt)
	record.Threads = m.session.threads
	m.threadSaveGeneration++
	generation, gate := m.threadSaveGeneration, m.threadSaves
	return m, func() tea.Msg {
		limit := store.DefaultExternalHistoryLimit
		if settingsStore != nil {
			if settings, err := settingsStore.LoadExternalSettings(); err == nil {
				limit = settings.HistoryLimit
			}
		}
		return externalStatusSavedMsg{err: gate.run(record.Key, generation, func() error { return historyStore.SaveExternalRecord(record, limit) })}
	}
}

// commentsFor are the queued threads as the agent hears them, with
// absolute paths so it needs no working directory.
func (m Model) commentsFor(threads []store.ReviewThread) []extmsg.Comment {
	var comments []extmsg.Comment
	for _, thread := range threads {
		if thread.State != store.ThreadQueued {
			continue
		}
		text, previous := threadPendingText(thread)
		comments = append(comments, extmsg.Comment{
			ID:       thread.ID,
			Path:     filepath.Join(m.workspaceRoot, filepath.FromSlash(thread.Rel)),
			Anchor:   threadAnchor(thread),
			Code:     thread.Code,
			Selected: thread.Selected,
			Text:     text,
			Previous: previous,
		})
	}
	return comments
}

// threadPendingText is what the agent has not answered: the user's
// messages since its last answer, and that answer ("" for a new thread).
func threadPendingText(thread store.ReviewThread) (text, previous string) {
	from := 0
	for index := len(thread.Messages) - 1; index >= 0; index-- {
		if thread.Messages[index].Author == store.ThreadAuthorAgent {
			previous, from = thread.Messages[index].Text, index+1
			break
		}
	}
	var texts []string
	for _, message := range thread.Messages[from:] {
		texts = append(texts, message.Text)
	}
	return strings.Join(texts, "\n\n"), previous
}

func threadAnchor(thread store.ReviewThread) extmsg.Anchor {
	anchor := extmsg.Anchor{Line: thread.Line, LineTo: thread.LineTo}
	if thread.ColumnFrom > 0 && thread.LineTo == thread.Line {
		anchor.ColumnFrom, anchor.ColumnTo = thread.ColumnFrom, thread.ColumnTo
	}
	return anchor
}

// commentsReply is the reply carrying a session's queued comments and the
// ids it carries (a long batch leaves some for the next wait); "" when
// none are queued. For an edit session it says where the session stands:
// still the user's to decide, or open for edits.
func (m Model) commentsReply(source threadSource) (string, []string) {
	comments := m.commentsFor(m.threadsOf(source))
	if len(comments) == 0 {
		return "", nil
	}
	reply, delivered := extmsg.CommentsReply(source.kind, source.session, comments)
	if source.kind == extmsg.SessionEdit {
		header, body, _ := strings.Cut(reply, "\n")
		if record, ok := m.agentEditsPendingRecord(source.session); ok && record.Phase() == store.PhaseReady {
			header += " · edit session " + source.session + " " + extmsg.PhraseStillUsers + ": answer first; stage a change only when the user asks for one or you see one is needed after answering — your first edit sends it back to editing; then end it again: run: ntee --msg --msg-edit-session " + source.session + " end"
		} else {
			header += " · edit session " + source.session + " is open for edits: stage any follow-ups in it as usual"
		}
		reply = header + "\n" + body
	}
	ids := make([]string, delivered)
	for index := range delivered {
		ids[index] = comments[index].ID
	}
	return reply, ids
}

// markDelivered moves the delivered threads from queued to delivered.
func markDelivered(threads []store.ReviewThread, ids []string) []store.ReviewThread {
	threads = slices.Clone(threads)
	now := time.Now()
	for index := range threads {
		if threads[index].State == store.ThreadQueued && slices.Contains(ids, threads[index].ID) {
			threads[index].State, threads[index].DeliveredAt = store.ThreadDelivered, now
		}
	}
	return threads
}

// deliverReviewSessionComments answers the review session's waiting agents
// with its queued comments; the session goes on (a comment is no end).
// reply, when set, is a wait to answer instead of the parked ones.
func (m Model) deliverReviewSessionComments(reply chan<- string) (Model, tea.Cmd, bool) {
	source := threadSource{kind: extmsg.SessionReview, session: m.session.id}
	if m.session.kind != extmsg.SessionReview || m.session.id == "" || reply == nil && len(m.session.waiters) == 0 {
		return m, nil, false
	}
	text, ids := m.commentsReply(source)
	if text == "" {
		return m, nil, false
	}
	delivered := false
	if reply != nil {
		select {
		case reply <- text:
			delivered = true
		default:
		}
	} else {
		for _, waiter := range m.session.waiters {
			select { // one answer per channel: a sender that gave up never blocks the UI
			case waiter <- text:
				delivered = true
			default:
			}
		}
		m.session.waiters = nil
	}
	if !delivered {
		return m, nil, false
	}
	m, save := m.withThreads(source, markDelivered(m.session.threads, ids))
	return m, save, true
}

// deliverEditComments answers an edit session's waiting agents (or the one
// wait reply) with its queued comments. The session stays where it is: a
// ready one goes back to editing only when an agent stages a change for
// them (staging).
func (m Model) deliverEditComments(source threadSource, reply chan<- string) (Model, tea.Cmd) {
	if reply == nil && len(m.agentEdits.waiters[source.session]) == 0 {
		return m, nil
	}
	text, ids := m.commentsReply(source)
	if text == "" {
		return m, nil
	}
	delivered := false
	if reply != nil {
		select {
		case reply <- text:
			delivered = true
		default:
		}
	} else {
		m, delivered = m.answerAgentEditWaitersDelivered(source.session, text)
	}
	if !delivered {
		return m, nil
	}
	return m.withThreads(source, markDelivered(m.threadsOf(source), ids))
}

// receiveCommentReply takes an agent's answer on a comment: it joins the
// thread, the user sees it beside the lines (auto-drive lands on it), and
// the agent hears where it went.
func (m Model) receiveCommentReply(msg externalMessageMsg) (tea.Model, tea.Cmd) {
	id, text := msg.record.Args[0], msg.record.LineNote
	source, index, found := m.findThread(id, msg.sessionKind, msg.record.Session)
	if !found {
		if ended, ok := m.endedSessionFor(msg.record.Session); ok && msg.sessionKind == extmsg.SessionReview {
			sendExternalReply(msg.reply, ended.reply())
			return m, nil
		}
		sendExternalReply(msg.reply, extmsg.ErrorReply("no comment "+id+" in a running session — the user may have closed it"))
		return m, nil
	}
	threads := m.threadsOf(source)
	if err := store.CheckReviewThreadRoom(threads, id, len(text)); err != nil {
		sendExternalReply(msg.reply, extmsg.ErrorReply(err.Error()))
		return m, nil
	}
	threads = slices.Clone(threads)
	thread := threads[index]
	backToAgent := false
	if msg.backToAgent {
		_, backToAgent = m.rexTargetForSession(source.kind, source.session)
	}
	thread.Messages = append(slices.Clip(thread.Messages), store.ReviewThreadMessage{
		Author:      store.ThreadAuthorAgent,
		Agent:       msg.agent,
		Text:        text,
		At:          time.Now(),
		BackToAgent: backToAgent,
	})
	thread.State = store.ThreadReplied
	threads[index] = thread
	m, save := m.withThreads(source, threads)
	where := thread.Rel + " " + threadLinesLabel(thread)
	reply := "reply added to comment " + id + " — the user sees it beside " + where
	switch {
	case backToAgent:
		reply += " · with a Back-to-agent link to your Rex tab"
	case msg.backToAgent:
		reply += " · no Back-to-agent link: the editor or this session is not in Rex — tell the user to switch to your terminal"
	}
	sendExternalReply(msg.reply, extmsg.WithUnreadComments(reply, store.QueuedReviewThreads(m.threadsOf(source)), source.kind, source.session))

	onScreen, _ := m.reviewThreadSource()
	switch {
	case m.mode == modeReview && onScreen == source && m.review.follow:
		m = m.landOnThread(thread.Rel, id)
	case m.mode == modeReview && onScreen == source:
		if file, ok := m.selectedReviewFile(); !ok || file.workspaceRel != thread.Rel {
			m = m.markReviewUnseen(thread.Rel)
		}
		m.notice = "💬 agent replied on " + where + " — Ctrl+H shows the thread"
	default:
		m.notice = "💬 agent replied on comment " + id + " (" + where + ")"
	}
	return m, save
}

// markReviewUnseen marks a review file as having news the user has not
// looked at.
func (m Model) markReviewUnseen(rel string) Model {
	unseen := maps.Clone(m.review.unseen)
	if unseen == nil {
		unseen = map[string]bool{}
	}
	unseen[rel] = true
	m.review.unseen = unseen
	return m
}

// landOnThread selects the thread's file and puts the cursor on it, its
// box the active one.
func (m Model) landOnThread(rel, id string) Model {
	index, ok := m.review.fileByPath[rel]
	if !ok {
		return m
	}
	if index != m.review.selection.index {
		m, _ = m.selectReviewFile(index)
	}
	files := slices.Clone(m.review.files)
	file := files[index]
	noteIndex := slices.IndexFunc(file.notes, func(note reviewNote) bool { return note.thread == id })
	if noteIndex < 0 {
		return m
	}
	file.activeNote, file.revealOutdated = noteIndex, true
	files[index] = file
	m.review.files = files
	if file.loaded() && len(file.document.rows) > 0 {
		m.review.position = rowCursor{}.anchoredAt(file.noteRow(file.notes[noteIndex]), m.reviewSpanFor(file))
	}
	return m
}

// reviewNoteClick answers a click on the review's note box: a comment
// thread's box opens its conversation in the comments pane, ready to type.
// Anything else stays inert, and so does a click while the status bar holds
// a comment being written — the click must not throw it away.
func (m Model) reviewNoteClick() Model {
	file, ok := m.selectedReviewFile()
	if !ok || !m.reviewTakesComments() || (m.review.comment.open && !m.review.comment.inPane) {
		return m
	}
	note, ok := file.activeReviewNote()
	if !ok || note.thread == "" {
		return m
	}
	return m.pauseAutoDrive().openThreadConversation(note.thread)
}

// threadLinesLabel is "L15" or "L15–30".
func threadLinesLabel(thread store.ReviewThread) string {
	if thread.LineTo > thread.Line {
		return "L" + strconv.Itoa(thread.Line) + "–" + strconv.Itoa(thread.LineTo)
	}
	return "L" + strconv.Itoa(thread.Line)
}

// threadStateLabel is the box title's word for where a thread stands.
func threadStateLabel(thread store.ReviewThread) string {
	switch {
	case thread.Outdated:
		return "outdated"
	case thread.State == store.ThreadQueued:
		return "waiting for agent"
	case thread.State == store.ThreadDelivered:
		return "delivered"
	}
	return "replied"
}

// backToAgentLinkLabel is the clickable action appended to an agent review
// reply when the agent asked the user to continue in its Rex terminal tab.
const backToAgentLinkLabel = "↗ Back to agent"

// reviewNoteBackToAgentHit reports whether a click at terminal cell (x, y)
// landed on the Back-to-agent link inside the active floating comment note box.
func (m Model) reviewNoteBackToAgentHit(box lineNoteBox, x, y int) bool {
	if _, ok := m.activeReviewRexTarget(); !ok {
		return false
	}
	file, ok := m.selectedReviewFile()
	if !ok {
		return false
	}
	note, ok := file.activeReviewNote()
	if !ok || note.thread == "" {
		return false
	}
	paneRow := y - 2 - 1
	paneCol := x - (m.sidebarWidth() + 1)
	bodyRow := paneRow - (box.top + 1)
	if bodyRow < 0 || bodyRow >= box.bodyRows {
		return false
	}
	lineIndex := box.scroll + bodyRow
	if lineIndex < 0 || lineIndex >= len(box.lines) {
		return false
	}
	if strings.TrimSpace(ansi.Strip(box.lines[lineIndex])) != backToAgentLinkLabel {
		return false
	}
	innerCol := paneCol - (box.left + 2)
	return innerCol >= 0 && innerCol < ansi.StringWidth(backToAgentLinkLabel)
}

// threadNoteText is a thread's box: only its last message, who wrote it,
// and how many came before — the whole conversation is in Ctrl+T ›
// comments.
func (m Model) threadNoteText(thread store.ReviewThread) string {
	last, ok := thread.LastMessage()
	if !ok {
		return ""
	}
	var lines []string
	if earlier := len(thread.Messages) - 1; earlier > 0 {
		lines = append(lines, "> … "+strconv.Itoa(earlier)+" earlier "+pluralize("message", earlier)+" · Ctrl+H shows them", "──────────")
	}
	lines = append(lines, threadBoxText(last.Text))
	if last.Author == store.ThreadAuthorAgent && last.BackToAgent {
		if _, canJump := m.activeReviewRexTarget(); canJump {
			lines = append(lines, "", backToAgentLinkLabel)
		}
	}
	lines = append(lines, "")
	if last.Author == store.ThreadAuthorAgent {
		lines = append(lines, "> from: @agent"+cmp.Or(" "+last.Agent, ""))
	} else {
		lines = append(lines, "> from: @you")
	}
	return strings.Join(lines, "\n")
}

// The box beside the code shows at most this much of a message; the rest is
// in the Ctrl+H pane.
const (
	threadBoxMaxLines = 4
	threadBoxMaxRunes = 280
)

// threadBoxText cuts a message for the box beside the code: at most
// threadBoxMaxLines lines and threadBoxMaxRunes runes, ending in "…" and a
// pointer to the pane when cut.
func threadBoxText(text string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	cut := len(lines) > threadBoxMaxLines
	lines = lines[:min(len(lines), threadBoxMaxLines)]
	kept, runes := lines[:0:0], 0
	for _, line := range lines {
		if left := threadBoxMaxRunes - runes; len([]rune(line)) > left {
			kept, cut = append(kept, string([]rune(line)[:max(0, left)])), true
			break
		}
		kept, runes = append(kept, line), runes+len([]rune(line))
	}
	if !cut {
		return strings.Join(kept, "\n")
	}
	return strings.TrimRight(strings.Join(kept, "\n"), " \n") + "…\n> Ctrl+H reads it all"
}

// syncReviewThreadNotes lays the review's thread notes out from the
// session's threads: each thread is a note on its last line, next to the
// agent's notes. Unchanged notes keep their overlay (and its layout cache
// and scroll); the active note stays the one it was.
func (m Model) syncReviewThreadNotes() Model {
	if len(m.review.files) == 0 {
		return m
	}
	var threads []store.ReviewThread
	if source, ok := m.reviewThreadSource(); ok {
		threads = m.threadsOf(source)
	}
	byRel := map[string][]store.ReviewThread{}
	for _, thread := range threads {
		byRel[thread.Rel] = append(byRel[thread.Rel], thread)
	}
	var files []reviewFile
	for index, file := range m.review.files {
		notes, active, changed := m.threadNotes(file, byRel[file.workspaceRel])
		if !changed {
			continue
		}
		if files == nil {
			files = slices.Clone(m.review.files)
		}
		files[index].notes, files[index].activeNote = notes, active
	}
	if files != nil {
		m.review.files = files
	}
	return m
}

// threadNotes is a file's notes with its thread notes rebuilt from
// threads; changed false when they already match.
func (m Model) threadNotes(file reviewFile, threads []store.ReviewThread) (notes []reviewNote, active int, changed bool) {
	existing := map[string]reviewNote{}
	for _, note := range file.notes {
		if note.thread != "" {
			existing[note.thread] = note
		}
	}
	wanted := make([]reviewNote, 0, len(threads))
	for _, thread := range threads {
		text := m.threadNoteText(thread)
		line := max(thread.LineTo, thread.Line)
		previous, had := existing[thread.ID]
		if had && previous.overlay.text == text && previous.line == line && previous.outdated == thread.Outdated && previous.threadState == threadStateLabel(thread) {
			wanted = append(wanted, previous)
			continue
		}
		changed = true
		note := reviewNote{
			line:        line,
			thread:      thread.ID,
			threadTitle: thread.ID + " · " + threadLinesLabel(thread),
			threadState: threadStateLabel(thread),
			outdated:    thread.Outdated,
			overlay:     newLineNote(file.workspaceRel, max(0, line-1), text, 0, m.tabWidthFor(file.workspaceRel)),
		}
		// The box is as wide as its text needs: a short comment would cut its
		// title (reviewNoteLabels), so the title counts too.
		note.overlay.naturalWidth = max(note.overlay.naturalWidth, threadBoxTitleWidth(note)+2)
		wanted = append(wanted, note)
	}
	if !changed && len(wanted) == len(existing) {
		return file.notes, file.activeNote, false
	}
	var activeKey reviewNote
	if note, ok := file.activeReviewNote(); ok {
		activeKey = note
	}
	notes = make([]reviewNote, 0, len(file.notes)+len(wanted))
	for _, note := range file.notes {
		if note.thread == "" {
			notes = append(notes, note)
		}
	}
	notes = append(notes, wanted...)
	// Agent notes before thread notes on the same line, threads in id order.
	slices.SortStableFunc(notes, func(a, b reviewNote) int {
		if a.line != b.line {
			return cmp.Compare(a.line, b.line)
		}
		return cmp.Compare(boolRank(a.thread != ""), boolRank(b.thread != ""))
	})
	active = slices.IndexFunc(notes, func(note reviewNote) bool {
		return note.thread == activeKey.thread && note.line == activeKey.line
	})
	if active < 0 {
		active = slices.IndexFunc(notes, func(note reviewNote) bool { return note.thread != "" && note.thread == activeKey.thread })
	}
	return notes, max(0, min(active, len(notes)-1)), true
}

func boolRank(value bool) int {
	if value {
		return 1
	}
	return 0
}

// activateThreadNote makes a thread's note the file's active one.
func (m Model) activateThreadNote(rel, id string) Model {
	index, ok := m.review.fileByPath[rel]
	if !ok {
		return m
	}
	noteIndex := slices.IndexFunc(m.review.files[index].notes, func(note reviewNote) bool { return note.thread == id })
	if noteIndex < 0 {
		return m
	}
	files := slices.Clone(m.review.files)
	files[index].activeNote, files[index].revealOutdated = noteIndex, false
	m.review.files = files
	return m
}

// threadRels are the files with threads that a reload may outdate, so the
// load carries their lines over (newLineCarry).
func (m Model) threadRels() map[string]bool {
	source, ok := m.reviewThreadSource()
	if !ok {
		return nil
	}
	var rels map[string]bool
	for _, thread := range m.threadsOf(source) {
		if thread.Outdated {
			continue
		}
		if rels == nil {
			rels = map[string]bool{}
		}
		rels[thread.Rel] = true
	}
	return rels
}

// newLineCarry maps each line of the previous content (0-based) to its line
// in the next one, -1 for a line that was changed or removed. It runs on
// the load goroutine.
func newLineCarry(previous, next []string) []int {
	carry := make([]int, len(previous))
	for index := range carry {
		carry[index] = -1
	}
	for _, op := range diff.Lines(previous, next) {
		if op.Kind == diff.Equal {
			carry[op.AIdx] = op.BIdx
		}
	}
	return carry
}

// carryThreads moves a reloaded file's threads with its lines: a range
// whose lines all survived, still next to each other, shifts; one the
// reload changed is outdated, its conversation kept.
func carryThreads(threads []store.ReviewThread, rel string, carry []int) ([]store.ReviewThread, bool) {
	var carried []store.ReviewThread
	for index, thread := range threads {
		if thread.Rel != rel || thread.Outdated {
			continue
		}
		from, to := thread.Line-1, max(thread.LineTo, thread.Line)-1
		moved := from >= 0 && to < len(carry)
		for line := from; moved && line <= to; line++ {
			moved = carry[line] >= 0 && carry[line]-carry[from] == line-from
		}
		updated := thread
		if moved {
			updated.Line, updated.LineTo = carry[from]+1, carry[to]+1
		} else {
			updated.Outdated = true
		}
		if updated.Line == thread.Line && updated.LineTo == thread.LineTo && updated.Outdated == thread.Outdated {
			continue
		}
		if carried == nil {
			carried = slices.Clone(threads)
		}
		carried[index] = updated
	}
	if carried == nil {
		return threads, false
	}
	return carried, true
}

// carryReviewThreads applies a reloaded file's line carry to the review's
// threads, and says so when the agent's change outdated one.
func (m Model) carryReviewThreads(rel string, carry []int) (Model, tea.Cmd) {
	source, ok := m.reviewThreadSource()
	if !ok || carry == nil {
		return m, nil
	}
	before := m.threadsOf(source)
	threads, changed := carryThreads(before, rel, carry)
	if !changed {
		return m, nil
	}
	for index, thread := range threads {
		if thread.Outdated && !before[index].Outdated {
			m.notice = "💬 comment " + thread.ID + " on " + rel + " " + threadLinesLabel(before[index]) + " is outdated — the agent changed those lines"
		}
	}
	return m.withThreads(source, threads)
}

// releaseEditThreads forgets a finished edit session's threads — its record
// keeps them — and the unsent drafts of those (finished is the record as it
// finished), which nothing keeps.
func (m Model) releaseEditThreads(session string, finished []store.ReviewThread) Model {
	m = m.releaseThreadDrafts(finished)
	m = m.releaseThreadDrafts(m.threadsOf(threadSource{kind: extmsg.SessionEdit, session: session}))
	if _, ok := m.agentEdits.threads[session]; !ok {
		return m
	}
	all := maps.Clone(m.agentEdits.threads)
	delete(all, session)
	m.agentEdits.threads = all
	return m
}
