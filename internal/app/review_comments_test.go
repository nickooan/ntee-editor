package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/store"
)

// settleComments runs cmds and delivers what review comments lead to: saves,
// the edit session's change request, and the reloads they cause.
func settleComments(m Model, cmd tea.Cmd) Model {
	queue := execCmds(cmd)
	for len(queue) > 0 {
		msg := queue[0]
		queue = queue[1:]
		switch msg.(type) {
		case editThreadsSavedMsg, externalStatusSavedMsg, reviewPreparedMsg, reviewLoadedMsg, reviewFileResolvedMsg,
			agentEditReviewPreparedMsg, agentEditReviewRefreshedMsg:
			var next tea.Cmd
			m, next = deliver(m, msg)
			queue = append(queue, execCmds(next)...)
		}
	}
	return m
}

func commentKey(m Model, msg tea.KeyPressMsg) Model {
	next, cmd := m.Update(msg)
	return settleComments(next.(Model), cmd)
}

var shiftEnter = tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}

// writeComment opens the bar on what is selected, types text (a "\n" as
// Shift+Enter) and sends it with Enter — no confirm.
func writeComment(t *testing.T, m Model, text string) Model {
	t.Helper()
	m = commentKey(m, keyPress(tea.KeyEnter))
	if !m.review.comment.open {
		t.Fatalf("Enter opens the comment bar: err=%q", m.errText)
	}
	for index, line := range strings.Split(text, "\n") {
		if index > 0 {
			m = commentKey(m, shiftEnter)
		}
		m = runes(m, line)
	}
	m = commentKey(m, keyPress(tea.KeyEnter))
	if m.choice.open() || m.review.comment.open {
		t.Fatalf("Enter sends at once, closing the bar: choice=%+v", m.choice)
	}
	return m
}

func reviewThreads(m Model) []store.ReviewThread {
	source, _ := m.reviewThreadSource()
	return m.threadsOf(source)
}

func TestReviewSelectionIsTheEditorsCtrlA(t *testing.T) {
	m, _, _ := startedReviewSession(t)
	m = keySettled(m, shiftKey(tea.KeyUp)) // main.go, on its note's line 3
	row := m.review.position.row
	m.review.position.column = 0

	m = key(m, ctrlKey('a'))
	if selection := m.review.textSelection; !selection.active || selection.lineWise || selection.anchor != (textPosition{row: row}) || m.review.position.column != 4 {
		t.Fatalf("the first Ctrl+A selects the word: %+v cursor %+v", selection, m.review.position)
	}
	m = key(m, ctrlKey('a'))
	if selection := m.review.textSelection; !selection.lineWise || selection.anchor.row != row {
		t.Fatalf("the second selects the row, in line mode: %+v", selection)
	}
	m = key(m, shiftKey(tea.KeyUp))
	if selectedReviewPath(m) != "apps/web/main.go" || m.review.position.row != row-1 {
		t.Fatalf("Shift+↑ extends the selection instead of walking files: %s row %d", selectedReviewPath(m), m.review.position.row)
	}
	anchor, _ := m.reviewCommentAnchorAt()
	if anchor.line != 3 || anchor.lineTo != 3 || strings.Join(anchor.code, "|") != "- func main() {}|  func main() { run() }" {
		t.Fatalf("a removed row is quoted as removed, the lines are those still there: %+v", anchor)
	}
	if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "Enter comment · Shift+↑/↓ extend") {
		t.Fatalf("the hints say what the selection does:\n%s", plain)
	}

	m = key(m, keyPress(tea.KeyEscape))
	if m.review.textSelection.active || m.choice.open() {
		t.Fatalf("Esc clears the selection first: %+v choice=%v", m.review.textSelection, m.choice.open())
	}
	m = keySettled(m, shiftKey(tea.KeyDown))
	if selectedReviewPath(m) != "apps/web/new.go" {
		t.Fatal("without a line selection Shift+↓ walks files again")
	}
	m = key(m, ctrlKey('a'))
	m = key(m, keyPress(tea.KeyDown))
	if m.review.textSelection.active {
		t.Fatal("any other key ends the selection")
	}
}

