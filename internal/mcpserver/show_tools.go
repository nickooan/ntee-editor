package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nickooan/ntee-editor/internal/extmsg"
)

// The show tools put code in front of the user without changing it: one
// place with a note (show_code), or a walkthrough — a live review session
// the agent adds stops to, each a file with a note on a line, which the
// editor's auto-drive follows.
const (
	toolShow            = "show_code"
	toolWalkthrough     = "walkthrough_step"
	toolWalkthroughEnd  = "walkthrough_end"
	toolWalkthroughWait = "walkthrough_wait"
	// toolCommentReply answers a comment the user left in a review (a
	// walkthrough's or an edit session's): no session, the id names it.
	toolCommentReply = "comment_reply"
)

func isShowTool(name string) bool {
	switch name {
	case toolShow, toolWalkthrough, toolWalkthroughEnd, toolWalkthroughWait, toolCommentReply:
		return true
	}
	return false
}

func showNeedsPath(name string) bool {
	return name == toolShow || name == toolWalkthrough
}

// walkthroughFor is the walkthrough a call goes to: a step continues the
// current one or starts the next; end continues the current one; wait
// takes the current one, else the one that ended last.
func (tools *editTools) walkthroughFor(name string) (string, error) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	switch name {
	case toolWalkthrough:
		if tools.walkthrough == "" {
			tools.walkthroughCount++
			tools.walkthrough = tools.prefix + "-walk-" + strconv.Itoa(tools.walkthroughCount)
		}
		return tools.walkthrough, nil
	case toolWalkthroughEnd:
		if tools.walkthrough == "" {
			return "", fmt.Errorf("no walkthrough to end — send its stops with %s first", toolWalkthrough)
		}
		return tools.walkthrough, nil
	}
	if walkthrough := tools.walkthrough; walkthrough != "" {
		return walkthrough, nil
	}
	if tools.lastWalkthrough != "" {
		return tools.lastWalkthrough, nil
	}
	return "", fmt.Errorf("no walkthrough to wait on — send stops with %s and call %s first", toolWalkthrough, toolWalkthroughEnd)
}

// walkthroughEnded notes the agent's end: wait now defaults to it, but it
// stays the current walkthrough while the user has it open.
func (tools *editTools) walkthroughEnded(walkthrough string) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	tools.lastWalkthrough = walkthrough
}

// walkthroughOver lets the walkthrough go: the user finished or closed it,
// so the next step starts a new one.
func (tools *editTools) walkthroughOver(walkthrough string) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if tools.walkthrough == walkthrough {
		tools.walkthrough = ""
	}
	tools.lastWalkthrough = walkthrough
}

// checkShowArguments refuses a call the editor would refuse, before
// anything is sent.
func checkShowArguments(name string, arguments toolArguments) error {
	if showNeedsPath(name) && strings.TrimSpace(arguments.Path) == "" {
		return fmt.Errorf("%s needs path: the file, relative to working_dir or absolute", name)
	}
	switch {
	case arguments.Line < 0:
		return errors.New("line starts at 1")
	case name == toolShow && arguments.Line == 0:
		return fmt.Errorf("%s needs line: the line to show (and to put the note beside)", name)
	case len(arguments.Note) > extmsg.MaxLineNoteBytes:
		return fmt.Errorf("note is too long (max %d KiB) — keep it to a few short lines, and split a long story across stops", extmsg.MaxLineNoteBytes>>10)
	case strings.ContainsAny(arguments.Base, " \t\n"):
		return errors.New("base is one revision (a commit, tag or branch), without spaces")
	case arguments.Base != "" && name != toolWalkthrough:
		return fmt.Errorf("%s takes no base — only the first %s does", name, toolWalkthrough)
	case arguments.TimeoutSeconds > maxWaitSeconds:
		return fmt.Errorf("timeout_seconds is at most %d", maxWaitSeconds)
	}
	return nil
}

