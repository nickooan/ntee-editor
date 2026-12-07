package mcpserver

import (
	"context"
	"encoding/json"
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

func TestRexProbeControlsInitializeAndToolsList(t *testing.T) {
	t.Run("editor in Rex exposes Rex instructions and args", func(t *testing.T) {
		h := newRexHarness(t, rexterm.Environment{}, func(request string) string {
			if strings.TrimSpace(request) == extmsg.CommandInfo {
				return extmsg.InfoReply(true, true, rexterm.Location{Session: "session:ed", Block: "block:ed"})
			}
			return "ok"
		})
		h.request(1, "initialize", map[string]any{"protocolVersion": defaultProtocolVersion})
		var initialized struct {
			Instructions string `json:"instructions"`
		}
		if err := json.Unmarshal(h.await("1").Result, &initialized); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(initialized.Instructions, "enable_terminal_tab_jump") || !strings.Contains(initialized.Instructions, "SAME Rex") {
			t.Fatalf("expected Rex instructions when editor is in Rex, got:\n%s", initialized.Instructions)
		}

		h.request(2, "tools/list", nil)
		var listed struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Properties map[string]any `json:"properties"`
				} `json:"inputSchema"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(h.await("2").Result, &listed); err != nil {
			t.Fatal(err)
		}
		for _, tool := range listed.Tools {
			switch tool.Name {
			case toolReplace, toolWrite, toolShow, toolWalkthrough:
				if tool.InputSchema.Properties["enable_terminal_tab_jump"] == nil || tool.InputSchema.Properties["terminal_tab_id"] == nil {
					t.Fatalf("%s missing Rex tab-jump properties", tool.Name)
				}
			case toolCommentReply:
				if tool.InputSchema.Properties["back_to_agent"] == nil {
					t.Fatalf("comment_reply missing back_to_agent property")
				}
			}
		}
	})

	t.Run("editor outside Rex hides Rex instructions and args even if MCP env has Rex", func(t *testing.T) {
		mcpRex := rexterm.Environment{
			Detected:   true,
			BinaryPath: "/opt/rex/rex",
			Location:   rexterm.Location{Session: "session:agent", Block: "block:agent"},
		}
		h := newRexHarness(t, mcpRex, func(request string) string {
			if strings.TrimSpace(request) == extmsg.CommandInfo {
				return extmsg.InfoReply(false, false, rexterm.Location{})
			}
			return "ok"
		})
		h.request(1, "initialize", map[string]any{"protocolVersion": defaultProtocolVersion})
		var initialized struct {
			Instructions string `json:"instructions"`
		}
		if err := json.Unmarshal(h.await("1").Result, &initialized); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(initialized.Instructions, "enable_terminal_tab_jump") {
			t.Fatalf("must not expose Rex instructions when editor is outside Rex")
		}

		h.request(2, "tools/list", nil)
		var listed struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Properties map[string]any `json:"properties"`
				} `json:"inputSchema"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(h.await("2").Result, &listed); err != nil {
			t.Fatal(err)
		}
		for _, tool := range listed.Tools {
			if tool.InputSchema.Properties["enable_terminal_tab_jump"] != nil || tool.InputSchema.Properties["back_to_agent"] != nil {
				t.Fatalf("%s unexpectedly exposed Rex properties outside Rex", tool.Name)
			}
		}
	})

	t.Run("falls back to MCP Rex env when no editor is open yet", func(t *testing.T) {
		mcpRex := rexterm.Environment{
			Detected:   true,
			BinaryPath: "/opt/rex/rex",
			Location:   rexterm.Location{Session: "session:agent", Block: "block:agent"},
		}
		h := newRexHarness(t, mcpRex, func(string) string { return "ok" })
		h.mu.Lock()
		h.noEditor = true
		h.mu.Unlock()
		h.request(1, "initialize", map[string]any{"protocolVersion": defaultProtocolVersion})
		var initialized struct {
			Instructions string `json:"instructions"`
		}
		if err := json.Unmarshal(h.await("1").Result, &initialized); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(initialized.Instructions, "enable_terminal_tab_jump") {
			t.Fatalf("expected MCP Rex env fallback when no editor is open")
		}
	})
}

func TestRexArgumentsWireForwarding(t *testing.T) {
	mcpRex := rexterm.Environment{
		Detected:   true,
		BinaryPath: "/opt/rex/rex",
		Location: rexterm.Location{
			Server:  "unix:///tmp/rex/server.sock",
			Session: "session:agent",
			Block:   "block:agent-env",
		},
	}
	h := newRexHarness(t, mcpRex, func(string) string {
		return "ok staged a.go · rex editor: block=block:ed session=session:ed"
	})

	// Explicit terminal_tab_id overrides env; session/server fall back to env.
	res := h.call(1, toolWrite, map[string]any{
		"path":                     "a.go",
		"content":                  "package a\n",
		"enable_terminal_tab_jump": true,
		"terminal_tab_id":          "block:agent-explicit",
	})
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content[0].Text)
	}
	msg, err := extmsg.Parse(h.nextRequest())
	if err != nil {
		t.Fatalf("Parse wire request: %v", err)
	}
	if msg.RexTarget == nil || msg.RexTarget.Block != "block:agent-explicit" || msg.RexTarget.Session != "session:agent" || msg.RexTarget.Server != "unix:///tmp/rex/server.sock" {
		t.Fatalf("unexpected RexTarget: %+v", msg.RexTarget)
	}

	// Env fallback when terminal_tab_id is omitted with enable_terminal_tab_jump=true.
	res = h.call(2, toolWalkthrough, map[string]any{
		"path":                     "a.go",
		"line":                     1,
		"note":                     "walkthrough start",
		"enable_terminal_tab_jump": true,
	})
	if res.IsError {
		t.Fatalf("walkthrough error: %s", res.Content[0].Text)
	}
	walkMsg, err := extmsg.Parse(h.nextRequest())
	if err != nil {
		t.Fatalf("Parse walkthrough: %v", err)
	}
	if walkMsg.RexTarget == nil || walkMsg.RexTarget.Block != "block:agent-env" {
		t.Fatalf("expected env fallback block:agent-env, got %+v", walkMsg.RexTarget)
	}

	// comment_reply with back_to_agent=true forwards --back-to-agent.
	res = h.call(3, toolCommentReply, map[string]any{
		"comment":       "c1",
		"text":          "Full answer is in the agent tab.",
		"back_to_agent": true,
	})
	if res.IsError {
		t.Fatalf("comment_reply error: %s", res.Content[0].Text)
	}
	replyMsg, err := extmsg.Parse(h.nextRequest())
	if err != nil {
		t.Fatalf("Parse comment_reply: %v", err)
	}
	if !replyMsg.BackToAgent {
		t.Fatalf("expected BackToAgent=true on wire")
	}

	// Passing terminal_tab_id without enable_terminal_tab_jump is refused.
	badRes := h.call(4, toolWrite, map[string]any{
		"path":            "a.go",
		"content":         "x\n",
		"terminal_tab_id": "block:agent",
	})
	if !badRes.IsError || !strings.Contains(badRes.Content[0].Text, "enable_terminal_tab_jump") {
		t.Fatalf("expected error without enable_terminal_tab_jump, got %+v", badRes)
	}
}