func TestACommentReachesTheWaitingAgentAndItsAnswerJoinsTheThread(t *testing.T) {
	m, root, history := startedReviewSession(t)
	m, wait := sendReviewSession(m, sessionRecord(extmsg.CommandWait, "r1", "", ""))
	m = keySettled(m, shiftKey(tea.KeyUp))
	m = key(m, ctrlKey('a'))
	m = key(m, ctrlKey('a'))
	m = writeComment(t, m, "why run?\nsecond line")

	outcome := gotReply(t, wait)
	for _, want := range []string{
		"ok comments — 1 new comment from the user on review session r1",
		"comment c1 on " + filepath.Join(root, "apps", "web", "main.go") + "#L3 (line 3)",
		"  |   func main() { run() }",
		"  user:\n  | why run?\n  | second line",
		"run: ntee --msg --msg-review-session r1 --msg-note '<answer>' reply <comment id>",
	} {
		if !strings.Contains(outcome, want) {
			t.Fatalf("the agent hears %q:\n%s", want, outcome)
		}
	}
	if !extmsg.IsCommentsReply(replyFromOutcome(outcome)) || len(m.session.waiters) != 0 {
		t.Fatalf("the reply goes out as it is, and the wait was answered: %q", replyFromOutcome(outcome))
	}
	threads := reviewThreads(m)
	if len(threads) != 1 || threads[0].State != store.ThreadDelivered || threads[0].Line != 3 {
		t.Fatalf("the thread is delivered: %+v", threads)
	}
	if m.reviewSessionRunning() != true || m.review.comment.open || m.review.textSelection.active {
		t.Fatal("the review goes on, the bar and selection cleared")
	}
	plain := ansi.Strip(m.View().Content)
	if !strings.Contains(plain, "comment c1 · L3 · ") || !strings.Contains(plain, agentRobotAwake) || strings.Contains(plain, "agent thinking") || !strings.Contains(plain, "from: @you") {
		t.Fatalf("the thread's box shows on its line:\n%s", plain)
	}
	records, _ := history.LoadExternal()
	if len(records) != 1 || records[0].Status != store.ExternalRunning || len(records[0].Threads) != 1 {
		t.Fatalf("the session's record is written early, with its thread: %+v", records)
	}

	answer := make(chan string, 1)
	m = settleComments(deliver(m, externalMessageMsg{
		record:      store.ExternalRecord{Command: extmsg.CommandReply, Args: []string{"c1"}, LineNote: "run starts it", Session: "r1"},
		sessionKind: extmsg.SessionReview, reply: answer,
	}))
	if reply := gotReply(t, answer); !strings.Contains(reply, "reply added to comment c1 — the user sees it beside apps/web/main.go L3") {
		t.Fatalf("the agent hears where its answer went: %q", reply)
	}
	plain = ansi.Strip(m.View().Content)
	for _, want := range []string{"comment c1 · L3 · replied", "run starts it", "from: @agent", "1 earlier message"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("the box shows the last message (%q):\n%s", want, plain)
		}
	}

	// A follow-up on the same line answers the thread; with no agent
	// waiting it queues, and the next wait hears it at once.
	m = writeComment(t, m, "and stop?")
	if threads := reviewThreads(m); len(threads) != 1 || len(threads[0].Messages) != 3 || threads[0].State != store.ThreadQueued || !strings.Contains(m.notice, "queued") {
		t.Fatalf("Enter on the thread's line answers it: %+v notice=%q", threads, m.notice)
	}
	m, step := sendReviewSession(m, sessionRecord("review", "r1", "apps/web/new.go", ""))
	if reply := gotReply(t, step); !strings.Contains(reply, "1 unread user comment — run: ntee --msg --msg-review-session r1 wait") {
		t.Fatalf("the agent's next step hears there is a comment: %q", reply)
	}
	m, wait = sendReviewSession(m, sessionRecord(extmsg.CommandWait, "r1", "", ""))
	if outcome := gotReply(t, wait); !strings.Contains(outcome, "  your last answer:\n  | run starts it") || !strings.Contains(outcome, "  | and stop?") {
		t.Fatalf("a follow-up carries the agent's last answer: %s", outcome)
	}
	m, wait = sendReviewSession(m, sessionRecord(extmsg.CommandWait, "r1", "", ""))
	select {
	case outcome := <-wait:
		t.Fatalf("with nothing queued a wait is held: %q", outcome)
	default:
	}

	m, save := m.quitReviewSession()
	m = settleComments(m, save)
	if m.session.threads != nil {
		t.Fatal("the threads are released with the session")
	}
	if records, _ := history.LoadExternal(); len(records) != 1 || records[0].Status != store.ExternalReviewed || len(records[0].Threads[0].Messages) != 3 {
		t.Fatalf("the one record is saved for good with the whole conversation: %+v", records)
	}
}

func TestAnAgentNoteNeverReplacesACommentOnItsLine(t *testing.T) {
	m, _, _ := startedReviewSession(t)
	m = keySettled(m, shiftKey(tea.KeyUp))
	m = writeComment(t, m, "hm")
	m, _ = sendReviewFile(t, m, "r1", "apps/web/main.go#L3", "an answer as a note")
	file, _ := m.selectedReviewFile()
	threads, notes := 0, 0
	for _, note := range file.notes {
		if note.line == 3 && note.thread != "" {
			threads++
		}
		if note.line == 3 && note.thread == "" {
			notes++
		}
	}
	if threads != 1 || notes != 1 {
		t.Fatalf("line 3 keeps the comment beside the agent's note: %+v", file.notes)
	}
}

