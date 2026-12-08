package mcpserver

import (
	"strings"
	"testing"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/rexterm"
)

func TestOutsideEditTools(t *testing.T) {
	t.Run("should list edit_delete when tools are listed", func(t *testing.T) {
		h := newRexHarness(t, rexterm.Environment{}, func(string) string { return "ok" })
		tools, instructions := listToolsAndInstructions(t, h)
		found := false
		for _, tool := range tools {
			found = found || tool.Name == toolDelete
		}
		if !found || !strings.Contains(instructions, "Files outside the project") || !strings.Contains(instructions, "the user rejected") {
			t.Fatalf("edit_delete and the outside rules are taught: found=%v", found)
		}
	})

	t.Run("should send delete with the session when edit_delete is called", func(t *testing.T) {
		h := newRexHarness(t, rexterm.Environment{}, func(string) string {
			return "ok deleted /home/me/.claude/old.md (+0 −3) · " + extmsg.PhraseOutsideApplied + " at once, not staged — nothing to end or check for it"
		})
		result := h.call(10, toolDelete, map[string]any{"path": "/home/me/.claude/old.md"})
		if result.IsError || !strings.Contains(result.Content[0].Text, extmsg.PhraseOutsideApplied) {
			t.Fatalf("result = %+v", result)
		}
		message, err := extmsg.Parse(h.nextRequest())
		if err != nil {
			t.Fatal(err)
		}
		if message.Command != extmsg.CommandDelete || message.Session == "" || message.Paths[0] != "/home/me/.claude/old.md" || message.Agent == "" {
			t.Fatalf("the delete names its session, agent and file: %+v", message)
		}
	})

	t.Run("should keep the session for later edits when an outside edit started it", func(t *testing.T) {
		h := newRexHarness(t, rexterm.Environment{}, func(string) string { return "ok modified /x/a (+1 −1) · " + extmsg.PhraseOutsideApplied })
		h.call(20, toolWrite, map[string]any{"path": "/x/a", "content": "a"})
		first, _ := extmsg.Parse(h.nextRequest())
		h.call(21, toolWrite, map[string]any{"path": "b.go", "content": "b"})
		second, _ := extmsg.Parse(h.nextRequest())
		if first.Session == "" || first.Session != second.Session {
			t.Fatalf("outside and project edits share one session: %q %q", first.Session, second.Session)
		}
	})

	t.Run("should tell the agent nothing needs ending when only outside files were edited", func(t *testing.T) {
		h := newRexHarness(t, rexterm.Environment{}, func(request string) string {
			if strings.HasPrefix(request, "end") {
				message, _ := extmsg.Parse(request)
				return "error no edit session " + message.Session + " — nothing was staged"
			}
			return "ok created /x/a (+1 −0) · " + extmsg.PhraseOutsideApplied
		})
		h.call(30, toolWrite, map[string]any{"path": "/x/a", "content": "a"})
		h.nextRequest()
		result := h.call(31, toolEnd, map[string]any{})
		if result.IsError || !strings.Contains(result.Content[0].Text, "already written") {
			t.Fatalf("result = %+v", result)
		}
	})
}

func TestWatchInEditorHint(t *testing.T) {
	startedReply := func(string) string {
		return "ok staged a.go (+1 −0) · edit 1 · 1 file staged · edit session s1 " + extmsg.PhraseSessionStarted + "; send end when every edit is staged"
	}

	t.Run("should tell an auto-mode agent to take the user to the editor when an edit starts a session in Rex", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), startedReply)
		result := h.call(90, toolWrite, map[string]any{"path": "a.go", "content": "a"})
		if text := result.Content[0].Text; result.IsError || !strings.Contains(text, "auto mode") || !strings.Contains(text, "call "+toolFocusEditor+" now") {
			t.Fatalf("result = %+v", result)
		}
		_, instructions := listToolsAndInstructions(t, h)
		if !strings.Contains(instructions, "Starting a new edit session in auto mode") {
			t.Fatal("the instructions teach it too")
		}
	})

	t.Run("should not mention focus_editor when the agent runs outside Rex", func(t *testing.T) {
		h := newRexHarness(t, rexterm.Environment{}, startedReply)
		if text := h.call(91, toolWrite, map[string]any{"path": "a.go", "content": "a"}).Content[0].Text; strings.Contains(text, toolFocusEditor) {
			t.Fatalf("no Rex hint outside Rex: %s", text)
		}
	})

	t.Run("should not repeat the hint when a later edit adds to the session", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(string) string { return "ok replaced a.go L1 · edit 2 · 1 file staged" })
		if text := h.call(92, toolReplace, map[string]any{"path": "a.go", "old_text": "a", "new_text": "b"}).Content[0].Text; strings.Contains(text, "auto mode") {
			t.Fatalf("only the session's first edit carries it: %s", text)
		}
	})
}

