package app

import (
	"slices"
	"strconv"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/outsidefiles"
	"github.com/nickooan/ntee-editor/internal/store"
)

// outsideEditsState is the editor's side of the agents' edits to files
// outside the project: the asks waiting for the user (the first one in the
// choice box), the actions logged this run, and the log pane. asks and
// logged are replaced, never mutated: Model copies share them.
type outsideEditsState struct {
	actions     store.OutsideActionStore
	asks        []*outsideEditAsk
	askShown    int64 // the ask in the choice box, 0 for none
	logged      []store.OutsideAction
	panel       outsideLogPanel
	renderCache *outsideLogRenderCache
}

// outsideLogPanel is the ext file edits pane on the right of a live review,
// opened from the auto-drive panel's link. scroll counts rows back from the
// end, so a new entry shows at the bottom while the user has not scrolled
// up. session is the edit session whose stored actions loaded holds.
type outsideLogPanel struct {
	open    bool
	scroll  int
	session string
	loaded  []store.OutsideAction
	loadGen int
}

// maxLoggedOutsideActions caps the actions kept in memory for this run.
const maxLoggedOutsideActions = 200

// outsideLogLoadedMsg lands a session's stored outside actions.
type outsideLogLoadedMsg struct {
	session string
	gen     int
	actions []store.OutsideAction
	err     error
}

// rexFocusEditorResultMsg lands the editor focusing its own Rex tab, so the
// user sees an agent prompt (outside edit or op-command change).
type rexFocusEditorResultMsg struct {
	err    error
	reason string
}

// WithOutsideActions attaches the outside action log the panes read.
func (m Model) WithOutsideActions(log store.OutsideActionStore) Model {
	m.outsideEdits.actions = log
	return m
}

func (m Model) handleOutsideEditAsk(msg outsideEditAskMsg) Model {
	m.outsideEdits.asks = append(slices.Clip(m.outsideEdits.asks), msg.ask)
	return m
}

// withOutsideEditAsks opens the next waiting ask once the choice box is
// free: after every update, ahead of the jump-back countdown. An ask whose
// box something else took over waits for its turn again.
func withOutsideEditAsks(m *Model, cmd tea.Cmd) (tea.Cmd, bool) {
	state := &m.outsideEdits
	if state.askShown != 0 && m.choice.kind != choiceOutsideEdit {
		state.askShown = 0
		return cmd, true
	}
	if state.askShown != 0 || len(state.asks) == 0 || m.choice.open() || m.quitConfirm.open() {
		return cmd, false
	}
	ask := state.asks[0]
	state.askShown = ask.id
	m.choice = outsideEditChoice(ask)
	return tea.Batch(cmd, m.focusOwnRexTabCmd("an agent's edit outside the project waits for you here")), true
}

// focusOwnRexTabCmd brings the user to the editor's own Rex tab. The agent
// cannot do it for an ask, as it does for a review: its reply waits for the
// user's answer.
func (m Model) focusOwnRexTabCmd(reason string) tea.Cmd {
	if !m.rexEnv.Detected || m.focusRex == nil {
		return nil
	}
	focus, location := m.focusRex, m.rexEnv.Location
	return func() tea.Msg {
		return rexFocusEditorResultMsg{err: focus(location), reason: reason}
	}
}

// resolveOutsideEditAsk answers the ask in the box; the agent's socket
// goroutine reads the answer and writes the file or refuses.
func (m Model) resolveOutsideEditAsk(allow bool) (Model, tea.Cmd) {
	id := m.outsideEdits.askShown
	m.outsideEdits.askShown = 0
	index := slices.IndexFunc(m.outsideEdits.asks, func(ask *outsideEditAsk) bool { return ask.id == id })
	if index < 0 {
		return m, nil
	}
	ask := m.outsideEdits.asks[index]
	m.outsideEdits.asks = slices.Delete(slices.Clone(m.outsideEdits.asks), index, index+1)
	select {
	case ask.decision <- allow:
	default:
	}
	verb := outsideActionVerb(ask.change.Action)
	if allow {
		m.notice = "allowed " + verb + " " + homeShortPath(ask.change.Path)
	} else {
		m.notice = "rejected " + verb + " " + homeShortPath(ask.change.Path) + " — the agent was told"
	}
	return m, nil
}

