package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/rexterm"
	"github.com/nickooan/ntee-editor/internal/store"
)

func testRexEnv() rexterm.Environment {
	return rexterm.Environment{
		Detected:   true,
		BinaryPath: "/opt/rex/rex",
		Location:   rexterm.Location{Server: "unix:///tmp/rex/server.sock", Block: "block:editor"},
	}
}

func testRexAgent() *extmsg.RexAgent {
	return &extmsg.RexAgent{Server: "unix:///tmp/rex/server.sock", Block: "block:agent"}
}

func rexAgentEditsSetup(t *testing.T, policy string, rexEnv rexterm.Environment) (Model, string, *ExternalReceiver, *store.MemoryExternalSettings, *[]rexterm.Location) {
	t.Helper()
	m, root, receiver, _, settings := agentEditsModel(t, policy)
	targets := NewRexSessionTargets()
	receiver.WithRex(rexEnv, targets)
	m = m.WithRex(rexEnv, targets)
	m.rexJumpTickInterval = time.Millisecond
	var jumped []rexterm.Location
	if rexEnv.Detected {
		m.focusRex = func(target rexterm.Location) error {
			jumped = append(jumped, target)
			return nil
		}
	}
	return m, root, receiver, settings, &jumped
}

func stageRexEdit(t *testing.T, receiver *ExternalReceiver, root, session string, agent *extmsg.RexAgent) {
	t.Helper()
	filePath := filepath.Join(root, session+".txt")
	if err := os.WriteFile(filePath, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	request, err := extmsg.EditRequest(extmsg.CommandWrite, session, "", filePath, "new\n")
	if err != nil {
		t.Fatal(err)
	}
	if reply := receiver.Handle(extmsg.WithRexAgent(request, agent)); extmsg.IsErrorReply(reply) {
		t.Fatalf("write refused: %q", reply)
	}
}

func endRexEdit(t *testing.T, m Model, receiver *ExternalReceiver, settings *store.MemoryExternalSettings, session string) (Model, string) {
	t.Helper()
	current, _ := settings.LoadExternalSettings()
	m, endReply := sendAgentEditControl(t, m, receiver, extmsg.CommandEnd, session, current)
	return m, <-endReply
}

func TestRexEditSession(t *testing.T) {
	t.Run("should ask ntee --mcp to focus the editor when the edit session is ready for review", func(t *testing.T) {
		m, root, receiver, settings, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		stageRexEdit(t, receiver, root, "s1", testRexAgent())
		_, ready := endRexEdit(t, m, receiver, settings, "s1")
		if block, _, found := extmsg.RexFocusEditorIn(ready); !found || block != "block:editor" {
			t.Fatalf("ready reply missing focus-editor marker: %q", ready)
		}
	})

	t.Run("should register the agent tab when only edit_end carries it", func(t *testing.T) {
		m, root, receiver, settings, jumped := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		stageRexEdit(t, receiver, root, "s1", nil)
		endRequest := extmsg.WithRexAgent(extmsg.BuildRequest(extmsg.CommandEnd, "", extmsg.EditSessionOption+"s1", nil, ""), testRexAgent())
		if reply := receiver.Handle(endRequest); extmsg.IsErrorReply(reply) {
			t.Fatalf("end refused: %q", reply)
		}
		if _, ok := receiver.rexTargets.Get("s1"); !ok {
			t.Fatalf("edit_end did not register the agent tab")
		}
		m, ready := endRexEdit(t, m, receiver, settings, "s1")
		if _, _, found := extmsg.RexFocusEditorIn(ready); !found {
			t.Fatalf("ready reply missing focus-editor marker: %q", ready)
		}
		m, discard := m.startAgentEditDiscard("s1")
		m = countDownJumpBack(t, settleAgentEdits(m, discard))
		if len(*jumped) != 1 || (*jumped)[0].Block != "block:agent" {
			t.Fatalf("expected a jump to block:agent, got %+v", *jumped)
		}
	})

	t.Run("should jump back to the agent without a prompt when the user applies the session", func(t *testing.T) {
		m, root, receiver, settings, jumped := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		stageRexEdit(t, receiver, root, "s1", testRexAgent())
		m, _ = endRexEdit(t, m, receiver, settings, "s1")
		m.choice = choiceOverlay{}
		m, apply := m.startAgentEditApply("s1", store.AgentEditPolicyReview, false, store.GitFollowUpNone, 10, nil)
		m = countDownJumpBack(t, settleAgentEdits(m, apply))
		if len(*jumped) != 1 || (*jumped)[0].Block != "block:agent" {
			t.Fatalf("expected a jump to block:agent, got %+v", *jumped)
		}
		if m.rexJumpPending != nil {
			t.Fatalf("the queued jump was not consumed")
		}
	})

	t.Run("should jump back to the agent when the user discards the session", func(t *testing.T) {
		m, root, receiver, settings, jumped := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		stageRexEdit(t, receiver, root, "s1", testRexAgent())
		m, _ = endRexEdit(t, m, receiver, settings, "s1")
		m, discard := m.startAgentEditDiscard("s1")
		m = countDownJumpBack(t, settleAgentEdits(m, discard))
		if len(*jumped) != 1 || (*jumped)[0].Block != "block:agent" {
			t.Fatalf("expected a jump to block:agent, got %+v", *jumped)
		}
	})

	t.Run("should not jump back when the editor applies the session itself", func(t *testing.T) {
		m, root, receiver, settings, jumped := rexAgentEditsSetup(t, store.AgentEditPolicyApply, testRexEnv())
		stageRexEdit(t, receiver, root, "s1", testRexAgent())
		m, ready := endRexEdit(t, m, receiver, settings, "s1")
		settleAgentEdits(m, nil)
		if _, _, found := extmsg.RexFocusEditorIn(ready); found {
			t.Fatalf("an auto-applied session must not ask to focus the editor: %q", ready)
		}
		if len(*jumped) != 0 {
			t.Fatalf("unexpected jumps %+v", *jumped)
		}
	})

	t.Run("should neither mark nor jump when the editor runs outside Rex", func(t *testing.T) {
		m, root, receiver, settings, jumped := rexAgentEditsSetup(t, store.AgentEditPolicyReview, rexterm.Environment{})
		stageRexEdit(t, receiver, root, "s1", testRexAgent())
		m, ready := endRexEdit(t, m, receiver, settings, "s1")
		if _, _, found := extmsg.RexFocusEditorIn(ready); found {
			t.Fatalf("unexpected focus-editor marker outside Rex: %q", ready)
		}
		m, discard := m.startAgentEditDiscard("s1")
		settleAgentEdits(m, discard)
		if len(*jumped) != 0 {
			t.Fatalf("unexpected jumps %+v", *jumped)
		}
	})

	t.Run("should ignore the agent tab when it is on a different Rex server", func(t *testing.T) {
		m, root, receiver, settings, jumped := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		stageRexEdit(t, receiver, root, "s1", &extmsg.RexAgent{Server: "unix:///other/server.sock", Block: "block:agent"})
		m, ready := endRexEdit(t, m, receiver, settings, "s1")
		if _, _, found := extmsg.RexFocusEditorIn(ready); found {
			t.Fatalf("a different Rex server must not ask to focus the editor: %q", ready)
		}
		m, discard := m.startAgentEditDiscard("s1")
		settleAgentEdits(m, discard)
		if len(*jumped) != 0 {
			t.Fatalf("unexpected jumps %+v", *jumped)
		}
	})
}

func rexSessionModel(t *testing.T) (Model, *[]rexterm.Location) {
	t.Helper()
	m, root := newTestModel(t, nil)
	if err := os.WriteFile(filepath.Join(root, "tour.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m = m.WithRex(testRexEnv(), NewRexSessionTargets())
	m.rexJumpTickInterval = time.Millisecond
	var jumped []rexterm.Location
	m.focusRex = func(target rexterm.Location) error {
		jumped = append(jumped, target)
		return nil
	}
	return m, &jumped
}

func sendRexSessionStep(t *testing.T, m Model, kind extmsg.SessionKind, command string, agent *extmsg.RexAgent) (Model, string) {
	t.Helper()
	reply := make(chan string, 1)
	record := store.ExternalRecord{Command: command, Session: "walk-1"}
	if command != extmsg.CommandEnd {
		record.Paths, record.LineNote = []string{"tour.go#L2"}, "Entry point."
	}
	next, cmd := m.handleSessionMessage(externalMessageMsg{record: record, sessionKind: kind, sessionAutoStart: true, reply: reply, rexAgent: agent})
	return settleComments(next.(Model), cmd), <-reply
}

func runQueuedJump(t *testing.T, m Model) Model {
	t.Helper()
	withRexJumpBack(&m, nil)
	if m.rexJumpBack == nil {
		return m
	}
	return countDownJumpBack(t, m)
}

func deliverJumpBackTick(m Model) (Model, tea.Cmd) {
	return deliver(m, rexJumpCountdownMsg{generation: m.rexJumpBack.generation})
}

func countDownJumpBack(t *testing.T, m Model) Model {
	t.Helper()
	if m.choice.kind != choiceJumpBackToAgent || m.rexJumpBack == nil {
		t.Fatalf("expected the jump-back countdown box, got %v", m.choice.kind)
	}
	var cmd tea.Cmd
	for m.rexJumpBack != nil {
		m, cmd = deliverJumpBackTick(m)
	}
	for _, msg := range execCmds(cmd) {
		m, _ = deliver(m, msg)
	}
	return m
}

func TestRexWalkthroughAndTour(t *testing.T) {
	t.Run("should ask to focus the editor only on the first walkthrough step", func(t *testing.T) {
		m, _ := rexSessionModel(t)
		m, first := sendRexSessionStep(t, m, extmsg.SessionReview, extmsg.CommandReview, testRexAgent())
		if block, _, found := extmsg.RexFocusEditorIn(first); !found || block != "block:editor" {
			t.Fatalf("first step missing focus-editor marker: %q", first)
		}
		m, second := sendRexSessionStep(t, m, extmsg.SessionReview, extmsg.CommandReview, testRexAgent())
		if _, _, found := extmsg.RexFocusEditorIn(second); found {
			t.Fatalf("second step must not ask to focus the editor again: %q", second)
		}
		_, ended := sendRexSessionStep(t, m, extmsg.SessionReview, extmsg.CommandEnd, nil)
		if _, _, found := extmsg.RexFocusEditorIn(ended); found {
			t.Fatalf("the agent's end must not ask to focus the editor: %q", ended)
		}
	})

	t.Run("should jump back to the agent without a prompt when the user quits the review", func(t *testing.T) {
		m, jumped := rexSessionModel(t)
		m, _ = sendRexSessionStep(t, m, extmsg.SessionReview, extmsg.CommandReview, testRexAgent())
		m, _ = m.quitReviewSession()
		if m.choice.open() {
			t.Fatalf("no prompt expected, got %v", m.choice.kind)
		}
		m = runQueuedJump(t, m)
		if len(*jumped) != 1 || (*jumped)[0].Block != "block:agent" {
			t.Fatalf("expected a jump to block:agent, got %+v", *jumped)
		}
	})

	t.Run("should jump back to the agent when the user ends a tour", func(t *testing.T) {
		m, jumped := rexSessionModel(t)
		m, _ = sendRexSessionStep(t, m, extmsg.SessionNote, extmsg.CommandOpen, testRexAgent())
		m, _, handled := m.handleSessionStepKey("esc")
		if !handled {
			t.Fatalf("esc was not handled by the tour")
		}
		m = runQueuedJump(t, m)
		if len(*jumped) != 1 || (*jumped)[0].Block != "block:agent" {
			t.Fatalf("expected a jump to block:agent, got %+v", *jumped)
		}
	})

	t.Run("should jump back to the agent when the user finishes a tour", func(t *testing.T) {
		m, jumped := rexSessionModel(t)
		m, _ = sendRexSessionStep(t, m, extmsg.SessionNote, extmsg.CommandOpen, testRexAgent())
		m, _ = sendRexSessionStep(t, m, extmsg.SessionNote, extmsg.CommandEnd, nil)
		m = m.finishSession()
		m = runQueuedJump(t, m)
		if len(*jumped) != 1 || (*jumped)[0].Block != "block:agent" {
			t.Fatalf("expected a jump to block:agent, got %+v", *jumped)
		}
	})

	t.Run("should not jump back when the session carried no agent tab", func(t *testing.T) {
		m, jumped := rexSessionModel(t)
		m, first := sendRexSessionStep(t, m, extmsg.SessionReview, extmsg.CommandReview, nil)
		if _, _, found := extmsg.RexFocusEditorIn(first); found {
			t.Fatalf("unexpected focus-editor marker: %q", first)
		}
		m, _ = m.quitReviewSession()
		runQueuedJump(t, m)
		if len(*jumped) != 0 {
			t.Fatalf("unexpected jumps %+v", *jumped)
		}
	})
}

func jumpBackCountdownModel(t *testing.T) (Model, *[]rexterm.Location) {
	t.Helper()
	m, jumped := rexSessionModel(t)
	m = m.queueJumpBackToAgent(rexterm.Location{Server: "unix:///tmp/rex/server.sock", Block: "block:agent"})
	cmd, _ := withRexJumpBack(&m, nil)
	if cmd == nil {
		t.Fatalf("expected the countdown tick")
	}
	return m, jumped
}

func TestRexJumpBackCountdown(t *testing.T) {
	t.Run("should count down from 3 in the title and jump when it reaches zero", func(t *testing.T) {
		m, jumped := jumpBackCountdownModel(t)
		var titles []string
		var cmd tea.Cmd
		for m.rexJumpBack != nil {
			titles = append(titles, m.choice.title)
			if len(*jumped) != 0 {
				t.Fatalf("jumped before the countdown ended")
			}
			m, cmd = deliverJumpBackTick(m)
		}
		for _, msg := range execCmds(cmd) {
			m, _ = deliver(m, msg)
		}
		want := []string{"Jumping back to the agent's Rex tab in 3…", "Jumping back to the agent's Rex tab in 2…", "Jumping back to the agent's Rex tab in 1…"}
		if strings.Join(titles, "|") != strings.Join(want, "|") {
			t.Fatalf("titles = %q, want %q", titles, want)
		}
		if len(*jumped) != 1 || (*jumped)[0].Block != "block:agent" || m.choice.open() {
			t.Fatalf("expected one jump and a closed box, got %+v open=%v", *jumped, m.choice.open())
		}
	})

	t.Run("should tell the user that enter jumps now and esc stays when the box opens", func(t *testing.T) {
		m, _ := jumpBackCountdownModel(t)
		rendered := ansi.Strip(m.choice.render(80, 20))
		if !strings.Contains(rendered, "enter jumps now · esc stays in the editor") || !strings.Contains(rendered, "Jump now") || !strings.Contains(rendered, "Stay") {
			t.Fatalf("box is missing its hint or buttons:\n%s", rendered)
		}
	})

	t.Run("should jump at once when the user presses enter", func(t *testing.T) {
		m, jumped := jumpBackCountdownModel(t)
		next, cmd := m.handleChoiceKey("enter")
		m = next.(Model)
		for _, msg := range execCmds(cmd) {
			m, _ = deliver(m, msg)
		}
		if len(*jumped) != 1 || m.choice.open() || m.rexJumpBack != nil {
			t.Fatalf("expected an immediate jump, got %+v open=%v", *jumped, m.choice.open())
		}
	})

	t.Run("should stay in the editor and ignore later ticks when the user presses esc", func(t *testing.T) {
		m, jumped := jumpBackCountdownModel(t)
		generation := m.rexJumpBack.generation
		next, cmd := m.handleChoiceKey("esc")
		m = next.(Model)
		if cmd != nil || m.choice.open() || m.notice != "stayed in the editor" {
			t.Fatalf("esc must close the box without jumping: cmd=%v open=%v notice=%q", cmd != nil, m.choice.open(), m.notice)
		}
		m, cmd = deliver(m, rexJumpCountdownMsg{generation: generation})
		if cmd != nil || len(*jumped) != 0 {
			t.Fatalf("a tick after esc must do nothing, jumped %+v", *jumped)
		}
	})

	t.Run("should stay in the editor when esc is pressed as a real key", func(t *testing.T) {
		m, jumped := jumpBackCountdownModel(t)
		m, cmd := deliver(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		for _, msg := range execCmds(cmd) {
			m, _ = deliver(m, msg)
		}
		if m.choice.open() || m.rexJumpBack != nil || len(*jumped) != 0 {
			t.Fatalf("esc key must cancel the jump: open=%v jumped=%+v", m.choice.open(), *jumped)
		}
	})

	t.Run("should ignore a tick from an older countdown", func(t *testing.T) {
		m, jumped := jumpBackCountdownModel(t)
		m, cmd := deliver(m, rexJumpCountdownMsg{generation: m.rexJumpBack.generation - 1})
		if cmd != nil || m.rexJumpBack.secondsLeft != rexJumpBackCountdownStart || len(*jumped) != 0 {
			t.Fatalf("a stale tick changed the countdown: %+v", m.rexJumpBack)
		}
	})

	t.Run("should ignore a tick from a cancelled countdown when a new one starts", func(t *testing.T) {
		m, jumped := jumpBackCountdownModel(t)
		cancelledGeneration := m.rexJumpBack.generation
		next, _ := m.handleChoiceKey("esc")
		m = next.(Model)
		m = m.queueJumpBackToAgent(rexterm.Location{Server: "unix:///tmp/rex/server.sock", Block: "block:agent"})
		withRexJumpBack(&m, nil)
		m, cmd := deliver(m, rexJumpCountdownMsg{generation: cancelledGeneration})
		if cmd != nil || m.rexJumpBack.secondsLeft != rexJumpBackCountdownStart || len(*jumped) != 0 {
			t.Fatalf("the cancelled countdown's tick moved the new one: %+v", m.rexJumpBack)
		}
	})

	t.Run("should keep the highlighted button when the countdown ticks", func(t *testing.T) {
		m, _ := jumpBackCountdownModel(t)
		next, _ := m.handleChoiceKey("right")
		m = next.(Model)
		m, _ = deliverJumpBackTick(m)
		if m.choice.selected != 1 {
			t.Fatalf("selected = %d, want 1", m.choice.selected)
		}
	})

	t.Run("should not open the countdown when another box is already open", func(t *testing.T) {
		m, jumped := rexSessionModel(t)
		m.choice = choiceOverlay{kind: choiceClearTabs, title: "Close other tabs?", choices: []string{"Close", "Cancel"}}
		m = m.queueJumpBackToAgent(rexterm.Location{Block: "block:agent"})
		cmd, _ := withRexJumpBack(&m, nil)
		if cmd != nil || m.choice.kind != choiceClearTabs || m.rexJumpBack != nil || len(*jumped) != 0 {
			t.Fatalf("the open box must stay and no countdown start")
		}
		if !strings.Contains(m.notice, "another prompt is open") {
			t.Fatalf("notice = %q", m.notice)
		}
	})
}

func TestRexCommentReplyWithoutTarget(t *testing.T) {
	t.Run("should tell the agent no link was added when the session has no Rex target", func(t *testing.T) {
		m, _, _ := startedReviewSession(t)
		m = m.WithRex(testRexEnv(), NewRexSessionTargets())
		m = keySettled(m, shiftKey(tea.KeyUp))
		m = writeComment(t, m, "Why?")
		threads := reviewThreads(m)
		reply := make(chan string, 1)
		next, cmd := m.receiveCommentReply(externalMessageMsg{
			record:      store.ExternalRecord{Command: extmsg.CommandReply, Args: []string{threads[0].ID}, LineNote: "See my terminal."},
			reply:       reply,
			backToAgent: true,
		})
		m = settleComments(next.(Model), cmd)
		if text := <-reply; !strings.Contains(text, "no Back-to-agent link") {
			t.Fatalf("agent was not told the link is missing: %q", text)
		}
		if reviewThreads(m)[0].Messages[len(reviewThreads(m)[0].Messages)-1].BackToAgent {
			t.Fatalf("the reply must not be stored with a link")
		}
	})
}

func TestRexReviewChatBackToAgentLink(t *testing.T) {
	m, _, _ := startedReviewSession(t)
	m = m.WithRex(testRexEnv(), NewRexSessionTargets())
	target := rexterm.Location{Server: "unix:///tmp/rex/server.sock", Block: "block:agent"}
	m.session.rexTarget = &target
	var jumped []rexterm.Location
	m.focusRex = func(loc rexterm.Location) error {
		jumped = append(jumped, loc)
		return nil
	}

	// User leaves a comment on line 3, then agent replies with backToAgent=true.
	m = keySettled(m, shiftKey(tea.KeyUp))
	m = writeComment(t, m, "Can you explain the whole design?")
	threads := reviewThreads(m)
	if len(threads) != 1 {
		t.Fatalf("expected 1 thread, got %d", len(threads))
	}
	replyCh := make(chan string, 1)
	next, cmd := m.receiveCommentReply(externalMessageMsg{
		record: store.ExternalRecord{
			Command:  extmsg.CommandReply,
			Args:     []string{threads[0].ID},
			LineNote: "Too much detail for a short note — let's continue in the agent tab.",
		},
		reply:       replyCh,
		backToAgent: true,
	})
	m = settleComments(next.(Model), cmd)
	if reply := <-replyCh; !strings.Contains(reply, "with a Back-to-agent link") {
		t.Fatalf("agent was not told the link was added: %q", reply)
	}

	// Verify link renders in floating comment box and clicking its cell jumps immediately.
	file, ok := m.selectedReviewFile()
	if !ok {
		t.Fatalf("no selected review file")
	}
	box, ok := m.reviewNoteBox(file, m.mainPaneWidth()-4, m.reviewRowsHeight())
	if !ok {
		t.Fatalf("expected visible floating note box")
	}
	linkBodyRow := -1
	for row := 0; row < box.bodyRows; row++ {
		if strings.TrimSpace(ansi.Strip(box.lines[box.scroll+row])) == backToAgentLinkLabel {
			linkBodyRow = row
			break
		}
	}
	if linkBodyRow < 0 {
		t.Fatalf("floating comment box missing %q:\n%v", backToAgentLinkLabel, box.lines)
	}
	clickX := m.sidebarWidth() + 1 + box.left + 2 + 2
	clickY := 2 + 1 + box.top + 1 + linkBodyRow
	clickedModel, jumpCmd := m.handleMouse(tea.MouseClickMsg{X: clickX, Y: clickY, Button: tea.MouseLeft})
	m = clickedModel.(Model)
	if m.review.threadsPanel.open {
		t.Fatalf("clicking Back-to-agent link in floating box should jump, not open Ctrl+H")
	}
	for _, msg := range execCmds(jumpCmd) {
		m, _ = deliver(m, msg)
	}
	if len(jumped) != 1 || jumped[0].Block != "block:agent" {
		t.Fatalf("expected 1 jump from floating note box, got %+v", jumped)
	}

	// Clicking a non-link row in the floating box still opens Ctrl+H conversation pane.
	nonLinkY := 2 + 1 + box.top + 1
	if nonLinkY == clickY {
		nonLinkY++
	}
	openedModel, _ := m.handleMouse(tea.MouseClickMsg{X: clickX, Y: nonLinkY, Button: tea.MouseLeft})
	m = openedModel.(Model)
	if !m.review.threadsPanel.open || !m.review.threadsPanel.detail {
		t.Fatalf("clicking non-link row in floating box should open Ctrl+H conversation")
	}

	// Verify link renders in Ctrl+H conversation pane and clicking it jumps immediately.
	asideWidth := m.threadsPanelWidth()
	asideLeft := m.sidebarWidth() + m.mainPaneWidth()
	width := asideWidth - 4
	innerHeight := m.bodyHeight() - 2
	updatedThreads := reviewThreads(m)
	footer := m.threadConversationFooter(updatedThreads[0], width)
	body, linkRows := m.cachedConversationLines(updatedThreads[0], width, true)
	visible := max(1, innerHeight-2-len(footer))
	end := len(body)
	start := max(0, end-visible)
	paneLinkRow := -1
	for bodyIdx := start; bodyIdx < end; bodyIdx++ {
		if linkRows[bodyIdx] {
			paneLinkRow = 2 + (bodyIdx - start)
			break
		}
	}
	if paneLinkRow < 0 {
		t.Fatalf("Ctrl+H conversation pane missing %q link row", backToAgentLinkLabel)
	}
	paneClickModel, paneJumpCmd := m.handleMouse(tea.MouseClickMsg{
		X:      asideLeft + 1 + 3,
		Y:      2 + paneLinkRow,
		Button: tea.MouseLeft,
	})
	m = paneClickModel.(Model)
	for _, msg := range execCmds(paneJumpCmd) {
		m, _ = deliver(m, msg)
	}
	if len(jumped) != 2 || jumped[1].Block != "block:agent" {
		t.Fatalf("expected 2nd jump from Ctrl+H pane, got %+v", jumped)
	}
}