func TestUserBackFromEditor(t *testing.T) {
	t.Run("should tell the agent the user is back and the session stays open when edit_wait hears it", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(string) string {
			return "ok " + extmsg.PhraseUserBack + " from the editor's review of edit session s1 — it stays open"
		})
		result := h.call(80, toolWait, map[string]any{"session": "s1", "timeout_seconds": 5})
		text := result.Content[0].Text
		for _, want := range []string{extmsg.PhraseUserBack, "edit session s1 stays open", "call " + toolWait + " again", toolFocusEditor} {
			if result.IsError || !strings.Contains(text, want) {
				t.Fatalf("the reply says %q:\n%s", want, text)
			}
		}
	})

	t.Run("should tell the agent the walkthrough stays open when walkthrough_wait hears it", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(request string) string {
			if strings.HasPrefix(request, "wait") {
				return "ok " + extmsg.PhraseUserBack + " from the editor's review of review session w — it stays open"
			}
			return "ok step 1 queued"
		})
		h.call(81, toolWalkthrough, map[string]any{"path": "a.go", "line": 1, "note": "look"})
		h.nextRequest()
		result := h.call(82, toolWalkthroughWait, map[string]any{"timeout_seconds": 5})
		if text := result.Content[0].Text; result.IsError || !strings.Contains(text, "stays open") || !strings.Contains(text, "call "+toolWalkthroughWait+" again") {
			t.Fatalf("result = %+v", result)
		}
	})
}

