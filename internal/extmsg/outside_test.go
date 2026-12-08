package extmsg

import (
	"strings"
	"testing"
)

func TestOutsideEditCommands(t *testing.T) {
	agent := RexAgent{Block: "block:agent"}

	t.Run("should parse delete with one path and no payload when sent with an edit session", func(t *testing.T) {
		request, err := EditRequest(CommandDelete, "e1", "agent-1", "/home/me/.claude/notes.md", "")
		if err != nil {
			t.Fatal(err)
		}
		message, err := Parse(request)
		if err != nil {
			t.Fatalf("Parse(%q): %v", request, err)
		}
		if message.Command != CommandDelete || message.Session != "e1" || message.Agent != "agent-1" || len(message.Paths) != 1 || message.HasPayload {
			t.Fatalf("delete names its session, agent and one path: %+v", message)
		}
	})

	t.Run("should refuse a payload on delete when one is sent", func(t *testing.T) {
		if _, err := Parse("delete --edit-session=e1\n/tmp/a\n---\ncontent"); err == nil || !strings.Contains(err.Error(), "takes no") {
			t.Fatalf("a delete with content is refused: %v", err)
		}
	})

	t.Run("should refuse delete when it names no edit session", func(t *testing.T) {
		if _, err := Parse("delete\n/tmp/a\n"); err == nil {
			t.Fatal("a delete needs an edit session")
		}
	})

	t.Run("should refuse delete when it names two paths", func(t *testing.T) {
		if _, err := Parse("delete --edit-session=e1\n/tmp/a\n/tmp/b\n"); err == nil {
			t.Fatal("a delete takes one path")
		}
	})

	t.Run("should accept the rex agent when added to delete", func(t *testing.T) {
		request, _ := EditRequest(CommandDelete, "e1", "", "/tmp/a", "")
		message, err := Parse(WithRexAgent(request, &agent))
		if err != nil || message.RexAgent == nil || message.RexAgent.Block != agent.Block {
			t.Fatalf("a delete carries the agent's tab: %+v %v", message.RexAgent, err)
		}
	})

	t.Run("should require a rex agent when parsing recall", func(t *testing.T) {
		if _, err := Parse("recall\n---\nI need the file\n"); err == nil || !strings.Contains(err.Error(), RexAgentOption) {
			t.Fatalf("a recall without the agent's tab is refused: %v", err)
		}
	})

	t.Run("should carry the reason as the note when a recall is built", func(t *testing.T) {
		message, err := Parse(RecallRequest(agent, "  the settings edit was rejected  "))
		if err != nil {
			t.Fatal(err)
		}
		if message.Command != CommandRecall || message.LineNote != "the settings edit was rejected" || message.RexAgent == nil {
			t.Fatalf("a recall carries its reason and tab: %+v", message)
		}
	})

	t.Run("should parse a recall without a note when no reason is given", func(t *testing.T) {
		message, err := Parse(RecallRequest(agent, ""))
		if err != nil || message.LineNote != "" {
			t.Fatalf("a recall without a reason parses: %+v %v", message, err)
		}
	})

	t.Run("should refuse a recall when its reason is too long", func(t *testing.T) {
		if _, err := Parse(RecallRequest(agent, strings.Repeat("a", MaxCommentReplyBytes+1))); err == nil {
			t.Fatal("an overlong reason is refused")
		}
	})

	t.Run("should refuse a recall when it names a path", func(t *testing.T) {
		if _, err := Parse(WithRexAgent("recall\n/tmp/a\n", &agent)); err == nil {
			t.Fatal("a recall takes no paths")
		}
	})

	t.Run("should parse focus with the agent's tab when it is built", func(t *testing.T) {
		message, err := Parse(FocusEditorRequest(agent, SessionNone, ""))
		if err != nil || message.Command != CommandFocus || message.RexAgent == nil || message.RexAgent.Block != agent.Block || message.Session != "" {
			t.Fatalf("focus carries the agent's tab: %+v %v", message, err)
		}
	})

	t.Run("should carry the session the user goes back to when focus names one", func(t *testing.T) {
		for _, kind := range []SessionKind{SessionEdit, SessionReview} {
			message, err := Parse(FocusEditorRequest(agent, kind, "s1"))
			if err != nil || message.SessionKind != kind || message.Session != "s1" {
				t.Fatalf("kind %v: %+v %v", kind, message, err)
			}
		}
	})

	t.Run("should refuse focus when it has no agent tab, names a path or a note session", func(t *testing.T) {
		for _, text := range []string{"focus\n", WithRexAgent("focus\n/tmp/a\n", &agent), WithRexAgent("focus --session=t1\n", &agent)} {
			if _, err := Parse(text); err == nil {
				t.Fatalf("%q is refused", text)
			}
		}
	})

	t.Run("should round-trip the editor tab without asking for a jump when it is added to a reply", func(t *testing.T) {
		line := WithRexEditorTab("ok the user chose to stay", "block:editor")
		block, stripped, found := RexEditorTabIn(line)
		if !found || block != "block:editor" || stripped != "ok the user chose to stay" {
			t.Fatalf("got %q %q %v", block, stripped, found)
		}
		if _, _, jump := RexFocusEditorIn(line); jump {
			t.Fatal("the editor tab is no request to jump")
		}
		if got := WithRexEditorTab("ok", ""); got != "ok" {
			t.Fatalf("an empty block leaves the reply as it is: %q", got)
		}
	})

	t.Run("should keep the editor's outside confirm wait under the sender's timeout when both are set", func(t *testing.T) {
		if OutsideConfirmWait >= OutsideEditTimeout {
			t.Fatalf("the editor holds an outside edit %v, the sender waits %v", OutsideConfirmWait, OutsideEditTimeout)
		}
		if EditorRecallWait >= RecallTimeout {
			t.Fatalf("the editor holds a recall %v, the sender waits %v", EditorRecallWait, RecallTimeout)
		}
	})
}
