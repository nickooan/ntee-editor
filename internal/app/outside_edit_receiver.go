package app

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/filetree"
	"github.com/nickooan/ntee-editor/internal/outsidefiles"
	"github.com/nickooan/ntee-editor/internal/staging"
	"github.com/nickooan/ntee-editor/internal/store"
)

// outsideEditAsk is an agent's edit to a file outside the project, waiting
// for the user's allow or reject. decision is buffered: the UI answers it
// without ever blocking, and the socket goroutine reads it.
type outsideEditAsk struct {
	id       int64
	change   outsidefiles.Change
	session  string
	agent    string
	decision chan<- bool
}

// outsideEditAskMsg asks the UI to put an outside edit before the user.
type outsideEditAskMsg struct {
	ask *outsideEditAsk
}

// outsideAskExpiredMsg tells the UI the agent stopped waiting for an ask.
type outsideAskExpiredMsg struct {
	id int64
}

// outsideActionLoggedMsg tells the UI an outside edit was logged.
type outsideActionLoggedMsg struct {
	action store.OutsideAction
}

// WithOutsideActions attaches the outside action log.
func (r *ExternalReceiver) WithOutsideActions(log store.OutsideActionStore) *ExternalReceiver {
	if log != nil {
		r.outsideActions = log
	}
	return r
}

// outsideProjectPath reports an absolute path that lies outside the opened
// folder, with its #L<n> anchor split off. A relative path, or a path inside
// the folder — through an in-project symlink pointing out included — is not
// one: those keep going through the jail, which refuses an escape.
func (r *ExternalReceiver) outsideProjectPath(raw string) (string, int, bool) {
	pathText, line := splitLineAnchor(raw)
	path := filepath.FromSlash(pathText)
	if !filepath.IsAbs(path) {
		return "", 0, false
	}
	path = filepath.Clean(path)
	if !filetree.IsEscapingRel(r.relativeToWorkspace(path)) {
		return "", 0, false
	}
	return path, line, true
}

// handleOutsideEdit carries out an edit session's request on a file outside
// the project, on the socket goroutine: reads come from the disk; a write,
// replace or delete is never staged — it is written at once, or after the
// user allows it when the setting asks first — and every attempt is logged
// under the session.
func (r *ExternalReceiver) handleOutsideEdit(message extmsg.Message, settings store.ExternalSettings, path string, line int) string {
	if outsidefiles.IsProtected(path) {
		return extmsg.ErrorReply(outsidefiles.ErrProtected.Error() + ": " + path)
	}
	var change outsidefiles.Change
	var err error
	switch message.Command {
	case extmsg.CommandRead, extmsg.CommandShow:
		content, err := outsidefiles.ReadFile(path)
		switch {
		case err != nil:
			return extmsg.ErrorReply(err.Error())
		case message.Command == extmsg.CommandShow:
			return extmsg.BodyReply(content)
		}
		return extmsg.BodyReplyWith(content, extmsg.WithVersion(extmsg.ReadSourceDetail(""), staging.Version(content))+" · outside the project: edits to it are written at once, not staged")
	case extmsg.CommandStaged:
		return extmsg.OkReply("not staged")
	case extmsg.CommandWrite:
		if line > 0 {
			return extmsg.ErrorReply("write sets the whole file — leave #L" + strconv.Itoa(line) + " off")
		}
		change, err = outsidefiles.PlanWrite(path, message.Payload, message.Expect)
	case extmsg.CommandReplace:
		payload, decodeErr := extmsg.DecodeReplace(message.Payload)
		if decodeErr != nil {
			return extmsg.ErrorReply(decodeErr.Error())
		}
		change, err = outsidefiles.PlanReplace(path, staging.Replacement{Old: payload.Old, New: payload.New, All: payload.All, HintLine: line, Expect: message.Expect})
	case extmsg.CommandDelete:
		change, err = outsidefiles.PlanDelete(path)
	default:
		return extmsg.ErrorReply(message.Command + " takes no file outside the project")
	}
	if err != nil {
		return extmsg.ErrorReply(outsideEditErrorText(err))
	}
	if target, ok := resolveRexTargetFromWire(r.rexEnv, message.RexAgent); ok {
		r.rexTargets.Set(message.Session, target)
	}

	decision := store.OutsideDecisionAllowedBySetting
	if settings.OutsideEditPolicy != store.OutsideEditPolicyAllow {
		decision = r.askOutsideEdit(change, message)
	}
	action := store.OutsideAction{
		Session:      message.Session,
		Agent:        message.Agent,
		Action:       string(change.Action),
		Path:         change.Path,
		BeforeExists: change.BeforeExists,
		Before:       change.Before,
		After:        change.After,
		Added:        change.Added,
		Removed:      change.Removed,
		Decision:     decision,
		At:           time.Now(),
	}
	if !action.Applied() {
		logWarning := r.logOutsideAction(action)
		if decision == store.OutsideDecisionNoAnswer {
			return extmsg.ErrorReply(fmt.Sprintf("%s within %s on %s of %s — nothing was changed; ask the user in your terminal whether to try again%s",
				extmsg.PhraseOutsideNoAnswer, r.outsideConfirmWait.Round(time.Second), outsideActionVerb(change.Action), change.Path, logWarning))
		}
		return extmsg.ErrorReply(fmt.Sprintf("%s %s of %s — nothing was changed. Do not retry it. If your task cannot go on without it, stop and tell the user what you needed it for%s",
			extmsg.PhraseOutsideRejected, outsideActionVerb(change.Action), change.Path, logWarning))
	}
	if err := outsidefiles.Apply(change); err != nil {
		return extmsg.ErrorReply(outsideEditErrorText(err))
	}
	logWarning := r.logOutsideAction(action)
	text := fmt.Sprintf("%s %s (+%d −%d) · %s at once, not staged — nothing to end or check for it%s",
		change.Action, change.Path, change.Added, change.Removed, extmsg.PhraseOutsideApplied, logWarning)
	if change.Action == outsidefiles.ActionDeleted {
		return extmsg.OkReply(text)
	}
	return extmsg.OkReply(extmsg.WithVersion(text, staging.Version(change.After)))
}