func TestTheAgentChangingCommentedLinesOutdatesTheThread(t *testing.T) {
	m, root, _ := startedReviewSession(t)
	m = keySettled(m, shiftKey(tea.KeyUp))
	m = writeComment(t, m, "rename run")
	must(t, os.WriteFile(filepath.Join(root, "apps", "web", "main.go"), []byte("// a header\npackage main\n\nfunc main() { run() }\n"), 0o644))
	m, _ = sendReviewFile(t, m, "r1", "apps/web/main.go", "")
	m = settleComments(m, nil)
	if threads := reviewThreads(m); threads[0].Outdated || threads[0].Line != 4 {
		t.Fatalf("lines added above move the thread: %+v", threads[0])
	}
	must(t, os.WriteFile(filepath.Join(root, "apps", "web", "main.go"), []byte("// a header\npackage main\n\nfunc main() { start() }\n"), 0o644))
	m, _ = sendReviewFile(t, m, "r1", "apps/web/main.go", "")
	threads := reviewThreads(m)
	if !threads[0].Outdated || !strings.Contains(m.notice, "comment c1 on apps/web/main.go L4 is outdated") {
		t.Fatalf("changing its line outdates it: %+v notice=%q", threads[0], m.notice)
	}
	file, _ := m.selectedReviewFile()
	var threadNote reviewNote
	for _, note := range file.notes {
		if note.thread == "c1" {
			threadNote = note
		}
	}
	if marks := file.noteMarkerRows(); marks[file.noteRow(threadNote)] != diffNoteMarkOutdated {
		t.Fatalf("its box closes, a dim mark stays: %v", marks)
	}
	if plain := ansi.Strip(m.View().Content); strings.Contains(plain, "comment c1 · L4") {
		t.Fatalf("no box for an outdated thread:\n%s", plain)
	}
	for range len(file.notes) {
		if active, _ := m.review.files[m.review.selection.index].activeReviewNote(); active.thread == "c1" && m.review.files[m.review.selection.index].revealOutdated {
			break
		}
		m = key(m, typeRune(']'))
	}
	if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "comment c1 · L4 · outdated") {
		t.Fatalf("stepping to it opens it, marked outdated:\n%s", plain)
	}
}

func TestCarryThreadsShiftsOrOutdates(t *testing.T) {
	threads := []store.ReviewThread{{ID: "c1", Rel: "a.go", Line: 2, LineTo: 3}, {ID: "c2", Rel: "b.go", Line: 1, LineTo: 1}}
	shifted, changed := carryThreads(threads, "a.go", newLineCarry([]string{"a", "b", "c"}, []string{"new", "a", "b", "c"}))
	if !changed || shifted[0].Line != 3 || shifted[0].LineTo != 4 || shifted[0].Outdated || shifted[1].Line != 1 {
		t.Fatalf("an insertion above shifts only that file's thread: %+v", shifted)
	}
	if threads[0].Line != 2 {
		t.Fatal("the shared slice is never mutated")
	}
	split, _ := carryThreads(threads, "a.go", newLineCarry([]string{"a", "b", "c"}, []string{"a", "b", "inserted", "c"}))
	if !split[0].Outdated {
		t.Fatalf("a line inserted inside the range outdates it: %+v", split[0])
	}
	if _, changed := carryThreads(threads, "a.go", newLineCarry([]string{"a", "b", "c"}, []string{"a", "b", "c"})); changed {
		t.Fatal("an unchanged file changes nothing")
	}
}

func TestCommentKeysStayInertOutsideALiveReview(t *testing.T) {
	m, _ := gitReviewWorkspace(t)
	m = reviewOf(t, m, "apps/web/main.go", "apps/web/new.go")
	before := selectedReviewPath(m)
	m = key(m, ctrlKey('a'))
	m = keySettled(m, shiftKey(tea.KeyDown))
	m = key(m, keyPress(tea.KeyEnter))
	if m.review.textSelection.active || m.review.comment.open || m.errText != "" || m.notice != "" {
		t.Fatalf("a plain review takes no comments: sel=%+v bar=%v err=%q notice=%q", m.review.textSelection, m.review.comment.open, m.errText, m.notice)
	}
	if selectedReviewPath(m) == before {
		t.Fatal("Shift+↓ walks files as it always did")
	}
	if plain := ansi.Strip(m.View().Content); strings.Contains(plain, "Enter comment") {
		t.Fatalf("no comment hints:\n%s", plain)
	}
}

