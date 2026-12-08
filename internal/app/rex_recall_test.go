package app

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/rexterm"
	"github.com/nickooan/ntee-editor/internal/store"
)

func recallMessage(reason string, reply chan string) externalMessageMsg {
	record := store.ExternalRecord{Command: extmsg.CommandRecall, LineNote: reason}
	return externalMessageMsg{record: record, reply: reply, rexAgent: testRexAgent()}
}

func TestRexUserBack(t *testing.T) {
	agentTab := rexterm.Location{Server: "unix:///tmp/rex/server.sock", Block: "block:agent"}

	reviewSessionWithRex := func(t *testing.T) (Model, *[]rexterm.Location) {
		m, _, _ := startedReviewSession(t)
		m = m.WithRex(testRexEnv(), NewRexSessionTargets())
		target := agentTab
		m.session.rexTarget = &target
		var jumped []rexterm.Location
		m.focusRex = func(location rexterm.Location) error {
			jumped = append(jumped, location)
			return nil
		}
		return m, &jumped
	}

	t.Run("should answer the waiting agent and keep the session when the user clicks Back to agent", func(t *testing.T) {
		m, jumped := reviewSessionWithRex(t)
		session := m.session.id
		reply := make(chan string, 1)
		m, _ = m.waitForSessionEnd(session, reply)
		m, jump := m.backToAgentFromReview(agentTab)
		for _, msg := range execCmds(jump) {
			m, _ = deliver(m, msg)
		}
		select {
		case outcome := <-reply:
			if !strings.Contains(outcome, extmsg.PhraseUserBack) || !strings.Contains(outcome, "stays open") {
				t.Fatalf("the agent hears the user is back: %q", outcome)
			}
		default:
			t.Fatal("the waiting agent was answered")
		}
		if m.session.id != session || !m.reviewSessionRunning() || len(*jumped) != 1 {
			t.Fatalf("the session goes on and the user jumps: session %q running %v jumps %d", m.session.id, m.reviewSessionRunning(), len(*jumped))
		}
	})

	t.Run("should tell the next wait once when no agent was waiting", func(t *testing.T) {
		m, _ := reviewSessionWithRex(t)
		session := m.session.id
		m, _ = m.backToAgentFromReview(agentTab)
		first := make(chan string, 1)
		m, _ = m.waitForSessionEnd(session, first)
		if outcome := <-first; !strings.Contains(outcome, extmsg.PhraseUserBack) {
			t.Fatalf("the next wait hears it: %q", outcome)
		}
		second := make(chan string, 1)
		m, _ = m.waitForSessionEnd(session, second)
		select {
		case outcome := <-second:
			t.Fatalf("only once: %q", outcome)
		default:
		}
	})

	t.Run("should answer an edit session's waiting agent when the user comes back", func(t *testing.T) {
		m, root, receiver, _, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		stageRexEdit(t, receiver, root, "e1", testRexAgent())
		m, cmd := deliver(m, agentEditsChangedMsg{session: "e1"})
		m = settleAgentEdits(m, cmd)
		reply := make(chan string, 1)
		m, _ = deliver(m, externalMessageMsg{record: sessionRecord(extmsg.CommandWait, "e1", "", ""), sessionKind: extmsg.SessionEdit, reply: reply})
		m = m.tellAgentUserBack(threadSource{kind: extmsg.SessionEdit, session: "e1"})
		select {
		case outcome := <-reply:
			if !strings.Contains(outcome, extmsg.PhraseUserBack) || !strings.Contains(outcome, "edit session e1") {
				t.Fatalf("reply = %q", outcome)
			}
		default:
			t.Fatal("the waiting agent was answered")
		}
		if _, pending := m.agentEditsPendingRecord("e1"); !pending {
			t.Fatal("the edit session stays pending")
		}
	})
}

