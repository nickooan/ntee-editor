package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/opcmd"
	"github.com/nickooan/ntee-editor/internal/store"
)

// opCommandChange is a validated, ready-to-apply mutation on the global
// Ctrl+R op-command store.
type opCommandChange struct {
	Action      string // extmsg.OpCommandActionCreate | Update | Delete
	PreviousKey string
	Before      *store.OpCommand
	After       *store.OpCommand
}

// opCommandAsk is an agent's op-command mutation waiting for the user's allow
// or reject. decision is buffered so the UI never blocks when answering it.
type opCommandAsk struct {
	id       int64
	change   opCommandChange
	decision chan<- bool
}

// opCommandAskMsg asks the UI to show an op-command confirmation prompt.
type opCommandAskMsg struct {
	ask *opCommandAsk
}

// opCommandAskExpiredMsg tells the UI the agent stopped waiting for an ask.
type opCommandAskExpiredMsg struct {
	id int64
}

// opCommandsChangedMsg tells the UI an agent mutated the global op-commands
// store so the live Ctrl+R / Ctrl+T state reloads immediately.
type opCommandsChangedMsg struct {
	notice string
}

// WithOpCommands attaches the global op-command store that external opcmd
// requests read and mutate.
func (r *ExternalReceiver) WithOpCommands(commandStore store.OpCommandStore) *ExternalReceiver {
	if commandStore != nil {
		r.opCommands = commandStore
	}
	return r
}

// handleOpCommand serves "opcmd list|create|update|delete" on the socket
// goroutine: list reads directly; mutations validate against opcmd rules,
// optionally prompt the user per OpCommandPolicy, persist, and reload the UI.
func (r *ExternalReceiver) handleOpCommand(message extmsg.Message, settings store.ExternalSettings) string {
	if r.opCommands == nil {
		return extmsg.ErrorReply("this editor has no op-command store")
	}
	action := message.Args[0]
	if action == extmsg.OpCommandActionList {
		commands, err := r.opCommands.LoadOpCommands()
		if err != nil {
			return extmsg.ErrorReply("cannot read op-commands: " + err.Error())
		}
		entries := make([]extmsg.OpCommandEntry, 0, len(commands))
		for _, command := range commands {
			entries = append(entries, extmsg.OpCommandEntry{
				Name:      command.Name,
				FileTypes: command.FileTypes,
				Command:   command.Command,
				UpdatedAt: command.UpdatedAt,
			})
		}
		data, err := json.Marshal(entries)
		if err != nil {
			return extmsg.ErrorReply("cannot encode op-commands: " + err.Error())
		}
		return extmsg.BodyReply(string(data))
	}

	payload, err := extmsg.DecodeOpCommandPayload(action, message.Payload)
	if err != nil {
		return extmsg.ErrorReply(err.Error())
	}

	r.opCommandMu.Lock()
	existing, loadErr := r.opCommands.LoadOpCommands()
	var change opCommandChange
	var planErr error
	if loadErr == nil {
		change, planErr = planOpCommandChange(action, payload, existing)
	}
	r.opCommandMu.Unlock()
	if loadErr != nil {
		return extmsg.ErrorReply("cannot read op-commands: " + loadErr.Error())
	}
	if planErr != nil {
		return extmsg.ErrorReply(planErr.Error())
	}

	askedUser := settings.OpCommandPolicy != store.OpCommandPolicyAllow
	if askedUser {
		decision := r.askOpCommand(change)
		switch decision {
		case opCommandDecisionNoAnswer:
			return extmsg.ErrorReply(fmt.Sprintf("%s within %s on %s op-command %s — nothing was changed; ask the user in your terminal whether to try again",
				extmsg.PhraseOpCommandNoAnswer, r.opCommandConfirmWait.Round(time.Second), opCommandActionVerb(change.Action), formatOpCommandChangeTarget(change)))
		case opCommandDecisionRejected:
			return extmsg.ErrorReply(fmt.Sprintf("%s %s op-command %s — nothing was changed. Do not retry it. If your task cannot go on without it, stop and tell the user what you needed it for",
				extmsg.PhraseOpCommandRejected, opCommandActionVerb(change.Action), formatOpCommandChangeTarget(change)))
		}
	}

	// Re-validate and write under opCommandMu so a concurrent edit while the
	// prompt was open cannot overwrite unexpected state or introduce a clash.
	r.opCommandMu.Lock()
	writeErr := r.commitOpCommandChange(action, payload, change, askedUser)
	r.opCommandMu.Unlock()
	if writeErr != nil {
		return extmsg.ErrorReply(writeErr.Error())
	}

	notice := ""
	if !askedUser {
		notice = "agent " + opCommandPastTense(change.Action) + " op-command " + formatOpCommandChangeTarget(change)
	}
	r.notify(opCommandsChangedMsg{notice: notice})
	return extmsg.OkReply(formatOpCommandSuccessReply(change))
}

type opCommandDecision uint8

const (
	opCommandDecisionAllowed opCommandDecision = iota
	opCommandDecisionRejected
	opCommandDecisionNoAnswer
)

