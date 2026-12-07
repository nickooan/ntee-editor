package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
		Location: rexterm.Location{
			Server:  "unix:///tmp/rex/server.sock",
			Session: "session:editor",
			Window:  "window:editor",
			Block:   "block:editor",
		},
	}
}

func testAgentRexTarget() *extmsg.RexTarget {
	return &extmsg.RexTarget{
		Server:  "unix:///tmp/rex/server.sock",
		Session: "session:editor",
		Block:   "block:agent",
	}
}

func rexAgentEditsSetup(t *testing.T, policy string, rexEnv rexterm.Environment) (Model, string, *ExternalReceiver, *store.MemoryExternalSettings, *[]rexterm.Location) {
	t.Helper()
	m, root, receiver, _, settings := agentEditsModel(t, policy)
	targets := NewRexSessionTargets()
	receiver.WithRex(rexEnv, targets)
	m = m.WithRex(rexEnv, targets)
	var jumped []rexterm.Location
	if rexEnv.Detected {
		m.focusRex = func(target rexterm.Location) error {
			jumped = append(jumped, target)
			return nil
		}
	}
	return m, root, receiver, settings, &jumped
}

func TestRexInfoProbeAndGating(t *testing.T) {
	t.Run("outside Rex disables all Rex responses", func(t *testing.T) {
		m, root, receiver, settings, jumped := rexAgentEditsSetup(t, store.AgentEditPolicyReview, rexterm.Environment{})
		if detected, ok := extmsg.ParseInfoReply(receiver.Handle(extmsg.InfoRequest())); !ok || detected {
			t.Fatalf("expected terminal=other outside Rex, got %q", receiver.Handle(extmsg.InfoRequest()))
		}
		targetFile := filepath.Join(root, "a.txt")
		if err := os.WriteFile(targetFile, []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		req, err := extmsg.EditRequest(extmsg.CommandWrite, "s1", "", targetFile, "new\n")
		if err != nil {
			t.Fatal(err)
		}
		reply := receiver.Handle(extmsg.WithRexTarget(req, testAgentRexTarget()))
		if _, _, found := extmsg.RexEditorIn(reply); found {
			t.Fatalf("unexpected rex editor identity when not in Rex: %q", reply)
		}
		curSettings, _ := settings.LoadExternalSettings()
		m, endReply := sendAgentEditControl(t, m, receiver, extmsg.CommandEnd, "s1", curSettings)
		if _, found := extmsg.RexJumpIn(<-endReply); found {
			t.Fatalf("unexpected rex jump instruction outside Rex")
		}
		m, cmd := m.startAgentEditDiscard("s1")
		m = settleAgentEdits(m, cmd)
		if m.choice.kind == choiceJumpBackToAgent {
			t.Fatalf("must not prompt to jump back outside Rex")
		}
		if len(*jumped) != 0 {
			t.Fatalf("unexpected jumps: %+v", *jumped)
		}
	})

	t.Run("info probe hides IDs when external messages disabled", func(t *testing.T) {
		_, _, receiver, settings, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		enabledReply := receiver.Handle(extmsg.InfoRequest())
		if detected, ok := extmsg.ParseInfoReply(enabledReply); !ok || !detected || !strings.Contains(enabledReply, "block=block:editor") {
			t.Fatalf("unexpected enabled info reply: %q", enabledReply)
		}
		_ = settings.SaveExternalSettings(store.ExternalSettings{Enabled: false})
		disabledReply := receiver.Handle(extmsg.InfoRequest())
		if detected, ok := extmsg.ParseInfoReply(disabledReply); !ok || !detected || strings.Contains(disabledReply, "block=") {
			t.Fatalf("disabled info reply should report terminal=rex without IDs, got %q", disabledReply)
		}
	})

	t.Run("mismatched Rex server ignores tab jump", func(t *testing.T) {
		m, root, receiver, settings, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		targetFile := filepath.Join(root, "a.txt")
		if err := os.WriteFile(targetFile, []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		req, _ := extmsg.EditRequest(extmsg.CommandWrite, "s1", "", targetFile, "new\n")
		otherServer := &extmsg.RexTarget{Server: "unix:///other/server.sock", Session: "session:editor", Block: "block:agent"}
		reply := receiver.Handle(extmsg.WithRexTarget(req, otherServer))
		if _, _, found := extmsg.RexEditorIn(reply); found {
			t.Fatalf("mismatched Rex server must not register tab jump: %q", reply)
		}
		curSettings, _ := settings.LoadExternalSettings()
		m, _ = sendAgentEditControl(t, m, receiver, extmsg.CommandEnd, "s1", curSettings)
		m, cmd := m.startAgentEditDiscard("s1")
		m = settleAgentEdits(m, cmd)
		if m.choice.kind == choiceJumpBackToAgent {
			t.Fatalf("mismatched Rex server must not open jump-back prompt")
		}
	})
}

func TestRexEditSessionLifecycleAndConfirmOverlay(t *testing.T) {
	m, root, receiver, settings, jumped := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
	filePath := filepath.Join(root, "main.go")
	if err := os.WriteFile(filePath, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Session start registers agent Rex target and returns editor Rex IDs.
	req, err := extmsg.EditRequest(extmsg.CommandWrite, "s-apply", "", filePath, "package main\n// updated\n")
	if err != nil {
		t.Fatal(err)
	}
	startReply := receiver.Handle(extmsg.WithRexTarget(req, testAgentRexTarget()))
	edSession, edBlock, found := extmsg.RexEditorIn(startReply)
	if !found || edSession != "session:editor" || edBlock != "block:editor" {
		t.Fatalf("session start missing editor Rex identity: %q", startReply)
	}

	// 2. Ready-for-review reply includes jump-to-editor command.
	curSettings, _ := settings.LoadExternalSettings()
	m, endReply := sendAgentEditControl(t, m, receiver, extmsg.CommandEnd, "s-apply", curSettings)
	readyLine := <-endReply
	jumpCmd, found := extmsg.RexJumpIn(readyLine)
	if !found || jumpCmd != "rex block focus -s session:editor block:editor && rex do session.select session_id=session:editor window_id=window:editor" {
		t.Fatalf("ready reply missing jump command: %q", readyLine)
	}

	// 3. Park a waiter, then user applies -> waiter hears outcome, confirm box opens, No does not jump.
	m, waitReply := sendAgentEditControl(t, m, receiver, extmsg.CommandWait, "s-apply", curSettings)
	m, applyCmd := m.startAgentEditApply("s-apply", store.AgentEditPolicyReview, false, store.GitFollowUpCommit, 10, nil)
	m = settleAgentEdits(m, applyCmd)

	select {
	case outcome := <-waitReply:
		if !strings.Contains(outcome, "finished") {
			t.Fatalf("unexpected waiter outcome: %q", outcome)
		}
	default:
		t.Fatalf("waiter should receive outcome before jump-back overlay")
	}
	if m.choice.kind != choiceJumpBackToAgent {
		t.Fatalf("expected choiceJumpBackToAgent overlay, got %v", m.choice.kind)
	}
	nextModel, cmd := m.handleChoiceKey("n")
	m = nextModel.(Model)
	if cmd != nil || len(*jumped) != 0 {
		t.Fatalf("choosing No must not jump: cmd=%v jumped=%+v", cmd, *jumped)
	}

	// 4. Discard session -> confirm box opens, Yes triggers focusRex(agentTarget).
	req2, _ := extmsg.EditRequest(extmsg.CommandWrite, "s-discard", "", filePath, "package main\n// discard me\n")
	_ = receiver.Handle(extmsg.WithRexTarget(req2, testAgentRexTarget()))
	m, _ = sendAgentEditControl(t, m, receiver, extmsg.CommandEnd, "s-discard", curSettings)
	m.choice = choiceOverlay{} // dismiss ready overlay if shown
	m, discardCmd := m.startAgentEditDiscard("s-discard")
	m = settleAgentEdits(m, discardCmd)
	if m.choice.kind != choiceJumpBackToAgent {
		t.Fatalf("expected choiceJumpBackToAgent after discard, got %v", m.choice.kind)
	}
	nextModel, jumpExec := m.handleChoiceKey("y")
	m = nextModel.(Model)
	for _, msg := range execCmds(jumpExec) {
		m, _ = deliver(m, msg)
	}
	if len(*jumped) != 1 || (*jumped)[0].Block != "block:agent" || (*jumped)[0].Session != "session:editor" {
		t.Fatalf("expected jump to agent block, got %+v", *jumped)
	}

	// 5. Auto-apply policy must NOT open jump-back overlay.
	mAuto, rootAuto, receiverAuto, settingsAuto, jumpedAuto := rexAgentEditsSetup(t, store.AgentEditPolicyApply, testRexEnv())
	autoFile := filepath.Join(rootAuto, "auto.txt")
	_ = os.WriteFile(autoFile, []byte("a\n"), 0o644)
	autoReq, _ := extmsg.EditRequest(extmsg.CommandWrite, "s-auto", "", autoFile, "b\n")
	_ = receiverAuto.Handle(extmsg.WithRexTarget(autoReq, testAgentRexTarget()))
	autoSettings, _ := settingsAuto.LoadExternalSettings()
	mAuto, _ = sendAgentEditControl(t, mAuto, receiverAuto, extmsg.CommandEnd, "s-auto", autoSettings)
	if mAuto.choice.kind == choiceJumpBackToAgent || len(*jumpedAuto) != 0 {
		t.Fatalf("auto-apply must not prompt to jump back")
	}
}

func TestRexWalkthroughAndTourLifecycle(t *testing.T) {
	m, root := newTestModel(t, nil)
	filePath := filepath.Join(root, "tour.go")
	if err := os.WriteFile(filePath, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m = m.WithRex(testRexEnv(), NewRexSessionTargets())
	var jumped []rexterm.Location
	m.focusRex = func(target rexterm.Location) error {
		jumped = append(jumped, target)
		return nil
	}

	// Walkthrough (SessionReview): step 1 returns editor Rex ID and jump command.
	reply1 := make(chan string, 1)
	next, cmd := m.handleSessionMessage(externalMessageMsg{
		record: store.ExternalRecord{
			Command:  extmsg.CommandReview,
			Paths:    []string{"tour.go#L2"},
			LineNote: "Entry point.",
			Session:  "walk-1",
		},
		sessionKind:      extmsg.SessionReview,
		sessionAutoStart: true,
		reply:            reply1,
		rexTarget:        testAgentRexTarget(),
	})
	m = settleComments(next.(Model), cmd)
	startLine := <-reply1
	if _, _, ok := extmsg.RexEditorIn(startLine); !ok {
		t.Fatalf("walkthrough start missing editor Rex ID: %q", startLine)
	}
	if _, ok := extmsg.RexJumpIn(startLine); !ok {
		t.Fatalf("walkthrough start missing jump command: %q", startLine)
	}

	// Complete walkthrough -> reply includes jump command.
	replyEnd := make(chan string, 1)
	next, cmd = m.handleSessionMessage(externalMessageMsg{
		record:      store.ExternalRecord{Command: extmsg.CommandEnd, Session: "walk-1"},
		sessionKind: extmsg.SessionReview,
		reply:       replyEnd,
	})
	m = settleComments(next.(Model), cmd)
	if _, ok := extmsg.RexJumpIn(<-replyEnd); !ok {
		t.Fatalf("walkthrough end missing jump command")
	}

	// Quit review session -> prompts jump back; Yes jumps.
	m, _ = m.quitReviewSession()
	if m.choice.kind != choiceJumpBackToAgent {
		t.Fatalf("expected jump-back overlay after quitting walkthrough, got %v", m.choice.kind)
	}
	next, jumpCmd := m.handleChoiceKey("enter")
	m = next.(Model)
	for _, msg := range execCmds(jumpCmd) {
		m, _ = deliver(m, msg)
	}
	if len(jumped) != 1 || jumped[0].Block != "block:agent" {
		t.Fatalf("expected jump to block:agent, got %+v", jumped)
	}
}

func TestRexReviewChatBackToAgentLink(t *testing.T) {
	m, _, _ := startedReviewSession(t)
	m = m.WithRex(testRexEnv(), NewRexSessionTargets())
	target := rexterm.Location{Server: "unix:///tmp/rex/server.sock", Session: "session:editor", Block: "block:agent"}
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
	<-replyCh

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
