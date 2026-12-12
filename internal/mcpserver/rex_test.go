package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/rexterm"
)

func newRexHarness(t *testing.T, rexEnv rexterm.Environment, editorReply func(string) string) *harness {
	t.Helper()
	h := newHarness(t)
	// Replace harness server with one carrying RexEnv if requested.
	if rexEnv.Detected {
		_ = h.input.Close()
		socketDir, err := os.MkdirTemp("/tmp", "nteemcprex")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(socketDir) })
		socketPath := filepath.Join(socketDir, "ntee.sock")
		h2 := &harness{
			t:          t,
			responses:  make(chan response, 64),
			pending:    map[string]response{},
			received:   make(chan string, 64),
			served:     make(chan error, 1),
			workingDir: t.TempDir(),
			reply:      editorReply,
		}
		listener, err := extmsg.Listen(socketPath, func(text string) string {
			h2.received <- text
			h2.mu.Lock()
			reply := h2.reply
			h2.mu.Unlock()
			return reply(text)
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { listener.Close() })
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		h2.input = inW
		now := time.Date(2026, 11, 19, 10, 15, 0, 0, time.Local)
		cfg := Config{
			FindSocket: func([]string) (string, error) {
				h2.mu.Lock()
				defer h2.mu.Unlock()
				if h2.noEditor {
					return "", extmsg.ErrNoEditor
				}
				return socketPath, nil
			},
			WorkingDir: h2.workingDir,
			Version:    "test",
			Now:        func() time.Time { return now },
			RexEnv:     rexEnv,
		}
		go func() {
			h2.served <- Serve(context.Background(), inR, outW, cfg)
			outW.Close()
		}()
		go func() {
			dec := json.NewDecoder(outR)
			for {
				var decoded response
				if err := dec.Decode(&decoded); err != nil {
					break
				}
				h2.responses <- decoded
			}
			close(h2.responses)
		}()
		t.Cleanup(func() { inW.Close() })
		return h2
	}
	if editorReply != nil {
		h.setReply(editorReply)
	}
	return h
}

type listedTool struct {
	Name        string `json:"name"`
	InputSchema struct {
		Properties map[string]any `json:"properties"`
	} `json:"inputSchema"`
}

func listToolsAndInstructions(t *testing.T, h *harness) ([]listedTool, string) {
	t.Helper()
	h.request(1, "initialize", map[string]any{"protocolVersion": defaultProtocolVersion})
	var initialized struct {
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(h.await("1").Result, &initialized); err != nil {
		t.Fatal(err)
	}
	h.request(2, "tools/list", nil)
	var listed struct {
		Tools []listedTool `json:"tools"`
	}
	if err := json.Unmarshal(h.await("2").Result, &listed); err != nil {
		t.Fatal(err)
	}
	return listed.Tools, initialized.Instructions
}

func agentRexEnvironment(runner func(ctx context.Context, binary string, args ...string) ([]byte, error)) rexterm.Environment {
	return rexterm.Environment{
		Detected:   true,
		BinaryPath: "/opt/rex/rex",
		Location:   rexterm.Location{Server: "unix:///tmp/rex/server.sock", Block: "block:agent"},
	}.WithRunner(runner)
}

func recordingRexRunner(calls *[][]string, failSelect bool) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		*calls = append(*calls, args)
		joined := strings.Join(args, " ")
		switch {
		case strings.HasSuffix(joined, "--json"):
			return []byte(`{"session_id":"session:s","block":{"window_id":"window:editor","owner":"client:app"}}`), nil
		case failSelect && strings.Contains(joined, "session.select"):
			return []byte("Error: Rex.app is not accepting actions."), errors.New("exit status 1")
		}
		return nil, nil
	}
}

var removedRexArguments = []string{"enable_terminal_tab_jump", "terminal_tab_id", "rex_session", "rex_server"}

