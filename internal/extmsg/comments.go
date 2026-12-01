package extmsg

import (
	"regexp"
	"strconv"
	"strings"
)

// CommandReply is an agent's answer on a user's review comment: one
// comment id argument, the answer after the separator line.
const CommandReply = "reply"

const (
	// MaxCommentBytes caps one comment the user writes.
	MaxCommentBytes = 2 << 10
	// MaxCommentReplyBytes caps one answer an agent sends: a chat beside
	// the code, never a long text — more belongs in its terminal.
	MaxCommentReplyBytes = 2 << 10
	// maxCommentsReplyBytes keeps a comments reply well under the one-line
	// reply cap a sender reads (replyLimit); comments past it wait for the
	// next wait.
	maxCommentsReplyBytes = 48 << 10
	// maxCommentCodeLines and maxCommentCodeRunes cap the code a comment
	// quotes, so one wide selection cannot crowd out the rest.
	maxCommentCodeLines = 40
	maxCommentCodeRunes = 240
)

var commentIDPattern = regexp.MustCompile(`^c[0-9]{1,9}$`)

// IsCommentID reports whether text is a comment id as the editor gives
// them ("c" and a number).
func IsCommentID(text string) bool { return commentIDPattern.MatchString(text) }

// Anchor is where a comment sits: 1-based lines, LineTo 0 for one line;
// a column span (1-based, inclusive) only on one line, 0 for whole lines.
type Anchor struct {
	Line, LineTo         int
	ColumnFrom, ColumnTo int
}

// String is the anchor as a path suffix: "#L15", "#L15-L30" or
// "#L15C5-C10".
func (anchor Anchor) String() string {
	text := "#L" + strconv.Itoa(anchor.Line)
	switch {
	case anchor.LineTo > anchor.Line:
		text += "-L" + strconv.Itoa(anchor.LineTo)
	case anchor.ColumnFrom > 0:
		text += "C" + strconv.Itoa(anchor.ColumnFrom) + "-C" + strconv.Itoa(anchor.ColumnTo)
	}
	return text
}

// Describe is the anchor in words: "line 15", "lines 15–30" or "line 15,
// columns 5–10".
func (anchor Anchor) Describe() string {
	switch {
	case anchor.LineTo > anchor.Line:
		return "lines " + strconv.Itoa(anchor.Line) + "–" + strconv.Itoa(anchor.LineTo)
	case anchor.ColumnFrom > 0:
		return "line " + strconv.Itoa(anchor.Line) + ", columns " + strconv.Itoa(anchor.ColumnFrom) + "–" + strconv.Itoa(anchor.ColumnTo)
	}
	return "line " + strconv.Itoa(anchor.Line)
}

// Comment is one user comment as an agent hears it.
type Comment struct {
	ID       string
	Path     string // absolute, so the agent needs no working directory
	Anchor   Anchor
	Code     []string // the commented lines as the review shows them; a removed line starts with "-"
	Selected string   // the selected text of a column span, "" for whole lines
	Text     string
	Previous string // a follow-up's thread: the agent's last answer, "" for a new thread
}

// commentsPrefix starts the reply a session's wait gets when the user
// left comments for its agent.
const commentsPrefix = "ok comments — "

// IsCommentsReply reports whether a reply carries user comments.
func IsCommentsReply(reply string) bool { return strings.HasPrefix(reply, commentsPrefix) }

// CommentReplyHint is how an agent answers a comment from the command line.
func CommentReplyHint(kind SessionKind, session string) string {
	return "ntee --msg " + kind.MsgFlag() + " " + session + " --msg-note '<answer>' reply <comment id>"
}

// CommentsReply is a session wait's answer carrying the user's comments,
// as many as fit; delivered says how many did (at least one). It spans
// several lines: every line of code and text is quoted with "| ", so
// nothing the user wrote can pass for the reply's own structure.
func CommentsReply(kind SessionKind, session string, comments []Comment) (reply string, delivered int) {
	var body strings.Builder
	for _, comment := range comments {
		block := commentBlock(comment)
		if delivered > 0 && body.Len()+len(block) > maxCommentsReplyBytes {
			break
		}
		body.WriteString(block)
		delivered++
	}
	header := commentsPrefix + strconv.Itoa(delivered) + " new " + pluralWord(delivered, "comment") + " from the user on " + kindName(kind) + " session " + session +
		" — answer each in a few short, clear lines (at most 2 KiB; for more, say so and continue in your terminal): run: " + CommentReplyHint(kind, session) +
		"; then wait again: run: ntee --msg " + kind.MsgFlag() + " " + session + " wait"
	if left := len(comments) - delivered; left > 0 {
		header += " (" + strconv.Itoa(left) + " more on the next wait)"
	}
	return header + "\n" + strings.TrimRight(body.String(), "\n"), delivered
}

func commentBlock(comment Comment) string {
	var block strings.Builder
	block.WriteString("comment " + comment.ID + " on " + comment.Path + comment.Anchor.String() + " (" + comment.Anchor.Describe() + ")\n")
	if len(comment.Code) > 0 {
		block.WriteString("  code:\n")
		for index, line := range comment.Code {
			if index == maxCommentCodeLines {
				block.WriteString("  | … " + strconv.Itoa(len(comment.Code)-index) + " more lines\n")
				break
			}
			block.WriteString("  | " + cutRunes(line, maxCommentCodeRunes) + "\n")
		}
	}
	if comment.Selected != "" {
		block.WriteString("  selected: " + cutRunes(comment.Selected, maxCommentCodeRunes) + "\n")
	}
	if comment.Previous != "" {
		block.WriteString("  your last answer:\n")
		writeQuoted(&block, comment.Previous)
	}
	block.WriteString("  user:\n")
	writeQuoted(&block, comment.Text)
	return block.String()
}

func writeQuoted(block *strings.Builder, text string) {
	for line := range strings.SplitSeq(strings.TrimRight(text, "\n"), "\n") {
		block.WriteString("  | " + line + "\n")
	}
}

// WithUnreadComments adds a nudge to an agent's reply: the user left
// comments the agent has not heard yet, which its next wait answers with.
func WithUnreadComments(text string, unread int, kind SessionKind, session string) string {
	if unread <= 0 {
		return text
	}
	return text + " · " + strconv.Itoa(unread) + " unread user " + pluralWord(unread, "comment") + " — run: ntee --msg " + kind.MsgFlag() + " " + session + " wait"
}

func kindName(kind SessionKind) string {
	switch kind {
	case SessionEdit:
		return "edit"
	case SessionDiff:
		return "diff"
	case SessionNote:
		return "note"
	}
	return "review"
}

func pluralWord(count int, word string) string {
	if count == 1 {
		return word
	}
	return word + "s"
}

func cutRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