// handleOutsideAskExpired drops an ask the agent stopped waiting for.
func (m Model) handleOutsideAskExpired(msg outsideAskExpiredMsg) Model {
	index := slices.IndexFunc(m.outsideEdits.asks, func(ask *outsideEditAsk) bool { return ask.id == msg.id })
	if index < 0 {
		return m
	}
	ask := m.outsideEdits.asks[index]
	m.outsideEdits.asks = slices.Delete(slices.Clone(m.outsideEdits.asks), index, index+1)
	if m.outsideEdits.askShown == msg.id {
		m.outsideEdits.askShown = 0
		if m.choice.kind == choiceOutsideEdit {
			m.choice = choiceOverlay{}
		}
	}
	m.notice = "no answer in time: the agent's " + outsideActionVerb(ask.change.Action) + " " + homeShortPath(ask.change.Path) + " was dropped — nothing was changed"
	return m
}

func (m Model) handleOutsideActionLogged(msg outsideActionLoggedMsg) Model {
	logged := append(slices.Clip(m.outsideEdits.logged), msg.action)
	if overflow := len(logged) - maxLoggedOutsideActions; overflow > 0 {
		logged = slices.Clone(logged[overflow:])
	}
	m.outsideEdits.logged = logged
	return m
}

// outsideLogSession is the edit session the log pane follows: the staged
// review's, else none — a walkthrough shows every action of this run.
func (m Model) outsideLogSession() string {
	return m.review.agentEdits
}

// outsideLogEntries are the pane's actions, oldest first: the followed
// session's stored ones with this run's, or this run's alone.
func (m Model) outsideLogEntries() []store.OutsideAction {
	session := m.outsideLogSession()
	logged := m.outsideEdits.logged
	if session == "" {
		return logged
	}
	var entries []store.OutsideAction
	seen := map[string]bool{}
	if m.outsideEdits.panel.session == session {
		for _, action := range m.outsideEdits.panel.loaded {
			seen[action.Key] = true
			entries = append(entries, action)
		}
	}
	for _, action := range logged {
		if action.Session == session && !seen[action.Key] {
			entries = append(entries, action)
		}
	}
	slices.SortStableFunc(entries, func(left, right store.OutsideAction) int { return strings.Compare(left.Key, right.Key) })
	return entries
}

// outsideLogCount is how many actions the auto-drive link names, without
// building the pane's list.
func (m Model) outsideLogCount() int {
	session := m.outsideLogSession()
	if session == "" {
		return len(m.outsideEdits.logged)
	}
	count := 0
	for _, action := range m.outsideEdits.logged {
		if action.Session == session {
			count++
		}
	}
	if m.outsideEdits.panel.session == session {
		count = max(count, len(m.outsideEdits.panel.loaded))
	}
	return count
}

// toggleOutsideLogPanel opens the pane in place of the comments pane, and
// loads the followed session's stored actions; a second press closes it.
func (m Model) toggleOutsideLogPanel() (Model, tea.Cmd) {
	if m.outsideEdits.panel.open {
		m.outsideEdits.panel.open = false
		return m, nil
	}
	m.review.threadsPanel = reviewThreadsPanel{}
	panel := m.outsideEdits.panel
	panel.open, panel.scroll = true, 0
	session := m.outsideLogSession()
	if session == "" || m.outsideEdits.actions == nil {
		m.outsideEdits.panel = panel
		return m, nil
	}
	if panel.session != session {
		panel.session, panel.loaded = session, nil
	}
	panel.loadGen++
	m.outsideEdits.panel = panel
	actions, gen := m.outsideEdits.actions, panel.loadGen
	return m, func() tea.Msg {
		loaded, err := actions.LoadOutsideActionsForSession(session)
		return outsideLogLoadedMsg{session: session, gen: gen, actions: loaded, err: err}
	}
}

