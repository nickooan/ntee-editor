package app

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/filetree"
	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/keymap"
	"github.com/nickooan/ntee-editor/internal/store"
	"github.com/nickooan/ntee-editor/internal/syntax"
	"github.com/nickooan/ntee-editor/internal/view"
)

// Repo-wide content search (Ctrl+G). Everything expensive runs off the UI
// goroutine: the file snapshot streams in per-batch Cmds (grepBatchMsg — each
// batch appends and schedules the next, so results are usable while indexing
// and closing the overlay cancels the rest of the chain), and searches are
// debounced (grepTickMsg) then scanned in a background Cmd (grepResultsMsg).
// Generation counters tag every message so stale batches, ticks, and results
// are dropped instead of clobbering newer state.

type grepFile struct {
	rel        string
	content    string  // CRLF-normalized; line boundaries match view.NormalizeLines
	lineStarts []int32 // byte offset of each line start; [0] == 0
	// hasNonASCIIFoldRunes: the content holds K or ſ, which (?i) folds onto
	// k and s, so a literal query naming those letters uses the regexp here.
	hasNonASCIIFoldRunes bool
}

type grepHit struct {
	rel    string
	line   int
	column int
}

// maxGrepResults caps the hit list per query.
const maxGrepResults = 200

// Grep loads matching files' contents into memory, so bound how much it will
// hold to avoid ballooning RAM on a huge corpus (the corpus itself is already
// capped by Tree.MaxIndexFiles, but each file's text is resident here).
const (
	maxGrepFiles = 10000
	maxGrepBytes = 200 << 20 // 200 MB
)

// grepDebounce delays the search after the last keystroke so intermediate
// queries never pay for a whole-snapshot scan.
const grepDebounce = 100 * time.Millisecond

// grepLoadBatch bounds how many files each parallel load round reads, so the
// maxGrepFiles/maxGrepBytes caps stop the walk with at most one batch of
// wasted reads.
const grepLoadBatch = 512

// grepBatchMsg delivers one background-loaded batch of the snapshot. nextStart
// is the corpus index the next batch begins at; the handler schedules it, so
// the chain ends naturally when a message is dropped as stale.
type grepBatchMsg struct {
	gen       int
	files     []grepFile
	nextStart int
}

// grepTickMsg fires when the debounce window after a query change elapses.
type grepTickMsg struct{ gen int }

// grepResultsMsg delivers a background scan's hits. coveredFiles is how many
// snapshot files (a prefix, in corpus order) the hits were searched over.
type grepResultsMsg struct {
	gen          int
	results      []grepHit
	coveredFiles int
}

// openGrep opens the overlay immediately and kicks off the snapshot load in
// the background. From edit mode with unsaved changes it asks the user to save
// first — Enter on a hit opens another file, which would silently discard the
// buffer.
func (m Model) openGrep() (Model, tea.Cmd) {
	m = m.closeCompletion()
	if m.mode == modeEdit && m.edit.dirty {
		m.errText = "unsaved changes — save (" + m.keys.Label(keymap.Save) + ") before repo search"
		return m, nil
	}
	if m.corpusBuiltAt.IsZero() {
		// Grep snapshots the corpus at open; an empty cold corpus would
		// silently search nothing.
		m, cmd := m.ensureCorpus() // make sure the build is in flight
		m.errText = "index building — try repo search again shortly"
		return m, cmd
	}
	m, corpusCmd := m.ensureCorpus()
	m = m.beginGrep(grepTargetOpenFile)
	m.grep.corpus = slices.Clone(m.corpus)
	return m, tea.Batch(corpusCmd, m.grepLoadBatchCmd(m.grep.gen, 0))
}

// grepTarget says where Enter on a hit goes: the project grep opens the file
// in edit mode; a scoped grep over an in-memory set (review mode) hands the
// hit back to the view that owns the set.
type grepTarget uint8

const (
	grepTargetOpenFile grepTarget = iota
	grepTargetReview
)

