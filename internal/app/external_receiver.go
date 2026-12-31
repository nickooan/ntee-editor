package app

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/filetree"
	"github.com/nickooan/ntee-editor/internal/rexterm"
	"github.com/nickooan/ntee-editor/internal/staging"
	"github.com/nickooan/ntee-editor/internal/store"
)

// externalMessageMsg delivers one accepted external request to the UI.
// reply, when set, takes the UI's immediate outcome back to the sender
// ("opened", "waiting for the user"); replay marks a re-run from the history
// view, which must not touch the stored record.
type externalMessageMsg struct {
	record store.ExternalRecord
	replay bool
	// sessionKind is which kind of session record.Session is. Not stored —
	// a replay is never a session.
	sessionKind extmsg.SessionKind
	reply       chan<- string
	// agentEdits is an edit session's end: the settings that decide what
	// happens to its staged edits, read when the end arrived.
	agentEdits agentEditSettings
	// sessionAutoStart is the user's choice, read when the message arrived:
	// a new session starts without asking.
	sessionAutoStart bool
	// agent is the sending agent's id (--agent=), "" when unnamed.
	agent string
	// rexTarget and backToAgent carry optional Rex tab-jump metadata.
	rexAgent    *extmsg.RexAgent
	backToAgent bool
}

// externalReplyWait bounds how long a sender waits for the UI's outcome
// before getting a plain "delivered" — a busy UI must not stall the sender.
const externalReplyWait = 3 * time.Second

// externalQueueSize bounds requests waiting for the UI; beyond it senders are
// told the editor is busy instead of piling up goroutines.
const externalQueueSize = 32

// maxStoredRawBytes caps the raw text kept in history (the paths are kept in
// full; the raw copy is only for display).
const maxStoredRawBytes = 8 << 10

// ExternalReceiver is the socket server's handler: it checks the global
// switch, validates the request against the project's file jail, records it
// in the project history, and hands it to the UI. It runs on the server's
// connection goroutines, never the UI's.
type ExternalReceiver struct {
	workspaceRoot string
	settings      store.ExternalSettingsStore
	history       store.ExternalHistoryStore
	queue         chan externalMessageMsg
	replyWait     time.Duration // how long a request waits for the UI's outcome
	sessionWait   time.Duration // how long a session's wait waits for the user
	agentEdits    *staging.Registry
	rexEnv        rexterm.Environment
	rexTargets    *RexSessionTargets
	recallWait    time.Duration // how long a recall waits for the user's jump or stay

	// outsideActions logs the agents' edits to files outside the project;
	// outsideConfirmWait is how long such an edit waits for the user's
	// answer when the setting asks first.
	outsideActions     store.OutsideActionStore
	outsideConfirmWait time.Duration
	outsideAskSequence atomic.Int64

	// opCommands is the global Ctrl+R op-command store; opCommandMu guards
	// validation + writes (never held while waiting for the user's prompt).
	opCommands           store.OpCommandStore
	opCommandConfirmWait time.Duration
	opCommandAskSequence atomic.Int64
	opCommandMu          sync.Mutex

	sinkMu sync.Mutex
	sink   func(msg any)

	// notices are the UI notifications (notify) waiting for the notice
	// dispatcher, in the order they were raised; noticeWake signals it.
	noticeMu   sync.Mutex
	notices    []any
	noticeWake chan struct{}
}

// agentEditEndWait bounds how long an edit session's end waits for the UI:
// when the editor applies the staged files at once, the reply comes after
// they are written. It stays under the sender's extmsg.EditEndTimeout.
const agentEditEndWait = extmsg.EditorEndWait

// waitReplyMargin is how much earlier than the sender's --wait= budget a
// wait is answered, so the reply lands before the sender gives up and no
// connection is held past it.
const waitReplyMargin = 2 * time.Second

func NewExternalReceiver(workspaceRoot string, settings store.ExternalSettingsStore, history store.ExternalHistoryStore) *ExternalReceiver {
	return &ExternalReceiver{
		workspaceRoot: workspaceRoot,
		settings:      settings,
		history:       history,
		queue:         make(chan externalMessageMsg, externalQueueSize),
		noticeWake:    make(chan struct{}, 1),
		replyWait:     externalReplyWait,
		sessionWait:   extmsg.MaxSessionWait,
		recallWait:    extmsg.EditorRecallWait,

		outsideActions:       store.NewMemoryOutsideActionLog(),
		outsideConfirmWait:   extmsg.OutsideConfirmWait,
		opCommandConfirmWait: extmsg.OpCommandConfirmWait,
	}
}

