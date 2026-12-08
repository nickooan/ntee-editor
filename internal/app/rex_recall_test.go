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
		reply := receiver.Handle(extmsg.FocusEditorRequest(*testRexAgent()))
		if block, _, found := extmsg.RexFocusEditorIn(reply); !found || block != "block:editor" || !strings.HasPrefix(reply, "ok ") {
			t.Fatalf("the reply asks ntee --mcp to jump to the editor: %q", reply)
		}
	})

	t.Run("should refuse focus when the editor runs outside Rex", func(t *testing.T) {
		_, _, receiver, _, _ := rexAgentEditsSetup(t, store.AgentEditPolicyReview, rexterm.Environment{})
		if reply := receiver.Handle(extmsg.FocusEditorRequest(*testRexAgent())); !extmsg.IsErrorReply(reply) {
			t.Fatalf("reply = %q", reply)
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
