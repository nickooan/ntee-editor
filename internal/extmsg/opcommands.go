package extmsg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// CommandOpCommand manages the user's global Ctrl+R op-commands:
	// "opcmd list", or "opcmd create|update|delete" with a JSON payload.
	CommandOpCommand = "opcmd"

	OpCommandActionList   = "list"
	OpCommandActionCreate = "create"
	OpCommandActionUpdate = "update"
	OpCommandActionDelete = "delete"
)

// OpCommandEntry is one saved Ctrl+R op-command returned by "opcmd list".
type OpCommandEntry struct {
	Name      string    `json:"name"`
	FileTypes string    `json:"fileTypes"`
	Command   string    `json:"command"`
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
}

// OpCommandPayload is the JSON payload carried by opcmd create, update and
// delete requests. Pointer fields distinguish an omitted update field (keep
// existing value) from an explicit one (such as clearing fileTypes to "*").
type OpCommandPayload struct {
	TargetName      string  `json:"targetName,omitempty"`
	TargetFileTypes string  `json:"targetFileTypes,omitempty"`
	Name            *string `json:"name,omitempty"`
	FileTypes       *string `json:"fileTypes,omitempty"`
	Command         *string `json:"command,omitempty"`
}

// EncodeOpCommandPayload encodes an opcmd mutation payload as JSON.
func EncodeOpCommandPayload(payload OpCommandPayload) string {
	data, _ := json.Marshal(payload) // a struct of strings and *string always marshals
	return string(data)
}

// DecodeOpCommandPayload parses and checks an opcmd payload for its action.
func DecodeOpCommandPayload(action, text string) (OpCommandPayload, error) {
	var payload OpCommandPayload
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		return payload, errors.New("bad opcmd payload: " + err.Error())
	}
	switch action {
	case OpCommandActionCreate:
		if payload.Name == nil || strings.TrimSpace(*payload.Name) == "" {
			return payload, errors.New("opcmd create needs name")
		}
		if payload.Command == nil || strings.TrimSpace(*payload.Command) == "" {
			return payload, errors.New("opcmd create needs command")
		}
	case OpCommandActionUpdate:
		if strings.TrimSpace(payload.TargetName) == "" {
			return payload, errors.New("opcmd update needs targetName")
		}
		if payload.Name == nil && payload.FileTypes == nil && payload.Command == nil {
			return payload, errors.New("opcmd update needs at least one of name, fileTypes or command")
		}
	case OpCommandActionDelete:
		if payload.Name == nil || strings.TrimSpace(*payload.Name) == "" {
			return payload, errors.New("opcmd delete needs name")
		}
	default:
		return payload, fmt.Errorf("opcmd %s takes no payload", action)
	}
	return payload, nil
}

// OpCommandRequest builds the wire text for an opcmd request.
func OpCommandRequest(action string, payload *OpCommandPayload) (string, error) {
	var request string
	switch action {
	case OpCommandActionList:
		if payload != nil {
			return "", errors.New("opcmd list takes no payload")
		}
		request = CommandOpCommand + " " + OpCommandActionList + "\n"
	case OpCommandActionCreate, OpCommandActionUpdate, OpCommandActionDelete:
		if payload == nil {
			return "", errors.New("opcmd " + action + " needs a payload")
		}
		request = CommandOpCommand + " " + action + "\n" + LineNoteSeparator + "\n" + EncodeOpCommandPayload(*payload)
	default:
		return "", fmt.Errorf("unknown opcmd action %q — use %s, %s, %s or %s",
			action, OpCommandActionList, OpCommandActionCreate, OpCommandActionUpdate, OpCommandActionDelete)
	}
	if len(request) > MaxMessageBytes {
		return "", fmt.Errorf("request is too large (%d bytes, max %d KiB)", len(request), MaxMessageBytes>>10)
	}
	return request, nil
}

// SendOpCommand sends one opcmd request to the running editor. List reads a
// body reply; mutations read a single reply line. Cancelling ctx closes the
// connection so a waiting confirmation prompt stops at once.
func SendOpCommand(ctx context.Context, socketPath, action, request string, timeout time.Duration) (line, body string, hasBody bool, err error) {
	if action == OpCommandActionList {
		reply, err := exchange(ctx, socketPath, request, timeout, MaxBodyBytes+bodyHeaderBytes)
		if err != nil {
			return "", "", false, err
		}
		line, body, hasBody = SplitBodyReply(string(reply))
		return line, body, hasBody, nil
	}
	reply, err := exchange(ctx, socketPath, request, timeout, replyLimit)
	if err != nil {
		return "", "", false, err
	}
	return trimReply(reply), "", false, nil
}