// SetSink starts delivering queued requests to the UI (program.Send). One
// dispatcher goroutine keeps them in arrival order; requests that arrived
// before the sink was set wait in the queue.
func (r *ExternalReceiver) SetSink(sink func(msg any)) {
	r.sinkMu.Lock()
	r.sink = sink
	r.sinkMu.Unlock()
	go func() {
		for message := range r.queue {
			sink(message)
		}
	}()
	go r.dispatchNotices(sink)
}

// Handle is the extmsg.Handler.
func (r *ExternalReceiver) Handle(text string) string {
	settings, err := r.settings.LoadExternalSettings()
	if err != nil {
		return extmsg.ErrorReply("cannot read the external-message settings: " + err.Error())
	}
	if !settings.Enabled {
		return extmsg.ErrorReply("external messages are disabled — enable them in ntee under Ctrl+T › external")
	}
	message, err := extmsg.Parse(text)
	if err != nil {
		return extmsg.ErrorReply(err.Error())
	}
	if message.Command == extmsg.CommandFocus && message.Session == "" {
		return r.handleFocusEditor(message)
	}
	if message.Command == extmsg.CommandOpCommand {
		return r.handleOpCommand(message, settings)
	}
	// The request that makes an edit session the user's — the last check,
	// or an older session's last end — goes on to the UI.
	isEditEnd := message.SessionKind == extmsg.SessionEdit && (message.Command == extmsg.CommandEnd || message.Command == extmsg.CommandCheck)
	isRead := message.Command == extmsg.CommandRead || message.Command == extmsg.CommandStaged
	if message.SessionKind == extmsg.SessionEdit || isRead {
		if r.agentEdits == nil {
			return extmsg.ErrorReply("this editor takes no agent edits — open a folder to use them")
		}
		if message.Session != "" && slices.Contains([]string{extmsg.CommandRead, extmsg.CommandShow, extmsg.CommandStatus, extmsg.CommandSandbox}, message.Command) {
			r.notify(agentEditsSeenMsg{session: message.Session})
		}
		switch message.Command {
		case extmsg.CommandEnd:
			record, allEnded, err := r.agentEdits.MarkAgentEnded(message.Session, message.Agent)
			if err != nil {
				return extmsg.ErrorReply(err.Error())
			}
			if target, ok := resolveRexTargetFromWire(r.rexEnv, message.RexAgent); ok {
				r.rexTargets.Set(message.Session, target)
			}
			if !allEnded {
				// Other agents still edit: this one's part is done, and the
				// user is not asked until the last one ends.
				r.notify(agentEditsChangedMsg{session: message.Session})
				return extmsg.OkReply(agentEditPartEndedText(record))
			}
			if record.Phase() == store.PhaseFinalising {
				// Every agent's edits are in: one sandbox is built from them
				// for all, and the user is asked once every agent checked.
				go r.agentEdits.Sandbox(message.Session, false, nil)
				r.notify(agentEditsFinalisingMsg{session: message.Session})
				return extmsg.OkReply(agentEditFinalisingText(message.Session))
			}
		case extmsg.CommandCheck:
			result := map[string]store.AgentEditCheckResult{extmsg.CheckPass: store.CheckPassed, extmsg.CheckFail: store.CheckFailed, extmsg.CheckSkip: store.CheckSkipped}[message.Args[0]]
			record, allChecked, err := r.agentEdits.RecordCheck(message.Session, message.Agent, result, message.LineNote)
			if err != nil {
				return extmsg.ErrorReply(err.Error())
			}
			if !allChecked {
				r.notify(agentEditsChangedMsg{session: message.Session})
				checking := record.CheckingAgents()
				return extmsg.OkReply("check recorded — waiting for " + countText(len(checking), "other agent") + "'s check (" + staging.AgentNames(checking) +
					") before the user reviews edit session " + message.Session + "; to hear the outcome run: ntee --msg --msg-edit-session " + message.Session + " wait")
			}
		case extmsg.CommandReport:
			return r.handleGitReport(message)
		case extmsg.CommandWait, extmsg.CommandReply, extmsg.CommandFocus:
			// The UI holds the session's comment threads and waiters, and
			// knows whether its review is still open.
		default:
			return r.handleAgentEdit(message, settings)
		}
	}
	paths := make([]string, len(message.Paths))
	for i, raw := range message.Paths {
		rel, err := r.resolvePath(raw, message.Command == extmsg.CommandOpen)
		if err != nil {
			return extmsg.ErrorReply(err.Error())
		}
		paths[i] = rel
	}
	// A review session's note may go without a line: it then sits at the
	// file's first change.
	if message.LineNote != "" && message.SessionKind != extmsg.SessionReview && message.SessionKind != extmsg.SessionEdit && message.Command != extmsg.CommandReply && message.Command != extmsg.CommandRecall {
		if _, line := splitLineAnchor(paths[0]); line == 0 {
			return extmsg.ErrorReply("a note needs a line: " + message.Paths[0] + "#L<n>")
		}
	}

	now := time.Now()
	raw := text
	if len(raw) > maxStoredRawBytes {
		raw = raw[:maxStoredRawBytes] + "…"
	}
	record := store.ExternalRecord{
		Key:        store.NewExternalRecordKey(now),
		Command:    message.Command,
		Args:       message.Args,
		Base:       cmp.Or(message.Base(), store.ExternalDefaultBase),
		Paths:      paths,
		Raw:        raw,
		LineNote:   message.LineNote,
		PathNotes:  make([]string, len(paths)),
		Session:    message.Session,
		ReceivedAt: now,
		Status:     store.ExternalPending,
	}
	historyWarning := ""
	// A session's end/wait is no request to replay, and a review session is
	// saved whole by the editor once it is over.
	control := message.Command == extmsg.CommandEnd || message.Command == extmsg.CommandWait || message.Command == extmsg.CommandReply || message.Command == extmsg.CommandRecall || message.Command == extmsg.CommandFocus
	recorded := false
	if !control && message.SessionKind != extmsg.SessionReview {
		if err := r.history.AppendExternal(record, settings.HistoryLimit); err != nil {
			historyWarning = " (not saved to history: " + err.Error() + ")"
		} else {
			recorded = true
		}
	}

	reply := make(chan string, 1)
	queued := externalMessageMsg{
		record:           record,
		sessionKind:      message.SessionKind,
		reply:            reply,
		sessionAutoStart: settings.SessionAutoStart,
		agent:            message.Agent,
		rexAgent:         message.RexAgent,
		backToAgent:      message.BackToAgent,
	}
	if isEditEnd {
		queued.agentEdits = agentEditSettings{policy: settings.AgentEditPolicy, keep: settings.AgentEditKeep}
	}
	select {
	case r.queue <- queued:
	default:
		const busy = "the editor is busy — try again shortly"
		if recorded {
			_ = r.history.UpdateExternalStatus(record.Key, store.ExternalFailed, busy)
		}
		return extmsg.ErrorReply(busy)
	}
	// Only a session's wait is answered by the user (when the session is
	// over); every other request, session steps included, gets the UI's
	// immediate outcome.
	isWait := message.Command == extmsg.CommandWait
	wait := r.replyWait
	switch {
	case isWait:
		wait = r.waitFor(message.WaitBudget)
	case isEditEnd:
		wait = max(wait, agentEditEndWait)
	case message.Command == extmsg.CommandRecall:
		wait = max(wait, r.recallWait)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case outcome := <-reply:
		return replyFromOutcome(outcome) + historyWarning
	case <-timer.C:
		select {
		case outcome := <-reply: // answered just as the wait ran out
			return replyFromOutcome(outcome) + historyWarning
		case reply <- "": // claim the 1-slot buffer so a late delivery cannot land unread
		}
		if isWait {
			r.notify(sessionWaitExpiredMsg{reply: reply})
			return extmsg.OkReply(sessionWaitingReply(message.Session, message.SessionKind))
		}
		return extmsg.OkReply("delivered" + historyWarning)
	}
}