func TestACommentLeavesAReadyEditSessionWithTheUserUntilTheAgentEdits(t *testing.T) {
	m, _, wait := stagedReview(t)
	m = writeComment(t, m, "why main?")
	outcome := gotReply(t, wait)
	if !extmsg.IsCommentsReply(outcome) || !strings.Contains(outcome, "edit session e1 "+extmsg.PhraseStillUsers) || !strings.Contains(outcome, "  | why main?") {
		t.Fatalf("the waiting agent hears the comment, and that the session stays the user's: %s", outcome)
	}
	record, _ := m.agentEdits.registry.Snapshot("e1")
	if record.Phase() != store.PhaseReady || len(record.ChangeRequests) != 0 || m.agentEditReviewLocked() {
		t.Fatalf("a comment takes nothing from the user: phase %s, rounds %+v", record.Phase(), record.ChangeRequests)
	}
	if len(record.Threads) != 1 || record.Threads[0].State != store.ThreadDelivered {
		t.Fatalf("the thread is saved in the session's record: %+v", record.Threads)
	}

	m, late := sendAgentEditControl(t, m, m.agentEditsTestReceiver(t), extmsg.CommandWait, "e1", store.ExternalSettings{})
	select {
	case reply := <-late:
		t.Fatalf("an answered-for wait is held, like any wait on the user: %q", reply)
	default:
	}

	answer := make(chan string, 1)
	m = settleComments(deliver(m, externalMessageMsg{
		record:      store.ExternalRecord{Command: extmsg.CommandReply, Args: []string{"c1"}, LineNote: "it is the entry point", Session: "e1"},
		sessionKind: extmsg.SessionEdit, reply: answer, agent: "a1",
	}))
	if reply := gotReply(t, answer); !strings.HasPrefix(reply, "reply added to comment c1") {
		t.Fatalf("the answer joins the thread: %q", reply)
	}
	record, _ = m.agentEdits.registry.Snapshot("e1")
	if last, _ := record.Threads[0].LastMessage(); last.Agent != "a1" || last.Text != "it is the entry point" || record.Threads[0].State != store.ThreadReplied || record.Phase() != store.PhaseReady {
		t.Fatalf("the record keeps the answer, the session still the user's: %+v", record.Threads[0])
	}

	// The agent sees a change is needed: its edit sends the session back.
	reply := m.agentEditsTestReceiver(t).Handle(replaceRequest("e1", "main.go", extmsg.ReplacePayload{Old: "println(1)", New: "println(2)"}))
	if !strings.HasPrefix(reply, "ok ") || !strings.Contains(reply, "back to editing") {
		t.Fatalf("its own agent's edit for the comments is taken: %q", reply)
	}
	record, _ = m.agentEdits.registry.Snapshot("e1")
	if request, _ := record.OpenChangeRequest(); record.Phase() != store.PhaseEditing || strings.Join(request.ThreadIDs, ",") != "c1" {
		t.Fatalf("back to editing, the round logged for c1: %+v", record.ChangeRequests)
	}
	if m = m.releaseEditThreads("e1", nil); m.agentEdits.threads["e1"] != nil {
		t.Fatal("a finished session's threads are released")
	}
}

func TestCtrlHOpensTheCommentsPaneOnTheRight(t *testing.T) {
	m, _, _ := startedReviewSession(t)
	m = keySettled(m, shiftKey(tea.KeyUp))
	m = writeComment(t, m, "first question")
	m = keySettled(m, shiftKey(tea.KeyDown)) // new.go
	widthBefore := m.mainPaneWidth()

	m = key(m, ctrlKey('h'))
	if !m.review.threadsPanel.open || m.mainPaneWidth() >= widthBefore {
		t.Fatalf("Ctrl+H opens the pane, the review narrows: open=%v width %d → %d", m.review.threadsPanel.open, widthBefore, m.mainPaneWidth())
	}
	plain := ansi.Strip(m.View().Content)
	if !strings.Contains(plain, "comments · 1") || !strings.Contains(plain, "c1 · main.go L3") {
		t.Fatalf("the pane lists the threads:\n%s", plain)
	}
	m = keySettled(m, keyPress(tea.KeyEnter))
	if !m.review.threadsPanel.detail || selectedReviewPath(m) != "apps/web/main.go" {
		t.Fatalf("Enter opens the conversation and the review lands on it: %s", selectedReviewPath(m))
	}
	if !m.review.comment.open || !m.review.comment.inPane || m.review.comment.thread != "c1" || m.statusRowCount() != 1 {
		t.Fatal("the conversation opens with its chat input focused, in the pane, not the status bar")
	}
	if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "first question") || !strings.Contains(plain, "Enter send") {
		t.Fatalf("the whole conversation shows over the input:\n%s", plain)
	}
	m = runes(m, "and more")
	m = commentKey(m, keyPress(tea.KeyEnter)) // sent at once
	if threads := reviewThreads(m); len(threads[0].Messages) != 2 || threads[0].Messages[1].Text != "and more" {
		t.Fatalf("the message joins the thread: %+v", threads[0].Messages)
	}
	if !m.review.comment.open || !m.review.comment.inPane || m.review.comment.input.text != "" || !m.review.threadsPanel.detail {
		t.Fatal("the chat goes on: a fresh input in the same conversation")
	}
	if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "and more") {
		t.Fatalf("the newest message is in view:\n%s", plain)
	}
	m = runes(m, "draft")
	m = key(m, keyPress(tea.KeyEscape)) // the conversation
	if !m.review.threadsPanel.open || m.review.threadsPanel.detail || m.review.comment.open || m.threadDrafts["c1"].text != "draft" {
		t.Fatal("Esc goes back to the list, the thread keeping its draft")
	}
	m = key(m, keyPress(tea.KeyEscape)) // the pane
	m = commentKey(m, keyPress(tea.KeyEnter))
	if !m.review.comment.open || m.review.comment.inPane || m.review.comment.input.text != "" || m.statusRowCount() != 2 {
		t.Fatalf("Enter on the thread's line in the review opens an empty bar at the bottom: %+v", m.review.comment)
	}
	m = runes(m, "gone")
	m = key(m, keyPress(tea.KeyEscape)) // the bar
	if m.review.comment.open || m.review.comment.input.text != "" {
		t.Fatal("Esc in the review's bar throws its text away")
	}
	m = key(m, ctrlKey('h'))
	m = keySettled(m, keyPress(tea.KeyEnter))
	if m.review.comment.input.text != "draft" || !m.review.comment.inPane {
		t.Fatalf("back in the conversation, its draft is there: %+v", m.review.comment)
	}
	m = key(m, ctrlKey('h'))
	if !m.review.threadsPanel.open || m.review.threadsPanel.detail || m.review.comment.open || m.threadDrafts["c1"].text != "draft" {
		t.Fatalf("Ctrl+H in a conversation goes back to the list, keeping its draft: %+v", m.review.threadsPanel)
	}
	m = keySettled(m, keyPress(tea.KeyEnter))
	m = key(m, keyPress(tea.KeyEscape))
	m = key(m, keyPress(tea.KeyEscape))
	if m.review.threadsPanel.open || m.mode != modeReview || m.choice.open() {
		t.Fatalf("Esc in the list closes the pane, back to the review: mode=%v choice=%v", m.mode, m.choice.open())
	}
	m = key(m, keyPress(tea.KeyBackspace))
	if !m.review.threadsPanel.open {
		t.Fatal("Backspace — Ctrl+H on a legacy terminal — opens it too")
	}
}

