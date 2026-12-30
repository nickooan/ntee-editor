package app

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/syntax"
	"github.com/nickooan/ntee-editor/internal/view"
)

// synchronousHighlightLimitBytes is the largest file tokenized on the UI
// goroutine. Non-native chroma grammars take ~1 ms per KB, so keeping this
// under a half-frame prevents stutters on open/save/undo; larger files are
// tokenized by a background job and land through highlightReadyMsg.
const synchronousHighlightLimitBytes = 8 << 10

// twoStageHighlightThresholdBytes is the smallest file that runs a fast
// viewport-prefix pass before the full-file pass. Below this, a single full
// pass is already fast enough that running two passes would add overhead.
const twoStageHighlightThresholdBytes = 64 << 10

// viewportHighlightMarginLines extends Stage 1 past the visible bottom row so
// small scrolls land on already-colored lines while Stage 2 finishes.
const viewportHighlightMarginLines = 120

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
	fullContent  string // carried through a partial Stage 1 pass to feed Stage 2
	contentBytes int    // len(full content), kept for the cache budget
	editRevision int    // m.edit.rev when asked, to tell whether the user typed since
	partial      bool   // true for Stage 1 viewport-prefix tokenize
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
// request replaces a waiting one. For large files opened near the top, Stage 1
// tokenizes a prefix from byte 0 through visibleBottomLine + margin so visible
// colors paint quickly with accurate multi-line state, then queues Stage 2.
func (m Model) requestHighlight(key highlightKey, content string, visibleBottomLine int) Model {
	m.highlightGeneration++
	if prefixBytes := highlightPrefixByteLimit(content, visibleBottomLine); prefixBytes > 0 {
		m.highlightDue = &highlightRequest{
			generation:   m.highlightGeneration,
			key:          key,
			fileName:     m.openFile.FileName,
			content:      content[:prefixBytes],
			fullContent:  content,
			contentBytes: len(content),
			editRevision: m.edit.rev,
			partial:      true,
		}
		return m
	}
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

// highlightPrefixByteLimit returns the byte offset right after the line break
// ending visibleBottomLine + viewportHighlightMarginLines, or 0 when a single
// full-file pass is better (small file, or prefix is at least half the file).
func highlightPrefixByteLimit(content string, visibleBottomLine int) int {
	if len(content) < twoStageHighlightThresholdBytes {
		return 0
	}
	targetLines := max(1, visibleBottomLine+viewportHighlightMarginLines)
	halfBytes := len(content) / 2
	if strings.IndexByte(content, '\r') < 0 {
		offset := 0
		for range targetLines {
			newline := strings.IndexByte(content[offset:], '\n')
			if newline < 0 {
				return 0
			}
			offset += newline + 1
			if offset >= halfBytes {
				return 0
			}
		}
		return offset
	}
	offset := 0
	linesSeen := 0
	for offset < len(content) && linesSeen < targetLines {
		ch := content[offset]
		offset++
		if ch == '\r' {
			if offset < len(content) && content[offset] == '\n' {
				offset++
			}
			linesSeen++
		} else if ch == '\n' {
			linesSeen++
		}
		if offset >= halfBytes {
			return 0
		}
	}
	if linesSeen < targetLines {
		return 0
	}
	return offset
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
func withHighlightJob(m *Model, cmd tea.Cmd) (tea.Cmd, bool) {
	changed := false
	for !m.highlightRunning && (m.highlightDue != nil || m.highlightSearchDue != nil) {
		due := m.highlightDue
		if due == nil {
			due = m.highlightSearchDue
			m.highlightSearchDue = nil
		} else {
			m.highlightDue = nil
		}
		changed = true
		if rows, cached := m.highlightResults.get(due.key); cached {
			*m = m.applyHighlightRows(*due, rows)
			continue
		}
		m.highlightRunning = true
		m.highlightRunningKey, m.highlightRunningGeneration = due.key, due.generation
		request := *due
		cmd = tea.Batch(cmd, func() tea.Msg {
			rows := tokenizeHighlights(request.fileName, request.content)
			if request.partial && len(rows) > 0 {
				// Stage 1 cuts right after a line break so line-ending rules match;
				// drop the trailing empty row produced after that break.
				rows = rows[:len(rows)-1]
			}
			request.content = "" // the message need not keep the tokenized text alive
			return highlightReadyMsg{request: request, rows: rows}
		})
		break
	}
	return cmd, changed
}

// handleHighlightReady caches a finished tokenize and lands it where it is
// still wanted. A partial Stage 1 pass lands its prefix rows without caching
// and queues Stage 2 for the full file when the request is still current.
func (m Model) handleHighlightReady(msg highlightReadyMsg) (tea.Model, tea.Cmd) {
	m.highlightRunning = false
	if msg.request.partial {
		m = m.applyPartialHighlightRows(msg.request, msg.rows)
		if m.openFile != nil &&
			msg.request.key.path == m.openFile.Path &&
			msg.request.key.styleEpoch == m.highlightStyleEpoch &&
			msg.request.generation != 0 &&
			msg.request.generation == m.highlightGeneration &&
			m.highlightDue == nil &&
			msg.request.fullContent != "" {
			m.highlightDue = &highlightRequest{
				generation:   msg.request.generation,
				key:          msg.request.key,
				fileName:     msg.request.fileName,
				content:      msg.request.fullContent,
				contentBytes: msg.request.contentBytes,
				editRevision: msg.request.editRevision,
			}
		}
		return m, nil
	}
	if msg.request.key.styleEpoch == m.highlightStyleEpoch {
		m.highlightResults.put(msg.request.key, msg.rows, msg.request.contentBytes)
	}
	return m.applyHighlightRows(msg.request, msg.rows), nil
}

// applyPartialHighlightRows lands Stage 1 prefix rows onto hlLines (and any
// matching search snapshot) while keeping hlRowsPending true for Stage 2.
func (m Model) applyPartialHighlightRows(request highlightRequest, prefixRows [][]view.HighlightSegment) Model {
	if m.openFile == nil || request.key.path != m.openFile.Path || request.key.styleEpoch != m.highlightStyleEpoch {
		return m
	}
	if (m.mode == modeSearch || m.mode == modeSearchExec) && m.searchContentHash == request.key.hash && len(m.searchHl) > 0 {
		limit := min(len(prefixRows), len(m.searchHl))
		copy(m.searchHl[:limit], prefixRows[:limit])
	}
	if request.generation == 0 || request.generation != m.highlightGeneration {
		return m
	}
	if !m.highlightTracksBuffer() || m.edit.rev == request.editRevision {
		if len(m.hlLines) > 0 {
			updated := slices.Clone(m.hlLines)
			limit := min(len(prefixRows), len(updated))
			copy(updated[:limit], prefixRows[:limit])
			m.hlLines = updated
		}
		m.hlRowsPending = true
		return m
	}
	// User typed while Stage 1 ran: only adopt prefix rows that still spell
	// their current line, leaving later rows as carried.
	updated := slices.Clone(m.hlLines)
	if len(updated) != len(m.edit.lines) {
		updated = make([][]view.HighlightSegment, len(m.edit.lines))
	}
	limit := min(len(prefixRows), len(m.edit.lines))
	for index := range limit {
		if highlightRowSpells(prefixRows[index], m.edit.lines[index]) {
			updated[index] = prefixRows[index]
		}
	}
	m.hlLines = updated
	m.hlRowsPending = true
	return m
}

// applyHighlightRows lands a result on hlLines when it is for the current
// generation of the open file, and on the frozen search snapshot when that
// holds the same content.
func (m Model) applyHighlightRows(request highlightRequest, rows [][]view.HighlightSegment) Model {
	if m.openFile == nil || request.key.path != m.openFile.Path || request.key.styleEpoch != m.highlightStyleEpoch {
		return m
	}
	if (m.mode == modeSearch || m.mode == modeSearchExec) && m.searchContentHash == request.key.hash && m.searchHl != nil {
		m.searchHl = rows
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
