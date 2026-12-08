package app

import (
	"context"
	"maps"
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
	// reason and reply belong to an agent's recall: why it asks the user
	// back, and its waiting sender, told whether the user jumped or stayed.
	reason string
	reply  chan<- string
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
	return m.openJumpBackCountdown(rexJumpBack{target: target})
}

func (m Model) openJumpBackCountdown(countdown rexJumpBack) (Model, tea.Cmd) {
	m.rexJumpGeneration++
	countdown.secondsLeft, countdown.generation = rexJumpBackCountdownStart, m.rexJumpGeneration
	m.rexJumpBack = &countdown
	m.choice = jumpBackToAgentChoice(countdown.secondsLeft, countdown.reason)
	return m, m.jumpBackCountdownTick(m.rexJumpGeneration)
}

// handleRecallMessage is an agent asking the user back to its Rex tab: the
// jump-back countdown opens with the agent's reason, and the agent hears
// whether the user jumped or stayed. A user busy with another prompt is told
// instead of being pulled away.
func (m Model) handleRecallMessage(msg externalMessageMsg) (Model, tea.Cmd) {
	target, ok := resolveRexTargetFromWire(m.rexEnv, msg.rexAgent)
	if !ok {
		sendExternalReply(msg.reply, extmsg.ErrorReply("the editor cannot reach your Rex tab — it runs outside Rex or on another Rex server"))
		return m, nil
	}
	reason := msg.record.LineNote
	if m.choice.open() || m.quitConfirm.open() {
		m.notice = "the agent asks you back to its Rex tab"
		if reason != "" {
			m.notice += ": " + reason
		}
		sendExternalReply(msg.reply, extmsg.WithRexEditorTab(extmsg.PhraseRecallBusy+" — another prompt is open; the user was told you asked them back", m.rexEnv.Location.Block))
		return m, nil
	}
	return m.openJumpBackCountdown(rexJumpBack{target: target, reason: reason, reply: msg.reply})
}

func (m Model) jumpBackCountdownTick(generation int) tea.Cmd {
	return tea.Tick(m.rexJumpTickInterval, func(time.Time) tea.Msg {
		return rexJumpCountdownMsg{generation: generation}
	})
}

func jumpBackToAgentChoice(secondsLeft int, reason string) choiceOverlay {
	var body []overlayLine
	if reason != "" {
		body = append(body, overlayLine{text: "the agent: " + reason, style: overlayLineStrong})
	}
	body = append(body, overlayLine{text: "enter jumps now · esc stays in the editor", style: overlayLineDim})
	return choiceOverlay{
		kind:    choiceJumpBackToAgent,
		title:   "Jumping back to the agent's Rex tab in " + strconv.Itoa(secondsLeft) + "…",
		body:    body,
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
	m.choice = jumpBackToAgentChoice(next.secondsLeft, next.reason)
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
		sendRecallReply(countdown.reply, extmsg.WithRexEditorTab(extmsg.PhraseRecallStayed+" in the editor — carry on in your terminal and tell them there what you need", m.rexEnv.Location.Block))
		return m, nil
	}
	sendRecallReply(countdown.reply, extmsg.WithRexEditorTab(extmsg.PhraseRecallJumped+" to your Rex tab", m.rexEnv.Location.Block))
	return m, m.jumpToRexTargetCmd(countdown.target)
}

// backToAgentFromReview is a click on the review's Back-to-agent link: the
// user goes to the agent's tab, and the agent hears they are there.
func (m Model) backToAgentFromReview(target rexterm.Location) (Model, tea.Cmd) {
	jump := m.jumpToRexTargetCmd(target)
	if source, ok := m.reviewThreadSource(); ok {
		m = m.tellAgentUserBack(source)
	}
	return m, jump
}