// askOutsideEdit puts the edit before the user and waits for the answer, up
// to outsideConfirmWait. Without a UI to ask there is no answer.
func (r *ExternalReceiver) askOutsideEdit(change outsidefiles.Change, message extmsg.Message) string {
	if !r.hasSink() {
		return store.OutsideDecisionNoAnswer
	}
	decision := make(chan bool, 1)
	ask := &outsideEditAsk{id: r.outsideAskSequence.Add(1), change: change, session: message.Session, agent: message.Agent, decision: decision}
	r.notify(outsideEditAskMsg{ask: ask})
	timer := time.NewTimer(r.outsideConfirmWait)
	defer timer.Stop()
	select {
	case allowed := <-decision:
		if allowed {
			return store.OutsideDecisionAllowedByUser
		}
		return store.OutsideDecisionRejected
	case <-timer.C:
		r.notify(outsideAskExpiredMsg{id: ask.id})
		return store.OutsideDecisionNoAnswer
	}
}

// logOutsideAction saves the action and tells the UI. A failed save does
// not undo the edit: the reply says it was not logged.
func (r *ExternalReceiver) logOutsideAction(action store.OutsideAction) string {
	action.Key = store.NewOutsideActionKey(action.At)
	r.notify(outsideActionLoggedMsg{action: action.WithCappedContent()})
	if err := r.outsideActions.AppendOutsideAction(action); err != nil {
		return " (not logged: " + err.Error() + ")"
	}
	return ""
}

func (r *ExternalReceiver) hasSink() bool {
	r.sinkMu.Lock()
	defer r.sinkMu.Unlock()
	return r.sink != nil
}

func outsideEditErrorText(err error) string {
	var missing *staging.OldTextMissingError
	if errors.As(err, &missing) {
		return missing.Error() + " (ntee --msg read prints its content)"
	}
	return agentEditErrorText(err)
}

func outsideActionVerb(action outsidefiles.Action) string {
	switch action {
	case outsidefiles.ActionCreated:
		return "creating"
	case outsidefiles.ActionDeleted:
		return "deleting"
	}
	return "modifying"
}
