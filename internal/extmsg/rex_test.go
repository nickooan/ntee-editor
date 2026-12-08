package extmsg

import (
	"strings"
	"testing"
)

func TestRexAgentOption(t *testing.T) {
	agent := RexAgent{
		Block:  "block:01a2454a-f82c-7b4e-a1bf-348f4b08114e",
		Server: "unix:///Users/me/Library/Application%20Support/rex/server.sock",
	}

	t.Run("should round-trip the agent with an escaped server when added to a write", func(t *testing.T) {
		request, err := EditRequest(CommandWrite, "s1", "agent-1", "/repo/a.go", "package a\n")
		if err != nil {
			t.Fatalf("EditRequest: %v", err)
		}
		message, err := Parse(WithRexAgent(request, &agent))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if message.RexAgent == nil || *message.RexAgent != agent {
			t.Fatalf("RexAgent = %+v, want %+v", message.RexAgent, agent)
		}
		if message.Payload != "package a\n" {
			t.Fatalf("payload changed: %q", message.Payload)
		}
	})

	t.Run("should accept the agent when added to review, open and end", func(t *testing.T) {
		requests := []string{
			BuildRequest(CommandReview, "", ReviewSessionOption+"walk-1", []string{"/repo/a.go#L3"}, "note"),
			BuildRequest(CommandOpen, "", "", []string{"/repo/a.go#L3"}, "note"),
			BuildRequest(CommandEnd, "", EditSessionOption+"s1", nil, ""),
		}
		for _, request := range requests {
			message, err := Parse(WithRexAgent(request, &agent))
			if err != nil {
				t.Fatalf("Parse(%q): %v", request, err)
			}
			if message.RexAgent == nil || *message.RexAgent != agent {
				t.Fatalf("RexAgent = %+v for %q", message.RexAgent, request)
			}
		}
	})

	t.Run("should reject the agent when added to reply or wait", func(t *testing.T) {
		requests := []string{
			BuildRequest(CommandReply, "c3", "", nil, "answer"),
			BuildRequest(CommandWait, "", EditSessionOption+"s1", nil, ""),
		}
		for _, request := range requests {
			if _, err := Parse(WithRexAgent(request, &agent)); err == nil || !strings.Contains(err.Error(), RexAgentOption) {
				t.Fatalf("expected %s error for %q, got %v", RexAgentOption, request, err)
			}
		}
	})

	t.Run("should leave the request unchanged when the agent is nil or has no block", func(t *testing.T) {
		request := BuildRequest(CommandEnd, "", EditSessionOption+"s1", nil, "")
		if got := WithRexAgent(request, nil); got != request {
			t.Fatalf("nil agent changed request: %q", got)
		}
		if got := WithRexAgent(request, &RexAgent{Server: "unix:///s"}); got != request {
			t.Fatalf("blockless agent changed request: %q", got)
		}
	})

	t.Run("should reject a flag-like block or a server with whitespace when decoding", func(t *testing.T) {
		for _, raw := range []string{"block=--evil", "server=unix%3A%2F%2F%2Fs", "block=block%3Aa&server=a+b"} {
			if _, err := DecodeRexAgent(raw); err == nil {
				t.Fatalf("expected DecodeRexAgent(%q) to fail", raw)
			}
		}
	})
}

func TestBackToAgentOption(t *testing.T) {
	t.Run("should set BackToAgent when added to a reply", func(t *testing.T) {
		message, err := Parse(WithBackToAgent(BuildRequest(CommandReply, "c3", "", nil, "See terminal for full details.")))
		if err != nil {
			t.Fatalf("Parse reply: %v", err)
		}
		if !message.BackToAgent || message.LineNote != "See terminal for full details." {
			t.Fatalf("unexpected message %+v", message)
		}
	})

	t.Run("should reject BackToAgent when added to open", func(t *testing.T) {
		if _, err := Parse(WithBackToAgent(BuildRequest(CommandOpen, "", "", []string{"/repo/a.go#L1"}, "note"))); err == nil {
			t.Fatalf("expected error for --back-to-agent on open")
		}
	})
}

func TestRexFocusEditorMarker(t *testing.T) {
	t.Run("should return the editor block and strip the marker when it ends the line", func(t *testing.T) {
		block, stripped, found := RexFocusEditorIn(WithRexFocusEditor("ended — the user is reviewing 1 file", "block:ed"))
		if !found || block != "block:ed" || stripped != "ended — the user is reviewing 1 file" {
			t.Fatalf("got (%q, %q, %v)", block, stripped, found)
		}
	})

	t.Run("should keep the text after the marker when more follows it", func(t *testing.T) {
		line := WithVersion(WithRexFocusEditor("step 1 queued", "block:ed"), "0123456789ab")
		block, stripped, found := RexFocusEditorIn(line)
		if !found || block != "block:ed" || stripped != WithVersion("step 1 queued", "0123456789ab") {
			t.Fatalf("got (%q, %q, %v)", block, stripped, found)
		}
	})

	t.Run("should keep the following lines when a newline follows the marker", func(t *testing.T) {
		block, stripped, found := RexFocusEditorIn(WithRexFocusEditor("ended", "block:ed") + "\nedit session: s1")
		if !found || block != "block:ed" || stripped != "ended\nedit session: s1" {
			t.Fatalf("got (%q, %q, %v)", block, stripped, found)
		}
	})

	t.Run("should report not found when the line has no marker", func(t *testing.T) {
		if block, stripped, found := RexFocusEditorIn("ok file 1 queued"); found || block != "" || stripped != "ok file 1 queued" {
			t.Fatalf("got (%q, %q, %v)", block, stripped, found)
		}
	})

	t.Run("should report not found when the marker names a flag-like block", func(t *testing.T) {
		line := "ok" + rexFocusEditorMarker + "--evil"
		if _, stripped, found := RexFocusEditorIn(line); found || stripped != line {
			t.Fatalf("expected not found, got (%q, %v)", stripped, found)
		}
	})

	t.Run("should leave the text unchanged when the editor block is empty", func(t *testing.T) {
		if got := WithRexFocusEditor("ok", ""); got != "ok" {
			t.Fatalf("got %q", got)
		}
	})
}

func TestRemovedInfoCommand(t *testing.T) {
	t.Run("should reject info as an unknown command when parsed", func(t *testing.T) {
		if _, err := Parse("info\n"); err == nil {
			t.Fatalf("expected info to be rejected")
		}
	})
}