func TestTheAgentShowsAtWorkOnADeliveredComment(t *testing.T) {
	m, _, _ := startedReviewSession(t)
	m, wait := sendReviewSession(m, sessionRecord(extmsg.CommandWait, "r1", "", ""))
	m = keySettled(m, shiftKey(tea.KeyUp))
	m = key(m, keyPress(tea.KeyEnter))
	m = runes(m, "why?")
	next, cmd := m.Update(keyPress(tea.KeyEnter)) // sent at once
	m = next.(Model)
	gotReply(t, wait)
	if !m.review.threadsTicking || cmd == nil {
		t.Fatal("the spinner starts once the agent heard the comment")
	}
	plain := ansi.Strip(m.View().Content)
	if strings.Count(plain, agentRobotAwake) < 2 || strings.Contains(plain, "agent thinking") {
		t.Fatalf("the status line and the box show the robot at work, without the old text:\n%s", plain)
	}
	frame := m.review.threadsFrame
	next, _ = m.Update(threadsTickMsg{gen: m.review.gen})
	if m = next.(Model); m.review.threadsFrame != frame+1 || !m.review.threadsTicking {
		t.Fatal("a tick advances the spinner while the agent works")
	}

	m, _ = sendReviewSession(m, sessionRecord(extmsg.CommandWait, "r1", "", ""))
	next, _ = m.Update(threadsTickMsg{gen: m.review.gen})
	if m = next.(Model); m.review.threadsTicking {
		t.Fatal("an agent back in wait without answering stops the spinner")
	}
	if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "agent read it") {
		t.Fatalf("the box says the agent read it:\n%s", plain)
	}
}

func TestTheNoteBoxFlipsUpOverASelectionBelowIt(t *testing.T) {
	note := newLineNote("a.go", 0, "one\ntwo", 0, 4)
	box, _ := note.geometryClearOf(10, 10, 10, 3, 80, 40)
	if box.top != 11 {
		t.Fatalf("with only the cursor on its row the box sits below: %d", box.top)
	}
	box, _ = note.geometryClearOf(10, 10, 25, 3, 80, 40)
	if box.top+box.height() > 10 {
		t.Fatalf("a selection running on below flips the box up: top %d height %d", box.top, box.height())
	}
	box, _ = note.geometryClearOf(2, 2, 30, 3, 80, 40)
	if box.top <= 30 {
		t.Fatalf("no room above: the box goes past the selection: %d", box.top)
	}
}

func TestTheCommentBarCapsItsText(t *testing.T) {
	m, _, _ := startedReviewSession(t)
	m = commentKey(m, keyPress(tea.KeyEnter))
	for range maxCommentLines - 1 {
		m = commentKey(m, ctrlKey('j'))
	}
	if m.review.comment.input.lineCount() != maxCommentLines || m.errText != "" {
		t.Fatalf("Ctrl+J adds lines up to the cap: %d", m.review.comment.input.lineCount())
	}
	m = commentKey(m, ctrlKey('j'))
	if m.review.comment.input.lineCount() != maxCommentLines || !strings.Contains(m.errText, "at most 12 lines") {
		t.Fatalf("past the cap it is refused: %d %q", m.review.comment.input.lineCount(), m.errText)
	}
	if rows := m.statusRowCount(); rows != 1+commentBarMaxRows {
		t.Fatalf("the bar shows at most %d rows of text: %d", commentBarMaxRows, rows)
	}
	m = commentKey(m, keyPress(tea.KeyEscape))
	if m.review.comment.open || m.review.comment.input.text != "" {
		t.Fatal("Esc closes the bar, throwing the text away")
	}
}