// sessionWaitExpiredMsg tells the UI a session's wait gave up: its reply
// channel is no longer anyone's to answer.
type sessionWaitExpiredMsg struct {
	reply chan<- string
}

// waitFor is how long a wait is held: up to sessionWait, and short of the
// sender's budget when it gave one (older clients send none).
func (r *ExternalReceiver) waitFor(budget time.Duration) time.Duration {
	if budget <= 0 {
		return r.sessionWait
	}
	held := budget - waitReplyMargin
	if held < budget/2 {
		held = budget / 2
	}
	return min(held, r.sessionWait)
}

// sessionWaitingReply tells a session's agent the user hasn't answered yet
// and how to keep waiting.
func sessionWaitingReply(session string, kind extmsg.SessionKind) string {
	return "waiting — the user hasn't answered yet; run: ntee --msg " + kind.MsgFlag() + " " + session + " wait"
}

// replyFromOutcome turns the UI's outcome into the sender's reply line: an
// outcome starting with "error " or "ended ", a change request, or the
// user's comments (several lines) is already a reply.
func replyFromOutcome(outcome string) string {
	if extmsg.IsErrorReply(outcome) || extmsg.IsEndedReply(outcome) || extmsg.IsCommentsReply(outcome) {
		return outcome
	}
	return extmsg.OkReply(outcome)
}