func TestRexToolsList(t *testing.T) {
	t.Run("should list back_to_agent only on comment_reply when ntee --mcp runs in Rex", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(string) string { return "ok" })
		tools, instructions := listToolsAndInstructions(t, h)
		for _, tool := range tools {
			_, hasBackToAgent := tool.InputSchema.Properties["back_to_agent"]
			if hasBackToAgent != (tool.Name == toolCommentReply) {
				t.Fatalf("%s back_to_agent listed = %v", tool.Name, hasBackToAgent)
			}
			for _, removed := range removedRexArguments {
				if tool.InputSchema.Properties[removed] != nil {
					t.Fatalf("%s still lists %s", tool.Name, removed)
				}
			}
		}
		if !strings.Contains(instructions, "back_to_agent: true") || !strings.Contains(instructions, "Pass no Rex ids") ||
			!strings.Contains(instructions, "Commit & PR after applying:") || !strings.Contains(instructions, "call recall_user to bring the user back") {
			t.Fatalf("expected Rex instructions including commit & PR recall rule, got:\n%s", instructions)
		}
	})

	t.Run("should list no Rex arguments or instructions when ntee --mcp runs outside Rex", func(t *testing.T) {
		h := newRexHarness(t, rexterm.Environment{}, func(string) string { return "ok" })
		tools, instructions := listToolsAndInstructions(t, h)
		for _, tool := range tools {
			if tool.InputSchema.Properties["back_to_agent"] != nil {
				t.Fatalf("%s lists back_to_agent outside Rex", tool.Name)
			}
		}
		if strings.Contains(instructions, "Rex") || strings.Contains(instructions, "recall_user") {
			t.Fatalf("instructions mention Rex or recall_user outside Rex")
		}
		if !strings.Contains(instructions, "asks to commit & PR") || !strings.Contains(instructions, "push to that existing PR") {
			t.Fatalf("non-Rex instructions should still include commit & PR rule:\n%s", instructions)
		}
	})

	t.Run("should send no info probe to the editor when listing tools", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(string) string { return "ok" })
		listToolsAndInstructions(t, h)
		h.noRequest()
	})
}

