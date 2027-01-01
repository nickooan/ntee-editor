package app

import (
	"strings"
	"syscall"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// quits reports whether cmd ends the program.
func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, isQuit := cmd().(tea.QuitMsg)
	return isQuit
}

func TestQuitChordsAskFirst(t *testing.T) {
	for _, chord := range []tea.KeyPressMsg{ctrlKey('q'), ctrlKey('c')} {
		m, _ := newTestModel(t, nil)
		m = m.openFileAt("main.go")
		mode := m.mode
		next, cmd := m.Update(chord)
		m = next.(Model)
		if cmd != nil || !m.quitConfirm.open() {
			t.Fatalf("%s should ask, not quit", chord.String())
		}
		frame := ansi.Strip(m.render())
		for _, want := range []string{"Quit ntee-editor?", " Quit ", " Cancel ", "again to quit right away"} {
			if !strings.Contains(frame, want) {
				t.Fatalf("%s: the dialog shows %q:\n%s", chord.String(), want, frame)
			}
		}
		next, cmd = m.Update(keyPress(tea.KeyEsc))
		m = next.(Model)
		if cmd != nil || m.quitConfirm.open() || m.mode != mode {
			t.Fatalf("Esc cancels and leaves the editor as it was: open=%v mode=%v", m.quitConfirm.open(), m.mode)
		}
	}
}

func TestQuitConfirmQuits(t *testing.T) {
	answers := map[string][]tea.KeyPressMsg{
		"enter on Quit":   {keyPress(tea.KeyEnter)},
		"y":               {typeRune('y')},
		"Ctrl+Q again":    {ctrlKey('q')},
		"Ctrl+C after it": {ctrlKey('c')},
	}
	for name, keys := range answers {
		m, _ := newTestModel(t, nil)
		m = key(m, ctrlKey('q'))
		var cmd tea.Cmd
		for _, answer := range keys {
			var next tea.Model
			next, cmd = m.Update(answer)
			m = next.(Model)
		}
		if !quits(cmd) {
			t.Fatalf("%s should quit", name)
		}
	}
	m, _ := newTestModel(t, nil)
	m = key(m, ctrlKey('q'))
	m = key(m, keyPress(tea.KeyRight)) // onto Cancel
	if next, cmd := m.Update(keyPress(tea.KeyEnter)); cmd != nil || next.(Model).quitConfirm.open() {
		t.Fatal("Enter on Cancel closes the dialog without quitting")
	}
	m = key(m, keyPress(tea.KeyEsc))
	m = key(m, ctrlKey('q'))
	if next, cmd := m.Update(typeRune('x')); cmd != nil || !next.(Model).quitConfirm.open() {
		t.Fatal("other keys are swallowed while it asks")
	}
}

// TestQuitConfirmKeepsTheQuestionUnderIt: asking to quit over another
// decision leaves that decision as it was when the user cancels.
func TestQuitConfirmKeepsTheQuestionUnderIt(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.choice = choiceOverlay{kind: choiceForceEndAgentEdits, title: "Stop waiting for edit session e1?", choices: []string{"Stop waiting", "Cancel"}}
	m = key(m, ctrlKey('q'))
	if m.topOverlay() != overlayQuitConfirm || !strings.Contains(ansi.Strip(m.render()), "Quit ntee-editor?") {
		t.Fatal("the quit question goes on top")
	}
	m = key(m, keyPress(tea.KeyEsc))
	if m.topOverlay() != overlayChoice || m.choice.kind != choiceForceEndAgentEdits {
		t.Fatalf("the earlier question is back: %v %v", m.topOverlay(), m.choice.kind)
	}
}

func TestQuitConfirmSaysWhatQuittingDoes(t *testing.T) {
	m, _, _ := startedReviewSession(t)
	m.opMode.run = &opRunState{commandLine: "make test"}
	m.draftSet["lib/other.go"] = true
	body := quitConfirmText(m.quitConfirmChoice())
	for _, want := range []string{"review session r1 ends", "running command is stopped: make test", "1 file with unsaved edits kept as drafts"} {
		if !strings.Contains(body, want) {
			t.Fatalf("the dialog says %q:\n%s", want, body)
		}
	}

	quiet, _ := newTestModel(t, nil)
	body = quitConfirmText(quiet.quitConfirmChoice())
	for _, unwanted := range []string{"review session", "running command", "unsaved"} {
		if strings.Contains(body, unwanted) {
			t.Fatalf("nothing to warn about, but it says %q:\n%s", unwanted, body)
		}
	}
}

