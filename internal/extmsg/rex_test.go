package extmsg

import (
	"testing"

	"github.com/nickooan/ntee-editor/internal/rexterm"
)

func TestRexTargetOptionParse(t *testing.T) {
	target := RexTarget{
		Block:   "block:01a2454a-f82c-7b4e-a1bf-348f4b08114e",
		Session: "session:01a20743-6ebd-7069-9c4e-109f495434fc",
		Server:  "unix:///Users/me/Library/Application%20Support/rex/server.sock",
	}
	request, err := EditRequest(CommandWrite, "s1", "agent-1", "/repo/a.go", "package a\n")
	if err != nil {
		t.Fatalf("EditRequest: %v", err)
	}
	request = WithRexTarget(request, &target)
	message, err := Parse(request)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if message.RexTarget == nil || *message.RexTarget != target {
		t.Fatalf("RexTarget = %+v, want %+v", message.RexTarget, target)
	}

	reviewReq := WithRexTarget(BuildRequest(CommandReview, "", ReviewSessionOption+"walk-1", []string{"/repo/a.go#L3"}, "note"), &target)
	reviewMsg, err := Parse(reviewReq)
	if err != nil {
		t.Fatalf("Parse review: %v", err)
	}
	if reviewMsg.RexTarget == nil || *reviewMsg.RexTarget != target {
		t.Fatalf("review RexTarget = %+v, want %+v", reviewMsg.RexTarget, target)
	}

	badEnd := WithRexTarget(BuildRequest(CommandEnd, "", EditSessionOption+"s1", nil, ""), &target)
	if _, err := Parse(badEnd); err == nil {
		t.Fatalf("expected error for --rex-target on end")
	}

	if _, err := DecodeRexTarget("block=--evil"); err == nil {
		t.Fatalf("expected error for flag-like block")
	}
}

func TestBackToAgentOptionParse(t *testing.T) {
	request := WithBackToAgent(BuildRequest(CommandReply, "c3", "", nil, "See terminal for full details."))
	message, err := Parse(request)
	if err != nil {
		t.Fatalf("Parse reply: %v", err)
	}
	if !message.BackToAgent {
		t.Fatalf("expected BackToAgent=true")
	}

	badOpen := WithBackToAgent(BuildRequest(CommandOpen, "", "", []string{"/repo/a.go#L1"}, "note"))
	if _, err := Parse(badOpen); err == nil {
		t.Fatalf("expected error for --back-to-agent on open")
	}
}

func TestInfoCommandAndReplies(t *testing.T) {
	message, err := Parse(InfoRequest())
	if err != nil {
		t.Fatalf("Parse info: %v", err)
	}
	if message.Command != CommandInfo {
		t.Fatalf("Command = %q", message.Command)
	}
	if _, err := Parse("info extra\n"); err == nil {
		t.Fatalf("expected error for info with args")
	}

	rexReply := InfoReply(true, true, rexterm.Location{Block: "block:ed", Session: "session:ed", Server: "unix:///tmp/s.sock"})
	if detected, ok := ParseInfoReply(rexReply); !ok || !detected {
		t.Fatalf("ParseInfoReply(%q) = (%v, %v)", rexReply, detected, ok)
	}
	otherReply := InfoReply(false, false, rexterm.Location{})
	if detected, ok := ParseInfoReply(otherReply); !ok || detected {
		t.Fatalf("ParseInfoReply(%q) = (%v, %v)", otherReply, detected, ok)
	}

	line := WithVersion(WithRexEditorIdentity("staged a.go", "session:ed", "block:ed"), "0123456789ab")
	session, block, found := RexEditorIn(line)
	if !found || session != "session:ed" || block != "block:ed" {
		t.Fatalf("RexEditorIn(%q) = (%q, %q, %v)", line, session, block, found)
	}

	jumpLine := WithRexJumpToEditor("edit session s1 ended", "rex block focus -s session:ed block:ed")
	command, found := RexJumpIn(jumpLine)
	if !found || command != "rex block focus -s session:ed block:ed" {
		t.Fatalf("RexJumpIn(%q) = (%q, %v)", jumpLine, command, found)
	}
}