// relativeToWorkspace makes an absolute path workspace-relative. The sender
// and the editor may spell the same directory differently (macOS /var vs
// /private/var), so a lexical miss retries with symlinks resolved. A path
// outside the workspace comes back starting with "..".
func (r *ExternalReceiver) relativeToWorkspace(absolute string) string {
	if rel, ok := relativeInsideDir(r.workspaceRoot, absolute); ok {
		return rel
	}
	realRoot, err := filepath.EvalSymlinks(r.workspaceRoot)
	if err != nil {
		return ".."
	}
	// A deleted file has no real path; resolve its deepest existing ancestor.
	existing, missing := absolute, ""
	for {
		if resolved, err := filepath.EvalSymlinks(existing); err == nil {
			candidate := filepath.Join(resolved, missing)
			if rel, ok := relativeInsideDir(realRoot, candidate); ok {
				return rel
			}
			return ".."
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return ".."
		}
		missing = filepath.Join(filepath.Base(existing), missing)
		existing = parent
	}
}

// relativeInsideDir reports target's path relative to dir when target lies
// inside dir. On darwin it also matches differing-case spellings that refer to
// the same directory (case-insensitive APFS), verified with os.SameFile so
// case-sensitive volumes are never conflated.
func relativeInsideDir(dir, target string) (string, bool) {
	dir = filepath.Clean(dir)
	target = filepath.Clean(target)
	if rel, err := filepath.Rel(dir, target); err == nil && !filetree.IsEscapingRel(rel) {
		return rel, true
	}
	if runtime.GOOS != "darwin" {
		return "", false
	}
	if len(target) < len(dir) || !strings.EqualFold(target[:len(dir)], dir) {
		return "", false
	}
	if len(target) > len(dir) && target[len(dir)] != filepath.Separator {
		return "", false
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return "", false
	}
	prefixInfo, err := os.Stat(target[:len(dir)])
	if err != nil || !os.SameFile(dirInfo, prefixInfo) {
		return "", false
	}
	if len(target) == len(dir) {
		return ".", true
	}
	return target[len(dir)+1:], true
}

// resolvePath maps a sender's path — absolute, or relative to the opened
// folder, optionally with a #L<n> anchor — to a workspace-relative path with
// the anchor kept. It must stay inside the workspace's file jail. An open
// target must be an existing file; review paths may be deleted files.
func (r *ExternalReceiver) resolvePath(raw string, mustExist bool) (string, error) {
	pathText, line := splitLineAnchor(raw)
	if pathText == "" {
		return "", fmt.Errorf("empty path in %q", raw)
	}
	rel := filepath.FromSlash(pathText)
	if filepath.IsAbs(rel) {
		rel = r.relativeToWorkspace(rel)
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == "." || filetree.IsEscapingRel(rel) || !filetree.IsContained(r.workspaceRoot, rel) {
		return "", fmt.Errorf("path outside the project: %s", pathText)
	}
	if mustExist {
		info, err := os.Stat(filepath.Join(r.workspaceRoot, filepath.FromSlash(rel)))
		switch {
		case errors.Is(err, os.ErrNotExist):
			return "", fmt.Errorf("no such file: %s", pathText)
		case err != nil:
			return "", err
		case info.IsDir():
			return "", fmt.Errorf("not a file: %s", pathText)
		}
	}
	if line > 0 {
		rel += fmt.Sprintf("#L%d", line)
	}
	return rel, nil
}