func (r *ExternalReceiver) askOpCommand(change opCommandChange) opCommandDecision {
	if !r.hasSink() {
		return opCommandDecisionNoAnswer
	}
	decision := make(chan bool, 1)
	ask := &opCommandAsk{id: r.opCommandAskSequence.Add(1), change: change, decision: decision}
	r.notify(opCommandAskMsg{ask: ask})
	timer := time.NewTimer(r.opCommandConfirmWait)
	defer timer.Stop()
	select {
	case allowed := <-decision:
		if allowed {
			return opCommandDecisionAllowed
		}
		return opCommandDecisionRejected
	case <-timer.C:
		r.notify(opCommandAskExpiredMsg{id: ask.id})
		return opCommandDecisionNoAnswer
	}
}

func (r *ExternalReceiver) commitOpCommandChange(action string, payload extmsg.OpCommandPayload, approved opCommandChange, verifyUnchanged bool) error {
	existing, err := r.opCommands.LoadOpCommands()
	if err != nil {
		return fmt.Errorf("cannot read op-commands: %w", err)
	}
	planned, err := planOpCommandChange(action, payload, existing)
	if err != nil {
		return err
	}
	if verifyUnchanged && !sameOpCommandBefore(approved.Before, planned.Before) {
		return errors.New("op-command changed while waiting for confirmation — list op-commands and try again")
	}
	if planned.Action == extmsg.OpCommandActionDelete {
		if err := r.opCommands.DeleteOpCommand(planned.PreviousKey); err != nil {
			return fmt.Errorf("cannot delete op-command: %w", err)
		}
		return nil
	}
	record := *planned.After
	record.UpdatedAt = time.Now()
	if err := r.opCommands.PutOpCommand(planned.PreviousKey, record); err != nil {
		return fmt.Errorf("cannot save op-command: %w", err)
	}
	return nil
}

func sameOpCommandBefore(left, right *store.OpCommand) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.Key() == right.Key() && left.Name == right.Name && left.FileTypes == right.FileTypes && left.Command == right.Command
}

// validateOpCommandFields enforces the same name, file-type, single-line and
// opcmd.Parse rules as the Ctrl+T op-commands editor.
func validateOpCommandFields(rawName, rawFileTypes, rawCommand string) (name, fileTypes, command string, err error) {
	if strings.ContainsAny(rawName, "\r\n") {
		return "", "", "", errors.New("name must be a single line")
	}
	if strings.ContainsAny(rawFileTypes, "\r\n") {
		return "", "", "", errors.New("file_types must be a single line")
	}
	if strings.ContainsAny(rawCommand, "\r\n") {
		return "", "", "", errors.New("command must be a single line — join steps with && or ;")
	}
	name = strings.TrimSpace(rawName)
	command = strings.TrimSpace(rawCommand)
	switch {
	case name == "":
		return "", "", "", errors.New("name is empty")
	case strings.ContainsAny(name, " \t"):
		return "", "", "", errors.New("name must not contain spaces")
	case strings.Contains(name, "@"):
		return "", "", "", errors.New("name must not contain @")
	}
	fileTypes, err = opcmd.NormalizeFileTypes(rawFileTypes)
	if err != nil {
		return "", "", "", err
	}
	if command == "" {
		return "", "", "", errors.New("command is empty")
	}
	if _, err := opcmd.Parse(command); err != nil {
		return "", "", "", err
	}
	return name, fileTypes, command, nil
}

// findOpCommandConflict finds another saved command whose name matches and
// whose file-type spec overlaps fileTypes.
func findOpCommandConflict(commands []store.OpCommand, excludeKey, name, fileTypes string) (store.OpCommand, bool) {
	for _, existing := range commands {
		if existing.Key() != excludeKey && existing.Name == name && opcmd.FileTypesOverlap(existing.FileTypes, fileTypes) {
			return existing, true
		}
	}
	return store.OpCommand{}, false
}

// findOpCommandTarget resolves a target op-command by name and optional
// file-type spec. When rawFileTypes is empty, a unique command with that name
// matches; multiple variants return an error listing their file-type specs.
func findOpCommandTarget(commands []store.OpCommand, rawName, rawFileTypes string) (store.OpCommand, error) {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return store.OpCommand{}, errors.New("target name is empty")
	}
	if strings.TrimSpace(rawFileTypes) != "" {
		if strings.ContainsAny(rawFileTypes, "\r\n") {
			return store.OpCommand{}, errors.New("file_types must be a single line")
		}
		fileTypes, err := opcmd.NormalizeFileTypes(rawFileTypes)
		if err != nil {
			return store.OpCommand{}, err
		}
		for _, existing := range commands {
			if existing.Name == name && existing.FileTypes == fileTypes {
				return existing, nil
			}
		}
		return store.OpCommand{}, fmt.Errorf("no op-command named %q for %s", name, describeFileTypes(fileTypes))
	}
	var matches []store.OpCommand
	for _, existing := range commands {
		if existing.Name == name {
			matches = append(matches, existing)
		}
	}
	switch len(matches) {
	case 0:
		return store.OpCommand{}, fmt.Errorf("no op-command named %q", name)
	case 1:
		return matches[0], nil
	default:
		specs := make([]string, len(matches))
		for index, match := range matches {
			specs[index] = match.FileTypes
		}
		return store.OpCommand{}, fmt.Errorf("multiple op-commands are named %q (file_types: %s) — specify file_types to pick one", name, strings.Join(specs, ", "))
	}
}

