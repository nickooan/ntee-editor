package extmsg

import (
	"errors"
	"net/url"
	"strings"

	"github.com/nickooan/ntee-editor/internal/rexterm"
)

// RexAgent is the agent's Rex terminal tab, carried by RexAgentOption so the
// editor can jump the user back to it.
type RexAgent struct {
	Block  string
	Server string
}

const (
	rexFocusEditorMarker = " · rex focus editor="
	rexEditorTabMarker   = " · rex editor tab="
)

// EncodeRexAgent encodes agent as a single whitespace-free URL query value
// suitable for RexAgentOption.
func EncodeRexAgent(agent RexAgent) string {
	values := url.Values{}
	if agent.Block != "" {
		values.Set("block", agent.Block)
	}
	if agent.Server != "" {
		values.Set("server", agent.Server)
	}
	return values.Encode()
}

// DecodeRexAgent parses and validates a RexAgentOption value.
func DecodeRexAgent(raw string) (RexAgent, error) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return RexAgent{}, errors.New("malformed rex agent")
	}
	agent := RexAgent{
		Block:  strings.TrimSpace(values.Get("block")),
		Server: strings.TrimSpace(values.Get("server")),
	}
	if !rexterm.ValidateID(agent.Block) {
		return RexAgent{}, errors.New("rex agent needs a valid block id")
	}
	if agent.Server != "" && !rexterm.ValidateServer(agent.Server) {
		return RexAgent{}, errors.New("rex agent has an invalid server")
	}
	return agent, nil
}

// WithRexAgent adds RexAgentOption to a request's first line. A nil agent or
// empty block leaves the request unchanged.
func WithRexAgent(request string, agent *RexAgent) string {
	if agent == nil || agent.Block == "" {
		return request
	}
	return withFirstLineOption(request, RexAgentOption+EncodeRexAgent(*agent))
}

// RecallRequest asks the editor to bring the user back to the agent's Rex
// tab, saying why in reason ("" for none).
func RecallRequest(agent RexAgent, reason string) string {
	request := CommandRecall + "\n"
	if reason = strings.TrimSpace(reason); reason != "" {
		request += LineNoteSeparator + "\n" + reason + "\n"
	}
	return WithRexAgent(request, &agent)
}

// FocusEditorRequest asks the editor for its Rex tab, so the agent's
// ntee --mcp can take the user there; the reply carries the focus-editor
// marker. With a session (kind SessionEdit or SessionReview), the editor
// first checks it is still open, and answers "ended …" without the marker
// when it is not, so the user is not sent to a review that is gone.
func FocusEditorRequest(agent RexAgent, kind SessionKind, session string) string {
	request := CommandFocus
	if session != "" && kind.Option() != "" {
		request += " " + kind.Option() + session
	}
	return WithRexAgent(request+"\n", &agent)
}

// WithRexEditorTab appends the editor's Rex tab to a reply without asking
// for a jump, so the agent can take the user back to the editor later. An
// empty editorBlock leaves text unchanged.
func WithRexEditorTab(text, editorBlock string) string {
	if editorBlock == "" {
		return text
	}
	return text + rexEditorTabMarker + editorBlock
}

// RexEditorTabIn finds the marker added by WithRexEditorTab and returns the
// editor's block and the line without the marker.
func RexEditorTabIn(line string) (editorBlock, stripped string, found bool) {
	return cutBlockMarker(line, rexEditorTabMarker)
}

// WithBackToAgent adds BackToAgentOption to a reply request's first line.
func WithBackToAgent(request string) string {
	return withFirstLineOption(request, BackToAgentOption)
}

func withFirstLineOption(request, option string) string {
	first, rest, hasNewline := strings.Cut(request, "\n")
	updated := first + " " + option
	if hasNewline {
		return updated + "\n" + rest
	}
	return updated
}

// WithRexFocusEditor appends the marker asking ntee --mcp to jump the user to
// the editor's Rex tab now. An empty editorBlock leaves text unchanged.
func WithRexFocusEditor(text, editorBlock string) string {
	if editorBlock == "" {
		return text
	}
	return text + rexFocusEditorMarker + editorBlock
}

// RexFocusEditorIn finds the marker added by WithRexFocusEditor and returns
// the editor's block and the line without the marker.
func RexFocusEditorIn(line string) (editorBlock, stripped string, found bool) {
	return cutBlockMarker(line, rexFocusEditorMarker)
}

// cutBlockMarker finds marker followed by a Rex block id (up to a space or
// newline) and returns the block and the line without them; an invalid
// block is no marker.
func cutBlockMarker(line, marker string) (block, stripped string, found bool) {
	before, rest, has := strings.Cut(line, marker)
	if !has {
		return "", line, false
	}
	block, after := rest, ""
	if end := strings.IndexAny(rest, " \n"); end >= 0 {
		block, after = rest[:end], rest[end:]
	}
	if !rexterm.ValidateID(block) {
		return "", line, false
	}
	return block, before + after, true
}
