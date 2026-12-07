package app

import (
	"context"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/rexterm"
)

const maxRexSessionTargets = 256

// RexSessionTargets stores each pending edit session's registered Rex agent
// target so both socket goroutines (ExternalReceiver) and the Bubble Tea UI
// (Model) share the same live state across value copies of Model.
type RexSessionTargets struct {
	mu      sync.Mutex
	targets map[string]rexterm.Location
}

// NewRexSessionTargets creates an empty shared Rex target registry.
func NewRexSessionTargets() *RexSessionTargets {
	return &RexSessionTargets{targets: map[string]rexterm.Location{}}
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

func resolveRexTargetFromWire(env rexterm.Environment, agent *extmsg.RexAgent) (rexterm.Location, bool) {
	if !env.Detected || agent == nil {
		return rexterm.Location{}, false
	}
	resolved, err := env.ResolveTarget(rexterm.Location{Server: agent.Server, Block: agent.Block})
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

// rexFocusEditorSuffix asks ntee --mcp to jump the user to the editor's tab:
// only when both sides run in Rex and the agent registered its tab.
func (m Model) rexFocusEditorSuffix(agentTarget *rexterm.Location) string {
	if !m.rexEnv.Detected || agentTarget == nil {
		return ""
	}
	return extmsg.WithRexFocusEditor("", m.rexEnv.Location.Block)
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

// queueJumpBackToAgent marks the agent's tab to jump to once the current
// update finishes; withRexJumpBack turns it into the focus command.
func (m Model) queueJumpBackToAgent(target rexterm.Location) Model {
	if !m.rexEnv.Detected {
		return m
	}
	copied := target
	m.rexJumpPending = &copied
	return m
}

func withRexJumpBack(m *Model, cmd tea.Cmd) (tea.Cmd, bool) {
	if m.rexJumpPending == nil {
		return cmd, false
	}
	target := *m.rexJumpPending
	m.rexJumpPending = nil
	return tea.Batch(cmd, m.jumpToRexTargetCmd(target)), true
}