func TestFocusEditor(t *testing.T) {
	t.Run("should list focus_editor only when running in Rex", func(t *testing.T) {
		for _, inRex := range []bool{true, false} {
			environment := rexterm.Environment{}
			if inRex {
				environment = agentRexEnvironment(nil)
			}
			tools, _ := listToolsAndInstructions(t, newRexHarness(t, environment, func(string) string { return "ok" }))
			listed := false
			for _, tool := range tools {
				listed = listed || tool.Name == toolFocusEditor
			}
			if listed != inRex {
				t.Fatalf("in Rex %v: listed %v", inRex, listed)
			}
		}
	})

	t.Run("should jump to the tab the editor names when focus_editor is called", func(t *testing.T) {
		var calls [][]string
		h := newRexHarness(t, agentRexEnvironment(recordingRexRunner(&calls, false)), func(string) string {
			return extmsg.WithRexFocusEditor("ok the editor's Rex tab is block:editor", "block:editor")
		})
		result := h.call(70, toolFocusEditor, map[string]any{})
		if result.IsError || !strings.Contains(result.Content[0].Text, "jumped the user to the editor's Rex tab (block:editor)") {
			t.Fatalf("result = %+v", result)
		}
		message, err := extmsg.Parse(h.nextRequest())
		if err != nil || message.Command != extmsg.CommandFocus || message.RexAgent == nil {
			t.Fatalf("focus carries the agent's tab: %+v %v", message, err)
		}
		if len(calls) != 3 || calls[1][len(calls[1])-1] != "block:editor" {
			t.Fatalf("the editor's block is focused: %#v", calls)
		}
	})

	t.Run("should jump to the tab the editor last named when no editor answers", func(t *testing.T) {
		var calls [][]string
		h := newRexHarness(t, agentRexEnvironment(recordingRexRunner(&calls, false)), func(string) string {
			return extmsg.WithRexEditorTab("ok "+extmsg.PhraseRecallStayed+" in the editor", "block:editor")
		})
		h.call(71, toolRecallUser, map[string]any{})
		h.nextRequest()
		h.mu.Lock()
		h.noEditor = true
		h.mu.Unlock()
		result := h.call(72, toolFocusEditor, map[string]any{})
		if result.IsError || !strings.Contains(result.Content[0].Text, "as the editor last named it") || len(calls) != 3 {
			t.Fatalf("result = %+v calls=%d", result, len(calls))
		}
	})

	t.Run("should name the open session and say to wait again when it sends the user back", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(recordingRexRunner(new([][]string), false)), func(request string) string {
			if strings.HasPrefix(request, "focus") {
				return extmsg.WithRexFocusEditor("ok the editor's Rex tab is block:editor", "block:editor")
			}
			return "ok staged a.go"
		})
		h.call(74, toolWrite, map[string]any{"path": "a.go", "content": "a"})
		staged, _ := extmsg.Parse(h.nextRequest())
		result := h.call(75, toolFocusEditor, map[string]any{})
		focus, _ := extmsg.Parse(h.nextRequest())
		if focus.SessionKind != extmsg.SessionEdit || focus.Session != staged.Session {
			t.Fatalf("focus names the session: %+v", focus)
		}
		if !strings.Contains(result.Content[0].Text, "call "+toolWait+" now") {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("should keep the user here and say the session ended when the editor says so", func(t *testing.T) {
		var calls [][]string
		h := newRexHarness(t, agentRexEnvironment(recordingRexRunner(&calls, false)), func(request string) string {
			switch {
			case strings.HasPrefix(request, "focus --edit-session="):
				return "ended edit session s1 already ended in the editor: discarded by the user"
			case strings.HasPrefix(request, "focus"):
				return extmsg.WithRexFocusEditor("ok the editor's Rex tab is block:editor", "block:editor")
			}
			return "ok staged a.go"
		})
		h.call(76, toolWrite, map[string]any{"path": "a.go", "content": "a"})
		h.nextRequest()
		result := h.call(77, toolFocusEditor, map[string]any{})
		h.nextRequest()
		if text := result.Content[0].Text; result.IsError || !strings.Contains(text, "already ended") || !strings.Contains(text, "NOT sent") || len(calls) != 0 {
			t.Fatalf("no jump to an ended session: %+v calls=%d", result, len(calls))
		}
		again := h.call(78, toolFocusEditor, map[string]any{})
		plain, _ := extmsg.Parse(h.nextRequest())
		if plain.Session != "" || again.IsError || len(calls) != 3 {
			t.Fatalf("asked again, it jumps plainly: %+v %+v calls=%d", plain, again, len(calls))
		}
	})

	t.Run("should say so when the editor's tab is unknown and no editor answers", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(string) string { return "ok" })
		h.mu.Lock()
		h.noEditor = true
		h.mu.Unlock()
		if result := h.call(73, toolFocusEditor, map[string]any{}); !result.IsError || !strings.Contains(result.Content[0].Text, "tell the user to switch") {
			t.Fatalf("result = %+v", result)
		}
	})
}

