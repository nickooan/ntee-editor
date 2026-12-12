package app

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/extmsg"
)

const opCommandAskPreviewWidth = 72

// opCommandAsksState queues agent op-command confirmation prompts; asks is
// replaced rather than mutated in place because Model copies share slices.
type opCommandAsksState struct {
	asks     []*opCommandAsk
	askShown int64 // id of the ask currently in m.choice, 0 for none
}

func (m Model) handleOpCommandAsk(msg opCommandAskMsg) Model {
	m.opCommandAsks.asks = append(slices.Clip(m.opCommandAsks.asks), msg.ask)
	return m
}

// withOpCommandAsks opens the next waiting op-command ask once the choice box
// is free, mirroring withOutsideEditAsks.
func withOpCommandAsks(m *Model, cmd tea.Cmd) (tea.Cmd, bool) {
	state := &m.opCommandAsks
	if state.askShown != 0 && m.choice.kind != choiceOpCommand {
		state.askShown = 0
		return cmd, true
	}
	if state.askShown != 0 || len(state.asks) == 0 || m.choice.open() || m.quitConfirm.open() {
		return cmd, false
	}
	ask := state.asks[0]
	state.askShown = ask.id
	m.choice = opCommandChoice(ask)
	return tea.Batch(cmd, m.focusOwnRexTabCmd("an agent's op-command change waits for you here")), true
}

// resolveOpCommandAsk answers the prompt in the choice box; the waiting socket
// goroutine reads the decision and commits or refuses the change.
func (m Model) resolveOpCommandAsk(allow bool) (Model, tea.Cmd) {
	id := m.opCommandAsks.askShown
	m.opCommandAsks.askShown = 0
	index := slices.IndexFunc(m.opCommandAsks.asks, func(ask *opCommandAsk) bool { return ask.id == id })
	if index < 0 {
		return m, nil
	}
	ask := m.opCommandAsks.asks[index]
	m.opCommandAsks.asks = slices.Delete(slices.Clone(m.opCommandAsks.asks), index, index+1)
	select {
	case ask.decision <- allow:
	default:
	}
	verb := opCommandActionVerb(ask.change.Action)
	target := formatOpCommandChangeTarget(ask.change)
	if allow {
		m.notice = "allowed " + verb + " op-command " + target
	} else {
		m.notice = "rejected " + verb + " op-command " + target + " — the agent was told"
	}
	return m, nil
}

func (m Model) handleOpCommandAskExpired(msg opCommandAskExpiredMsg) Model {
	index := slices.IndexFunc(m.opCommandAsks.asks, func(ask *opCommandAsk) bool { return ask.id == msg.id })
	if index < 0 {
		return m
	}
	ask := m.opCommandAsks.asks[index]
	m.opCommandAsks.asks = slices.Delete(slices.Clone(m.opCommandAsks.asks), index, index+1)
	if m.opCommandAsks.askShown == msg.id {
		m.opCommandAsks.askShown = 0
		if m.choice.kind == choiceOpCommand {
			m.choice = choiceOverlay{}
		}
	}
	m.notice = "no answer in time: the agent's " + opCommandActionVerb(ask.change.Action) + " op-command " + formatOpCommandChangeTarget(ask.change) + " was dropped — nothing was changed"
	return m
}

func (m Model) handleOpCommandsChanged(msg opCommandsChangedMsg) (tea.Model, tea.Cmd) {
	if msg.notice != "" {
		m.notice = msg.notice
	}
	return m.loadOpCommandsCmd()
}

func opCommandChoice(ask *opCommandAsk) choiceOverlay {
	change := ask.change
	var title, footer string
	var body []overlayLine

	switch change.Action {
	case extmsg.OpCommandActionCreate:
		title = "Agent wants to create a Ctrl+R op-command"
		body = append(body,
			overlayLine{text: formatOpCommandLabel(*change.After), style: overlayLineStrong},
			overlayLine{text: ""},
			overlayLine{text: ansi.Truncate("+ "+change.After.Command, opCommandAskPreviewWidth, "…"), style: overlayLineAdded},
		)
		footer = "Global (~/.ntee-editor/global) · Allow saves it now · Reject leaves op-commands unchanged"
	case extmsg.OpCommandActionUpdate:
		title = "Agent wants to update a Ctrl+R op-command"
		if change.Before.Key() != change.After.Key() {
			body = append(body,
				overlayLine{text: "- " + formatOpCommandLabel(*change.Before), style: overlayLineRemoved},
				overlayLine{text: "+ " + formatOpCommandLabel(*change.After), style: overlayLineAdded},
			)
		} else {
			body = append(body, overlayLine{text: formatOpCommandLabel(*change.After), style: overlayLineStrong})
		}
		body = append(body, overlayLine{text: ""})
		if change.Before.Command != change.After.Command {
			body = append(body,
				overlayLine{text: ansi.Truncate("- "+change.Before.Command, opCommandAskPreviewWidth, "…"), style: overlayLineRemoved},
				overlayLine{text: ansi.Truncate("+ "+change.After.Command, opCommandAskPreviewWidth, "…"), style: overlayLineAdded},
			)
		} else {
			body = append(body, overlayLine{text: ansi.Truncate("  "+change.After.Command, opCommandAskPreviewWidth, "…"), style: overlayLinePlain})
		}
		footer = "Global (~/.ntee-editor/global) · Allow saves it now · Reject leaves op-commands unchanged"
	case extmsg.OpCommandActionDelete:
		title = "Agent wants to delete a Ctrl+R op-command"
		body = append(body,
			overlayLine{text: formatOpCommandLabel(*change.Before), style: overlayLineStrong},
			overlayLine{text: ""},
			overlayLine{text: ansi.Truncate("- "+change.Before.Command, opCommandAskPreviewWidth, "…"), style: overlayLineRemoved},
		)
		footer = "Global (~/.ntee-editor/global) · Allow deletes it now · Reject keeps it"
	}
	body = append(body, overlayLine{text: ""}, overlayLine{text: footer, style: overlayLineDim})

	return choiceOverlay{
		kind:    choiceOpCommand,
		title:   title,
		body:    body,
		choices: []string{"Allow", "Reject"},
	}
}