// beginGrep resets the overlay to an empty, loading session.
func (m Model) beginGrep(target grepTarget) Model {
	m.grep.open = true
	m.grep.target = target
	m.grep.query = ""
	m.grep.cursor = 0
	m.grep.index = 0
	m.grep.results = nil
	m.grep.corpus = nil
	m.grep.files = nil
	m.grep.fileIndex = nil
	m.grep.hlRel = ""
	m.grep.hl = nil
	m.grep.prevLines = nil
	m.grep.loading = true
	m.grep.loadBytes = 0
	m.grep.gen++
	m.grep.nextSearchGen() // invalidates any tick left over from a prior session
	m.grep.resultsGen = m.grep.searchGen
	m.grep.resultsCoverFiles = 0
	return m
}

// openGrepOver opens the overlay over an in-memory file set instead of the
// project corpus — nothing to load, so it is searchable at once. The files
// are taken as given (the caller already normalized and capped them).
func (m Model) openGrepOver(files []grepFile, target grepTarget) Model {
	m = m.closeCompletion()
	m = m.beginGrep(target)
	m.grep.loading = false
	m.grep.files = files
	m.grep.fileIndex = make(map[string]int, len(files))
	for i, file := range files {
		m.grep.fileIndex[file.rel] = i
		m.grep.loadBytes += len(file.content)
	}
	return m
}

// newGrepFile prepares content for grep.files: CRLF-normalized with its line
// starts indexed.
func newGrepFile(rel, content string) grepFile {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	return grepFile{rel: rel, content: content, lineStarts: buildLineStarts(content), hasNonASCIIFoldRunes: containsNonASCIIFoldRunes(content)}
}

// closeGrep hides the overlay and releases the snapshot — grep.files can hold
// hundreds of MB and nothing keeps it useful between opens.
func (m Model) closeGrep() Model {
	m.grep.open = false
	m.grep.loading = false
	m.grep.loadBytes = 0
	m.grep.corpus = nil
	m.grep.files = nil
	m.grep.fileIndex = nil
	m.grep.hlRel = ""
	m.grep.hl = nil
	m.grep.prevLines = nil
	return m
}

// grepLoadBatchCmd reads one batch of the corpus' file contents off the UI
// goroutine with a bounded worker pool and delivers it via grepBatchMsg. The
// handler appends the batch and schedules the next one, so the snapshot streams
// in and results over the loaded prefix are usable while indexing continues.
// The captured corpus slice and root are never mutated (the corpusMsg handler
// replaces m.corpus wholesale), so reading them from the workers is safe.
func (m Model) grepLoadBatchCmd(gen, start int) tea.Cmd {
	root := m.root
	corpus := m.grep.corpus
	sizeCap := m.cfg.Editor.MaxHighlightKB * 1024
	return func() tea.Msg {
		end := min(start+grepLoadBatch, len(corpus))
		batch := corpus[start:end]
		reader, ok := filetree.NewJailedReader(root)
		if !ok {
			return grepBatchMsg{gen: gen, nextStart: end}
		}
		slots := make([]*grepFile, len(batch))
		forEachParallel(len(batch), func(i int) {
			content, ok := reader.ReadTextMax(batch[i], sizeCap)
			if !ok {
				return
			}
			file := newGrepFile(batch[i], content)
			slots[i] = &file
		})
		files := make([]grepFile, 0, len(batch))
		for _, gf := range slots {
			if gf != nil {
				files = append(files, *gf)
			}
		}
		return grepBatchMsg{gen: gen, files: files, nextStart: end}
	}
}