func TestTheReceiverHandsARepliesToTheUI(t *testing.T) {
	_, root := newTestModel(t, nil)
	settings := store.NewMemoryExternalSettings(store.ExternalSettings{Enabled: true, HistoryLimit: 10})
	history := store.NewMemoryExternalHistory()
	receiver := NewExternalReceiver(root, settings, history)
	delivered := make(chan externalMessageMsg, 2)
	receiver.SetSink(func(msg any) {
		if queued, ok := msg.(externalMessageMsg); ok {
			delivered <- queued
		}
	})
	for _, text := range []string{"reply c3\n---\nrenamed\n", "reply --review-session=r1 c3\n---\nrenamed\n"} {
		replies := make(chan string, 1)
		go func() { replies <- receiver.Handle(text) }()
		msg := <-delivered
		if msg.record.Command != extmsg.CommandReply || msg.record.Args[0] != "c3" || msg.record.LineNote != "renamed" {
			t.Fatalf("%q reaches the UI whole: %+v", text, msg.record)
		}
		msg.reply <- extmsg.ErrorReply("no comment c3")
		if reply := <-replies; reply != "error no comment c3" {
			t.Fatalf("the UI's outcome is the reply: %q", reply)
		}
	}
	if records, _ := history.LoadExternal(); len(records) != 0 {
		t.Fatalf("a reply is never recorded: %+v", records)
	}
}

func TestTheBoxCutsALongMessage(t *testing.T) {
	if got := threadBoxText("short\nanswer"); got != "short\nanswer" {
		t.Fatalf("a short message is kept whole: %q", got)
	}
	got := threadBoxText("one\ntwo\nthree\nfour\nfive")
	if got != "one\ntwo\nthree\nfour…\n> Ctrl+H reads it all" {
		t.Fatalf("past %d lines it is cut: %q", threadBoxMaxLines, got)
	}
	got = threadBoxText(strings.Repeat("x", threadBoxMaxRunes+50))
	if !strings.HasPrefix(got, strings.Repeat("x", threadBoxMaxRunes)+"…") || !strings.Contains(got, "Ctrl+H") {
		t.Fatalf("past %d runes it is cut: %q", threadBoxMaxRunes, got)
	}
}

func TestThreadDraftsEndWithTheirSession(t *testing.T) {
	m, _, history := startedReviewSession(t)
	m = keySettled(m, shiftKey(tea.KeyUp))
	m = writeComment(t, m, "question")
	m = key(m, ctrlKey('h'))
	m = keySettled(m, keyPress(tea.KeyEnter))
	m = runes(m, "unsent")
	m = key(m, ctrlKey('h')) // back to the list, the draft kept
	m = key(m, ctrlKey('h')) // out of the pane
	if m.threadDrafts["c1"].text != "unsent" || m.review.threadsPanel.open {
		t.Fatalf("the thread keeps its draft while the session runs: %+v", m.threadDrafts)
	}
	m, save := m.quitReviewSession()
	m = settleComments(m, save)
	if len(m.threadDrafts) != 0 {
		t.Fatalf("the session's end releases its drafts: %+v", m.threadDrafts)
	}
	records, _ := history.LoadExternal()
	for _, message := range records[0].Threads[0].Messages {
		if strings.Contains(message.Text, "unsent") {
			t.Fatal("a draft never reaches the history")
		}
	}

	if m = m.withThreadDraft("c7", multiLineInput{text: "x"}).releaseEditThreads("e1", []store.ReviewThread{{ID: "c7"}}); len(m.threadDrafts) != 0 {
		t.Fatal("a finished edit session releases its drafts too")
	}
}

func TestACommentSentWhileTheAgentChecksReachesItOnceReady(t *testing.T) {
	m, _, receiver, registry, settings := agentEditsModel(t, store.AgentEditPolicyReview)
	receiver.Handle("replace --edit-session=e1 --agent=a1\nmain.go\n---\n" + extmsg.EncodeReplace(extmsg.ReplacePayload{Old: "func main() {\n}", New: "func main() {\n\tprintln(1)\n}"}))
	m = settleAgentEdits(deliver(m, agentEditsChangedMsg{session: "e1", started: true, policy: store.AgentEditPolicyReview}))
	if _, _, err := registry.MarkAgentEnded("e1", "a1"); err != nil {
		t.Fatal(err)
	}
	m = m.refreshAgentEditsPending()
	m = writeComment(t, m, "rename it?")
	if threads := reviewThreads(m); len(threads) != 1 || threads[0].State != store.ThreadQueued {
		t.Fatalf("no agent waits: the comment queues: %+v", threads)
	}
	if _, _, err := registry.RecordCheck("e1", "a1", store.CheckPassed, "ok"); err != nil {
		t.Fatal(err)
	}
	current, _ := settings.LoadExternalSettings()
	checked := make(chan string, 1)
	m = settleAgentEdits(deliver(m, externalMessageMsg{record: sessionRecord("check", "e1", "", ""), sessionKind: extmsg.SessionEdit, reply: checked, agentEdits: agentEditSettings{policy: current.AgentEditPolicy}}))
	<-checked

	reply := make(chan string, 1)
	m = settleComments(deliver(m, externalMessageMsg{record: sessionRecord(extmsg.CommandWait, "e1", "", ""), sessionKind: extmsg.SessionEdit, reply: reply}))
	if outcome := gotReply(t, reply); !extmsg.IsCommentsReply(outcome) || !strings.Contains(outcome, extmsg.PhraseStillUsers) || !strings.Contains(outcome, "  | rename it?") {
		t.Fatalf("the wait hears the comment, told how to act on it: %s", outcome)
	}
	// Acting on it is the agent's edit, which the ready session now takes.
	edited := receiver.Handle("replace --edit-session=e1 --agent=a1\nmain.go\n---\n" + extmsg.EncodeReplace(extmsg.ReplacePayload{Old: "println(1)", New: "println(9)"}))
	if record, _ := registry.Snapshot("e1"); !strings.HasPrefix(edited, "ok ") || record.Phase() != store.PhaseEditing {
		t.Fatalf("the agent can act on a comment it heard after the session went ready: %q", edited)
	}
}