// callShow sends a show tool's request: show_code opens the file at its
// line with the note; a walkthrough step reviews one file in the
// walkthrough's live review session, the note on its line.
func (tools *editTools) callShow(ctx context.Context, name string, arguments toolArguments) toolResult {
	if name == toolCommentReply {
		return tools.callCommentReply(ctx, arguments)
	}
	if err := checkShowArguments(name, arguments); err != nil {
		return textResult(err.Error()+" — nothing was sent", true)
	}
	var paths []string
	if showNeedsPath(name) {
		target := tools.resolve(arguments.Path)
		if arguments.Line > 0 {
			target += "#L" + strconv.Itoa(arguments.Line)
		}
		paths = []string{target}
	}
	socketPath, err := tools.config.FindSocket(paths)
	if err != nil {
		return textResult(noShowEditorText(err), true)
	}
	if name == toolShow {
		request := extmsg.WithRexAgent(extmsg.BuildRequest(extmsg.CommandOpen, "", "", paths, arguments.Note), tools.rexAgent())
		line, _, _, err := extmsg.SendEdit(ctx, socketPath, extmsg.CommandOpen, request, tools.config.RequestTimeout)
		if err != nil {
			return textResult("cannot reach the editor: "+err.Error(), true)
		}
		return textResult(showCodeText(line), extmsg.IsErrorReply(line))
	}

	walkthrough, err := tools.walkthroughFor(name)
	if err != nil {
		return textResult(err.Error(), true)
	}
	option := extmsg.SessionReview.Option() + walkthrough
	command, request, timeout := "", "", tools.config.RequestTimeout
	switch name {
	case toolWalkthrough:
		command = extmsg.CommandReview
		request = extmsg.WithRexAgent(extmsg.BuildRequest(extmsg.CommandReview, arguments.Base, option, paths, arguments.Note), tools.rexAgent())
	case toolWalkthroughEnd:
		command, request = extmsg.CommandEnd, extmsg.BuildRequest(extmsg.CommandEnd, "", option, nil, "")
	case toolWalkthroughWait:
		seconds := arguments.TimeoutSeconds
		if seconds <= 0 {
			seconds = defaultWaitSeconds
		}
		budget := time.Duration(min(seconds, maxWaitSeconds)) * time.Second
		command, timeout = extmsg.CommandWait, budget+waitReplyMargin
		request = extmsg.BuildRequest(extmsg.CommandWait, "", option+" "+extmsg.WaitOption+budget.String(), nil, "")
	}
	line, _, _, err := extmsg.SendEdit(ctx, socketPath, command, request, timeout)
	switch {
	case err != nil && name == toolWalkthroughWait && os.IsTimeout(err):
		return textResult(walkthroughWaitingText(walkthrough), false)
	case err != nil:
		return textResult("cannot reach the editor: "+err.Error()+walkthroughTag(walkthrough), true)
	}
	switch {
	case extmsg.IsEndedReply(line):
		tools.walkthroughOver(walkthrough)
		return textResult(forShowTools(line)+" — the user closed the walkthrough: stop sending stops (a new "+toolWalkthrough+" starts a new walkthrough, only if they ask)"+walkthroughTag(walkthrough), false)
	case name == toolWalkthroughEnd && !extmsg.IsErrorReply(line):
		// The user still has it open: a later stop joins it (the editor
		// takes steps again), until they finish or close it.
		tools.walkthroughEnded(walkthrough)
		return textResult(forShowTools(line)+" — call "+toolWalkthroughWait+" to hear when the user is done, if you need to; while they have it open, a further "+toolWalkthrough+" still adds to this walkthrough (then call "+toolWalkthroughEnd+" again)"+walkthroughTag(walkthrough), false)
	case name == toolWalkthroughWait && (strings.HasPrefix(line, "ok waiting") || strings.HasPrefix(line, "waiting")):
		return textResult(walkthroughWaitingText(walkthrough), false)
	case name == toolWalkthroughWait && strings.HasPrefix(line, "ok finished"):
		tools.walkthroughOver(walkthrough)
	case name == toolWalkthroughWait && strings.Contains(line, extmsg.PhraseUserBack):
		return textResult(userBackText("walkthrough "+walkthrough, toolWalkthroughWait)+walkthroughTag(walkthrough), false)
	case name == toolWalkthroughWait && extmsg.IsCommentsReply(line):
		// A comment is no end: the walkthrough goes on.
		return textResult(commentsText(line, toolWalkthroughWait)+walkthroughTag(walkthrough), false)
	}
	return textResult(forShowTools(line)+walkthroughTag(walkthrough), extmsg.IsErrorReply(line))
}

func walkthroughTag(walkthrough string) string {
	return "\nwalkthrough: " + walkthrough
}

func walkthroughWaitingText(walkthrough string) string {
	return "still waiting — the user is still going through walkthrough " + walkthrough + "; call " + toolWalkthroughWait + " again" + walkthroughTag(walkthrough)
}

