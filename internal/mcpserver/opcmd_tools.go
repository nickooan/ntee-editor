package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/opcmd"
)

const (
	toolOpCommandList   = "op_command_list"
	toolOpCommandCreate = "op_command_create"
	toolOpCommandUpdate = "op_command_update"
	toolOpCommandDelete = "op_command_delete"
)

func isOpCommandTool(name string) bool {
	switch name {
	case toolOpCommandList, toolOpCommandCreate, toolOpCommandUpdate, toolOpCommandDelete:
		return true
	}
	return false
}

func (tools *editTools) callOpCommand(ctx context.Context, name string, arguments toolArguments) toolResult {
	action, payload, err := buildOpCommandCall(name, arguments)
	if err != nil {
		return textResult(err.Error()+" — nothing was sent", true)
	}
	var socketPaths []string
	if workingDir := tools.currentWorkingDir(); workingDir != "" {
		socketPaths = []string{filepath.Join(workingDir, "_")}
	}
	socketPath, err := tools.config.FindSocket(socketPaths)
	if err != nil {
		return textResult(noOpCommandEditorText(err), true)
	}
	request, err := extmsg.OpCommandRequest(action, payload)
	if err != nil {
		return textResult(err.Error(), true)
	}
	timeout := tools.config.RequestTimeout
	if action != extmsg.OpCommandActionList {
		timeout = tools.config.OpCommandTimeout
	}
	line, body, hasBody, err := extmsg.SendOpCommand(ctx, socketPath, action, request, timeout)
	if err != nil {
		if errors.Is(err, extmsg.ErrNoReply) {
			return textResult("the ntee editor closed the connection before answering — check "+toolOpCommandList+" before retrying", true)
		}
		return textResult("could not reach the ntee editor: "+err.Error(), true)
	}
	if extmsg.IsErrorReply(line) {
		return textResult(strings.TrimPrefix(line, "error "), true)
	}
	if action == extmsg.OpCommandActionList {
		if !hasBody {
			return textResult("unexpected op-command list reply from editor: "+line, true)
		}
		return formatOpCommandListResult(body)
	}
	return textResult(strings.TrimPrefix(line, "ok "), false)
}

func buildOpCommandCall(toolName string, arguments toolArguments) (string, *extmsg.OpCommandPayload, error) {
	switch toolName {
	case toolOpCommandList:
		return extmsg.OpCommandActionList, nil, nil

	case toolOpCommandCreate:
		if arguments.Name == nil || strings.TrimSpace(*arguments.Name) == "" {
			return "", nil, fmt.Errorf("%s needs name", toolName)
		}
		if arguments.Command == nil || strings.TrimSpace(*arguments.Command) == "" {
			return "", nil, fmt.Errorf("%s needs command", toolName)
		}
		if err := checkOpCommandName(*arguments.Name); err != nil {
			return "", nil, err
		}
		if arguments.FileTypes != nil {
			if err := checkOpCommandFileTypes(*arguments.FileTypes); err != nil {
				return "", nil, err
			}
		}
		if err := checkOpCommandTemplate(*arguments.Command); err != nil {
			return "", nil, err
		}
		return extmsg.OpCommandActionCreate, &extmsg.OpCommandPayload{
			Name:      arguments.Name,
			FileTypes: arguments.FileTypes,
			Command:   arguments.Command,
		}, nil

	case toolOpCommandUpdate:
		if strings.TrimSpace(arguments.TargetName) == "" {
			return "", nil, fmt.Errorf("%s needs target_name", toolName)
		}
		if arguments.Name == nil && arguments.FileTypes == nil && arguments.Command == nil {
			return "", nil, fmt.Errorf("%s needs at least one of name, file_types or command", toolName)
		}
		if strings.TrimSpace(arguments.TargetFileTypes) != "" {
			if err := checkOpCommandFileTypes(arguments.TargetFileTypes); err != nil {
				return "", nil, fmt.Errorf("target_file_types: %w", err)
			}
		}
		if arguments.Name != nil {
			if err := checkOpCommandName(*arguments.Name); err != nil {
				return "", nil, err
			}
		}
		if arguments.FileTypes != nil {
			if err := checkOpCommandFileTypes(*arguments.FileTypes); err != nil {
				return "", nil, err
			}
		}
		if arguments.Command != nil {
			if err := checkOpCommandTemplate(*arguments.Command); err != nil {
				return "", nil, err
			}
		}
		return extmsg.OpCommandActionUpdate, &extmsg.OpCommandPayload{
			TargetName:      strings.TrimSpace(arguments.TargetName),
			TargetFileTypes: strings.TrimSpace(arguments.TargetFileTypes),
			Name:            arguments.Name,
			FileTypes:       arguments.FileTypes,
			Command:         arguments.Command,
		}, nil

	case toolOpCommandDelete:
		if arguments.Name == nil || strings.TrimSpace(*arguments.Name) == "" {
			return "", nil, fmt.Errorf("%s needs name", toolName)
		}
		if arguments.FileTypes != nil && strings.TrimSpace(*arguments.FileTypes) != "" {
			if err := checkOpCommandFileTypes(*arguments.FileTypes); err != nil {
				return "", nil, err
			}
		}
		return extmsg.OpCommandActionDelete, &extmsg.OpCommandPayload{
			Name:      arguments.Name,
			FileTypes: arguments.FileTypes,
		}, nil
	}
	return "", nil, fmt.Errorf("unknown op-command tool %q", toolName)
}

func checkOpCommandName(raw string) error {
	if strings.ContainsAny(raw, "\r\n") {
		return errors.New("name must be a single line")
	}
	name := strings.TrimSpace(raw)
	switch {
	case name == "":
		return errors.New("name is empty")
	case strings.ContainsAny(name, " \t"):
		return errors.New("name must not contain spaces")
	case strings.Contains(name, "@"):
		return errors.New("name must not contain @")
	}
	return nil
}

func checkOpCommandFileTypes(raw string) error {
	if strings.ContainsAny(raw, "\r\n") {
		return errors.New("file_types must be a single line")
	}
	_, err := opcmd.NormalizeFileTypes(raw)
	return err
}

func checkOpCommandTemplate(raw string) error {
	if strings.ContainsAny(raw, "\r\n") {
		return errors.New("command must be a single line — join steps with && or ;")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("command is empty")
	}
	_, err := opcmd.Parse(trimmed)
	return err
}

func formatOpCommandListResult(body string) toolResult {
	var entries []extmsg.OpCommandEntry
	if err := json.Unmarshal([]byte(body), &entries); err != nil {
		return textResult("cannot decode op-commands from editor: "+err.Error(), true)
	}
	if len(entries) == 0 {
		return textResult("0 global Ctrl+R op-commands saved (~/.ntee-editor/global/).", false)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%d global Ctrl+R op-commands (~/.ntee-editor/global/):\n", len(entries))
	for _, entry := range entries {
		fmt.Fprintf(&out, "- %s  [file_types: %s]  %s\n", entry.Name, entry.FileTypes, entry.Command)
	}
	return textResult(strings.TrimRight(out.String(), "\n"), false)
}

func noOpCommandEditorText(err error) string {
	if errors.Is(err, extmsg.ErrNoEditor) {
		return "no ntee editor is open on this project — open ntee on the folder (with Ctrl+T › external enabled) to manage Ctrl+R op-commands"
	}
	return "cannot find the ntee editor socket: " + err.Error()
}
