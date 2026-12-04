package app

import (
	"slices"
	"sort"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/lsp"
)

// completionMsg carries an async textDocument/completion result. rel, line and
// start tag the request's file, cursor line, and identifier-start column so a
// stale answer (the user switched files, moved, or typed past the word) can be
// dropped.
type completionMsg struct {
	rel   string
	line  int
	start int
	items []lsp.CompletionItem
	err   error
}

// isIdentRune reports whether r can appear in a code identifier (incl. $ for JS).
func isIdentRune(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// identStart walks back from cx over identifier runes and returns the start col.
func identStart(line []rune, cx int) int {
	i := input.Clamp(cx, 0, len(line))
	for i > 0 && isIdentRune(line[i-1]) {
		i--
	}
	return i
}

// isIdentifierText reports whether s is one or more identifier runes.
func isIdentifierText(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !isIdentRune(r) {
			return false
		}
	}
	return true
}

// requestCompletion syncs the server to the current buffer (flushBurst sends
// DidChange) and fires an async textDocument/completion at the cursor.
func (m Model) requestCompletion() (tea.Model, tea.Cmd) {
	if m.openFile == nil || m.completionPending {
		return m, nil
	}
	client, ok := m.lsp.ClientFor(m.openFile.Path)
	if !ok {
		return m, nil
	}
	// The server must see the just-typed prefix. Sync directly rather than
	// flushBurst so completion doesn't snapshot (fragment) the undo history
	// mid-word; the burst still flushes at its normal boundary. contentJoined
	// shares the rev-keyed join with pushSnapshot, and does not hash.
	content := m.edit.contentJoined()
	client.DidChange(m.openFile.Path, content, m.edit.rev)
	line := m.edit.cy
	start := identStart(m.edit.line(), m.edit.cx)
	utf16Col := lsp.UTF16Col(m.edit.lines[line], m.edit.cx)
	path := m.openFile.Path
	rel := m.openRel
	m.completionPending = true
	return m, func() tea.Msg {
		items, err := client.Completion(path, line, utf16Col)
		return completionMsg{rel: rel, line: line, start: start, items: items, err: err}
	}
}

// handleCompletion lands an async completion answer, dropping it if the buffer
// moved on (different file, different line, or the identifier under the cursor
// shifted).
func (m Model) handleCompletion(msg completionMsg) (tea.Model, tea.Cmd) {
	m.completionPending = false
	if msg.err != nil || m.mode != modeEdit || m.openFile == nil {
		return m, nil
	}
	if msg.rel != m.openRel {
		return m, nil // answer for a file the user already left
	}
	if m.edit.cy != msg.line || identStart(m.edit.line(), m.edit.cx) != msg.start {
		return m, nil // context moved while the request was in flight
	}
	if len(msg.items) == 0 {
		m.completionOpen = false
		return m, nil
	}
	m.completionAll = msg.items
	m.completionSorted, m.completionSortedLowerKeys = sortCompletions(msg.items)
	m.completionOpen = true
	return m.filterCompletions(), nil
}

// sortCompletions orders a server's items by SortText then Label (stable)
// and lowercases each filter key, once per answer: filterCompletions runs on
// every keystroke while the popup is open. Filtering keeps this order, and a
// stable sort of a filtered subsequence equals the subsequence of the sorted
// list, so the popup is ordered exactly as sorting per keystroke did.
func sortCompletions(items []lsp.CompletionItem) ([]lsp.CompletionItem, []string) {
	sorted := slices.Clone(items)
	sort.SliceStable(sorted, func(i, j int) bool {
		ki, kj := completionSortKey(sorted[i]), completionSortKey(sorted[j])
		if ki != kj {
			return ki < kj
		}
		return sorted[i].Label < sorted[j].Label
	})
	lowerKeys := make([]string, len(sorted))
	for index, item := range sorted {
		key := item.FilterText
		if key == "" {
			key = item.Label
		}
		lowerKeys[index] = strings.ToLower(key)
	}
	return sorted, lowerKeys
}

