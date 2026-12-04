package app

import (
	"slices"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/keymap"
	"github.com/nickooan/ntee-editor/internal/store"
	"github.com/nickooan/ntee-editor/internal/view"
)

// enterSearch opens the in-file search over a frozen copy of content,
// remembering the mode to return to. The frozen content is tokenized so the
// search view keeps syntax colors (same size gate as the file pane).
func (m Model) enterSearch(prev mode, content string) Model {
	m.searchPrevMode = prev
	m.searchInput = ""
	m.searchFocused = 0
	m = m.freezeSearchSnapshot(content)
	m.mode = modeSearch
	return m
}

// freezeSearchSnapshot (re)freezes the search view's content and its syntax
// colors — on search entry, and again after a searchReplace mutates the
// buffer (the old snapshot would show pre-replace text and offsets).
func (m Model) freezeSearchSnapshot(content string) Model {
	m.searchContent = content
	m.searchHl, m.searchContentHash = nil, ""
	if m.openFile == nil {
		return m
	}
	if kb := m.cfg.Editor.MaxHighlightKB; kb > 0 && len(content) > kb*1024 {
		return m
	}
	hash, ok := m.edit.hashIfJoined(content)
	if !ok {
		hash = store.ContentHash(content)
	}
	m.searchContentHash = hash
	return m.withSearchHighlights(content, hash, nil)
}

// withSearchHighlights fills searchHl for the frozen content: hlLines when
// they are a complete highlight of it (a save or a replace just made them),
// else a cached result, else a tokenize — here for a small file, by the
// background job for a larger one, showing meanwhile the rows of previous
// (or of hlLines) that spell their line.
func (m Model) withSearchHighlights(content, hash string, previous [][]view.HighlightSegment) Model {
	if rows := m.reusableHighlights(hash); rows != nil {
		m.searchHl = rows
		return m
	}
	key := m.highlightKeyFor(hash)
	if rows, ok := m.highlightResults.get(key); ok {
		m.searchHl = rows
		return m
	}
	if len(content) <= synchronousHighlightLimitBytes {
		rows := tokenizeHighlights(m.openFile.FileName, content)
		m.highlightResults.put(key, rows, len(content))
		m.searchHl = rows
		return m
	}
	if previous == nil && m.hlPath == m.openRel {
		previous = m.hlLines
	}
	m.searchHl = carriedHighlightRows(previous, m.searchMC.splitLines(content))
	if !m.highlightJobFor(key) {
		m.highlightSearchDue = &highlightRequest{key: key, fileName: m.openFile.FileName, content: content, contentBytes: len(content), editRevision: m.edit.rev}
	}
	return m
}

// reusableHighlights is a copy of hlLines when they are a complete rescan of
// the content hashing to hash, so search need not tokenize the whole file
// again; nil otherwise.
func (m Model) reusableHighlights(hash string) [][]view.HighlightSegment {
	if m.hlLines == nil || m.hlRowsPending || m.hlPath != m.openRel || m.hlHash != hash {
		return nil
	}
	return slices.Clone(m.hlLines)
}

func (m Model) handleSearchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch {
	case m.keys.Matches(keymap.Find, k):
		return m.nextMatch(1), nil
	case m.keys.Matches(keymap.Exec, k):
		if m.searchInput != "" && len(m.searchMatches()) > 0 {
			return m.enterSearchExec(), nil
		}
		m.errText = "no matches to act on"
		return m, nil
	}
	switch k {
	case "esc":
		m.mode = m.searchPrevMode
	case "enter":
		m = m.acceptSearch()
	case "up":
		m = m.nextMatch(-1)
	case "down":
		m = m.nextMatch(1)
	case "backspace":
		if runes := []rune(m.searchInput); len(runes) > 0 {
			m.searchInput = string(runes[:len(runes)-1])
			m = m.focusNearestMatch()
		}
	case "space":
		m.searchInput += " "
		m = m.focusNearestMatch()
	default:
		if t := keyText(msg); t != "" {
			m.searchInput += t
			m = m.focusNearestMatch()
		}
	}
	return m, nil
}

// focusNearestMatch focuses the first match at/after the edit cursor line
// (wrapping to the file's first match), so a typed search starts near the
// editing position instead of the top of the file.
func (m Model) focusNearestMatch() Model {
	m.searchFocused = 0
	if m.searchPrevMode != modeEdit {
		return m
	}
	for i, mt := range m.searchMatches() {
		if mt.LineIndex >= m.edit.cy {
			m.searchFocused = i
			break
		}
	}
	return m
}

// nextMatch cycles the focused match (wrapping) in either direction.
func (m Model) nextMatch(direction int) Model {
	matches := m.searchMatches()
	if len(matches) == 0 {
		return m
	}
	n := len(matches)
	m.searchFocused = ((m.searchFocused+direction)%n + n) % n
	return m
}

// acceptSearch commits the focused match: in edit mode the cursor jumps onto
// it (byte offset → rune column — the single offset bridge); in view mode the
// match line is centered.
func (m Model) acceptSearch() Model {
	matches := m.searchMatches()
	m.mode = m.searchPrevMode
	if len(matches) == 0 || m.searchFocused >= len(matches) {
		return m
	}
	mt := matches[m.searchFocused]
	if m.searchPrevMode == modeEdit {
		m.edit.clearSelection()
		m.edit.cy = input.Clamp(mt.LineIndex, 0, len(m.edit.lines)-1)
		line := m.edit.lines[m.edit.cy]
		m.edit.cx = utf8.RuneCountInString(line[:clampByte(mt.Start, len(line))])
		return m.anchorCursorLine()
	}
	m.fileScrollY = anchorScroll(mt.LineIndex, m.contentHeight(), len(m.fileLines))
	return m
}

// anchorScroll positions line ~30% from the top of a pane of the given height.
func anchorScroll(line, height, totalLines int) int {
	return input.Clamp(line-height*3/10, 0, max(0, totalLines-1))
}

// anchorCursorLine scrolls the edit pane so the cursor line sits ~30% from
// the top — a landed match or jump target should never hug the bottom edge.
func (m Model) anchorCursorLine() Model {
	m.fileScrollY = anchorScroll(m.edit.cy, m.contentHeight(), len(m.edit.lines))
	return m
}