// showCodeText is show_code's reply: shown, or waiting for the user (who was
// busy and is asked first), in plain terms.
func showCodeText(line string) string {
	if strings.HasPrefix(line, "waiting") {
		return "the user was busy, so the editor asks them first — it shows the code once they accept; carry on"
	}
	return forShowTools(line)
}

func noShowEditorText(err error) string {
	if errors.Is(err, extmsg.ErrNoEditor) {
		return "no ntee editor is open on this project — nothing was shown; show the code in your reply instead (file:line and a short excerpt)"
	}
	return "cannot find the ntee editor (" + err.Error() + ") — nothing was shown; show the code in your reply instead"
}

var (
	cliSessionWaitHint = regexp.MustCompile(`run: ntee --msg --msg-review-session \S+ wait`)
	cliSessionEndHint  = regexp.MustCompile(`end it first: ntee --msg --msg-\S+ \S+ end`)
)

// showHintsForTools rewrites the editor's ntee --msg hints for the show
// tools.
var showHintsForTools = strings.NewReplacer(
	"leave --msg-base off after the first file", "leave base off after the first "+toolWalkthrough,
	"send its reviews with --msg-review-session", "send its stops with "+toolWalkthrough,
)

func forShowTools(reply string) string {
	reply = cliSessionWaitHint.ReplaceAllString(reply, "call "+toolWalkthroughWait)
	reply = cliSessionEndHint.ReplaceAllString(reply, "end it first (the user or the agent running it must end it)")
	return showHintsForTools.Replace(reply)
}

// callCommentReply sends the agent's answer on a user's comment; the
// editor finds the thread by its id.
func (tools *editTools) callCommentReply(ctx context.Context, arguments toolArguments) toolResult {
	text := strings.TrimSpace(arguments.Text)
	switch {
	case !extmsg.IsCommentID(arguments.Comment):
		return textResult("comment is the id the comment came with (such as c3) — nothing was sent", true)
	case text == "":
		return textResult("text is your answer — nothing was sent", true)
	case len(text) > extmsg.MaxCommentReplyBytes:
		return textResult(fmt.Sprintf("text is too long (max %d KiB) — answer in a few short lines, and continue in your terminal for more; nothing was sent", extmsg.MaxCommentReplyBytes>>10), true)
	}
	socketPath, err := tools.config.FindSocket(nil)
	if err != nil {
		return textResult(noShowEditorText(err), true)
	}
	request := extmsg.BuildRequest(extmsg.CommandReply, arguments.Comment, "", nil, text)
	if arguments.BackToAgent {
		request = extmsg.WithBackToAgent(request)
	}
	line, _, _, err := extmsg.SendEdit(ctx, socketPath, extmsg.CommandReply, request, tools.config.RequestTimeout)
	if err != nil {
		return textResult("cannot reach the editor: "+err.Error(), true)
	}
	return textResult(forShowTools(forTools(line)), extmsg.IsErrorReply(line))
}

// commentsText is a wait's answer carrying the user's comments, in tool
// terms: the comments as the editor wrote them, then how to answer.
func commentsText(line, waitTool string) string {
	header, body, _ := strings.Cut(line, "\n")
	count, _, _ := strings.Cut(strings.TrimPrefix(header, "ok comments — "), " from the user")
	text := "the user left " + count + " in the editor, on the code they were reviewing:\n" + body + "\n\n" +
		"Answer each with " + toolCommentReply + " (comment id, text): a few short, clear lines (ideally 1–4, at most 2 KiB), read in a small box beside the code; the user may keep chatting, so stay brief. " +
		"For a longer explanation, say so in one line and continue in your terminal. " +
		"If you change the commented lines, answer first saying what you changed and why: the comment then shows as outdated."
	switch {
	case strings.Contains(header, extmsg.PhraseStillUsers):
		text += "\nThe edit session is still the user's to decide (they may apply or discard it). Answer first. Stage a change only when the user asks for one, or you see one is needed after answering: your first " + toolReplace + "/" + toolWrite + " (read_file first) sends the session back to editing — then call " + toolEnd + ", check it again, and " + waitTool + ". With no change, just answer and call " + waitTool + " again."
	case strings.Contains(header, "is open for edits"):
		text += "\nThe edit session is open for edits: stage any follow-ups as usual, then " + toolEnd + " and " + waitTool + "."
	default:
		text += "\nThen call " + waitTool + " again."
	}
	if more := strings.Index(header, " more on the next wait"); more >= 0 {
		text += " More comments are queued: " + waitTool + " brings them."
	}
	return text
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}
