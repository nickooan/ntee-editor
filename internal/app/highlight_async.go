package app

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/syntax"
	"github.com/nickooan/ntee-editor/internal/view"
)

// synchronousHighlightLimitBytes is the largest file tokenized on the UI
// goroutine. Chroma takes about a millisecond per KB, so this is one frame;
// a larger file is tokenized by a background job and its rows land through
// highlightReadyMsg.
const synchronousHighlightLimitBytes = 16 << 10

// tokenizeHighlights is syntax.HighlightLines; tests swap it to count calls.
var tokenizeHighlights = syntax.HighlightLines

// highlightKey names one highlight result: a file's content in one style.
type highlightKey struct {
	path       string // absolute: relative paths repeat across roots
	hash       string
	styleEpoch int
}

// highlightRequest is a tokenize waiting for, or running on, the job.
type highlightRequest struct {
	generation   int // highlightGeneration it was asked at; 0 for a search-only request
	key          highlightKey
	fileName     string
	content      string // dropped once tokenized
	contentBytes int    // len(content), kept for the cache budget
	editRevision int    // m.edit.rev when asked, to tell whether the user typed since
}

// highlightReadyMsg lands a background tokenize.
type highlightReadyMsg struct {
	request highlightRequest
	rows    [][]view.HighlightSegment
}

// highlightKickMsg starts a job Init found pending: Init cannot mark it
// running, so it hands the start to the first Update.
type highlightKickMsg struct{}

// highlightResultCache keeps recent results so switching back to a tab, or
// undoing to a state already seen, colors at once instead of tokenizing
// again. It is bounded by the source bytes its entries were made from.
// Entries are never handed out directly: hlMarkLine and the splice helpers
// rewrite the outer slice in place, so get returns a copy.
type highlightResultCache struct {
	entries     []highlightCacheEntry // least recently used first
	sourceBytes int
}

type highlightCacheEntry struct {
	key         highlightKey
	rows        [][]view.HighlightSegment
	sourceBytes int
}

// highlightCacheBudgetBytes bounds the cached results by source size; the
// rows hold roughly ten times that.
const highlightCacheBudgetBytes = 2 << 20

func (cache *highlightResultCache) get(key highlightKey) ([][]view.HighlightSegment, bool) {
	if cache == nil {
		return nil, false
	}
	for index, entry := range cache.entries {
		if entry.key == key {
			cache.entries = append(slices.Delete(cache.entries, index, index+1), entry)
			return slices.Clone(entry.rows), true
		}
	}
	return nil, false
}

func (cache *highlightResultCache) put(key highlightKey, rows [][]view.HighlightSegment, sourceBytes int) {
	if cache == nil || rows == nil || sourceBytes > highlightCacheBudgetBytes {
		return
	}
	for index, entry := range cache.entries {
		if entry.key == key {
			cache.sourceBytes -= entry.sourceBytes
			cache.entries = slices.Delete(cache.entries, index, index+1)
			break
		}
	}
	cache.entries = append(cache.entries, highlightCacheEntry{key: key, rows: slices.Clone(rows), sourceBytes: sourceBytes})
	cache.sourceBytes += sourceBytes
	for cache.sourceBytes > highlightCacheBudgetBytes {
		cache.sourceBytes -= cache.entries[0].sourceBytes
		cache.entries = slices.Delete(cache.entries, 0, 1)
	}
}

func (cache *highlightResultCache) clear() {
	if cache != nil {
		cache.entries, cache.sourceBytes = nil, 0
	}
}

// highlightTracksBuffer reports whether the open file's highlights follow
// the edit buffer rather than the on-disk snapshot. Search, diff-review, and
// conflict-solving modes always sit on top of a live edit session, so the
// buffer is the truth there too (conflict mode even mutates it in place).
// The inspection dashboard, the external-message history over it, and review
// mode only pause whatever mode they opened over.
func (m Model) highlightTracksBuffer() bool {
	mode := m.mode
	switch mode {
	case modeReview:
		mode = m.review.previousMode
	case modeInspect, modeExternalHistory:
		mode = m.inspectPrevMode
	}
	return mode == modeEdit || mode == modeSearch || mode == modeSearchExec ||
		mode == modeDiff || mode == modeConflict || mode == modeOpenAPI ||
		mode == modeBlame || mode == modeGraphQL
}

// highlightKeyFor names the open file's content in the current style.
func (m Model) highlightKeyFor(hash string) highlightKey {
	return highlightKey{path: m.openFile.Path, hash: hash, styleEpoch: m.highlightStyleEpoch}
}

// highlightPendingFor reports whether a job for key will still land on
// hlLines: the one waiting, or the one running for the current generation.
func (m Model) highlightPendingFor(key highlightKey) bool {
	if m.highlightDue != nil && m.highlightDue.key == key {
		return true
	}
	return m.highlightRunning && m.highlightRunningKey == key && m.highlightRunningGeneration == m.highlightGeneration
}

// highlightJobFor reports whether a job for key is waiting or running at
// all, whatever it lands on.
func (m Model) highlightJobFor(key highlightKey) bool {
	for _, due := range []*highlightRequest{m.highlightDue, m.highlightSearchDue} {
		if due != nil && due.key == key {
			return true
		}
	}
	return m.highlightRunning && m.highlightRunningKey == key
}