// tellAgentUserBack answers the session's waiting agents that the user came
// to their tab; with none waiting, the next wait hears it (rexUserBack). The
// session goes on: coming back is no end.
func (m Model) tellAgentUserBack(source threadSource) Model {
	reply := userBackReply(source)
	switch {
	case source.kind == extmsg.SessionEdit && len(m.agentEdits.waiters[source.session]) > 0:
		return m.answerAgentEditWaiters(source.session, reply)
	case source.kind == extmsg.SessionReview && m.session.id == source.session && len(m.session.waiters) > 0:
		for _, waiter := range m.session.waiters {
			select {
			case waiter <- reply:
			default:
			}
		}
		m.session.waiters = nil
		return m
	}
	pending := maps.Clone(m.rexUserBack)
	if pending == nil {
		pending = map[string]bool{}
	}
	pending[source.session] = true
	m.rexUserBack = pending
	return m
}

// takeUserBack reports, once, that the user came back to the agent's tab
// while nothing of the session's waited.
func (m Model) takeUserBack(session string) (Model, bool) {
	if !m.rexUserBack[session] {
		return m, false
	}
	pending := maps.Clone(m.rexUserBack)
	delete(pending, session)
	m.rexUserBack = pending
	return m, true
}

func userBackReply(source threadSource) string {
	what := "review session "
	if source.kind == extmsg.SessionEdit {
		what = "edit session "
	}
	return extmsg.PhraseUserBack + " from the editor's review of " + what + source.session +
		" — it stays open: talk with them in your terminal, then wait again; run: ntee --msg " + source.kind.MsgFlag() + " " + source.session + " wait"
}

// handleFocusMessage is an agent taking the user back to the editor for a
// session: only while that session is still open here. One the user already
// applied, discarded or closed answers "ended …" without the focus marker,
// so ntee --mcp keeps the user where they are.
func (m Model) handleFocusMessage(msg externalMessageMsg) Model {
	if _, ok := resolveRexTargetFromWire(m.rexEnv, msg.rexAgent); !ok {
		sendExternalReply(msg.reply, extmsg.ErrorReply("the editor cannot take the user to its Rex tab — it runs outside Rex or on another Rex server"))
		return m
	}
	session := msg.record.Session
	if ended, over := m.focusSessionEnded(msg.sessionKind, session); over {
		sendExternalReply(msg.reply, ended)
		return m
	}
	block := m.rexEnv.Location.Block
	sendExternalReply(msg.reply, extmsg.WithRexFocusEditor("the editor's Rex tab is "+block+" · session "+session+" is still open", block))
	return m
}

// focusSessionEnded is the "ended …" reply for a session the user is no
// longer in, else over=false.
func (m Model) focusSessionEnded(kind extmsg.SessionKind, session string) (reply string, over bool) {
	if kind == extmsg.SessionEdit {
		registry := m.agentEdits.registry
		if registry == nil {
			return extmsg.EndedReply("edit session " + session + " is not in this editor"), true
		}
		if _, pending := registry.Snapshot(session); pending {
			return "", false
		}
		if record, finished := registry.Finished(session); finished {
			return extmsg.EndedReply("edit session " + session + " already ended in the editor: " + record.Outcome), true
		}
		return extmsg.EndedReply("edit session " + session + " is not open in the editor"), true
	}
	if m.session.id == session {
		return "", false
	}
	if ended, ok := m.endedSessionFor(session); ok {
		return extmsg.EndedReply("session " + session + " already ended in the editor: " + ended.reason), true
	}
	return extmsg.EndedReply("session " + session + " is not open in the editor"), true
}

// handleFocusEditor answers an agent asking for the editor's Rex tab, on the
// socket goroutine: the reply's focus-editor marker makes ntee --mcp take
// the user there.
func (r *ExternalReceiver) handleFocusEditor(message extmsg.Message) string {
	if !r.rexEnv.Detected {
		return extmsg.ErrorReply("the editor runs outside Rex — tell the user to switch to it")
	}
	if _, ok := resolveRexTargetFromWire(r.rexEnv, message.RexAgent); !ok {
		return extmsg.ErrorReply("your Rex tab is on another Rex server than the editor's — tell the user to switch to it")
	}
	block := r.rexEnv.Location.Block
	return extmsg.OkReply(extmsg.WithRexFocusEditor("the editor's Rex tab is "+block, block))
}

// sendRecallReply answers a recall's sender without blocking: one that
// already gave up has nobody reading.
func sendRecallReply(reply chan<- string, outcome string) {
	if reply == nil {
		return
	}
	select {
	case reply <- outcome:
	default:
	}
}
