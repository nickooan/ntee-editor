package app

import (
	"fmt"
	"os"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/keymap"
)

// The quit chords (Ctrl+C and the Quit binding, Ctrl+Q by default) ask
// first. The question has its own slot above every other overlay, so asking
// never replaces a decision already on screen (an :rm, an external request,
// an agent edit choice): Cancel puts the user back exactly where they were.
// Pressing a quit chord again while it asks quits at once.

// isQuitChord reports whether key quits the editor: Ctrl+C always, and the
// Quit binding unless a keybind is being captured (it may be the new key).
func (m Model) isQuitChord(key string) bool {
	return key == "ctrl+c" || (!m.keybindPicker.capturing && m.keys.Matches(keymap.Quit, key))
}

// askToQuit opens the quit confirmation, or quits when it is already open.
// The splash covers every overlay, so a quit during it is not asked.
func (m Model) askToQuit() (tea.Model, tea.Cmd) {
	if m.quitConfirm.open() || m.splash {
		return m.quit()
	}
	m.quitConfirm = m.quitConfirmChoice()
	return m, nil
}

// quitConfirmChoice says what quitting does: what is kept for next time and
// what stops now.
func (m Model) quitConfirmChoice() choiceOverlay {
	choice := choiceOverlay{
		kind:    choiceQuitEditor,
		title:   "Quit ntee-editor?",
		choices: []string{"Quit", "Cancel"},
	}
	body := []overlayLine{{text: filepath.Base(m.workspaceRoot) + tabsOpenText(len(m.tabs)), style: overlayLineStrong}}
	if m.reviewSessionRunning() {
		body = append(body, overlayLine{text: "● review session " + m.session.id + " ends — the agent is told it is over", style: overlayLineHighlight})
	}
	if run := m.opMode.run; run != nil && !run.finished {
		body = append(body, overlayLine{text: "▶ the running command is stopped: " + run.commandLine, style: overlayLineHighlight})
	}
	if unsaved := m.unsavedFileCount(); unsaved > 0 {
		body = append(body, overlayLine{text: fmt.Sprintf("✎ %s with unsaved edits kept as drafts for next time", filesText(unsaved)), style: overlayLinePlain})
	}
	if len(body) > 1 {
		body = append(body, overlayLine{}) // what happens now, apart from what is kept
	}
	body = append(body,
		overlayLine{text: "tabs and cursor positions are restored next time", style: overlayLineDim},
		overlayLine{text: "press " + m.keys.Label(keymap.Quit) + " again to quit right away", style: overlayLineDim},
	)
	choice.body = body
	return choice
}

// unsavedFileCount is how many files quitting stashes as drafts: the open
// buffer when it has unsaved edits, plus the drafts already stashed.
func (m Model) unsavedFileCount() int {
	count := len(m.draftSet)
	if m.openFile != nil && m.edit.dirty && !m.draftSet[m.openRel] {
		count++
	}
	return count
}

func tabsOpenText(tabs int) string {
	switch tabs {
	case 0:
		return ""
	case 1:
		return "  ·  1 tab open"
	}
	return fmt.Sprintf("  ·  %d tabs open", tabs)
}

func filesText(count int) string {
	if count == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", count)
}

// handleQuitConfirmKey answers the quit confirmation: Quit (Enter on it, or
// y) quits, Cancel (or n/Esc) closes it. Other keys are swallowed.
func (m Model) handleQuitConfirmKey(key string) (tea.Model, tea.Cmd) {
	next, chosen, done := m.quitConfirm.handleKey(key)
	if !done {
		m.quitConfirm = next
		return m, nil
	}
	m.quitConfirm = choiceOverlay{}
	if chosen == 0 {
		return m.quit()
	}
	return m, nil
}

// TerminationSignalMsg is a SIGINT, SIGTERM or SIGHUP the program received
// (cmd/ntee forwards them; Bubble Tea's own handler is off). It quits without
// asking — nobody may be at the keyboard, and a closed terminal can't answer
// — but through quit, so unsaved edits are kept as drafts, the session is
// saved, and a live review's agent hears it is over. In raw mode a Ctrl+C
// press is a key, not a signal, and asks as usual.
type TerminationSignalMsg struct {
	Signal os.Signal
}
