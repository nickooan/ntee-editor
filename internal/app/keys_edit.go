package app

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/filetree"
	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/keymap"
)

// contentHeight approximates the file pane's inner height (header + borders +
// status line, minus the tab strip when shown), used for paging and match
// centering.
func (m Model) contentHeight() int {
	return max(1, m.height-5-m.tabRows())
}

// tabRows is the number of rows the tab area occupies (strip + divider), 0 when
// there are no tabs.
func (m Model) tabRows() int {
	if len(m.tabs) > 0 {
		return 2
	}
	return 0
}

func (m Model) handleEditKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.openFile == nil {
		m.mode = modeQuery
		return m, nil
	}

	k := msg.String()
	t := keyText(msg)
	isText := t != "" && k != "space"

	if m.sessionStepVisible() {
		if next, cmd, handled := m.handleSessionStepKey(k); handled {
			return next, cmd
		}
	}

	if session, locked := m.stagedReadOnly(); locked && m.editKeyChangesBuffer(k, isText) {
		return m.refuseStagedEdit(session), nil
	}

	// The completion popup, when open, consumes its navigation/accept/dismiss
	// keys; any other key (except typing/backspace, which manage the popup
	// themselves) closes it and is then processed normally.
	if m.completionOpen {
		if next, cmd, done := m.completionKey(msg); done {
			return next, cmd
		}
		if !isText && k != "backspace" {
			// Popup only — the signature pin survives e.g. arrowing through
			// the argument list.
			m = m.dismissPopup()
		}
	} else if !isText && k != "backspace" {
		// Any non-typing key is a word boundary: lift an Esc dismissal so the
		// popup auto-opens again at the next word. Without this, one Esc kept
		// completion suppressed across new lines until a punctuation rune was
		// typed (Space/Enter never went through afterEditType).
		m.completionDismissed = false
	}

	if action, bound := m.keys.ActionFor(k); bound {
		if next, cmd, handled := m.handleEditAction(action); handled {
			return next, cmd
		}
	}

	if m.edit.hasSelection() && editKeyReplacesSelection(k, isText) {
		m = m.deleteEditSelection()
		if k == "backspace" || k == "delete" {
			return m.afterEditBackspace()
		}
	}

	switch k {
	case "esc":
		// Esc peels state in order: popup (consumed above by completionKey),
		// then an external note, then the pinned signature, then a selection,
		// then the mode itself.
		if m.lineNoteVisible() {
			return m.dismissLineNote(), nil
		}
		if m.sigPinned != nil {
			return m.sigUnpin(), nil
		}
		// First Esc clears a selection; the next discards unsaved edits and
		// returns to the query bar (the pane keeps showing the on-disk file).
		if m.edit.hasSelection() {
			m.edit.clearSelection()
			return m, nil
		}
		m = m.flushBurst() // checkpoint so the discarded state stays reachable via undo history
		if m.edit.dirty {
			// A deliberate discard: drop the draft and make disk content the
			// new timeline head — the tab stops being red, a later switch
			// won't re-stash, and one Ctrl+Z recovers the discarded text.
			_ = m.db.DeleteDraft(m.openRel)
			delete(m.draftSet, m.openRel)
			prevRev := m.edit.rev
			m.edit = newEditor(m.openFile.Content)
			m.edit.rev = prevRev + 1
			m.snapDirty = true
			m = m.pushSnapshot("edit")
			m.notice = "unsaved changes discarded"
		}
		m.mode = modeQuery
		m.jumpStack = nil       // quitting edit mode ends the jump trail
		m = m.closeCompletion() // pending request + pin die with the mode
		return m.refreshFileHighlights(), nil

	case "up":
		return m.moveEditCursor(0, -1), nil
	case "down":
		return m.moveEditCursor(0, 1), nil
	case "left":
		return m.moveEditCursor(-1, 0), nil
	case "right":
		return m.moveEditCursor(1, 0), nil
	case "shift+up", "shift+down":
		delta := 1
		if k == "shift+up" {
			delta = -1
		}
		// A note too tall for its box takes Shift+↑/↓; otherwise they select.
		if box, scrollable := m.lineNoteScrollableBox(); scrollable {
			return m.scrollLineNote(box, delta), nil
		}
		m.edit.extendLineSelection(delta)
		return m, nil
	case "pgup":
		return m.pageEdit(-1), nil
	case "pgdown":
		return m.pageEdit(1), nil
	case "home":
		m.edit.clearSelection()
		m.edit.cx = 0
		return m.sigCheckCursor().flushBurst(), nil
	case "end":
		m.edit.clearSelection()
		m.edit.cx = len(m.edit.line())
		return m.flushBurst(), nil

	case "enter":
		m = m.sigUnpin() // a pin never survives leaving its line
		cy := m.edit.cy
		m.edit.newline()
		m = m.hlMarkLine(cy)
		m = m.hlInsertLine(cy + 1)
		m.snapDirty = true
		return m.flushBurst(), nil

	case "backspace":
		linesBefore := len(m.edit.lines)
		cyBefore := m.edit.cy
		var deleted rune
		if line := m.edit.line(); m.edit.cx > 0 && m.edit.cx <= len(line) {
			deleted = line[m.edit.cx-1]
		}
		m.edit.backspace()
		joined := len(m.edit.lines) < linesBefore
		if joined {
			m = m.hlRemoveLine(cyBefore)
		}
		m = m.hlMarkLine(m.edit.cy)
		m.snapDirty = true
		m = m.sigAfterBackspace(deleted, joined)
		return m.afterEditBackspace()

	case "delete":
		if m.edit.cx < len(m.edit.line()) {
			deleted := m.edit.line()[m.edit.cx]
			m.edit.cx++
			m.edit.backspace()
			m = m.hlMarkLine(m.edit.cy)
			m.snapDirty = true
			m = m.sigAfterBackspace(deleted, false)
		}
		return m, nil

	case "tab":
		m.edit.insert(strings.Repeat(" ", m.tabWidthFor(m.openRel)))
		m = m.hlMarkLine(m.edit.cy)
		m.snapDirty = true
		return m, nil

	case "space":
		m.edit.insert(" ")
		m = m.hlMarkLine(m.edit.cy)
		m.snapDirty = true
		return m.flushBurst(), nil // word boundary → coalesce the burst

	default:
		if isText {
			m.edit.insert(t)
			m = m.hlMarkLine(m.edit.cy)
			m.snapDirty = true
			return m.afterEditType(t)
		}
	}
	return m, nil
}

