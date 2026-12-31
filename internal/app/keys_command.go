package app

import (
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/filetree"
	"github.com/nickooan/ntee-editor/internal/fuzzy"
	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/keymap"
)

// enterCommand focuses the bottom : command bar.
func (m Model) enterCommand() Model {
	m.cmdPrevMode = m.mode
	m.cmdInput = ""
	m.cmdCursor = 0
	m.mode = modeCommand
	return m
}

func (m Model) handleCommandKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = m.cmdPrevMode
	case "enter":
		return m.executeCommand(strings.TrimSpace(m.cmdInput))
	default:
		m.cmdInput, m.cmdCursor = editLineInput(m.cmdInput, m.cmdCursor, msg)
	}
	return m, nil
}

func (m Model) executeCommand(cmd string) (tea.Model, tea.Cmd) {
	m.mode = m.cmdPrevMode
	if cmd == "" {
		return m, nil
	}
	name, arg, _ := strings.Cut(cmd, " ")
	arg = strings.TrimSpace(arg)

	switch name {
	// Save / quit / open have dedicated keys (Ctrl+S, Ctrl+Q, Ctrl+P and the
	// query bar), so they are intentionally not command-bar verbs.
	case "jump", "jp":
		if m.cmdPrevMode == modeEdit {
			idx, ok := parseJumpTarget(arg, len(m.edit.lines))
			if !ok {
				m.errText = "jump needs a line number, top, or end"
				break
			}
			m.edit.clearSelection()
			m.edit.cy = idx
			m.edit.cx = 0
			m = m.anchorCursorLine()
		} else if m.openFile != nil {
			idx, ok := parseJumpTarget(arg, len(m.fileLines))
			if !ok {
				m.errText = "jump needs a line number, top, or end"
				break
			}
			m.fileScrollY = input.Clamp(idx, 0, max(0, len(m.fileLines)-1))
		} else {
			m.errText = "no open file"
		}

	case "revert":
		// Works from any mode with an open file: loads the last "save"
		// snapshot into an edit session (undoable; Ctrl+S writes it).
		if m.openFile == nil {
			m.errText = "no open file"
			break
		}
		if session, locked := m.stagedReadOnly(); locked {
			m = m.refuseStagedEdit(session)
			break
		}
		snap, ok := m.db.LastSave(m.openRel)
		if !ok {
			m.errText = "no saved snapshot to revert to"
			break
		}
		if m.cmdPrevMode != modeEdit {
			m = m.beginEditSession(m.openFile.Content)
		}
		m.edit = newEditor(snap.Content)
		m.edit.dirty = snap.Content != strings.ReplaceAll(m.openFile.Content, "\r\n", "\n")
		m.snapDirty = true
		m = m.pushSnapshot("edit") // the revert itself is undoable
		m.mode = modeEdit
		m.notice = "reverted to last save — " + m.keys.Label(keymap.Save) + " to write"
		m = m.refreshFileHighlights()

	case "tab":
		// Name-jump lands in edit mode via openFileAt (superseding the
		// restored cmdPrevMode); close verbs just prune the tab list.
		m, _ = m.tabCommand(arg)

	case "refresh":
		// Force a full rebuild now, dropping the mtime-keyed dir cache so even
		// same-second external changes are picked up.
		filetree.ClearDirCache()
		m.corpusRebuilding = true
		m, gitCmd := m.maybeGitRefresh()
		return m, tea.Batch(m.rebuildCorpusCmd(), gitCmd)

	default:
		m.errText = "unknown command :" + name
	}
	return m, nil
}

// The finder's two variants share one overlay; the prompt is what tells them
// apart (and is matched by refreshFuzzyCandidates when a rebuild lands).
const (
	fuzzyPromptGoto        = "goto "
	fuzzyPromptUncommitted = "uncommitted "
	fuzzyPromptRepo        = "Repo: "
	fuzzyPromptReview      = "in review "
)