// reviewCell is the screen cell of a row and column of the selected
// review file, mirroring rowViewCellPosition (short rows: no horizontal
// window).
func reviewCell(t *testing.T, m Model, row, column int) (int, int) {
	t.Helper()
	file, ok := m.selectedReviewFile()
	if !ok {
		t.Fatal("no review file selected")
	}
	span := m.reviewSpanFor(file)
	top := m.review.position.viewportTop(span)
	return m.sidebarWidth() + 1 + diffGutterWidth(file.document, span.height) + 3 + column, 2 + 1 + row - top
}

func dragInReview(t *testing.T, m Model, from, to textPosition) Model {
	t.Helper()
	x, y := reviewCell(t, m, from.row, from.column)
	m = mousePress(m, x, y)
	x, y = reviewCell(t, m, to.row, to.column)
	m = mouseMotion(m, x, y)
	return mouseRelease(m, x, y)
}

func selectReviewPath(t *testing.T, m Model, rel string) Model {
	t.Helper()
	for index, file := range m.review.files {
		if file.workspaceRel == rel {
			m, _ = m.selectReviewFile(index)
			return m
		}
	}
	t.Fatalf("%s is not in the review", rel)
	return m
}

func TestDragSelectsInAPlainReviewAndEscClearsFirst(t *testing.T) {
	m, _ := gitReviewWorkspace(t)
	m = reviewOf(t, m, "apps/web/main.go")
	// Rows: "package main", "", "- func main() {}", "+ func main() { run() }".
	m = dragInReview(t, m, textPosition{row: 0, column: 8}, textPosition{row: 3, column: 4})
	file, _ := m.selectedReviewFile()
	cursor := m.review.position.textPosition()
	if text := m.review.textSelection.text(cursor, file.document.rowText); text != "main\n\nfunc main() {}\nfunc" {
		t.Fatalf("a drag in a plain review selected %q (cursor %+v)", text, cursor)
	}
	if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "Esc clear") {
		t.Fatalf("the hint says Esc clears:\n%s", plain)
	}
	m = key(m, keyPress(tea.KeyEscape))
	if m.mode != modeReview || m.review.textSelection.active {
		t.Fatalf("Esc clears the selection before leaving: mode=%v %+v", m.mode, m.review.textSelection)
	}
	m = key(m, keyPress(tea.KeyEscape))
	if m.mode == modeReview {
		t.Fatal("the next Esc leaves the review")
	}
}

func TestDraggedCommentAnchors(t *testing.T) {
	m, _, _ := startedReviewSession(t)
	m = selectReviewPath(t, m, "apps/web/main.go")

	m = dragInReview(t, m, textPosition{row: 3, column: 5}, textPosition{row: 3, column: 9})
	anchor, _ := m.reviewCommentAnchorAt()
	if anchor.line != 3 || anchor.lineTo != 3 || anchor.columnFrom != 6 || anchor.columnTo != 9 || anchor.selected != "main" {
		t.Fatalf("a drag within a row anchors on its columns: %+v", anchor)
	}

	m = dragInReview(t, m, textPosition{row: 0, column: 2}, textPosition{row: 3, column: 4})
	anchor, _ = m.reviewCommentAnchorAt()
	if anchor.line != 1 || anchor.lineTo != 3 || anchor.columnFrom != 0 || anchor.selected != "" || len(anchor.code) != 4 {
		t.Fatalf("a drag across rows anchors on whole lines: %+v", anchor)
	}

	m = dragInReview(t, m, textPosition{row: 0, column: 2}, textPosition{row: 1, column: 0})
	anchor, _ = m.reviewCommentAnchorAt()
	if anchor.line != 1 || anchor.lineTo != 1 || len(anchor.code) != 1 {
		t.Fatalf("a drag ending at a row's start leaves that row out: %+v", anchor)
	}

	m = key(m, keyPress(tea.KeyEnter))
	if !m.review.comment.open || m.review.comment.anchor.line != 1 {
		t.Fatalf("Enter comments on the dragged selection: %+v", m.review.comment)
	}
}