// editKeyReplacesSelection reports whether a key acts on the selection
// instead of the cursor: typing and the editing keys replace it,
// Backspace/Delete only remove it.
func editKeyReplacesSelection(key string, isText bool) bool {
	switch key {
	case "enter", "backspace", "delete", "tab", "space":
		return true
	}
	return isText
}

// deleteEditSelection deletes the selection and keeps the highlight cache
// row-aligned with the buffer: the rows a multi-line delete removes leave
// hlLines too.
func (m Model) deleteEditSelection() Model {
	linesBefore := len(m.edit.lines)
	if !m.edit.deleteSelection() {
		return m
	}
	if removed := linesBefore - len(m.edit.lines); removed > 0 {
		m = m.hlRemoveLines(m.edit.cy+1, removed)
	}
	m = m.hlMarkLine(m.edit.cy)
	m.snapDirty = true
	return m.sigUnpin()
}

// handleEditAction runs an edit-mode action reached through its (rebindable)
// key. handled is false for actions edit mode does not own.
// editKeyChangesBuffer reports whether an edit-mode key would change the
// buffer or the file: typing, the editing keys, and save/undo/redo.
func (m Model) editKeyChangesBuffer(key string, isText bool) bool {
	switch key {
	case "enter", "backspace", "delete", "tab", "space":
		return true
	}
	if action, bound := m.keys.ActionFor(key); bound {
		switch action {
		case keymap.Save, keymap.Undo, keymap.Redo:
			return true
		}
		return false
	}
	return isText
}