// fuzzyGotoCandidates builds the Ctrl+P list: recents first, then the rest of
// the corpus, directories last so an empty query stays a file list. It
// reorders queryPrepared — the corpus already prepared when it landed —
// rather than preparing 50k paths again on every open.
func (m Model) fuzzyGotoCandidates() []fuzzy.Prepared {
	prepared := m.queryPrepared
	if len(prepared) != len(m.corpus)+len(m.dirCorpus) {
		prepared = filetree.PrepareCorpus(m.corpus, m.dirCorpus)
	}
	recents := m.db.RecentFiles(20)
	if len(recents) == 0 {
		return slices.Clone(prepared)
	}
	recentRank := make(map[string]int, len(recents))
	for rank, recent := range recents {
		if _, seen := recentRank[recent.Path]; !seen {
			recentRank[recent.Path] = rank
		}
	}
	foundRecents := make([]fuzzy.Prepared, len(recents))
	found := make([]bool, len(recents))
	// Single allocation: reserve len(recents) leading slots, write non-recents
	// after them, then place matched recents directly in front.
	ordered := make([]fuzzy.Prepared, len(prepared)+len(recents))
	writeIndex := len(recents)
	for index, candidate := range prepared {
		if rank, recent := recentRank[candidate.Text]; recent && index < len(m.corpus) {
			foundRecents[rank], found[rank] = candidate, true
			continue
		}
		ordered[writeIndex] = candidate
		writeIndex++
	}
	foundCount := 0
	for _, ok := range found {
		if ok {
			foundCount++
		}
	}
	start := len(recents) - foundCount
	frontIndex := start
	for rank, candidate := range foundRecents {
		if found[rank] {
			ordered[frontIndex] = candidate
			frontIndex++
		}
	}
	return ordered[start:writeIndex]
}

// fuzzyUncommittedCandidates builds the Ctrl+U list: the corpus ∩ gitDirty
// intersection (dirs, deleted files, and rename origins in the dirty set are
// never in the walk corpus, so only openable files remain).
func (m Model) fuzzyUncommittedCandidates() []string {
	var ordered []string
	for _, rel := range m.corpus {
		if m.gitDirty[rel] {
			ordered = append(ordered, rel)
		}
	}
	return ordered
}

// openFuzzy opens the Ctrl+P finder. The corpus is the full project walk with
// recents moved to the front, so an empty query lists recently opened files.
func (m Model) openFuzzy() (Model, tea.Cmd) {
	m = m.closeCompletion()
	m, cmd := m.ensureCorpus()
	return m.showFuzzyPrepared(fuzzyPromptGoto, m.fuzzyGotoCandidates()), cmd
}

// showFuzzy opens the shared finder overlay over candidates; the prompt names
// the variant (refreshFuzzyCandidates and Enter dispatch on it).
func (m Model) showFuzzy(prompt string, candidates []string) Model {
	return m.showFuzzyPrepared(prompt, fuzzy.Prepare(candidates))
}

func (m Model) showFuzzyPrepared(prompt string, candidates []fuzzy.Prepared) Model {
	m.fuzzyOpen = true
	m.fuzzyQuery = ""
	m.fuzzyLastQuery = ""
	m.fuzzyIndex = 0
	m.fuzzyPrompt = prompt
	m.fuzzyCorpus = candidates
	m.fuzzyMatches = fuzzy.Filter("", m.fuzzyCorpus)
	return m
}

// openUncommitted opens the Ctrl+U finder: the same fuzzy overlay as Ctrl+P,
// but its corpus is only the files with uncommitted git changes (the corpus ∩
// gitDirty intersection — dirs, deleted files, and rename origins in the dirty
// set are never in the walk corpus, so only openable files remain). A fresh
// status refresh is batched so the set stays honest for the next open.
func (m Model) openUncommitted() (Model, tea.Cmd) {
	if !m.gitStatusEnabled() {
		m.errText = "not a git repository"
		return m, nil
	}
	if m.corpusBuiltAt.IsZero() {
		// The corpus ∩ gitDirty intersection is empty until the index lands.
		m, cmd := m.ensureCorpus() // make sure the build is in flight
		m.errText = "index building — try again shortly"
		return m, cmd
	}
	m = m.closeCompletion()
	m, cmd := m.ensureCorpus()
	ordered := m.fuzzyUncommittedCandidates()
	if len(ordered) == 0 {
		m.notice = "no uncommitted files"
		m, gitCmd := m.maybeGitRefresh()
		return m, tea.Batch(cmd, gitCmd)
	}

	m = m.showFuzzy(fuzzyPromptUncommitted, ordered)
	m, gitCmd := m.maybeGitRefresh()
	return m, tea.Batch(cmd, gitCmd)
}

