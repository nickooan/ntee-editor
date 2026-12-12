package app

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/nickooan/ntee-editor/internal/input"
)

// choiceOverlayKind says which decision an open choice overlay is asking
// for; the zero value means no overlay is open.
type choiceOverlayKind uint8

const (
	choiceNone                 choiceOverlayKind = iota
	choiceRemovePath                             // :rm confirmation — payload in confirmRm/confirmRmDir
	choiceClearTabs                              // tab-strip right-click confirmation — closes clean non-active tabs
	choiceExternalRequest                        // an external open/review request — payload in external.pending
	choiceQuitReviewSession                      // leaving a live review session — the agent is told to stop
	choiceAgentEditsReady                        // an agent ended an edit session — review it now? payload in agentEdits.choiceSession
	choiceApplyAgentEdits                        // write a staged edit session to disk — same payload
	choiceDiscardAgentEdits                      // drop a staged edit session — same payload
	choiceLeaveAgentEditReview                   // Esc on a staged review: apply, discard or keep for later — same payload
	choiceForceEndAgentEdits                     // stop waiting for a session's agents still editing — same payload
	choiceAgentEditsUnsaved                      // before applying: replace or skip files with unsaved work — same payload
	choiceQuitEditor                             // Ctrl+C / Ctrl+Q: quit or cancel — in quitConfirm, above every other overlay
	choiceJumpBackToAgent                        // a session ended under Rex — counting down to the agent's tab; payload in rexJumpBack
	choiceOutsideEdit                            // allow an agent's edit to a file outside the project — payload in outsideEdits.asks
	choiceOpCommand                              // allow an agent's create/update/delete of a Ctrl+R op-command — payload in opCommandAsks.asks
)

// overlayLineStyle is how one body line of a choice overlay is drawn.
type overlayLineStyle uint8

const (
	overlayLinePlain overlayLineStyle = iota
	overlayLineStrong
	overlayLineDim
	overlayLineHighlight // the line the user must not miss (a repo switch)
	overlayLineAdded     // a line a change adds, in a preview
	overlayLineRemoved   // a line a change removes, in a preview
	overlayLinePath      // a file path, strong, cut from its start so the file name stays
)

type overlayLine struct {
	text  string
	style overlayLineStyle
}

// choiceOverlay is the editor's one modal decision box: a title, body lines,
// and a row of choice buttons. ←/→ or Tab move between choices, Enter picks
// the highlighted one, y/n pick the first/last, and Esc picks the last (the
// safe "cancel"/"ignore" choice by convention). Every other key is swallowed.
type choiceOverlay struct {
	kind     choiceOverlayKind
	title    string
	body     []overlayLine
	choices  []string
	selected int
}

var (
	choiceButtonStyle         lipgloss.Style
	choiceButtonSelectedStyle lipgloss.Style
	overlayHighlightStyle     lipgloss.Style
	overlayPlainStyle         lipgloss.Style
)

func rebuildChoiceStyles() {
	choiceButtonStyle = lipgloss.NewStyle().Foreground(colFg).Background(colBgChrome)
	choiceButtonSelectedStyle = lipgloss.NewStyle().Bold(true).Foreground(colBg).Background(colAqua)
	overlayHighlightStyle = lipgloss.NewStyle().Bold(true).Foreground(colOrange).Background(colBg)
	overlayPlainStyle = lipgloss.NewStyle().Foreground(colFg).Background(colBg)
}

func (c choiceOverlay) open() bool {
	return c.kind != choiceNone
}

// handleKey applies one key. done is true once a choice is made, with chosen
// its index; the caller closes the overlay and acts on the choice.
func (c choiceOverlay) handleKey(key string) (next choiceOverlay, chosen int, done bool) {
	last := len(c.choices) - 1
	switch key {
	case "left", "shift+tab":
		c.selected = (c.selected + last) % (last + 1)
	case "right", "tab":
		c.selected = (c.selected + 1) % (last + 1)
	case "enter":
		return c, c.selected, true
	case "y":
		return c, 0, true
	case "n", "esc":
		return c, last, true
	}
	return c, 0, false
}