func TestRexAgentForwarding(t *testing.T) {
	t.Run("should attach the agent tab to write, replace and edit_end when ntee --mcp runs in Rex", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(string) string { return "ok staged a.go" })
		want := extmsg.RexAgent{Block: "block:agent", Server: "unix:///tmp/rex/server.sock"}
		calls := []struct {
			tool      string
			arguments map[string]any
		}{
			{toolWrite, map[string]any{"path": "a.go", "content": "package a\n"}},
			{toolReplace, map[string]any{"path": "a.go", "old_text": "a", "new_text": "b"}},
			{toolEnd, map[string]any{}},
		}
		for index, call := range calls {
			if result := h.call(10+index, call.tool, call.arguments); result.IsError {
				t.Fatalf("%s: %s", call.tool, result.Content[0].Text)
			}
			message, err := extmsg.Parse(h.nextRequest())
			if err != nil {
				t.Fatalf("%s: parse wire request: %v", call.tool, err)
			}
			if message.RexAgent == nil || *message.RexAgent != want {
				t.Fatalf("%s: RexAgent = %+v, want %+v", call.tool, message.RexAgent, want)
			}
		}
	})

	t.Run("should attach the agent tab to show_code and walkthrough_step when ntee --mcp runs in Rex", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(string) string { return "ok step 1 queued" })
		for index, tool := range []string{toolShow, toolWalkthrough} {
			if result := h.call(20+index, tool, map[string]any{"path": "a.go", "line": 1, "note": "look"}); result.IsError {
				t.Fatalf("%s: %s", tool, result.Content[0].Text)
			}
			message, err := extmsg.Parse(h.nextRequest())
			if err != nil {
				t.Fatalf("%s: parse wire request: %v", tool, err)
			}
			if message.RexAgent == nil || message.RexAgent.Block != "block:agent" {
				t.Fatalf("%s: RexAgent = %+v", tool, message.RexAgent)
			}
		}
	})

	t.Run("should attach no agent tab when ntee --mcp runs outside Rex", func(t *testing.T) {
		h := newRexHarness(t, rexterm.Environment{}, func(string) string { return "ok staged a.go" })
		if result := h.call(30, toolWrite, map[string]any{"path": "a.go", "content": "x\n"}); result.IsError {
			t.Fatalf("write: %s", result.Content[0].Text)
		}
		message, err := extmsg.Parse(h.nextRequest())
		if err != nil {
			t.Fatal(err)
		}
		if message.RexAgent != nil {
			t.Fatalf("unexpected RexAgent %+v", message.RexAgent)
		}
	})

	t.Run("should forward back_to_agent on comment_reply when it is set", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(string) string { return "ok reply added to comment c1" })
		if result := h.call(40, toolCommentReply, map[string]any{"comment": "c1", "text": "See my terminal.", "back_to_agent": true}); result.IsError {
			t.Fatalf("comment_reply: %s", result.Content[0].Text)
		}
		message, err := extmsg.Parse(h.nextRequest())
		if err != nil {
			t.Fatal(err)
		}
		if !message.BackToAgent {
			t.Fatalf("expected BackToAgent on the wire")
		}
	})

	t.Run("should reject back_to_agent when it is passed to another tool", func(t *testing.T) {
		h := newRexHarness(t, agentRexEnvironment(nil), func(string) string { return "ok" })
		result := h.call(50, toolWrite, map[string]any{"path": "a.go", "content": "x\n", "back_to_agent": true})
		if !result.IsError || !strings.Contains(result.Content[0].Text, "back_to_agent") {
			t.Fatalf("expected back_to_agent error, got %+v", result)
		}
		h.noRequest()
	})
}

func TestRexJumpToEditor(t *testing.T) {
	readyReply := extmsg.WithRexFocusEditor("ok edit session s1 ended — the user is reviewing 1 staged file", "block:editor")

	t.Run("should focus the editor block and strip the marker when the reply asks to focus the editor", func(t *testing.T) {
		var calls [][]string
		h := newRexHarness(t, agentRexEnvironment(recordingRexRunner(&calls, false)), func(string) string { return readyReply })
		result := h.call(60, toolCheck, map[string]any{"session": "s1", "result": "pass", "note": "ok"})
		text := result.Content[0].Text
		if result.IsError || strings.Contains(text, "rex focus editor=") || !strings.Contains(text, "jumped the user to the editor's Rex tab") {
			t.Fatalf("unexpected result %+v", result)
		}
		if len(calls) != 3 || calls[len(calls)-2][len(calls[len(calls)-2])-1] != "block:editor" {
			t.Fatalf("expected inspect, focus and select of block:editor, got %#v", calls)
		}
	})

	t.Run("should report the jump failure when Rex refuses to switch tabs", func(t *testing.T) {
		var calls [][]string
		h := newRexHarness(t, agentRexEnvironment(recordingRexRunner(&calls, true)), func(string) string { return readyReply })
		result := h.call(61, toolCheck, map[string]any{"session": "s1", "result": "pass", "note": "ok"})
		text := result.Content[0].Text
		if !strings.Contains(text, "could not jump the user to the editor's Rex tab") || !strings.Contains(text, "not accepting actions") {
			t.Fatalf("expected jump failure note, got %q", text)
		}
	})

	t.Run("should not focus when the reply has no marker", func(t *testing.T) {
		var calls [][]string
		h := newRexHarness(t, agentRexEnvironment(recordingRexRunner(&calls, false)), func(string) string { return "ok staged a.go" })
		h.call(62, toolWrite, map[string]any{"path": "a.go", "content": "x\n"})
		if len(calls) != 0 {
			t.Fatalf("unexpected rex calls %#v", calls)
		}
	})
}
