package mcpserver

import (
	"strings"
	"testing"

	"github.com/nickooan/ntee-editor/internal/extmsg"
)

func commentsReply(kind extmsg.SessionKind, session, extra string) string {
	reply, _ := extmsg.CommentsReply(kind, session, []extmsg.Comment{{ID: "c1", Path: "/w/a.go", Anchor: extmsg.Anchor{Line: 3, LineTo: 5}, Text: "why?"}})
	header, body, _ := strings.Cut(reply, "\n")
	return header + extra + "\n" + body
}

func TestCommentReplySendsTheAnswer(t *testing.T) {
	h := newHarness(t)
	h.setReply(func(string) string {
		return "ok reply added to comment c1 — the user sees it beside a.go L3 · 1 unread user comment — run: ntee --msg --msg-review-session r1 wait"
	})
	result := h.call(1, toolCommentReply, map[string]any{"comment": "c1", "text": "  because\n"})
	if got := h.nextRequest(); got != extmsg.BuildRequest(extmsg.CommandReply, "c1", "", nil, "because") {
		t.Fatalf("reply request = %q", got)
	}
	if text := result.Content[0].Text; result.IsError || !strings.Contains(text, "1 unread user comment — call walkthrough_wait") {
		t.Fatalf("the nudge is in tool terms: %+v", result)
	}
	for index, arguments := range []map[string]any{
		{"comment": "3", "text": "x"},
		{"comment": "c1", "text": " "},
		{"comment": "c1", "text": strings.Repeat("x", extmsg.MaxCommentReplyBytes+1)},
	} {
		if result := h.call(index+2, toolCommentReply, arguments); !result.IsError || !strings.Contains(result.Content[0].Text, "nothing was sent") {
			t.Fatalf("%v is refused before sending: %+v", arguments, result)
		}
	}
	h.noRequest()
}

func TestAWalkthroughWaitBringsCommentsAndGoesOn(t *testing.T) {
	h := newHarness(t)
	walkthrough := h.sessionTag + "walk-1"
	h.setReply(func(string) string { return "ok file 1 queued" })
	h.call(1, toolWalkthrough, map[string]any{"path": "a.go"})
	h.nextRequest()
	h.setReply(func(string) string { return commentsReply(extmsg.SessionReview, walkthrough, "") })
	result := h.call(2, toolWalkthroughWait, nil)
	h.nextRequest()
	text := result.Content[0].Text
	for _, want := range []string{"the user left 1 new comment in the editor", "comment c1 on /w/a.go#L3-L5 (lines 3–5)", "Answer each with comment_reply", "Then call walkthrough_wait again", "walkthrough: " + walkthrough} {
		if result.IsError || !strings.Contains(text, want) {
			t.Fatalf("the wait's text has %q:\n%s", want, text)
		}
	}
	h.setReply(func(string) string { return "ok file 2 added to the review" })
	h.call(3, toolWalkthrough, map[string]any{"path": "b.go"})
	if got := h.nextRequest(); !strings.Contains(got, "--review-session="+walkthrough) {
		t.Fatalf("a comment is no end: the next stop joins the same walkthrough: %q", got)
	}
}

func TestEditWaitCommentsKeepTheSessionForAFollowUp(t *testing.T) {
	h := newHarness(t)
	session := h.sessionTag + "1"
	h.call(1, toolWrite, map[string]any{"path": "a.go", "content": "x"})
	h.nextRequest()
	h.setReply(func(string) string {
		return "ok edit session " + session + " ended — the user is reviewing 1 staged file"
	})
	h.call(2, toolEnd, nil)
	h.nextRequest()
	h.setReply(func(string) string {
		return commentsReply(extmsg.SessionEdit, session, " · edit session "+session+" "+extmsg.PhraseStillUsers+": answer first; stage a change only when the user asks for one or you see one is needed after answering — your first edit sends it back to editing; then end it again: run: ntee --msg --msg-edit-session "+session+" end")
	})
	result := h.call(3, toolWait, nil)
	h.nextRequest()
	if text := result.Content[0].Text; result.IsError || !strings.Contains(text, "still the user's to decide") || !strings.Contains(text, "Stage a change only when the user asks for one") || !strings.Contains(text, "With no change, just answer") {
		t.Fatalf("the agent hears it answers first and edits only when needed: %s", text)
	}
	h.setReply(func(string) string { return "ok replaced a.go L1 · edit 2 · 1 file staged" })
	h.call(4, toolReplace, map[string]any{"path": "a.go", "old_text": "x", "new_text": "y"})
	if got := h.nextRequest(); !strings.HasPrefix(got, "replace --edit-session="+session+" ") {
		t.Fatalf("the follow-up goes to the reopened session: %q", got)
	}
}

func TestCommentHintsAreInToolTerms(t *testing.T) {
	reply := "ok waiting — edit session e1 is back to editing for the user's comments: answer each: run: " +
		extmsg.CommentReplyHint(extmsg.SessionEdit, "e1") + "; stage any follow-ups in it, then end it again: run: ntee --msg --msg-edit-session e1 end"
	if got := forTools(reply); !strings.Contains(got, "answer each: call comment_reply (comment, text)") || !strings.Contains(got, "end it again: call edit_end") || strings.Contains(got, "ntee --msg") {
		t.Fatalf("forTools(%q) = %q", reply, got)
	}
}