// reviewNoteBoxCell is a screen cell inside the selected review file's note
// box, mirroring reviewNoteHit.
func reviewNoteBoxCell(t *testing.T, m Model) (int, int) {
	t.Helper()
	file, _ := m.selectedReviewFile()
	box, ok := m.reviewNoteBox(file, m.mainPaneWidth()-4, m.reviewRowsHeight())
	if !ok {
		t.Fatal("no note box on screen")
	}
	x, y := m.sidebarWidth()+1+box.left+1, 2+1+max(0, box.top)+1
	if _, onNote := m.reviewNoteHit(x, y); !onNote {
		t.Fatalf("cell (%d,%d) is not on the box %+v", x, y, box)
	}
	return x, y
}

func TestClickingACommentBoxOpensItsChat(t *testing.T) {
	m, _, _ := startedReviewSession(t)
	m = keySettled(m, shiftKey(tea.KeyUp)) // main.go, its agent note shown
	x, y := reviewNoteBoxCell(t, m)
	if m = click(m, x, y); m.review.threadsPanel.open {
		t.Fatal("an agent note's box stays inert")
	}
	if plain := ansi.Strip(m.View().Content); strings.Contains(plain, "click to chat") {
		t.Fatalf("an agent note offers no chat:\n%s", plain)
	}

	m = writeComment(t, m, "first question")
	if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "click to chat") {
		t.Fatalf("a comment's box says it opens the chat:\n%s", plain)
	}
	position := m.review.position
	x, y = reviewNoteBoxCell(t, m)

	dead := m
	dead.review.session = "elsewhere" // a review that takes no comments
	if dead = click(dead, x, y); dead.review.threadsPanel.open || dead.review.comment.open {
		t.Fatal("outside a live review the box stays inert")
	}
	if plain := ansi.Strip(dead.View().Content); strings.Contains(plain, "click to chat") {
		t.Fatalf("outside a live review the box offers no chat:\n%s", plain)
	}

	m = click(m, x, y)
	panel := m.review.threadsPanel
	if !panel.open || !panel.detail || panel.index != 0 {
		t.Fatalf("the click opens the pane on the thread's conversation: %+v", panel)
	}
	if !m.review.comment.open || !m.review.comment.inPane || m.review.comment.thread != "c1" {
		t.Fatalf("its chat input is focused: %+v", m.review.comment)
	}
	if m.review.position.row != position.row || m.drag.active || m.review.textSelection.active {
		t.Fatalf("the click neither moves the cursor nor starts a drag: row %d → %d drag=%+v", position.row, m.review.position.row, m.drag)
	}
	if listed := key(m, ctrlKey('h')); !listed.review.threadsPanel.open || listed.review.threadsPanel.detail {
		t.Fatalf("Ctrl+H in the chat a click opened goes to the thread list: %+v", listed.review.threadsPanel)
	}
	if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "first question") || !strings.Contains(plain, "Enter send") {
		t.Fatalf("the conversation shows over its input:\n%s", plain)
	}
}

func TestClickingACommentBoxKeepsWhatWasTyped(t *testing.T) {
	m, _, _ := startedReviewSession(t)
	m = keySettled(m, shiftKey(tea.KeyUp))
	m = writeComment(t, m, "on main")
	m = keySettled(m, shiftKey(tea.KeyDown)) // new.go
	m = writeComment(t, m, "on new")
	if threads := reviewThreads(m); len(threads) != 2 || threads[1].ID != "c2" || threads[1].Rel != "apps/web/new.go" {
		t.Fatalf("two threads, c2 on new.go: %+v", threads)
	}
	x, y := reviewNoteBoxCell(t, m) // c2's box

	m = commentKey(m, keyPress(tea.KeyEnter)) // a reply in the status bar
	m = runes(m, "keep")
	if m = click(m, x, y); !m.review.comment.open || m.review.comment.inPane || m.review.comment.input.text != "keep" || m.review.threadsPanel.open {
		t.Fatalf("a click never throws away the comment being written: %+v", m.review.comment)
	}
	m = key(m, keyPress(tea.KeyEscape))

	m = m.openThreadConversation("c1")
	m = runes(m, "half")
	m = click(m, x, y)
	if m.threadDrafts["c1"].text != "half" {
		t.Fatalf("the conversation being typed keeps its text: %+v", m.threadDrafts)
	}
	if m.review.comment.thread != "c2" || !m.review.comment.inPane || m.review.threadsPanel.index != 1 {
		t.Fatalf("the clicked thread's conversation opens: %+v panel %+v", m.review.comment, m.review.threadsPanel)
	}
}

func TestExpiredWaiterDoesNotMarkCommentDelivered(t *testing.T) {
	m, _, wait := stagedReview(t)
	// Simulate the wait timer expiring and claiming the 1-slot reply buffer
	// before sessionWaitExpiredMsg reaches Update.
	wait <- ""
	m = writeComment(t, m, "keep queued")
	threads := reviewThreads(m)
	if len(threads) != 1 || threads[0].State != store.ThreadQueued {
		t.Fatalf("comment must remain queued when waiter already expired: %+v", threads)
	}
}