func quitConfirmText(choice choiceOverlay) string {
	lines := make([]string, len(choice.body))
	for index, line := range choice.body {
		lines[index] = line.text
	}
	return strings.Join(lines, "\n")
}

func TestQuitDuringTheSplashIsNotAsked(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.splash = true
	if _, cmd := m.Update(ctrlKey('c')); !quits(cmd) {
		t.Fatal("the splash covers the dialog, so a quit there quits")
	}
}

func TestPasteIsSwallowedWhileAskingToQuit(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = m.openFileAt("main.go")
	before := m.edit.contentJoined()
	m = key(m, ctrlKey('q'))
	next, _ := m.Update(tea.PasteMsg{Content: "pasted"})
	if m = next.(Model); m.edit.contentJoined() != before || !m.quitConfirm.open() {
		t.Fatal("a paste must not reach the buffer under the dialog")
	}
}

// TestQuitConfirmIsAboveEveryOverlay: whatever overlay is open, the quit
// question is the top one (it is drawn and takes the keys), and closing it
// leaves that overlay on top again.
func TestQuitConfirmIsAboveEveryOverlay(t *testing.T) {
	overlays := map[overlayKind]func(m Model) Model{
		overlayChoice: func(m Model) Model {
			m.choice = choiceOverlay{kind: choiceForceEndAgentEdits, title: "Stop waiting?", choices: []string{"Stop waiting", "Cancel"}}
			return m
		},
		overlayMessage: func(m Model) Model { m.messageOverlay = "big.bin looks like a binary file."; return m },
		overlayStatusMessage: func(m Model) Model {
			m.statusMessage = statusMessageOverlay{
				open:    true,
				entries: []statusMessageEntry{{severity: statusMessageError, label: "Error", body: "long error"}},
			}
			return m
		},
		overlayFuzzy:            func(m Model) Model { m.fuzzyOpen = true; return m },
		overlayDefinitionPicker: func(m Model) Model { m.defPickOpen = true; return m },
		overlayGrep:             func(m Model) Model { m.grep.open = true; return m },
		overlayOpCommands:       func(m Model) Model { m.opMode.open = true; return m },
	}
	for underneath, open := range overlays {
		m, _ := newTestModel(t, nil)
		m = open(m)
		if m.topOverlay() != underneath {
			t.Fatalf("fixture: overlay %v is on top", underneath)
		}
		m = key(m, ctrlKey('q'))
		if m.topOverlay() != overlayQuitConfirm || !strings.Contains(ansi.Strip(m.render()), "Quit ntee-editor?") {
			t.Fatalf("over overlay %v the quit question is on top and drawn", underneath)
		}
		m = key(m, keyPress(tea.KeyEsc))
		if m.topOverlay() != underneath {
			t.Fatalf("cancel leaves overlay %v on top, got %v", underneath, m.topOverlay())
		}
	}
}

// TestQuitConfirmTakesNoClicksThrough: the Ctrl+R overlay took the mouse
// ahead of every other overlay, so a click on a link it had drawn still
// opened it under the quit question.
func TestQuitConfirmTakesNoClicksThrough(t *testing.T) {
	m, opened := linkRunFixture(t, "printf 'see https://example.com/a for docs\\n'")
	x, y := frameCell(t, m, "https://example.com/a")
	m = key(m, ctrlKey('q'))
	if next, cmd := leftClick(m, x+3, y); cmd != nil || len(*opened) != 0 || next.notice != "" {
		t.Fatalf("a click under the quit question must not open the link: opened=%q notice=%q", *opened, next.notice)
	}
	m = key(m, keyPress(tea.KeyEsc))
	if _, cmd := leftClick(m, x+3, y); cmd == nil {
		t.Fatal("once it is closed the link opens again")
	}
}

// TestTerminationSignalQuitsWithoutAskingButKeepsDrafts: a SIGINT/SIGTERM/
// SIGHUP quits at once (nobody may be there to answer) through the normal
// quit, so unsaved edits are still kept as a draft.
func TestTerminationSignalQuitsWithoutAskingButKeepsDrafts(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = m.openFileAt("main.go")
	m = runes(m, "unsaved")
	m = key(m, ctrlKey('q')) // even with the question open
	next, cmd := m.Update(TerminationSignalMsg{Signal: syscall.SIGTERM})
	m = next.(Model)
	if !quits(cmd) || m.quitConfirm.open() {
		t.Fatal("a termination signal quits without asking")
	}
	if draft, ok := m.db.LoadDraft("main.go"); !ok || !strings.Contains(draft.Content, "unsaved") {
		t.Fatalf("the unsaved edit is kept as a draft: %+v %v", draft, ok)
	}
}
