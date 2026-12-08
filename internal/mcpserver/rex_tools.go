package mcpserver

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/rexterm"
)

// The tools that exist only under Rex: recall_user brings the user from the
// editor's tab back to the agent's, focus_editor takes them to the editor.
const (
	toolRecallUser  = "recall_user"
	toolFocusEditor = "focus_editor"
)

// rexToolDefinitions are the tools listed only when ntee --mcp runs in Rex.
var rexToolDefinitions = []toolDefinition{
	{
		Name:  toolRecallUser,
		Title: "Bring the user back to your tab",
		Description: "Bring the user from the editor back to your Rex tab, saying why in one short line. The editor counts down a few seconds and the user may choose to stay; the reply says which. " +
			"Call it when you need the user in your terminal — above all after they rejected an edit to a file outside the project that your task cannot go on without; then explain in your terminal. " +
			"It ends nothing: an edit session or walkthrough stays open, so call edit_wait or walkthrough_wait again once you have explained.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"reason": map[string]any{"type": "string", "description": "One short line the user sees first, e.g. 'the settings edit you rejected is needed to finish the hook — let's talk here'."},
			},
			"additionalProperties": false,
		},
	},
	{
		Name:  toolFocusEditor,
		Title: "Take the user to the editor's tab",
		Description: "Jump the user from your Rex tab to the ntee editor's tab at once — when they ask to go back to the editor, or after you explained something in your terminal and they should carry on reviewing there. " +
			"Then wait as before (edit_wait or walkthrough_wait).",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
	},
}

// callRecallUser asks the editor to count the user back to this agent's
// tab. With no editor to ask, or one that cannot reach the tab, this
// process jumps the user itself. The reply names the editor's tab, and what
// stays open to wait on again.
func (tools *editTools) callRecallUser(ctx context.Context, arguments toolArguments) toolResult {
	if !tools.config.RexEnv.Detected {
		return textResult(toolRecallUser+" works only in a Rex tab — tell the user to switch to your terminal", true)
	}
	reason := strings.TrimSpace(arguments.Reason)
	if len(reason) > extmsg.MaxCommentReplyBytes || !utf8.ValidString(reason) {
		return textResult("reason is too long — keep it to one short line", true)
	}
	agent := tools.rexAgent()
	socketPath, err := tools.config.FindSocket(nil)
	if err != nil {
		return tools.focusOwnTab(ctx, "no ntee editor to ask")
	}
	line, _, _, err := extmsg.SendEdit(ctx, socketPath, extmsg.CommandRecall, extmsg.RecallRequest(*agent, reason), tools.config.RecallTimeout)
	switch {
	case err != nil:
		return tools.focusOwnTab(ctx, "the editor did not answer ("+err.Error()+")")
	case extmsg.IsErrorReply(line):
		return tools.focusOwnTab(ctx, strings.TrimPrefix(line, "error "))
	}
	if block, stripped, found := extmsg.RexEditorTabIn(line); found {
		tools.rememberEditorBlock(block)
		line = stripped
	}
	text := "the editor shows the user your request to come back — carry on in your terminal"
	switch {
	case strings.Contains(line, extmsg.PhraseRecallBusy):
		text = strings.TrimPrefix(line, "ok ") + " — they may not come at once; carry on in your terminal"
	case strings.Contains(line, extmsg.PhraseRecallStayed):
		text = strings.TrimPrefix(line, "ok ")
	case strings.Contains(line, extmsg.PhraseRecallJumped):
		text = strings.TrimPrefix(line, "ok ") + " — explain in your terminal what you need"
	}
	return textResult(text+tools.editorTabText()+tools.stillOpenText(), false)
}

// callFocusEditor takes the user to the editor's tab: the editor names it
// (its reply's focus marker makes call's jumpToEditorWhenAsked jump), else
// the tab its last reply named.
func (tools *editTools) callFocusEditor(ctx context.Context) toolResult {
	if !tools.config.RexEnv.Detected {
		return textResult(toolFocusEditor+" works only in a Rex tab — tell the user to switch to the editor", true)
	}
	socketPath, err := tools.config.FindSocket(nil)
	if err == nil {
		line, _, _, sendErr := extmsg.SendEdit(ctx, socketPath, extmsg.CommandFocus, extmsg.FocusEditorRequest(*tools.rexAgent()), tools.config.RequestTimeout)
		if sendErr == nil && !extmsg.IsErrorReply(line) {
			return textResult(tools.jumpToEditorWhenAsked(ctx, strings.TrimPrefix(line, "ok ")), false)
		}
		if sendErr == nil {
			err = errors.New(strings.TrimPrefix(line, "error "))
		} else {
			err = sendErr
		}
	}
	block := tools.rememberedEditorBlock()
	if block == "" {
		return textResult("cannot find the editor's Rex tab ("+err.Error()+") — tell the user to switch to it", true)
	}
	editor := rexterm.Location{Server: tools.config.RexEnv.Location.Server, Block: block}
	if focusErr := tools.config.RexEnv.Focus(ctx, editor); focusErr != nil {
		return textResult("could not jump the user to the editor's Rex tab ("+block+"): "+focusErr.Error()+" — tell the user to switch to it", true)
	}
	return textResult("jumped the user to the editor's Rex tab ("+block+", as the editor last named it)", false)
}

func (tools *editTools) focusOwnTab(ctx context.Context, why string) toolResult {
	if err := tools.config.RexEnv.Focus(ctx, tools.config.RexEnv.Location); err != nil {
		return textResult(why+"; could not jump the user to your Rex tab either: "+err.Error()+" — tell the user to switch to your terminal", true)
	}
	return textResult(why+"; "+extmsg.PhraseRecallJumped+" to your Rex tab directly — explain in your terminal what you need"+tools.editorTabText()+tools.stillOpenText(), false)
}

// userBackText is a wait answered because the user clicked the review's
// Back-to-agent link: they are in this agent's terminal now, and what they
// left stays open.
func userBackText(what, waitTool string) string {
	return extmsg.PhraseUserBack + ": the user clicked Back to agent in the editor's review and is in your terminal now. " +
		what + " stays open — do not end, discard or stop waiting because of it. Greet them and talk here (answer what they ask, or say what you need), " +
		"then call " + waitTool + " again; call " + toolFocusEditor + " when they should go back to the editor."
}

func (tools *editTools) editorTabText() string {
	if block := tools.rememberedEditorBlock(); block != "" {
		return "\neditor tab: " + block + " — call " + toolFocusEditor + " to take the user back to the editor"
	}
	return ""
}

// stillOpenText names what a recall left open for this agent to wait on
// again: the recall ends no session.
func (tools *editTools) stillOpenText() string {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	var open []string
	switch {
	case tools.current != "":
		open = append(open, "edit session "+tools.current+" is still yours to edit — stage more, then "+toolEnd)
	case tools.lastEnded != "":
		open = append(open, "edit session "+tools.lastEnded+" stays open in the editor — call "+toolWait+" again once you have explained here")
	}
	if tools.walkthrough != "" {
		open = append(open, "walkthrough "+tools.walkthrough+" stays open — call "+toolWalkthroughWait+" again once you have explained here")
	}
	if len(open) == 0 {
		return ""
	}
	return "\nThe recall ends nothing: " + strings.Join(open, "; ") + ". Do not end, discard or stop waiting because of it."
}
