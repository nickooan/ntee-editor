package extmsg

import (
	"errors"
	"net/url"
	"strings"

	"github.com/nickooan/ntee-editor/internal/rexterm"
)

// RexTarget is the agent's Rex terminal identity carried on a session-starting
// request when terminal tab jumping is enabled.
type RexTarget struct {
	Block   string
	Session string
	Server  string
}

const (
	rexEditorMarker = " · rex editor: "
	rexJumpMarker   = " · rex jump to editor: "
)

// EncodeRexTarget encodes target as a single whitespace-free URL query value
// suitable for RexTargetOption.
func EncodeRexTarget(target RexTarget) string {
	values := url.Values{}
	if target.Block != "" {
		values.Set("block", target.Block)
	}
	if target.Session != "" {
		values.Set("session", target.Session)
	}
	if target.Server != "" {
		values.Set("server", target.Server)
	}
	return values.Encode()
}

// DecodeRexTarget parses and validates a RexTargetOption value.
func DecodeRexTarget(raw string) (RexTarget, error) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return RexTarget{}, errors.New("malformed rex target")
	}
	target := RexTarget{
		Block:   strings.TrimSpace(values.Get("block")),
		Session: strings.TrimSpace(values.Get("session")),
		Server:  strings.TrimSpace(values.Get("server")),
	}
	if !rexterm.ValidateID(target.Block) {
		return RexTarget{}, errors.New("rex target needs a valid block id")
	}
	if target.Session != "" && !rexterm.ValidateID(target.Session) {
		return RexTarget{}, errors.New("rex target has an invalid session id")
	}
	if target.Server != "" && !rexterm.ValidateServer(target.Server) {
		return RexTarget{}, errors.New("rex target has an invalid server")
	}
	return target, nil
}

// WithRexTarget adds RexTargetOption to a request's first line. A nil target
// or empty block leaves the request unchanged.
func WithRexTarget(request string, target *RexTarget) string {
	if target == nil || target.Block == "" {
		return request
	}
	first, rest, hasNewline := strings.Cut(request, "\n")
	updated := first + " " + RexTargetOption + EncodeRexTarget(*target)
	if hasNewline {
		return updated + "\n" + rest
	}
	return updated
}

// WithBackToAgent adds BackToAgentOption to a reply request's first line.
func WithBackToAgent(request string) string {
	first, rest, hasNewline := strings.Cut(request, "\n")
	updated := first + " " + BackToAgentOption
	if hasNewline {
		return updated + "\n" + rest
	}
	return updated
}

// InfoRequest is the lightweight capability probe sent by ntee --mcp.
func InfoRequest() string {
	return CommandInfo + "\n"
}

// InfoReply formats the editor's answer to an info probe. When includeIDs is
// false (for example, external messages disabled), only the terminal type is
// reported.
func InfoReply(rexDetected, includeIDs bool, location rexterm.Location) string {
	if !rexDetected {
		return OkReply("terminal=other")
	}
	detail := "terminal=rex"
	if includeIDs && location.Block != "" {
		detail += " block=" + location.Block
		if location.Session != "" {
			detail += " session=" + location.Session
		}
		if location.Server != "" {
			detail += " server=" + url.QueryEscape(location.Server)
		}
	}
	return OkReply(detail)
}

// ParseInfoReply reads an editor's info reply and reports whether the editor
// is running under Rex terminal.
func ParseInfoReply(line string) (rexDetected bool, ok bool) {
	rest, isOK := strings.CutPrefix(strings.TrimSpace(line), "ok ")
	if !isOK {
		return false, false
	}
	for _, field := range strings.Fields(rest) {
		if value, found := strings.CutPrefix(field, "terminal="); found {
			return value == "rex", true
		}
	}
	return false, false
}

// WithRexEditorIdentity appends the editor's own Rex block and session IDs to
// a session-creation reply.
func WithRexEditorIdentity(text, session, block string) string {
	if block == "" || session == "" {
		return text
	}
	return text + rexEditorMarker + "block=" + block + " session=" + session
}

// RexEditorIn extracts the editor's Rex session and block IDs added by
// WithRexEditorIdentity.
func RexEditorIn(line string) (session, block string, found bool) {
	_, rest, has := strings.Cut(line, rexEditorMarker)
	if !has {
		return "", "", false
	}
	segment, _, _ := strings.Cut(rest, " · ")
	for _, field := range strings.Fields(segment) {
		switch {
		case strings.HasPrefix(field, "block="):
			block = strings.TrimPrefix(field, "block=")
		case strings.HasPrefix(field, "session="):
			session = strings.TrimPrefix(field, "session=")
		}
	}
	return session, block, block != "" && session != ""
}

// WithRexJumpToEditor appends the exact Rex CLI focus command the agent should
// run to jump the user to the editor's tab.
func WithRexJumpToEditor(text, focusCommand string) string {
	if focusCommand == "" {
		return text
	}
	return text + rexJumpMarker + focusCommand
}

// RexJumpIn extracts the Rex CLI jump command added by WithRexJumpToEditor.
func RexJumpIn(line string) (command string, found bool) {
	_, rest, has := strings.Cut(line, rexJumpMarker)
	if !has {
		return "", false
	}
	segment, _, _ := strings.Cut(rest, " · ")
	segment = strings.TrimSpace(segment)
	return segment, segment != ""
}
