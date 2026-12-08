package app

import (
	"context"
	"strconv"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/rexterm"
)

const (
	maxRexSessionTargets      = 256
	rexJumpBackCountdownStart = 3
)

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

// rexJumpCountdownMsg is one second of the jump-back countdown; a tick from
// an older countdown (generation) is ignored.
type rexJumpCountdownMsg struct {
	generation int
}

// rexJumpBack is the jump-back countdown: the agent's tab, the seconds left
// before the jump, and the generation that tells its ticks from older ones.
type rexJumpBack struct {
	target      rexterm.Location
	secondsLeft int
	generation  int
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
	m.rexJumpTickInterval = time.Second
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

// queueJumpBackToAgent marks the agent's tab to jump back to once the current
// update finishes; withRexJumpBack then starts the countdown.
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
	next, countdown := m.startJumpBackCountdown(target)
	*m = next
	return tea.Batch(cmd, countdown), true
}

// startJumpBackCountdown opens the jump-back box counting down from
// rexJumpBackCountdownStart, unless another box is already open: the user is
// busy there, so they are told instead of being pulled away.
func (m Model) startJumpBackCountdown(target rexterm.Location) (Model, tea.Cmd) {
	if m.choice.open() {
		m.notice = "not jumping back to the agent's Rex tab — another prompt is open"
		return m, nil
	}
	m.rexJumpGeneration++
	m.rexJumpBack = &rexJumpBack{target: target, secondsLeft: rexJumpBackCountdownStart, generation: m.rexJumpGeneration}
	m.choice = jumpBackToAgentChoice(rexJumpBackCountdownStart)
	return m, m.jumpBackCountdownTick(m.rexJumpGeneration)
}

func (m Model) jumpBackCountdownTick(generation int) tea.Cmd {
	return tea.Tick(m.rexJumpTickInterval, func(time.Time) tea.Msg {
		return rexJumpCountdownMsg{generation: generation}
	})
}

func jumpBackToAgentChoice(secondsLeft int) choiceOverlay {
	return choiceOverlay{
		kind:  choiceJumpBackToAgent,
		title: "Jumping back to the agent's Rex tab in " + strconv.Itoa(secondsLeft) + "…",
		body: []overlayLine{
			{text: "enter jumps now · esc stays in the editor", style: overlayLineDim},
		},
		choices: []string{"Jump now", "Stay"},
	}
}

// handleJumpBackCountdown counts the open jump-back box down one second and
// jumps at zero. A tick after the box was answered or replaced does nothing.
func (m Model) handleJumpBackCountdown(msg rexJumpCountdownMsg) (Model, tea.Cmd) {
	countdown := m.rexJumpBack
	if countdown == nil || countdown.generation != msg.generation || m.choice.kind != choiceJumpBackToAgent {
		return m, nil
	}
	if countdown.secondsLeft <= 1 {
		return m.finishJumpBack(true)
	}
	next := *countdown
	next.secondsLeft--
	m.rexJumpBack = &next
	selected := m.choice.selected
	m.choice = jumpBackToAgentChoice(next.secondsLeft)
	m.choice.selected = selected
	return m, m.jumpBackCountdownTick(next.generation)
}

// finishJumpBack closes the jump-back box: jump runs the focus, otherwise the
// user stays in the editor.
func (m Model) finishJumpBack(jump bool) (Model, tea.Cmd) {
	countdown := m.rexJumpBack
	m.rexJumpBack = nil
	if m.choice.kind == choiceJumpBackToAgent {
		m.choice = choiceOverlay{}
	}
	if countdown == nil {
		return m, nil
	}
	if !jump {
		m.notice = "stayed in the editor"
		return m, nil
	}
	return m, m.jumpToRexTargetCmd(countdown.target)
}