func (m Model) handleOutsideLogLoaded(msg outsideLogLoadedMsg) Model {
	panel := m.outsideEdits.panel
	if msg.session != panel.session || msg.gen != panel.loadGen {
		return m
	}
	if msg.err != nil {
		m.errText = "ext file edits: " + msg.err.Error()
		return m
	}
	panel.loaded = msg.actions
	m.outsideEdits.panel = panel
	return m
}

// handleOutsideLogPanelKey drives the open pane: it scrolls, Esc closes it.
func (m Model) handleOutsideLogPanelKey(key string) (tea.Model, tea.Cmd) {
	panel := m.outsideEdits.panel
	page := max(1, m.reviewRowsHeight()/2)
	switch key {
	case "esc", "left":
		panel.open = false
	case "up":
		panel.scroll++
	case "down":
		panel.scroll = max(0, panel.scroll-1)
	case "pgup":
		panel.scroll += page
	case "pgdown":
		panel.scroll = max(0, panel.scroll-page)
	case "home":
		panel.scroll = 1 << 30
	case "end":
		panel.scroll = 0
	default:
		if m.isOutsideLogKey(key) {
			panel.open = false
		}
	}
	m.outsideEdits.panel = panel
	return m, nil
}

// scrollOutsideLogPanel moves the pane by the wheel: positive is up.
func (m Model) scrollOutsideLogPanel(rows int) Model {
	m.outsideEdits.panel.scroll = max(0, m.outsideEdits.panel.scroll+rows)
	return m
}

// outsideLogKey toggles the pane in a live review.
const outsideLogKey = "L"

func (m Model) isOutsideLogKey(key string) bool {
	return key == outsideLogKey || key == "shift+l"
}

// clampedOutsideLogScroll keeps the stored scroll inside the body, so
// scrolling back down after overshooting the top answers at once.
func clampedOutsideLogScroll(scroll, bodyRows, visibleRows int) int {
	return input.Clamp(scroll, 0, max(0, bodyRows-visibleRows))
}

// outsideLogRenderCache keeps each entry's rendered lines per width: an
// entry never changes once logged, and frames redraw often.
type outsideLogRenderCache struct {
	mu      sync.Mutex
	entries map[outsideLogCacheKey][]string
}

type outsideLogCacheKey struct {
	key   string
	width int
}

const maxOutsideLogCacheEntries = 1024

func newOutsideLogRenderCache() *outsideLogRenderCache {
	return &outsideLogRenderCache{entries: map[outsideLogCacheKey][]string{}}
}

func (cache *outsideLogRenderCache) clear() {
	if cache == nil {
		return
	}
	cache.mu.Lock()
	cache.entries = map[outsideLogCacheKey][]string{}
	cache.mu.Unlock()
}

func (cache *outsideLogRenderCache) lines(action store.OutsideAction, number, width int, render func() []string) []string {
	if cache == nil {
		return render()
	}
	cacheKey := outsideLogCacheKey{key: action.Key + "#" + strconv.Itoa(number), width: width}
	cache.mu.Lock()
	cached, ok := cache.entries[cacheKey]
	cache.mu.Unlock()
	if ok {
		return cached
	}
	rendered := render()
	cache.mu.Lock()
	if len(cache.entries) >= maxOutsideLogCacheEntries {
		cache.entries = map[outsideLogCacheKey][]string{}
	}
	cache.entries[cacheKey] = rendered
	cache.mu.Unlock()
	return rendered
}

// outsideActionOfChange is a planned change as the log shows it.
func outsideActionOfChange(change outsidefiles.Change) store.OutsideAction {
	return store.OutsideAction{
		Action: string(change.Action), Path: change.Path, BeforeExists: change.BeforeExists,
		Before: change.Before, After: change.After, Added: change.Added, Removed: change.Removed,
	}
}
