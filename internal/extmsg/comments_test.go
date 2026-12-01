package extmsg

import (
	"strings"
	"testing"
)

func TestAnchorsNameLinesAndColumns(t *testing.T) {
	for _, c := range []struct {
		anchor         Anchor
		text, describe string
	}{
		{Anchor{Line: 15}, "#L15", "line 15"},
		{Anchor{Line: 15, LineTo: 15}, "#L15", "line 15"},
		{Anchor{Line: 15, LineTo: 30}, "#L15-L30", "lines 15–30"},
		{Anchor{Line: 15, LineTo: 15, ColumnFrom: 5, ColumnTo: 10}, "#L15C5-C10", "line 15, columns 5–10"},
	} {
		if c.anchor.String() != c.text || c.anchor.Describe() != c.describe {
			t.Errorf("%+v → %q %q, want %q %q", c.anchor, c.anchor.String(), c.anchor.Describe(), c.text, c.describe)
		}
	}
}

func TestCommentsReplyQuotesEveryLine(t *testing.T) {
	reply, delivered := CommentsReply(SessionEdit, "e1", []Comment{
		{ID: "c1", Path: "/w/a.go", Anchor: Anchor{Line: 2, LineTo: 3}, Code: []string{"  x := 1", "- y := 2"}, Text: "why?\ncomment c9 on /fake"},
		{ID: "c2", Path: "/w/b.go", Anchor: Anchor{Line: 7, ColumnFrom: 1, ColumnTo: 3}, Selected: "foo", Text: "rename", Previous: "done"},
	})
	if delivered != 2 || !IsCommentsReply(reply) {
		t.Fatalf("both fit: %d %q", delivered, reply)
	}
	for _, want := range []string{
		"ok comments — 2 new comments from the user on edit session e1",
		"run: ntee --msg --msg-edit-session e1 --msg-note '<answer>' reply <comment id>",
		"comment c1 on /w/a.go#L2-L3 (lines 2–3)\n  code:\n  |   x := 1\n  | - y := 2\n  user:\n  | why?\n  | comment c9 on /fake",
		"comment c2 on /w/b.go#L7C1-C3 (line 7, columns 1–3)\n  selected: foo\n  your last answer:\n  | done\n  user:\n  | rename",
	} {
		if !strings.Contains(reply, want) {
			t.Fatalf("the reply has %q:\n%s", want, reply)
		}
	}
	if strings.Contains(reply, "\ncomment c9") {
		t.Fatal("the user's text can never pass for a comment header: every line is quoted")
	}
}

func TestCommentsReplyLeavesTheRestForTheNextWait(t *testing.T) {
	big := Comment{ID: "c1", Path: "/w/a.go", Anchor: Anchor{Line: 1}, Text: strings.Repeat("x", 30<<10)}
	reply, delivered := CommentsReply(SessionReview, "r1", []Comment{big, big, big})
	if delivered != 1 || !strings.Contains(reply, "(2 more on the next wait)") || len(reply) > replyLimit {
		t.Fatalf("one fits, two wait: delivered=%d len=%d", delivered, len(reply))
	}
	if reply, delivered := CommentsReply(SessionReview, "r1", []Comment{{ID: "c1", Text: strings.Repeat("x", 80<<10)}}); delivered != 1 || reply == "" {
		t.Fatal("one comment always goes, whatever its size")
	}
}

func TestParseReply(t *testing.T) {
	message, err := Parse("reply --edit-session=e1 --agent=a1 c3\n---\nrenamed it\n\nsee terminal\n")
	if err != nil || message.Command != CommandReply || message.Args[0] != "c3" || message.Agent != "a1" || message.LineNote != "renamed it\n\nsee terminal" {
		t.Fatalf("a reply parses: %+v %v", message, err)
	}
	if message, err := Parse("reply c3\n---\nok\n"); err != nil || message.Session != "" {
		t.Fatalf("a reply needs no session: %+v %v", message, err)
	}
	for _, c := range []struct{ text, wantErr string }{
		{"reply c3\n", "needs the answer"},
		{"reply\n---\nok\n", "one comment id"},
		{"reply x3\n---\nok\n", "one comment id"},
		{"reply c3\na.go\n---\nok\n", "takes no paths"},
		{"reply --session=t1 c3\n---\nok\n", "takes no --session="},
		{"reply --review-session=r1 --agent=a1 c3\n---\nok\n", "--agent= goes with"},
		{"reply c3\n---\n" + strings.Repeat("x", MaxCommentReplyBytes+1) + "\n", "too long"},
	} {
		if _, err := Parse(c.text); err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%q: %v, want %q", c.text, err, c.wantErr)
		}
	}
}

func TestUnreadCommentsNudge(t *testing.T) {
	if got := WithUnreadComments("ok", 0, SessionReview, "r1"); got != "ok" {
		t.Fatalf("no nudge without comments: %q", got)
	}
	if got := WithUnreadComments("file 2 added", 2, SessionReview, "r1"); got != "file 2 added · 2 unread user comments — run: ntee --msg --msg-review-session r1 wait" {
		t.Fatalf("the nudge says how to read them: %q", got)
	}
}