// filterCompletions narrows the server's items to those whose
// FilterText/Label starts with the identifier prefix under the cursor
// (case-insensitive), in sortCompletions' order. It closes the popup when
// nothing matches.
func (m Model) filterCompletions() Model {
	line := m.edit.line()
	start := identStart(line, m.edit.cx)
	m.completionStart = start
	prefix := strings.ToLower(string(line[start:input.Clamp(m.edit.cx, 0, len(line))]))

	out := make([]lsp.CompletionItem, 0, len(m.completionSorted))
	for index, item := range m.completionSorted {
		if strings.HasPrefix(m.completionSortedLowerKeys[index], prefix) {
			out = append(out, item)
		}
	}
	m.completionItems = out
	m.completionIndex = 0
	if len(out) == 0 {
		m.completionOpen = false
	}
	return m
}

// completionDetail is the dimmed signature column: labelDetails.detail wins,
// else the legacy Detail field (gopls puts the type/signature there).
func completionDetail(it lsp.CompletionItem) string {
	if it.LabelDetails != nil && it.LabelDetails.Detail != "" {
		return it.LabelDetails.Detail
	}
	return it.Detail
}

// completionOrigin is the right-aligned origin column: the candidate's package
// or import path (labelDetails.description).
func completionOrigin(it lsp.CompletionItem) string {
	if it.LabelDetails == nil {
		return ""
	}
	return it.LabelDetails.Description
}

func completionSortKey(it lsp.CompletionItem) string {
	if it.SortText != "" {
		return it.SortText
	}
	return it.Label
}

// acceptCompletion replaces the identifier prefix under the cursor with the
// selected item's insert text and closes the popup.
func (m Model) acceptCompletion() Model {
	if len(m.completionItems) == 0 {
		m.completionOpen = false
		return m
	}
	it := m.completionItems[input.Clamp(m.completionIndex, 0, len(m.completionItems)-1)]
	text := it.InsertText
	if text == "" {
		text = it.Label
	}
	itCopy := it
	m.sigLastAccepted = &itCopy // a "(" typed next still pins this item
	start := identStart(m.edit.line(), m.edit.cx)
	// Select the partial word so insert() replaces it (insert deletes the
	// selection first).
	m.edit.selection = charwiseSelection(textPosition{row: m.edit.cy, column: start})
	m.edit.insert(text)
	m = m.hlMarkLine(m.edit.cy)
	m.snapDirty = true
	m.completionOpen = false
	m.completionDismissed = false
	return m.flushBurst()
}

// completionKey consumes the popup's navigation/accept/dismiss keys while it is
// open; handled is false for any other key (the caller processes it normally).
func (m Model) completionKey(msg tea.KeyPressMsg) (Model, tea.Cmd, bool) {
	switch msg.String() {
	case "up":
		m.completionIndex = max(0, m.completionIndex-1)
		return m, nil, true
	case "down":
		m.completionIndex = min(len(m.completionItems)-1, m.completionIndex+1)
		return m, nil, true
	case "tab", "enter":
		return m.acceptCompletion(), nil, true
	case "esc":
		m.completionOpen = false
		m.completionDismissed = true
		return m, nil, true
	}
	return m, nil, false
}

// afterEditType manages the popup after a rune is typed: refilter an open popup,
// (re)request on "." or an identifier char, or close on anything else.
func (m Model) afterEditType(typed string) (tea.Model, tea.Cmd) {
	switch {
	case typed == ".":
		m.completionDismissed = false
		return m.requestCompletion()
	case isIdentifierText(typed):
		if m.completionOpen {
			return m.filterCompletions(), nil
		}
		if !m.completionDismissed {
			return m.requestCompletion()
		}
		return m, nil
	default:
		switch typed {
		case "(":
			m = m.pinSignatureOnParen()
		case ")":
			m = m.sigCloseParen()
		}
		// Non-identifier char ends the word: drop the popup and its suppression.
		m.completionOpen = false
		m.completionDismissed = false
		return m, nil
	}
}

// afterEditBackspace refilters an open popup after a delete, closing it once the
// prefix is gone.
func (m Model) afterEditBackspace() (tea.Model, tea.Cmd) {
	if !m.completionOpen {
		return m, nil
	}
	line := m.edit.line()
	if identStart(line, m.edit.cx) == m.edit.cx {
		m.completionOpen = false // backspaced to (or before) the word start
		return m, nil
	}
	return m.filterCompletions(), nil
}