// requestHighlight asks the job to tokenize content for hlLines; a later
// request replaces a waiting one.
func (m Model) requestHighlight(key highlightKey, content string) Model {
	m.highlightGeneration++
	m.highlightDue = &highlightRequest{
		generation:   m.highlightGeneration,
		key:          key,
		fileName:     m.openFile.FileName,
		content:      content,
		contentBytes: len(content),
		editRevision: m.edit.rev,
	}
	return m
}

// cancelHighlightRequest stops a waiting job and any running one from
// landing on hlLines (a running one still fills the cache).
func (m Model) cancelHighlightRequest() Model {
	m.highlightGeneration++
	m.highlightDue = nil
	return m
}

// withHighlightJob starts the waiting tokenize once nothing runs: one chroma
// job at a time, so holding undo on a big file cannot pile them up. Called
// after every Update, like withStagedTopsCheck. A request whose result was
// cached meanwhile lands at once instead.
func withHighlightJob(model tea.Model, cmd tea.Cmd) (tea.Model, tea.Cmd) {
	m, ok := model.(Model)
	if !ok || m.highlightRunning || (m.highlightDue == nil && m.highlightSearchDue == nil) {
		return model, cmd
	}
	due := m.highlightDue
	if due == nil {
		due = m.highlightSearchDue
		m.highlightSearchDue = nil
	} else {
		m.highlightDue = nil
	}
	if rows, cached := m.highlightResults.get(due.key); cached {
		m = m.applyHighlightRows(*due, rows)
		return withHighlightJob(m, cmd)
	}
	m.highlightRunning = true
	m.highlightRunningKey, m.highlightRunningGeneration = due.key, due.generation
	request := *due
	return m, tea.Batch(cmd, func() tea.Msg {
		rows := tokenizeHighlights(request.fileName, request.content)
		request.content = "" // the message need not keep the file alive
		return highlightReadyMsg{request: request, rows: rows}
	})
}

// handleHighlightReady caches a finished tokenize and lands it where it is
// still wanted.
func (m Model) handleHighlightReady(msg highlightReadyMsg) (tea.Model, tea.Cmd) {
	m.highlightRunning = false
	if msg.request.key.styleEpoch == m.highlightStyleEpoch {
		m.highlightResults.put(msg.request.key, msg.rows, msg.request.contentBytes)
	}
	return m.applyHighlightRows(msg.request, msg.rows), nil
}

// applyHighlightRows lands a result on hlLines when it is for the current
// generation of the open file, and on the frozen search snapshot when that
// holds the same content.
func (m Model) applyHighlightRows(request highlightRequest, rows [][]view.HighlightSegment) Model {
	if m.openFile == nil || request.key.path != m.openFile.Path || request.key.styleEpoch != m.highlightStyleEpoch {
		return m
	}
	if (m.mode == modeSearch || m.mode == modeSearchExec) && m.searchContentHash == request.key.hash && m.searchHl != nil {
		m.searchHl = slices.Clone(rows)
	}
	if request.generation == 0 || request.generation != m.highlightGeneration {
		return m
	}
	if !m.highlightTracksBuffer() || m.edit.rev == request.editRevision {
		m.hlLines, m.hlRowsPending = slices.Clone(rows), false
		return m
	}
	// The user typed while it ran: take the rows that still spell their
	// line and leave the rest as they are; the next rescan completes them.
	m.hlLines = mergeHighlightRows(m.hlLines, rows, m.edit.lines)
	m.hlRowsPending = true
	return m
}

// carriedHighlightRows keeps, for each of lines, a previous row that spells
// it exactly — at the same index, else at the same distance from the end
// (an undone block above shifts everything below) — and leaves the others
// nil (plain). The segments are what gets drawn, so a row that does not
// spell its line would show the wrong text, not just the wrong colors.
func carriedHighlightRows(previous [][]view.HighlightSegment, lines []string) [][]view.HighlightSegment {
	return mergeHighlightRows(make([][]view.HighlightSegment, len(lines)), previous, lines)
}

// mergeHighlightRows is current with each row replaced by the row of
// candidates that spells the line (index-aligned, else tail-aligned).
func mergeHighlightRows(current, candidates [][]view.HighlightSegment, lines []string) [][]view.HighlightSegment {
	merged := make([][]view.HighlightSegment, len(lines))
	tailOffset := len(candidates) - len(lines)
	for index, line := range lines {
		if index < len(current) && highlightRowSpells(current[index], line) {
			merged[index] = current[index]
		}
		switch {
		case index < len(candidates) && highlightRowSpells(candidates[index], line):
			merged[index] = candidates[index]
		case index+tailOffset >= 0 && index+tailOffset < len(candidates) && highlightRowSpells(candidates[index+tailOffset], line):
			merged[index] = candidates[index+tailOffset]
		}
	}
	return merged
}

// highlightRowSpells reports whether segments' texts make up line exactly.
// A nil row spells nothing (it renders the line plain, which is never
// wrong), so it is never carried over a non-empty line.
func highlightRowSpells(segments []view.HighlightSegment, line string) bool {
	if segments == nil {
		return false
	}
	rest := line
	for _, segment := range segments {
		if !strings.HasPrefix(rest, segment.Text) {
			return false
		}
		rest = rest[len(segment.Text):]
	}
	return rest == ""
}
