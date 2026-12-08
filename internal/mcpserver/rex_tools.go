package mcpserver

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/nickooan/ntee-editor/internal/extmsg"
)

// toolRecallUser exists only under Rex: it brings the user from the
// editor's tab back to the agent's.
const toolRecallUser = "recall_user"

// rexToolDefinitions are the tools listed only when ntee --mcp runs in Rex.
var rexToolDefinitions = []toolDefinition{
	{
		Name:  toolRecallUser,
		Title: "Bring the user back to your tab",
		Description: "Bring the user from the editor back to your Rex tab, saying why in one short line. The editor counts down a few seconds and the user may choose to stay; the reply says which. " +
			"Call it when you need the user in your terminal — above all after they rejected an edit to a file outside the project that your task cannot go on without; then explain in your terminal.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"reason": map[string]any{"type": "string", "description": "One short line the user sees first, e.g. 'the settings edit you rejected is needed to finish the hook — let's talk here'."},
			},
			"additionalProperties": false,
		},
	},
}

// callRecallUser asks the editor to count the user back to this agent's
// tab. With no editor to ask, or one that cannot reach the tab, this
// process jumps the user itself.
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
	case strings.Contains(line, extmsg.PhraseRecallBusy):
		return textResult(strings.TrimPrefix(line, "ok ")+" — they may not come at once; carry on in your terminal", false)
	case strings.Contains(line, extmsg.PhraseRecallStayed):
		return textResult(strings.TrimPrefix(line, "ok "), false)
	case strings.Contains(line, extmsg.PhraseRecallJumped):
		return textResult(strings.TrimPrefix(line, "ok ")+" — explain in your terminal what you need", false)
	}
	return textResult("the editor shows the user your request to come back — carry on in your terminal", false)
}

func (tools *editTools) focusOwnTab(ctx context.Context, why string) toolResult {
	if err := tools.config.RexEnv.Focus(ctx, tools.config.RexEnv.Location); err != nil {
		return textResult(why+"; could not jump the user to your Rex tab either: "+err.Error()+" — tell the user to switch to your terminal", true)
	}
	return textResult(why+"; "+extmsg.PhraseRecallJumped+" to your Rex tab directly — explain in your terminal what you need", false)
}
