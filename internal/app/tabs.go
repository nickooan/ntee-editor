package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nickooan/ntee-editor/internal/store"
)

// Tabs: every opened file becomes a tab (rels in m.tabs, display order). The
// list and active index persist in the store on every mutation, so a crash or
// relaunch restores the working set.

// addTab makes rel the active tab, appending it if new. Idempotent.
func (m Model) addTab(rel string) Model {
	for i, t := range m.tabs {
		if t == rel {
			m.tabActive = i
			m.persistTabs()
			return m
		}
	}
	m.tabs = append(m.tabs, rel)
	m.tabActive = len(m.tabs) - 1
	m.persistTabs()
	return m
}

func (m Model) persistTabs() {
	_ = m.db.SaveTabs(store.Tabs{Paths: m.tabs, Active: m.tabActive, Cursors: m.cursorMem})
}

// recordCursor remembers the active file's cursor (persisted in the tabs
// record) so returning to its tab restores the position.
func (m Model) recordCursor() Model {
	if m.openFile == nil {
		return m
	}
	m = m.rememberCursor()
	m.persistTabs()
	return m
}

// rememberCursor updates the in-memory cursor map without persisting tabs,
// for callers (showFile) that persist tabs right after adding/activating the
// incoming tab.
func (m Model) rememberCursor() Model {
	if m.openFile == nil {
		return m
	}
	m.cursorMem[m.openRel] = store.TabCursor{Cy: m.edit.cy, Cx: m.edit.cx}
	return m
}

// activateTab opens the i-th tab. A tab whose file has vanished is dropped
// (lazily) rather than erroring forever.
func (m Model) activateTab(i int) Model {
	if len(m.tabs) == 0 {
		return m
	}
	i = min(max(i, 0), len(m.tabs)-1)
	rel := m.tabs[i]
	if _, err := os.Stat(filepath.Join(m.root, rel)); err != nil && m.draftSet[rel] {
		// A new file switched away from before its first save: its work lives
		// in the draft, so reopen it as new rather than dropping the tab.
		return m.closeCompletion().openNewFileAt(rel)
	} else if err != nil {
		m.tabs = append(m.tabs[:i], m.tabs[i+1:]...)
		if m.tabActive >= len(m.tabs) {
			m.tabActive = max(0, len(m.tabs)-1)
		}
		m.persistTabs()
		m.errText = "file gone: " + filepath.Base(rel)
		return m
	}
	m = m.closeCompletion()
	return m.openFileAt(rel) // stash/restore/addTab happen inside
}

// cycleTab (Shift+Tab) focuses the next tab left→right, wrapping.
func (m Model) cycleTab() Model {
	if len(m.tabs) < 2 {
		return m
	}
	return m.activateTab((m.tabActive + 1) % len(m.tabs))
}

// findTab resolves a user-typed name: exact rel, then exact base name, then
// base-name prefix; first match wins.
func (m Model) findTab(arg string) (int, bool) {
	for i, rel := range m.tabs {
		if rel == arg {
			return i, true
		}
	}
	for i, rel := range m.tabs {
		if filepath.Base(rel) == arg {
			return i, true
		}
	}
	for i, rel := range m.tabs {
		if strings.HasPrefix(filepath.Base(rel), arg) {
			return i, true
		}
	}
	return 0, false
}

// tabDirty reports whether tab i should render red: the active tab from the
// live buffer, inactive tabs from having a stashed draft.
func (m Model) tabDirty(i int) bool {
	if i < 0 || i >= len(m.tabs) {
		return false
	}
	if i == m.tabActive && m.tabs[i] == m.openRel {
		return m.edit.dirty
	}
	return m.draftSet[m.tabs[i]]
}

func (m Model) tabIsUnsaved(relativePath string) bool {
	return m.draftSet[relativePath] || (relativePath == m.openRel && m.edit.dirty)
}

func (m Model) closeTabCandidates(shouldClose func(tabIndex int) bool) (Model, int, int) {
	closedCount := 0
	keptUnsaved := 0
	remaining := make([]string, 0, len(m.tabs))
	activePath := m.openRel
	if activePath == "" && m.tabActive >= 0 && m.tabActive < len(m.tabs) {
		activePath = m.tabs[m.tabActive]
	}
	for index, relativePath := range m.tabs {
		if shouldClose(index) {
			if m.tabIsUnsaved(relativePath) {
				keptUnsaved++
			} else {
				delete(m.cursorMem, relativePath)
				closedCount++
				continue
			}
		}
		remaining = append(remaining, relativePath)
	}
	m.tabs = remaining
	for index, relativePath := range m.tabs {
		if relativePath == activePath {
			m.tabActive = index
			break
		}
	}
	m.persistTabs()
	return m, closedCount, keptUnsaved
}

func (m Model) closeTabsSide(left bool) Model {
	low, high := 0, m.tabActive
	if !left {
		low, high = m.tabActive+1, len(m.tabs)
	}
	var keptUnsaved int
	m, _, keptUnsaved = m.closeTabCandidates(func(tabIndex int) bool {
		return tabIndex >= low && tabIndex < high
	})
	if keptUnsaved > 0 {
		m.notice = fmt.Sprintf("kept %d unsaved tab(s)", keptUnsaved)
	}
	return m
}

func (m Model) closeOtherTabs() Model {
	activeIndex := m.tabActive
	var closedCount, keptUnsaved int
	m, closedCount, keptUnsaved = m.closeTabCandidates(func(tabIndex int) bool {
		return tabIndex != activeIndex
	})
	switch {
	case closedCount > 0 && keptUnsaved > 0:
		m.notice = fmt.Sprintf("cleared %s · kept %d unsaved tab(s)", tabCountText(closedCount), keptUnsaved)
	case keptUnsaved > 0:
		m.notice = fmt.Sprintf("kept %d unsaved tab(s)", keptUnsaved)
	case closedCount > 0:
		m.notice = fmt.Sprintf("cleared %s", tabCountText(closedCount))
	}
	return m
}

func (m Model) otherTabCounts() (cleanCount, unsavedCount int) {
	for index, relativePath := range m.tabs {
		if index == m.tabActive {
			continue
		}
		if m.tabIsUnsaved(relativePath) {
			unsavedCount++
		} else {
			cleanCount++
		}
	}
	return cleanCount, unsavedCount
}

func (m Model) activeTabName() string {
	if m.tabActive >= 0 && m.tabActive < len(m.tabs) {
		return filepath.Base(m.tabs[m.tabActive])
	}
	if m.openRel != "" {
		return filepath.Base(m.openRel)
	}
	return ""
}

func tabCountText(count int) string {
	if count == 1 {
		return "1 tab"
	}
	return fmt.Sprintf("%d tabs", count)
}

// tabCommand handles `tab <name|cl|cr>` from the : and @exec bars. ok is false
// when the input was invalid (the caller may stay in its bar).
func (m Model) tabCommand(arg string) (Model, bool) {
	switch arg {
	case "":
		m.errText = "tab needs a name, cl, or cr"
		return m, false
	case "cl", "close-left":
		return m.closeTabsSide(true), true
	case "cr", "close-right":
		return m.closeTabsSide(false), true
	default:
		i, ok := m.findTab(arg)
		if !ok {
			m.errText = "no tab: " + arg
			return m, false
		}
		return m.activateTab(i), true
	}
}