// handleGrepBatch appends one loaded batch (in corpus order — batches arrive
// sequentially) and schedules the next. A search over the grown prefix fires
// when a query is typed and no search is pending — the pending case covers
// both an in-flight scan and an un-elapsed debounce, so batches never bypass
// the debounce or pile up scans. Completion always fires a final search: it is
// the guarantee that the displayed results cover the whole snapshot.
func (m Model) handleGrepBatch(msg grepBatchMsg) (tea.Model, tea.Cmd) {
	if !m.grep.open || msg.gen != m.grep.gen {
		return m, nil // stale: overlay closed or reopened — the chain ends here
	}
	truncated := false
	if m.grep.fileIndex == nil {
		m.grep.fileIndex = make(map[string]int, len(msg.files))
	}
	for _, gf := range msg.files {
		if len(m.grep.files) >= maxGrepFiles || m.grep.loadBytes >= maxGrepBytes {
			truncated = true
			break
		}
		m.grep.fileIndex[gf.rel] = len(m.grep.files)
		m.grep.files = append(m.grep.files, gf)
		m.grep.loadBytes += len(gf.content)
	}
	done := truncated || msg.nextStart >= len(m.grep.corpus)
	var cmds []tea.Cmd
	if done {
		m.grep.loading = false
		if truncated {
			m.notice = fmt.Sprintf("repo search limited to %d files — narrow your root or add ignores", len(m.grep.files))
		}
	} else {
		cmds = append(cmds, m.grepLoadBatchCmd(msg.gen, msg.nextStart))
	}
	if len([]rune(m.grep.query)) >= 2 {
		searchIdle := m.grep.resultsGen == m.grep.searchGen
		switch {
		case searchIdle && len(m.grep.results) >= maxGrepResults:
			// The first maxGrepResults hits in corpus order are already
			// known; files appended after them cannot change that.
			m.grep.resultsCoverFiles = len(m.grep.files)
		case searchIdle && (done || len(msg.files) > 0):
			// The displayed hits cover a prefix for this same query: scan
			// only the files added since and append.
			m.grep.nextSearchGen()
			cmds = append(cmds, m.grepSearchCmdFrom(m.grep.resultsCoverFiles, m.grep.results))
		case done:
			m.grep.nextSearchGen()
			cmds = append(cmds, m.grepSearchCmd())
		}
	}
	return m, tea.Batch(cmds...)
}

// handleGrepTick runs the debounced search over whatever prefix of the
// snapshot has loaded so far, unless a newer keystroke superseded this tick.
// While indexing, later batches re-search the grown prefix and completion
// fires the covering search.
func (m Model) handleGrepTick(msg grepTickMsg) (tea.Model, tea.Cmd) {
	if !m.grep.open || msg.gen != m.grep.searchGen {
		return m, nil
	}
	return m, m.grepSearchCmd()
}

// handleGrepResults lands a scan's hits, dropping results for outdated queries.
func (m Model) handleGrepResults(msg grepResultsMsg) (tea.Model, tea.Cmd) {
	if !m.grep.open || msg.gen != m.grep.searchGen {
		return m, nil
	}
	m.grep.results = msg.results
	m.grep.resultsGen = msg.gen
	m.grep.resultsCoverFiles = msg.coveredFiles
	m.grep.index = 0
	return m.refreshGrepPreview()
}

// queueGrepSearch registers a query change: short queries clear synchronously,
// otherwise a debounce tick is scheduled. The generation bump invalidates any
// earlier pending tick, so only the last keystroke's tick fires a search. Old
// results stay displayed until the new ones land (no flicker).
func (m Model) queueGrepSearch() (Model, tea.Cmd) {
	m.grep.nextSearchGen()
	if len([]rune(m.grep.query)) < 2 {
		m.grep.results = nil
		m.grep.index = 0
		m.grep.resultsGen = m.grep.searchGen
		m.grep.hlRel, m.grep.hl, m.grep.prevLines = "", nil, nil
		return m, nil
	}
	gen := m.grep.searchGen
	return m, tea.Tick(grepDebounce, func(time.Time) tea.Msg { return grepTickMsg{gen: gen} })
}

// nextSearchGen moves to a new search generation and tells scans still
// running for an older one to stop.
func (state *grepState) nextSearchGen() {
	state.searchGen++
	if state.latestSearchGen != nil {
		state.latestSearchGen.Store(int64(state.searchGen))
	}
}

// grepSearchCmd scans the whole snapshot for the current query.
func (m Model) grepSearchCmd() tea.Cmd {
	return m.grepSearchCmdFrom(0, nil)
}