// refreshFuzzyCandidates rebuilds an open finder's candidate list from the
// current corpus (and gitDirty for the uncommitted variant) when either input
// changes underneath it, preserving the typed filter and keeping the selection
// on the same file when it survives the refresh.
func (m Model) refreshFuzzyCandidates() Model {
	if !m.fuzzyOpen {
		return m
	}
	selected := m.fuzzySelectedPath()
	previousIndex := m.fuzzyIndex
	switch m.fuzzyPrompt {
	case fuzzyPromptUncommitted:
		m.fuzzyCorpus = fuzzy.Prepare(m.fuzzyUncommittedCandidates())
	case fuzzyPromptRepo:
		var ordered []string
		ordered, m.repoRels = m.repoPickerCandidates()
		m.fuzzyCorpus = fuzzy.Prepare(ordered)
	case fuzzyPromptReview:
		m.fuzzyCorpus = fuzzy.Prepare(m.reviewFuzzyCandidates())
	default:
		m.fuzzyCorpus = m.fuzzyGotoCandidates()
	}
	m.fuzzyLastQuery = "" // corpus replaced: cannot reuse prior match indices
	m = m.refreshFuzzy()  // re-filters the preserved fuzzyQuery, resets the index
	for i, match := range m.fuzzyMatches {
		if m.fuzzyCorpus[match.Index].Text == selected {
			m.fuzzyIndex = i
			return m
		}
	}
	m.fuzzyIndex = input.Clamp(previousIndex, 0, max(0, len(m.fuzzyMatches)-1))
	return m
}

// closeFuzzy hides the finder and releases the prepared corpus. That slice can
// be a few MB on a large workspace; there is no reason to keep it resident
// between opens, so drop it and let openFuzzy rebuild on demand.
func (m Model) closeFuzzy() Model {
	m.fuzzyOpen = false
	m.fuzzyCorpus = nil
	m.fuzzyMatches = nil
	m.fuzzyQuery = ""
	m.fuzzyLastQuery = ""
	m.fuzzyIndex = 0
	m.fuzzyPrompt = ""
	m.repoRels = nil
	return m
}

// workspaceLabel is the Ctrl+W row that roots the editor back at the opened
// directory, shown as its base name with a trailing slash.
func (m Model) workspaceLabel() string {
	return filepath.Base(m.workspaceRoot) + "/"
}

// repoPickerCandidates is the Ctrl+W list: the workspace itself first, then
// each nested git repo's workspace-relative directory. rels[i] is "" for the
// workspace row and the repo path for the others.
func (m Model) repoPickerCandidates() (labels, rels []string) {
	labels = append(labels, m.workspaceLabel())
	rels = append(rels, "")
	for _, rel := range m.workspaceRepos {
		labels = append(labels, rel+"/")
		rels = append(rels, rel)
	}
	return labels, rels
}

// openRepoPicker opens the Ctrl+W repo list. The opened directory has to be a
// workspace — a directory that is not itself a git repository. The list is
// repo roots only (plus the workspace row), filtered like Ctrl+P, and is the
// same whichever root the editor is currently at.
func (m Model) openRepoPicker() (Model, tea.Cmd) {
	if m.onlyFile != "" {
		m.errText = "single-file mode — open the folder to switch repos"
		return m, nil
	}
	if m.workspaceIsRepo {
		m.errText = "not a workspace directory"
		return m, nil
	}
	m = m.closeCompletion()
	labels, rels := m.repoPickerCandidates()
	m.repoRels = rels
	return m.showFuzzy(fuzzyPromptRepo, labels), nil
}

// selectWorkspaceRepo applies the Ctrl+W choice: it re-roots the editor at
// that repo ("" = the opened directory), so the tree, search, and git views
// all work on it alone. Choosing the current root just closes the picker.
func (m Model) selectWorkspaceRepo(rel string) (Model, tea.Cmd) {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	m = m.closeFuzzy()
	if rel == m.activeRepo {
		return m, nil
	}
	m, cmd := m.switchRoot(rel)
	if rel == "" {
		m.notice = "workspace " + strings.TrimSuffix(m.workspaceLabel(), "/")
	} else {
		m.notice = "repo " + rel
	}
	return m, cmd
}

func (m Model) handleFuzzyKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch {
	case m.keys.Matches(keymap.RepoPicker, k) && m.fuzzyPrompt != fuzzyPromptRepo:
		return m.openRepoPicker()
	case m.keys.Matches(keymap.RepoPicker, k), m.keys.Matches(keymap.GotoFile, k), m.keys.Matches(keymap.Uncommitted, k):
		return m.closeFuzzy(), nil
	}
	switch k {
	case "esc":
		m = m.closeFuzzy()
	case "enter":
		return m.confirmFuzzySelection()
	case "up", "shift+up":
		m.fuzzyIndex = max(0, m.fuzzyIndex-1)
	case "down", "shift+down":
		m.fuzzyIndex = min(max(0, len(m.fuzzyMatches)-1), m.fuzzyIndex+1)
	case "backspace":
		if runes := []rune(m.fuzzyQuery); len(runes) > 0 {
			m.fuzzyQuery = string(runes[:len(runes)-1])
			m = m.refreshFuzzy()
		}
	case "space":
		m.fuzzyQuery += " "
		m = m.refreshFuzzy()
	default:
		if t := keyText(msg); t != "" {
			m.fuzzyQuery += t
			m = m.refreshFuzzy()
		}
	}
	return m, nil
}