func TestRecallUser(t *testing.T) {
	t.Run("should list recall_user only when running in Rex", func(t *testing.T) {
		for _, inRex := range []bool{true, false} {
			environment := rexterm.Environment{}
			if inRex {
				environment = agentRexEnvironment(nil)
			}
			h := newRexHarness(t, environment, func(string) string { return "ok" })
			tools, instructions := listToolsAndInstructions(t, h)
			listed := false
			for _, tool := range tools {
				listed = listed || tool.Name == toolRecallUser
			}
			if listed != inRex || strings.Contains(instructions, "recall_user") != inRex {
				t.Fatalf("in Rex %v: listed %v", inRex, listed)
			}
		}
	})

	t.Run("should refuse recall_user as unknown when running outside Rex", func(t *testing.T) {
		h := newRexHarness(t, rexterm.Environment{}, func(string) string { return "ok" })
		h.request(5, "tools/call", map[string]any{"name": toolRecallUser, "arguments": map[string]any{}})
		if response := h.await("5"); response.Error == nil {
			t.Fatal("recall_user is not a tool outside Rex")
		}
	})

	t.Run("should send recall with the rex agent when recall_user is called", func(t *testing.T) {
		var calls [][]string
		h := newRexHarness(t, agentRexEnvironment(recordingRexRunner(&calls, false)), func(string) string {
			return "ok " + extmsg.PhraseRecallJumped + " to your Rex tab"
		})
		result := h.call(40, toolRecallUser, map[string]any{"reason": "I need the hook config you rejected"})
		if result.IsError || !strings.Contains(result.Content[0].Text, extmsg.PhraseRecallJumped) {
			t.Fatalf("result = %+v", result)
		}
		message, err := extmsg.Parse(h.nextRequest())
		if err != nil {
			t.Fatal(err)
		}
		if message.Command != extmsg.CommandRecall || message.RexAgent == nil || message.RexAgent.Block != "block:agent" || message.LineNote != "I need the hook config you rejected" {
			t.Fatalf("the recall carries the tab and reason: %+v", message)
		}
		if len(calls) != 0 {
			t.Fatalf("the editor jumps, not this process: %#v", calls)
		}
	})

	t.Run("should report the user stayed when the editor says so", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(string) string { return "ok " + extmsg.PhraseRecallStayed + " in the editor" })
		if result := h.call(41, toolRecallUser, map[string]any{}); result.IsError || !strings.Contains(result.Content[0].Text, extmsg.PhraseRecallStayed) {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("should focus the agent's own tab when no editor is open", func(t *testing.T) {
		var calls [][]string
		h := newRexHarness(t, agentRexEnvironment(recordingRexRunner(&calls, false)), func(string) string { return "ok" })
		h.mu.Lock()
		h.noEditor = true
		h.mu.Unlock()
		result := h.call(50, toolRecallUser, map[string]any{"reason": "back please"})
		if result.IsError || !strings.Contains(result.Content[0].Text, "directly") {
			t.Fatalf("result = %+v", result)
		}
		if len(calls) != 3 || calls[1][len(calls[1])-1] != "block:agent" {
			t.Fatalf("the agent's own block is focused: %#v", calls)
		}
	})

	t.Run("should name the editor's tab and the session still open when the user comes back", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(request string) string {
			if strings.HasPrefix(request, "recall") {
				return extmsg.WithRexEditorTab("ok "+extmsg.PhraseRecallJumped+" to your Rex tab", "block:editor")
			}
			if strings.HasPrefix(request, "end") {
				return "ok edit session s1 ended — " + extmsg.PhraseUserReviewing + " 1 staged file"
			}
			return "ok staged a.go"
		})
		h.call(60, toolWrite, map[string]any{"path": "a.go", "content": "a"})
		h.nextRequest()
		h.call(61, toolEnd, map[string]any{})
		ended, _ := extmsg.Parse(h.nextRequest())
		result := h.call(62, toolRecallUser, map[string]any{"reason": "longer answer"})
		text := result.Content[0].Text
		for _, want := range []string{"editor tab: block:editor", toolFocusEditor, "edit session " + ended.Session + " stays open", toolWait + " again", "do not wait", "end your turn"} {
			if !strings.Contains(text, want) {
				t.Fatalf("the reply says %q:\n%s", want, text)
			}
		}
		if strings.Contains(text, "rex editor tab=") {
			t.Fatalf("the wire marker is stripped:\n%s", text)
		}
	})

	t.Run("should fall back to its own jump when the editor refuses the recall", func(t *testing.T) {
		var calls [][]string
		h := newRexHarness(t, agentRexEnvironment(recordingRexRunner(&calls, false)), func(string) string { return "error the editor cannot reach your Rex tab" })
		if result := h.call(51, toolRecallUser, map[string]any{}); result.IsError || len(calls) != 3 {
			t.Fatalf("result = %+v calls=%d", result, len(calls))
		}
	})
}