// grepSearchCmdFrom scans the snapshot from file index from on, off the UI
// goroutine, and appends the hits to base (the hits over files[:from] for
// the same query). Contiguous chunks go to a bounded worker pool — per-worker
// hit slices need no locks, and merging in worker order keeps results in
// corpus order, identical to a sequential scan. The workers share one
// compiled regex: since Go 1.12 regexp pools its match state internally, so
// concurrent use scales without Copy. Workers stop early once a newer search
// generation started: its result would be dropped anyway.
func (m Model) grepSearchCmdFrom(from int, base []grepHit) tea.Cmd {
	gen := m.grep.searchGen
	query := m.grep.query
	allFiles := m.grep.files
	latest := m.grep.latestSearchGen
	base = slices.Clone(base)
	return func() tea.Msg {
		re := view.CreateMultilineSearchRegex(query)
		files := allFiles[min(from, len(allFiles)):]
		if re == nil || len(files) == 0 || len(base) >= maxGrepResults {
			return grepResultsMsg{gen: gen, results: base, coveredFiles: len(allFiles)}
		}
		literal, isLiteral := grepLiteralFor(query)
		superseded := func() bool { return latest != nil && latest.Load() != int64(gen) }
		limit := maxGrepResults - len(base)
		workers := min(runtime.NumCPU(), len(files))
		chunk := (len(files) + workers - 1) / workers
		hitsByWorker := make([][]grepHit, workers)
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			lo, hi := w*chunk, min((w+1)*chunk, len(files))
			if lo >= hi {
				break
			}
			wg.Add(1)
			go func(w, lo, hi int) {
				defer wg.Done()
				var hits []grepHit
				for _, f := range files[lo:hi] {
					if superseded() {
						return
					}
					if isLiteral && literal.appliesTo(f) {
						hits = appendGrepLiteralHits(hits, f, literal, limit)
					} else {
						hits = appendGrepHits(hits, f, re, limit)
					}
					if len(hits) >= limit {
						break
					}
				}
				hitsByWorker[w] = hits
			}(w, lo, hi)
		}
		wg.Wait()
		results := base
		for _, hits := range hitsByWorker {
			take := min(len(hits), maxGrepResults-len(results))
			results = append(results, hits[:take]...)
			if len(results) >= maxGrepResults {
				break
			}
		}
		return grepResultsMsg{gen: gen, results: results, coveredFiles: len(allFiles)}
	}
}

// buildLineStarts returns the byte offset of every line start in content.
func buildLineStarts(content string) []int32 {
	starts := make([]int32, 1, strings.Count(content, "\n")+1)
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			starts = append(starts, int32(i+1))
		}
	}
	return starts
}

// lineForOffset returns the index of the line containing byte offset off.
func lineForOffset(starts []int32, off int) int {
	return sort.Search(len(starts), func(i int) bool { return int(starts[i]) > off }) - 1
}

// appendGrepHits appends one hit per matching line of f to dst, scanning the
// whole content instead of line-at-a-time — regexp's literal-prefix fast path
// makes this far cheaper than a MatchString call per line. After each hit the
// scan resumes at the next line start: same-line matches dedupe to one hit and
// the offset strictly advances, so even empty-width matches terminate. A
// multi-line-spanning match (e.g. via (?s)) reports its start line.
func appendGrepHits(dst []grepHit, f grepFile, re *regexp.Regexp, limit int) []grepHit {
	off := 0
	for off < len(f.content) {
		loc := re.FindStringIndex(f.content[off:])
		if loc == nil {
			break
		}
		matchByte := off + loc[0]
		line := lineForOffset(f.lineStarts, matchByte)
		column := utf8.RuneCountInString(f.content[int(f.lineStarts[line]):matchByte])
		dst = append(dst, grepHit{rel: f.rel, line: line, column: column})
		if len(dst) >= limit || line+1 >= len(f.lineStarts) {
			break
		}
		off = int(f.lineStarts[line+1])
	}
	return dst
}

// grepSelectedFile returns the corpus entry for the current selection. Called
// from the overlay renderer every frame, so the lookup is a map hit, not a
// scan over a snapshot of up to maxGrepFiles entries.
func (m Model) grepSelectedFile() (grepFile, grepHit, bool) {
	if len(m.grep.results) == 0 {
		return grepFile{}, grepHit{}, false
	}
	hit := m.grep.results[input.Clamp(m.grep.index, 0, len(m.grep.results)-1)]
	if i, ok := m.grep.fileIndex[hit.rel]; ok {
		return m.grep.files[i], hit, true
	}
	return grepFile{}, grepHit{}, false
}