// confirmFuzzySelection activates the currently selected fuzzy row (shared by
// Enter and left-click): opens files (honoring #L<n>), drills into directories,
// switches workspace repos, or selects a review file.
func (m Model) confirmFuzzySelection() (tea.Model, tea.Cmd) {
	if len(m.fuzzyMatches) == 0 {
		return m.closeFuzzy(), nil
	}
	idx := input.Clamp(m.fuzzyIndex, 0, len(m.fuzzyMatches)-1)
	matchIndex := m.fuzzyMatches[idx].Index
	if m.fuzzyPrompt == fuzzyPromptRepo {
		rel := ""
		if matchIndex >= 0 && matchIndex < len(m.repoRels) {
			rel = m.repoRels[matchIndex]
		}
		return m.selectWorkspaceRepo(rel)
	}
	rel := m.fuzzyCorpus[matchIndex].Text
	if m.fuzzyPrompt == fuzzyPromptReview {
		return m.closeFuzzy().pauseAutoDrive().selectReviewPath(rel)
	}
	if strings.HasSuffix(rel, "/") {
		// Directory: drill down inside the finder instead of opening.
		m.fuzzyQuery = rel
		return m.refreshFuzzy(), nil
	}
	_, line := splitLineAnchor(m.fuzzyQuery) // read before closeFuzzy clears the query
	m = m.closeFuzzy()
	if m.mode == modeEdit {
		m = m.flushBurst() // keep the abandoned buffer reachable in history
	}
	return m.openFileAtLine(rel, line), nil
}

// fuzzySelectedPath mirrors the finder's current position in the sidebar:
// the selected candidate, or the drilled-in directory prefix when the
// filter has no matches. Empty when the finder is closed.
func (m Model) fuzzySelectedPath() string {
	if !m.fuzzyOpen {
		return ""
	}
	if len(m.fuzzyMatches) > 0 {
		idx := input.Clamp(m.fuzzyIndex, 0, len(m.fuzzyMatches)-1)
		return m.fuzzyCorpus[m.fuzzyMatches[idx].Index].Text
	}
	// No matches: keep the tree anchored to the query's directory part.
	searchText := m.fuzzySearchText()
	if i := strings.LastIndex(searchText, "/"); i >= 0 {
		return searchText[:i+1]
	}
	return ""
}

// fuzzySearchText is the finder query without its optional "#L<n>" line
// anchor: the anchor only matters on Enter, never for matching.
func (m Model) fuzzySearchText() string {
	searchText, _ := splitLineAnchor(m.fuzzyQuery)
	return searchText
}

func (m Model) refreshFuzzy() Model {
	searchText := m.fuzzySearchText()
	// Extending a non-directory query can only keep a subset of the previous
	// matches: narrow them instead of rescanning the full 50k corpus.
	if m.fuzzyLastQuery != "" && !strings.HasSuffix(m.fuzzyLastQuery, "/") &&
		len(searchText) > len(m.fuzzyLastQuery) && strings.HasPrefix(searchText, m.fuzzyLastQuery) {
		m.fuzzyMatches = fuzzy.FilterSubset(searchText, m.fuzzyCorpus, m.fuzzyMatches)
	} else {
		m.fuzzyMatches = fuzzy.Filter(searchText, m.fuzzyCorpus)
	}
	m.fuzzyLastQuery = searchText
	// Repo rows are directories the user selects, not drills into, so an
	// exact "repo/" query must stay in the list. The goto finder drops that
	// row: Enter-on-a-directory sets the query to the dir, and leaving it
	// ranked first would loop.
	if m.fuzzyPrompt == fuzzyPromptRepo {
		m.fuzzyIndex = 0
		return m
	}
	if q := strings.ToLower(searchText); strings.HasSuffix(q, "/") {
		kept := m.fuzzyMatches[:0]
		for _, match := range m.fuzzyMatches {
			// Only a directory row ends in "/" like q: skip lowercasing
			// (an allocation) for every file row.
			text := m.fuzzyCorpus[match.Index].Text
			if strings.HasSuffix(text, "/") && strings.ToLower(text) == q {
				continue
			}
			kept = append(kept, match)
		}
		m.fuzzyMatches = kept
	}
	m.fuzzyIndex = 0
	return m
}