// render centers the box in the main pane.
func (c choiceOverlay) render(width, height int) string {
	lines := make([]string, 0, len(c.body)+4)
	contentWidth := len([]rune(c.title))
	for _, line := range c.body {
		contentWidth = max(contentWidth, len([]rune(line.text)))
	}
	buttons := make([]string, len(c.choices))
	buttonsWidth := 0
	for i, choice := range c.choices {
		style := choiceButtonStyle
		if i == c.selected {
			style = choiceButtonSelectedStyle
		}
		buttons[i] = style.Render(" " + choice + " ")
		buttonsWidth += len([]rune(choice)) + 2
	}
	buttonsWidth += 2 * max(0, len(c.choices)-1)
	hint := "←/→ choose · enter confirm · esc " + strings.ToLower(c.choices[len(c.choices)-1])
	contentWidth = max(contentWidth, buttonsWidth, len([]rune(hint)))
	boxWidth := input.Clamp(contentWidth+4, 20, max(20, width-2))
	textWidth := boxWidth - 2

	lines = append(lines, modalTitleStyle.Render(truncateRunes(c.title, textWidth)), "")
	for _, line := range c.body {
		text := truncateRunes(line.text, textWidth)
		switch line.style {
		case overlayLineStrong:
			lines = append(lines, modalTitleStyle.Render(text))
		case overlayLineDim:
			lines = append(lines, overlayHintStyle.Render(text))
		case overlayLineHighlight:
			lines = append(lines, overlayHighlightStyle.Render(text))
		case overlayLineAdded:
			lines = append(lines, panelGoodStyle.Render(text))
		case overlayLineRemoved:
			lines = append(lines, panelBadStyle.Render(text))
		case overlayLinePath:
			lines = append(lines, modalTitleStyle.Render(truncatePathStart(line.text, textWidth)))
		default:
			lines = append(lines, overlayPlainStyle.Render(text))
		}
	}
	if len(c.body) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, strings.Join(buttons, whitespaceStyle.Render("  ")), "", overlayHintStyle.Render(truncateRunes(hint, textWidth)))
	box := modalStyle.Width(boxWidth + 2).Render(strings.Join(lines, "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box,
		lipgloss.WithWhitespaceStyle(whitespaceStyle))
}

// removePathChoice is the :rm confirmation — deletion is irreversible, so it
// names exactly what goes.
func removePathChoice(rel string, isDirectory bool) choiceOverlay {
	title := "remove file " + rel + "?"
	if isDirectory {
		title = "remove directory " + rel + " and its contents?"
	}
	return choiceOverlay{kind: choiceRemovePath, title: title, choices: []string{"Remove", "Cancel"}}
}

func clearTabsChoice(cleanCount, unsavedCount int, activeName string) choiceOverlay {
	summary := fmt.Sprintf("closes %s", tabCountText(cleanCount))
	if activeName != "" {
		summary += ", keeping " + activeName
	}
	body := []overlayLine{{text: summary, style: overlayLineStrong}}
	if unsavedCount > 0 {
		body = append(body, overlayLine{
			text:  fmt.Sprintf("✎ %s with unsaved edits will be kept", tabCountText(unsavedCount)),
			style: overlayLineHighlight,
		})
	}
	return choiceOverlay{
		kind:    choiceClearTabs,
		title:   "Clear other tabs?",
		body:    body,
		choices: []string{"Clear", "Cancel"},
	}
}

func (m Model) askClearOtherTabs() Model {
	cleanCount, unsavedCount := m.otherTabCounts()
	if cleanCount == 0 {
		if unsavedCount > 0 {
			m.notice = fmt.Sprintf("no clean tabs to clear (%d unsaved kept)", unsavedCount)
		} else {
			m.notice = "no other tabs to clear"
		}
		return m
	}
	m.choice = clearTabsChoice(cleanCount, unsavedCount, m.activeTabName())
	return m
}

// handleChoiceKey routes a key to the open choice overlay and, once a choice
// is made, closes it and acts on what it was asking.
func (m Model) handleChoiceKey(key string) (tea.Model, tea.Cmd) {
	kind, choiceCount := m.choice.kind, len(m.choice.choices)
	next, chosen, done := m.choice.handleKey(key)
	if !done {
		m.choice = next
		return m, nil
	}
	m.choice = choiceOverlay{}
	switch kind {
	case choiceRemovePath:
		rel := m.confirmRm
		m.confirmRm, m.confirmRmDir = "", false
		if chosen == 0 {
			return m.queryRemove(rel)
		}
		m.notice = "rm cancelled"
	case choiceClearTabs:
		if chosen == 0 {
			return m.closeOtherTabs(), nil
		}
	case choiceExternalRequest:
		return m.resolveExternalChoice(chosen == 0)
	case choiceQuitReviewSession:
		if chosen == 0 {
			return m.quitReviewSession()
		}
	case choiceAgentEditsReady, choiceApplyAgentEdits, choiceDiscardAgentEdits, choiceLeaveAgentEditReview, choiceForceEndAgentEdits, choiceAgentEditsUnsaved:
		return m.resolveAgentEditsChoice(kind, chosen, choiceCount)
	case choiceJumpBackToAgent:
		return m.finishJumpBack(chosen == 0)
	case choiceOutsideEdit:
		return m.resolveOutsideEditAsk(chosen == 0)
	case choiceOpCommand:
		return m.resolveOpCommandAsk(chosen == 0)
	}
	return m, nil
}