func (m Model) handleGrepKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	query := multiLineInput{text: m.grep.query, cursor: m.grep.cursor}
	switch msg.String() {
	case "esc":
		m = m.closeGrep()
	case "up":
		// Inside a multi-line query the arrow moves the cursor; from the first
		// line it falls through to the result list (single-line queries keep
		// their old behavior).
		if moved, ok := query.movedLine(-1); ok {
			m.grep.cursor = moved.cursor
			break
		}
		m.grep.index = max(0, m.grep.index-1)
		m, cmd = m.refreshGrepPreview()
	case "down":
		if moved, ok := query.movedLine(1); ok {
			m.grep.cursor = moved.cursor
			break
		}
		m.grep.index = min(max(0, len(m.grep.results)-1), m.grep.index+1)
		m, cmd = m.refreshGrepPreview()
	case "enter":
		m = m.confirmGrepSelection()
	default:
		edited, changed, _ := query.editKey(msg)
		m.grep.query, m.grep.cursor = edited.text, edited.cursor
		if changed {
			m, cmd = m.queueGrepSearch()
		}
	}
	return m, cmd
}

// confirmGrepSelection closes the grep overlay and jumps to the selected hit's
// file, line, and match column (shared by Enter and mouse click).
func (m Model) confirmGrepSelection() Model {
	_, hit, ok := m.grepSelectedFile()
	target := m.grep.target
	m = m.closeGrep()
	if !ok {
		return m
	}
	if target == grepTargetReview {
		return m.reviewGoToGrepHit(hit)
	}
	m = m.openFileAt(hit.rel)
	if m.mode == modeEdit {
		m.edit.cy = input.Clamp(hit.line, 0, len(m.edit.lines)-1)
		m.edit.cx = hit.column
		m.edit.clampCursor()
		m = m.anchorCursorLine()
	}
	return m
}

// grepPaste lands a bracketed paste (tea.PasteMsg) into the query, newlines
// kept, so the query matches the snapshot's CRLF-normalized content.
func (m Model) grepPaste(text string) (Model, tea.Cmd) {
	query := multiLineInput{text: m.grep.query, cursor: m.grep.cursor}.inserted(pastedText(text))
	m.grep.query, m.grep.cursor = query.text, query.cursor
	return m.queueGrepSearch()
}

// grepPreviewMsg delivers the selected hit's whole-file tokenize, computed off
// the UI goroutine — a per-arrow-key synchronous tokenize stalls key handling
// on large files. rel guards against the selection moving on mid-flight.
type grepPreviewMsg struct {
	gen          int
	rel          string
	key          highlightKey
	contentBytes int
	hl           [][]view.HighlightSegment
}

// refreshGrepPreview keeps the selected hit's preview lines current and fires
// the async highlight when the selection changed file: the split lands
// immediately (the preview text must render this frame), a cached highlight
// lands synchronously, and otherwise the tokenize arrives as grepPreviewMsg.
func (m Model) refreshGrepPreview() (Model, tea.Cmd) {
	f, _, ok := m.grepSelectedFile()
	if !ok {
		m.grep.hlRel, m.grep.hl, m.grep.prevLines = "", nil, nil
		return m, nil
	}
	if f.rel == m.grep.hlRel {
		return m, nil
	}
	m.grep.hlRel = f.rel
	m.grep.prevLines = strings.Split(f.content, "\n") // pre-normalized ⇒ same as NormalizeLines
	absPath := filepath.Join(m.root, filepath.FromSlash(f.rel))
	key := highlightKey{path: absPath, hash: store.ContentHash(f.content), styleEpoch: m.highlightStyleEpoch}
	if rows, cached := m.highlightResults.get(key); cached {
		m.grep.hl = rows
		return m, nil
	}
	m.grep.hl = nil
	gen, rel, content := m.grep.gen, f.rel, f.content
	return m, func() tea.Msg {
		return grepPreviewMsg{
			gen:          gen,
			rel:          rel,
			key:          key,
			contentBytes: len(content),
			hl:           syntax.HighlightLines(path.Base(rel), content),
		}
	}
}

// handleGrepPreview lands the async tokenize for the still-selected file and
// stores it in the shared highlight cache so revisiting or opening it hits.
func (m Model) handleGrepPreview(msg grepPreviewMsg) (tea.Model, tea.Cmd) {
	if msg.key.styleEpoch == m.highlightStyleEpoch && msg.hl != nil {
		m.highlightResults.put(msg.key, msg.hl, msg.contentBytes)
	}
	if !m.grep.open || msg.gen != m.grep.gen || msg.rel != m.grep.hlRel {
		return m, nil
	}
	m.grep.hl = msg.hl
	return m, nil
}