func TestRexRecall(t *testing.T) {
	t.Run("should show the reason in the countdown when a recall arrives", func(t *testing.T) {
		m, _, _, _, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		reply := make(chan string, 1)
		m, cmd := deliver(m, recallMessage("the settings edit you rejected is needed", reply))
		if m.choice.kind != choiceJumpBackToAgent || cmd == nil {
			t.Fatalf("the countdown opens: %v", m.choice.kind)
		}
		if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "the agent: the settings edit you rejected is needed") {
			t.Fatalf("the box shows the reason:\n%s", plain)
		}
	})

	t.Run("should reply stayed when the user picks Stay", func(t *testing.T) {
		m, _, _, _, jumped := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		reply := make(chan string, 1)
		m, _ = deliver(m, recallMessage("", reply))
		m = runes(m, "n")
		if outcome := <-reply; !strings.Contains(outcome, extmsg.PhraseRecallStayed) {
			t.Fatalf("the agent hears the user stayed: %q", outcome)
		}
		if m.choice.open() || len(*jumped) != 0 {
			t.Fatal("no jump happens")
		}
	})

	t.Run("should jump and reply jumped when the countdown runs out", func(t *testing.T) {
		m, _, _, _, jumped := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		reply := make(chan string, 1)
		m, _ = deliver(m, recallMessage("come back", reply))
		for m.rexJumpBack != nil {
			var cmd tea.Cmd
			m, cmd = deliverJumpBackTick(m)
			for _, msg := range execCmds(cmd) {
				if _, ok := msg.(rexJumpResultMsg); ok {
					m, _ = deliver(m, msg)
				}
			}
		}
		if outcome := <-reply; !strings.Contains(outcome, extmsg.PhraseRecallJumped) {
			t.Fatalf("the agent hears the user jumped: %q", outcome)
		}
		if len(*jumped) != 1 || (*jumped)[0] != (rexterm.Location{Server: "unix:///tmp/rex/server.sock", Block: "block:agent"}) {
			t.Fatalf("the user is taken to the agent's tab: %+v", *jumped)
		}
	})

	t.Run("should reply busy and leave a notice when another prompt is open", func(t *testing.T) {
		m, _, _, _, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		m.choice = removePathChoice("main.go", false)
		reply := make(chan string, 1)
		m, _ = deliver(m, recallMessage("need you", reply))
		if outcome := <-reply; !strings.Contains(outcome, extmsg.PhraseRecallBusy) {
			t.Fatalf("the agent hears the editor is busy: %q", outcome)
		}
		if m.choice.kind != choiceRemovePath || !strings.Contains(m.notice, "need you") {
			t.Fatalf("the open prompt stays and a notice names the reason: %v %q", m.choice.kind, m.notice)
		}
	})

	t.Run("should name the editor's tab when it answers a recall", func(t *testing.T) {
		m, _, _, _, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		reply := make(chan string, 1)
		m, _ = deliver(m, recallMessage("", reply))
		runes(m, "n")
		block, _, found := extmsg.RexEditorTabIn(<-reply)
		if !found || block != "block:editor" {
			t.Fatalf("the reply names the editor's tab: %q %v", block, found)
		}
	})

	t.Run("should answer focus with the editor's tab when both run in Rex", func(t *testing.T) {
		_, _, receiver, _, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		reply := receiver.Handle(extmsg.FocusEditorRequest(*testRexAgent(), extmsg.SessionNone, ""))
		if block, _, found := extmsg.RexFocusEditorIn(reply); !found || block != "block:editor" || !strings.HasPrefix(reply, "ok ") {
			t.Fatalf("the reply asks ntee --mcp to jump to the editor: %q", reply)
		}
	})

	t.Run("should refuse focus when the editor runs outside Rex", func(t *testing.T) {
		_, _, receiver, _, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, rexterm.Environment{})
		if reply := receiver.Handle(extmsg.FocusEditorRequest(*testRexAgent(), extmsg.SessionNone, "")); !extmsg.IsErrorReply(reply) {
			t.Fatalf("reply = %q", reply)
		}
	})

	focusMessage := func(kind extmsg.SessionKind, session string, reply chan string) externalMessageMsg {
		return externalMessageMsg{record: store.ExternalRecord{Command: extmsg.CommandFocus, Session: session}, sessionKind: kind, reply: reply, rexAgent: testRexAgent()}
	}

	t.Run("should send the user back when the focused edit session is still open", func(t *testing.T) {
		m, root, receiver, _, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		stageRexEdit(t, receiver, root, "e1", testRexAgent())
		reply := make(chan string, 1)
		deliver(m, focusMessage(extmsg.SessionEdit, "e1", reply))
		if block, _, found := extmsg.RexFocusEditorIn(<-reply); !found || block != "block:editor" {
			t.Fatal("an open session takes the user back")
		}
	})

	t.Run("should answer ended without the jump when the focused edit session was discarded", func(t *testing.T) {
		m, root, receiver, _, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		stageRexEdit(t, receiver, root, "e1", testRexAgent())
		if _, err := receiver.agentEdits.Discard("e1", "the user", 20); err != nil {
			t.Fatal(err)
		}
		reply := make(chan string, 1)
		deliver(m, focusMessage(extmsg.SessionEdit, "e1", reply))
		outcome := <-reply
		if !extmsg.IsEndedReply(outcome) || !strings.Contains(outcome, "already ended") {
			t.Fatalf("the agent hears the session ended: %q", outcome)
		}
		if _, _, jump := extmsg.RexFocusEditorIn(outcome); jump {
			t.Fatal("the user is not sent to a session that is gone")
		}
	})

	t.Run("should answer ended when the focused review session is not running", func(t *testing.T) {
		m, _, _, _, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, testRexEnv())
		reply := make(chan string, 1)
		deliver(m, focusMessage(extmsg.SessionReview, "walk-9", reply))
		if outcome := <-reply; !extmsg.IsEndedReply(outcome) {
			t.Fatalf("reply = %q", outcome)
		}
	})

	t.Run("should refuse the recall when the editor runs outside Rex", func(t *testing.T) {
		m, _, _, _, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, rexterm.Environment{})
		reply := make(chan string, 1)
		m, _ = deliver(m, recallMessage("", reply))
		if outcome := <-reply; !extmsg.IsErrorReply(outcome) || m.choice.open() {
			t.Fatalf("the agent is told the editor cannot reach its tab: %q", outcome)
		}
	})
}