func planOpCommandChange(action string, payload extmsg.OpCommandPayload, existing []store.OpCommand) (opCommandChange, error) {
	switch action {
	case extmsg.OpCommandActionCreate:
		rawFileTypes := store.AllFileTypes
		if payload.FileTypes != nil {
			rawFileTypes = *payload.FileTypes
		}
		name, fileTypes, command, err := validateOpCommandFields(*payload.Name, rawFileTypes, *payload.Command)
		if err != nil {
			return opCommandChange{}, err
		}
		if conflict, found := findOpCommandConflict(existing, "", name, fileTypes); found {
			return opCommandChange{}, fmt.Errorf("op-command %q already exists for %s — update it or choose a different name or file_types",
				name, describeFileTypes(conflict.FileTypes))
		}
		record := store.OpCommand{Name: name, FileTypes: fileTypes, Command: command}
		return opCommandChange{Action: extmsg.OpCommandActionCreate, After: &record}, nil

	case extmsg.OpCommandActionUpdate:
		target, err := findOpCommandTarget(existing, payload.TargetName, payload.TargetFileTypes)
		if err != nil {
			return opCommandChange{}, err
		}
		rawName, rawFileTypes, rawCommand := target.Name, target.FileTypes, target.Command
		if payload.Name != nil {
			rawName = *payload.Name
		}
		if payload.FileTypes != nil {
			rawFileTypes = *payload.FileTypes
		}
		if payload.Command != nil {
			rawCommand = *payload.Command
		}
		name, fileTypes, command, err := validateOpCommandFields(rawName, rawFileTypes, rawCommand)
		if err != nil {
			return opCommandChange{}, err
		}
		if name == target.Name && fileTypes == target.FileTypes && command == target.Command {
			return opCommandChange{}, errors.New("no changes — op-command already has those values")
		}
		if conflict, found := findOpCommandConflict(existing, target.Key(), name, fileTypes); found {
			return opCommandChange{}, fmt.Errorf("op-command %q already exists for %s — choose a different name or file_types",
				name, describeFileTypes(conflict.FileTypes))
		}
		before := target
		after := store.OpCommand{Name: name, FileTypes: fileTypes, Command: command}
		return opCommandChange{Action: extmsg.OpCommandActionUpdate, PreviousKey: target.Key(), Before: &before, After: &after}, nil

	case extmsg.OpCommandActionDelete:
		rawFileTypes := ""
		if payload.FileTypes != nil {
			rawFileTypes = *payload.FileTypes
		}
		target, err := findOpCommandTarget(existing, *payload.Name, rawFileTypes)
		if err != nil {
			return opCommandChange{}, err
		}
		before := target
		return opCommandChange{Action: extmsg.OpCommandActionDelete, PreviousKey: target.Key(), Before: &before}, nil
	}
	return opCommandChange{}, fmt.Errorf("unknown opcmd action %q", action)
}

func formatOpCommandLabel(command store.OpCommand) string {
	if command.FileTypes == "" || command.FileTypes == store.AllFileTypes {
		return command.Name + " (*)"
	}
	return command.Name + " (" + command.FileTypes + ")"
}

func formatOpCommandChangeTarget(change opCommandChange) string {
	if change.After != nil {
		return formatOpCommandLabel(*change.After)
	}
	if change.Before != nil {
		return formatOpCommandLabel(*change.Before)
	}
	return ""
}

func formatOpCommandSuccessReply(change opCommandChange) string {
	switch change.Action {
	case extmsg.OpCommandActionCreate:
		return fmt.Sprintf("created op-command %s: %s", formatOpCommandLabel(*change.After), change.After.Command)
	case extmsg.OpCommandActionUpdate:
		if change.Before.Key() != change.After.Key() {
			return fmt.Sprintf("updated op-command %s -> %s: %s", formatOpCommandLabel(*change.Before), formatOpCommandLabel(*change.After), change.After.Command)
		}
		return fmt.Sprintf("updated op-command %s: %s", formatOpCommandLabel(*change.After), change.After.Command)
	case extmsg.OpCommandActionDelete:
		return fmt.Sprintf("deleted op-command %s", formatOpCommandLabel(*change.Before))
	}
	return "done"
}

func opCommandActionVerb(action string) string {
	switch action {
	case extmsg.OpCommandActionCreate:
		return "creating"
	case extmsg.OpCommandActionDelete:
		return "deleting"
	}
	return "updating"
}

func opCommandPastTense(action string) string {
	switch action {
	case extmsg.OpCommandActionCreate:
		return "created"
	case extmsg.OpCommandActionDelete:
		return "deleted"
	}
	return "updated"
}