func (m Model) handleEditAction(action keymap.Action) (next tea.Model, cmd tea.Cmd, handled bool) {
	switch action {
	case keymap.Save:
		m = m.saveEdit()
		// A write just landed: refresh git status now instead of waiting out
		// the poll interval, so the tree yellows immediately (no-op when a
		// refresh is already in flight — the poll lands within seconds).
		next, cmd = m.maybeGitRefresh()
		return next, cmd, true
	case keymap.Undo:
		// History rewrites can remove the pinned call outright.
		return m.undo().sigUnpin(), nil, true
	case keymap.Redo:
		return m.redo().sigUnpin(), nil, true
	case keymap.Find:
		m = m.flushBurst()
		return m.enterSearch(modeEdit, m.edit.contentJoined()), nil, true
	case keymap.JumpToReference:
		next, cmd = m.jumpToReference()
		return next, cmd, true
	case keymap.JumpBack:
		next, cmd = m.jumpBack()
		return next, cmd, true
	case keymap.ExpandSelection:
		m.edit.expandSelection()
		return m, nil, true
	case keymap.Exec:
		return m.enterExec(), nil, true
	}
	return m, nil, false
}

// editPaste inserts bracketed-paste text into the buffer: newline-split, then
// one bulk splice into the buffer and the highlight cache (with per-line
// stitching a large paste into a large file was quadratic).
func (m Model) editPaste(text string) (tea.Model, tea.Cmd) {
	if m.openFile == nil {
		return m, nil
	}
	if session, locked := m.stagedReadOnly(); locked {
		return m.refuseStagedEdit(session), nil
	}
	s := strings.ReplaceAll(text, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if s == "" {
		return m, nil
	}
	segments := strings.Split(s, "\n")
	m = m.deleteEditSelection() // a paste replaces the selection
	cy := m.edit.cy
	m.edit.insertLines(segments)
	m = m.hlMarkLine(cy)
	if n := len(segments) - 1; n > 0 {
		m = m.hlInsertLines(cy+1, n)
	}
	m.snapDirty = true
	// Pasted text can contain unbalanced parens — depth tracking can't
	// follow, so the pin drops.
	m = m.sigUnpin()
	return m.flushBurst(), nil // a paste is one burst boundary
}

// pageEdit scrolls the file pane by one page with a one-line overlap (the old
// bottom line becomes the new top on PgDown, and the old top becomes the new
// bottom on PgUp), moving the cursor with it so it keeps its on-screen row. dir
// is +1 (down) or -1 (up). It recomputes the current top from the cursor rather
// than trusting m.fileScrollY, which is stale after arrow navigation.
func (m Model) pageEdit(dir int) Model {
	m = m.flushBurst() // a page jump is a burst boundary, like leaving a line
	m.edit.clearSelection()
	total := len(m.edit.lines)
	h := m.contentHeight() + 1 // rendered file rows in edit mode (single-line status)
	step := max(1, h-1)        // a page minus one line → one-line overlap
	top := fileViewportTop(m.edit.cy, m.fileScrollY, h, total)
	m.edit.cy = input.Clamp(m.edit.cy+dir*step, 0, total-1)
	m.edit.clampCursor()
	m.fileScrollY = input.Clamp(top+dir*step, 0, max(0, total-h))
	return m.sigCheckCursor()
}

// moveEditCursor moves the cursor; leaving the line is a burst boundary.
func (m Model) moveEditCursor(dx, dy int) Model {
	prevCy := m.edit.cy
	m.edit.move(dx, dy)
	if m.edit.cy != prevCy {
		m = m.flushBurst()
	}
	return m.sigCheckCursor()
}

// saveEdit writes the buffer to disk, checkpoints a "save" snapshot, and syncs
// the open-file record. Shared by Ctrl+S and :w.
func (m Model) saveEdit() Model {
	content := m.edit.contentJoined()
	if err := filetree.WriteViewFile(m.root, m.openRel, content); err != nil {
		m.errText = "save failed: " + err.Error()
		return m
	}
	m.openFile.Content = content
	m.edit.dirty = false
	m.invalidateTreeEntries() // a first save creates the file
	m = m.pushSnapshot("save")
	_ = m.db.DeleteDraft(m.openRel) // saved — the stashed draft is obsolete
	delete(m.draftSet, m.openRel)
	if client, ok := m.lsp.ClientFor(m.openFile.Path); ok {
		client.DidSave(m.openFile.Path)
	}
	if _, staged := m.agentEdits.stagedFiles[m.openRel]; staged {
		m = m.checkStagedTopsSoon() // the save moved the disk under its stack
	}
	m.notice = "saved"
	return m.refreshFileHighlights()
}
