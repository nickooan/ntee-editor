package app

import (
	"cmp"
	"context"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/rexterm"
)

const maxRexSessionTargets = 256

// RexSessionTargets stores each pending edit session's registered Rex agent
// target and the editor's most recently inspected Rex window (tab) ID so both
// socket goroutines (ExternalReceiver) and the Bubble Tea UI (Model) share the
// same live state across value copies of Model.
type RexSessionTargets struct {
	mu           sync.Mutex
	targets      map[string]rexterm.Location
	editorWindow string
}

// NewRexSessionTargets creates an empty shared Rex target registry.
func NewRexSessionTargets() *RexSessionTargets {
	return &RexSessionTargets{targets: map[string]rexterm.Location{}}
}

func (store *RexSessionTargets) SetEditorWindow(windowID string) {
	if store == nil || windowID == "" {
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	store.editorWindow = windowID
}

func (store *RexSessionTargets) EditorWindow() string {
	if store == nil {
		return ""
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.editorWindow
}

func (store *RexSessionTargets) Set(session string, target rexterm.Location) {
	if store == nil || session == "" {
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.targets == nil || len(store.targets) >= maxRexSessionTargets {
		store.targets = map[string]rexterm.Location{}
	}
	store.targets[session] = target
}

func (store *RexSessionTargets) Get(session string) (rexterm.Location, bool) {
	if store == nil || session == "" {
		return rexterm.Location{}, false
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	target, ok := store.targets[session]
	return target, ok
}

func (store *RexSessionTargets) Take(session string) (rexterm.Location, bool) {
	if store == nil || session == "" {
		return rexterm.Location{}, false
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	target, ok := store.targets[session]
	if ok {
		delete(store.targets, session)
	}
	return target, ok
}

func (store *RexSessionTargets) Delete(session string) {
	if store == nil || session == "" {
		return
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	delete(store.targets, session)
}

// rexJumpResultMsg lands an asynchronous Rex focus call back on the UI loop.
type rexJumpResultMsg struct {
	err error
}

// WithRex configures Rex terminal integration for the editor model. When
// env.Detected is false, all Rex features stay disabled.
func (m Model) WithRex(env rexterm.Environment, targets *RexSessionTargets) Model {
	m.rexEnv = env
	if targets == nil {
		targets = NewRexSessionTargets()
	}
	m.rexTargets = targets
	if env.Detected {
		m.focusRex = func(target rexterm.Location) error {
			return env.Focus(context.Background(), target)
		}
	} else {
		m.focusRex = nil
	}
	return m
}

// WithRex attaches the detected Rex environment and shared target map to the
// socket receiver.
func (r *ExternalReceiver) WithRex(env rexterm.Environment, targets *RexSessionTargets) *ExternalReceiver {
	r.rexEnv = env
	if targets == nil {
		targets = NewRexSessionTargets()
	}
	r.rexTargets = targets
	return r
}

func resolveRexTargetFromWire(env rexterm.Environment, raw *extmsg.RexTarget) (rexterm.Location, bool) {
	if !env.Detected || raw == nil {
		return rexterm.Location{}, false
	}
	resolved, err := env.ResolveTarget(rexterm.Location{
		Server:  raw.Server,
		Session: raw.Session,
		Block:   raw.Block,
	})
	if err != nil {
		return rexterm.Location{}, false
	}
	return resolved, true
}

func (m Model) rexTargetForSession(kind extmsg.SessionKind, session string) (rexterm.Location, bool) {
	if !m.rexEnv.Detected || session == "" {
		return rexterm.Location{}, false
	}
	switch kind {
	case extmsg.SessionEdit:
		return m.rexTargets.Get(session)
	case extmsg.SessionReview, extmsg.SessionNote, extmsg.SessionDiff:
		if m.session.id == session && m.session.rexTarget != nil {
			return *m.session.rexTarget, true
		}
	}
	return rexterm.Location{}, false
}

func (m Model) activeReviewRexTarget() (rexterm.Location, bool) {
	source, ok := m.reviewThreadSource()
	if !ok {
		return rexterm.Location{}, false
	}
	return m.rexTargetForSession(source.kind, source.session)
}

func (m Model) editorRexLocation() rexterm.Location {
	location := m.rexEnv.Location
	location.Window = cmp.Or(m.rexTargets.EditorWindow(), location.Window)
	return location
}

func (r *ExternalReceiver) refreshEditorRexWindow() {
	if !r.rexEnv.Detected || r.rexEnv.Location.Window != "" {
		return
	}
	if info, err := r.rexEnv.InspectBlock(context.Background(), r.rexEnv.Location); err == nil && info.WindowID != "" {
		r.rexTargets.SetEditorWindow(info.WindowID)
	}
}

func (m Model) rexReplySuffix(agentTarget *rexterm.Location, includeIdentity, includeJump bool) string {
	if !m.rexEnv.Detected || agentTarget == nil {
		return ""
	}
	editor := m.editorRexLocation()
	suffix := ""
	if includeIdentity {
		suffix = extmsg.WithRexEditorIdentity(suffix, editor.Session, editor.Block)
	}
	if includeJump {
		suffix = extmsg.WithRexJumpToEditor(suffix, rexterm.FocusCommand(editor, agentTarget.Session))
	}
	return suffix
}

func (m Model) jumpToRexTargetCmd(target rexterm.Location) tea.Cmd {
	if !m.rexEnv.Detected || m.focusRex == nil {
		return nil
	}
	focus := m.focusRex
	return func() tea.Msg {
		return rexJumpResultMsg{err: focus(target)}
	}
}

func jumpBackToAgentChoice(summary string) choiceOverlay {
	body := []overlayLine{}
	if summary != "" {
		body = append(body, overlayLine{text: summary, style: overlayLineStrong})
	}
	body = append(body, overlayLine{text: "switches focus to the agent's Rex tab", style: overlayLineDim})
	return choiceOverlay{
		kind:    choiceJumpBackToAgent,
		title:   "Session ended — jump back to agent?",
		body:    body,
		choices: []string{"Yes", "No"},
	}
}

// askJumpBackToAgent opens the modal Yes/No confirmation box after a session
// ends, only when Rex is active and no other modal overlay is already open.
func (m Model) askJumpBackToAgent(target rexterm.Location, summary string) Model {
	if !m.rexEnv.Detected || m.choice.open() {
		return m
	}
	copied := target
	m.rexJumpPending = &copied
	m.choice = jumpBackToAgentChoice(summary)
	return m
}