// dismissPopup clears the dropdown alone (any non-typing key while it is
// open); the signature pin survives — arrowing around the argument list must
// not lose it.
func (m Model) dismissPopup() Model {
	m.completionOpen = false
	m.completionPending = false
	m.completionDismissed = false
	return m
}

// closeCompletion clears popup state AND the signature pin (used when leaving
// edit mode / opening an overlay).
func (m Model) closeCompletion() Model {
	return m.dismissPopup().sigUnpin()
}

// sigUnpin clears all pin state, including the accepted-item memory.
func (m Model) sigUnpin() Model {
	m.sigPinned = nil
	m.sigDepth = 0
	m.sigLine, m.sigCol, m.sigAnchor = 0, 0, 0
	m.sigLastAccepted = nil
	return m
}

// completionMatchesWord reports whether the typed word is this candidate:
// its label, or its insert text (which is what accept actually wrote).
func completionMatchesWord(it lsp.CompletionItem, word string) bool {
	return it.Label == word || (it.InsertText != "" && it.InsertText == word)
}

// pinSignatureOnParen runs after a "(" was inserted (the cursor sits just past
// it). An existing pin only deepens (a nested call); otherwise the word before
// the paren is matched against the popup's candidates — selected row first,
// then the filtered list, the raw list, and finally the just-accepted item —
// and a match pins that function's signature row.
func (m Model) pinSignatureOnParen() Model {
	if m.sigPinned != nil {
		m.sigDepth++
		return m
	}
	line := m.edit.line()
	parenCol := m.edit.cx - 1 // the "(" itself
	if parenCol < 0 || parenCol > len(line) {
		return m
	}
	start := identStart(line, parenCol)
	if start == parenCol {
		return m // no word before the paren (e.g. "if (")
	}
	word := string(line[start:parenCol])

	var pick *lsp.CompletionItem
	if m.completionOpen && len(m.completionItems) > 0 {
		sel := m.completionItems[input.Clamp(m.completionIndex, 0, len(m.completionItems)-1)]
		if completionMatchesWord(sel, word) {
			pick = &sel
		}
	}
	if pick == nil && m.completionOpen {
		for _, it := range m.completionItems {
			if completionMatchesWord(it, word) {
				pick = &it
				break
			}
		}
		if pick == nil {
			for _, it := range m.completionAll {
				if completionMatchesWord(it, word) {
					pick = &it
					break
				}
			}
		}
	}
	if pick == nil && m.sigLastAccepted != nil && completionMatchesWord(*m.sigLastAccepted, word) {
		pick = m.sigLastAccepted
	}
	if pick == nil {
		return m
	}
	it := *pick
	m.sigPinned = &it
	m.sigDepth = 1
	m.sigLine, m.sigCol, m.sigAnchor = m.edit.cy, parenCol, start
	return m
}

// sigCloseParen handles a typed ")": the pin drops when the depth unwinds.
func (m Model) sigCloseParen() Model {
	if m.sigPinned == nil {
		return m
	}
	if m.sigDepth--; m.sigDepth <= 0 {
		return m.sigUnpin()
	}
	return m
}

// sigAfterBackspace adjusts the pin after a delete: a line join unpins
// outright (a selection delete already did, deleteEditSelection); removing a
// "(" or ")" rebalances the depth; and a delete that lands the cursor at or
// before the pinned "(" unpins.
func (m Model) sigAfterBackspace(deleted rune, joined bool) Model {
	if m.sigPinned == nil {
		return m
	}
	if joined {
		return m.sigUnpin()
	}
	switch deleted {
	case '(':
		if m.sigDepth--; m.sigDepth <= 0 {
			return m.sigUnpin()
		}
	case ')':
		m.sigDepth++
	}
	return m.sigCheckCursor()
}

// sigCheckCursor unpins when the cursor left the pinned call: a different
// line, or walking back to (or past) the opening "(".
func (m Model) sigCheckCursor() Model {
	if m.sigPinned == nil {
		return m
	}
	if m.edit.cy != m.sigLine || m.edit.cx <= m.sigCol {
		return m.sigUnpin()
	}
	return m
}
