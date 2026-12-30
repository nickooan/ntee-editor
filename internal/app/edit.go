package app

import (
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/store"
)

// Minimal multi-line editor state used by edit mode. Covers insert / delete /
// newline / cursor movement / save, plus a selection (the progressive Ctrl+A
// select, Shift+↑/↓ line extension, a mouse drag) that typing and delete act
// on.
type editor struct {
	lines []string
	cx    int
	cy    int
	dirty bool

	// rev counts line mutations; contentHashed keys its join+hash memo on it,
	// and the model's highlight skip (hlHash) depends on that hash being
	// current. Every method that mutates `lines` MUST bump it (alongside
	// setting dirty) or highlighting and snapshot dedupe go stale.
	rev int

	// selection is the active selection (text_selection.go); its moving end
	// is the cursor. selLevel/selAnchor are the progressive Ctrl+A's
	// bookkeeping: how far it has expanded, and the cursor column of its
	// first press, so the levels stay stable while the cursor rides the
	// selection end. selExpanding marks a selection Ctrl+A made — any other
	// (a mouse drag) makes the next Ctrl+A start over.
	selection    textSelection
	selLevel     int
	selAnchor    int
	selExpanding bool

	// contentJoined's and contentHashed's rev-keyed memo: burst boundaries
	// need the joined buffer plus its hash (dedupe, snapshot write, LSP
	// sync), and without this each call re-joins the whole file. The hash is
	// memoized apart, since a completion sync needs only the join. Value
	// fields — the cache travels with the Model copy that filled it.
	contentCacheRev int
	contentCacheOK  bool
	contentCache    string
	contentHashOK   bool
	contentHash     string
}

// selRange is a half-open [start,end) span of rune columns on one line.
type selRange struct{ start, end int }

func newEditor(content string) editor {
	return newEditorAtRevision(content, 0, "")
}

// newEditorAtRevision builds an editor seeded with rev and (when content was
// already LF-normalized) its precomputed hash, so opening, undoing, or
// restoring a draft skips re-joining and re-hashing the whole buffer.
func newEditorAtRevision(content string, rev int, hash string) editor {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	e := editor{
		lines:           strings.Split(normalized, "\n"),
		rev:             rev,
		contentCacheRev: rev,
		contentCacheOK:  true,
		contentCache:    normalized,
	}
	if hash != "" && normalized == content {
		e.contentHash = hash
		e.contentHashOK = true
	}
	return e
}

func (e editor) content() string { return strings.Join(e.lines, "\n") }

// contentJoined returns the buffer's content, joining at most once per rev
// (mutators bump rev).
func (e *editor) contentJoined() string {
	if !e.contentCacheOK || e.contentCacheRev != e.rev {
		e.contentCache = strings.Join(e.lines, "\n")
		e.contentCacheRev, e.contentCacheOK, e.contentHashOK = e.rev, true, false
	}
	return e.contentCache
}

// contentHashed returns the buffer's content and its store.ContentHash,
// joining and hashing at most once per rev.
func (e *editor) contentHashed() (content, hash string) {
	content = e.contentJoined()
	if !e.contentHashOK {
		e.contentHash, e.contentHashOK = store.ContentHash(content), true
	}
	return content, e.contentHash
}

// hashIfJoined returns contentHashed's hash when content is the buffer's
// memoized join, without joining when it is not.
func (e *editor) hashIfJoined(content string) (string, bool) {
	if !e.contentCacheOK || e.contentCacheRev != e.rev || e.contentCache != content {
		return "", false
	}
	_, hash := e.contentHashed()
	return hash, true
}

func (e *editor) line() []rune { return []rune(e.lines[e.cy]) }

func (e *editor) clampCursor() {
	if e.cy < 0 {
		e.cy = 0
	}
	if e.cy > len(e.lines)-1 {
		e.cy = len(e.lines) - 1
	}
	e.cx = input.Clamp(e.cx, 0, len(e.line()))
}

func (e *editor) cursorPosition() textPosition { return textPosition{row: e.cy, column: e.cx} }

func (e *editor) hasSelection() bool { return e.selection.active }

// clearSelection drops any active selection and resets the Ctrl+A level.
func (e *editor) clearSelection() {
	e.selection = textSelection{}
	e.selLevel = 0
	e.selExpanding = false
}

// selectTo moves the cursor to (row, column) with the selection running from
// anchor to it — a mouse drag's selection.
func (e *editor) selectTo(anchor textPosition, row, column int) {
	e.cy = input.Clamp(row, 0, len(e.lines)-1)
	e.cx = input.Clamp(column, 0, len(e.line()))
	e.selection = draggedSelection(anchor, e.cursorPosition())
	e.selLevel, e.selExpanding = 0, false
}

// lineText is line row, "" outside the buffer.
func (e *editor) lineText(row int) string {
	if row < 0 || row >= len(e.lines) {
		return ""
	}
	return e.lines[row]
}

func (e *editor) insert(text string) {
	e.deleteSelection() // typing over a selection replaces it
	line := e.line()
	at := input.Clamp(e.cx, 0, len(line))
	e.lines[e.cy] = string(line[:at]) + text + string(line[at:])
	e.cx = at + len([]rune(text))
	e.dirty = true
	e.rev++
}

func (e *editor) newline() {
	e.deleteSelection()
	line := e.line()
	at := input.Clamp(e.cx, 0, len(line))
	e.lines[e.cy] = string(line[:at])
	e.lines = slices.Insert(e.lines, e.cy+1, string(line[at:]))
	e.cy++
	e.cx = 0
	e.dirty = true
	e.rev++
}

// insertLines splices multi-line text at the cursor in one pass: the first
// segment joins the head of the cursor line, the last segment takes its tail,
// and the segments in between land as whole lines. One splice regardless of
// segment count — pasting via newline()+insert() per line is
// O(pasted × file lines).
func (e *editor) insertLines(segments []string) {
	if len(segments) == 1 {
		e.insert(segments[0])
		return
	}
	e.deleteSelection()
	line := e.line()
	at := input.Clamp(e.cx, 0, len(line))
	e.lines[e.cy] = string(line[:at]) + segments[0]
	rest := make([]string, len(segments)-1)
	copy(rest, segments[1:])
	rest[len(rest)-1] += string(line[at:])
	e.lines = slices.Insert(e.lines, e.cy+1, rest...)
	e.cy += len(segments) - 1
	e.cx = len([]rune(segments[len(segments)-1]))
	e.dirty = true
	e.rev++
}

func (e *editor) backspace() {
	// A backspace over a selection just deletes the selection (no extra char).
	if e.deleteSelection() {
		return
	}
	if e.cx > 0 {
		line := e.line()
		e.lines[e.cy] = string(line[:e.cx-1]) + string(line[e.cx:])
		e.cx--
		e.dirty = true
		e.rev++
		return
	}
	if e.cy == 0 {
		return
	}
	prev := []rune(e.lines[e.cy-1])
	e.cx = len(prev)
	e.lines[e.cy-1] = string(prev) + e.lines[e.cy]
	e.lines = append(e.lines[:e.cy], e.lines[e.cy+1:]...)
	e.cy--
	e.dirty = true
	e.rev++
}

func (e *editor) move(dx, dy int) {
	e.clearSelection() // any cursor move drops the selection
	e.cy = input.Clamp(e.cy+dy, 0, len(e.lines)-1)
	e.cx = input.Clamp(e.cx+dx, 0, len(e.line()))
}

// selectedText returns the selected text when the selection sits on the
// cursor line alone (the jump token); "" otherwise.
func (e *editor) selectedText() string {
	if !e.selection.active || !e.selection.singleRow(e.cursorPosition()) {
		return ""
	}
	line := e.line()
	span, _ := e.selection.columnsOn(e.cy, len(line), e.cursorPosition())
	return string(line[span.start:span.end])
}

// deleteSelection removes the selected text — a line-wise selection leaves
// one empty line in place of its lines — moves the cursor to where it
// started, and clears the selection. Reports whether anything was selected.
func (e *editor) deleteSelection() bool {
	if !e.selection.active {
		return false
	}
	cursor := e.cursorPosition()
	last := len(e.lines) - 1
	if e.selection.lineWise {
		firstRow, lastRow := e.selection.rows(cursor)
		firstRow, lastRow = input.Clamp(firstRow, 0, last), input.Clamp(lastRow, 0, last)
		rest := append([]string{""}, e.lines[lastRow+1:]...)
		e.lines = append(e.lines[:firstRow], rest...)
		e.cy, e.cx = firstRow, 0
	} else {
		from, to := e.selection.bounds(cursor)
		from.row, to.row = input.Clamp(from.row, 0, last), input.Clamp(to.row, 0, last)
		head, tail := []rune(e.lines[from.row]), []rune(e.lines[to.row])
		start := input.Clamp(from.column, 0, len(head))
		end := input.Clamp(to.column, 0, len(tail))
		if from.row == to.row {
			end = max(start, end)
		}
		e.lines[from.row] = string(head[:start]) + string(tail[end:])
		e.lines = slices.Delete(e.lines, from.row+1, to.row+1)
		e.cy, e.cx = from.row, start
	}
	e.clearSelection()
	e.dirty = true
	e.rev++
	return true
}

// expandSelection implements the progressive Ctrl+A select: the first press
// selects the word under the cursor, the next the whole line. The levels keep
// the dedupeRanges machinery so a syntax-scope level (via LSP or the lexer)
// can slot in between later. Once at the whole line, further presses are a
// no-op.
func (e *editor) expandSelection() {
	line := e.line()
	if !e.selection.active || !e.selExpanding {
		e.clearSelection()
		e.selAnchor = input.Clamp(e.cx, 0, len(line))
	}
	// Levels are computed from the stable anchor, not the moving cursor, so
	// they do not flip as the cursor rides the selection end.
	cands := dedupeRanges([]selRange{
		wordRange(line, e.selAnchor),
		{0, len(line)},
	})
	if len(cands) == 0 {
		return
	}
	if !e.selExpanding {
		e.selLevel = 0
	} else if e.selLevel < len(cands)-1 {
		e.selLevel++
	}
	if e.selLevel > len(cands)-1 {
		e.selLevel = len(cands) - 1
	}
	sel := cands[e.selLevel]
	e.selExpanding = true
	e.cx = sel.end // cursor rides the end of the selection
	// Reaching the whole-line span latches line-wise mode so Shift+↑/↓ can
	// extend it across lines.
	if sel.start == 0 && sel.end == len(line) {
		e.selection = lineWiseSelection(e.cy)
	} else {
		e.selection = charwiseSelection(textPosition{row: e.cy, column: sel.start})
	}
}

// extendLineSelection grows or shrinks a whole-line selection by dy lines, the
// cursor riding the moving end. It is a no-op unless a line-wise selection is
// already active (entered via the whole-line level of Ctrl+A).
func (e *editor) extendLineSelection(dy int) {
	if !e.selection.active || !e.selection.lineWise {
		return
	}
	e.cy = input.Clamp(e.cy+dy, 0, len(e.lines)-1)
	e.cx = len(e.line())
}

// selectionText returns the text to copy: the exact selected characters, or
// the whole selected lines with a trailing newline for a line-wise selection.
func (e *editor) selectionText() string {
	return e.selection.text(e.cursorPosition(), e.lineText)
}

func isEditSpace(r rune) bool { return r == ' ' || r == '\t' }

// wordRange returns the maximal run of non-whitespace runes containing (or, when
// the cursor sits on whitespace or at the line end, immediately before) cx.
// Returns an empty range at cx when the line has no word.
func wordRange(line []rune, cx int) selRange {
	n := len(line)
	i := input.Clamp(cx, 0, n)
	pos := i
	if pos >= n || isEditSpace(line[pos]) {
		pos = i - 1
		for pos >= 0 && isEditSpace(line[pos]) {
			pos--
		}
	}
	if pos < 0 { // nothing before the cursor — look after it
		pos = i
		for pos < n && isEditSpace(line[pos]) {
			pos++
		}
		if pos >= n {
			return selRange{i, i}
		}
	}
	start, end := pos, pos+1
	for start > 0 && !isEditSpace(line[start-1]) {
		start--
	}
	for end < n && !isEditSpace(line[end]) {
		end++
	}
	return selRange{start, end}
}

// identifierAt returns the identifier run containing cx (or ending exactly at
// cx — the cursor sitting just past a word still counts), else ok=false.
func identifierAt(line []rune, cx int) (start, end int, ok bool) {
	n := len(line)
	i := input.Clamp(cx, 0, n)
	pos := -1
	switch {
	case i < n && isIdentRune(line[i]):
		pos = i
	case i > 0 && isIdentRune(line[i-1]):
		pos = i - 1
	}
	if pos < 0 {
		return 0, 0, false
	}
	start, end = pos, pos+1
	for start > 0 && isIdentRune(line[start-1]) {
		start--
	}
	for end < n && isIdentRune(line[end]) {
		end++
	}
	return start, end, true
}

// identifierText returns the identifier at cx, or "".
func identifierText(line []rune, cx int) string {
	if s, e, ok := identifierAt(line, cx); ok {
		return string(line[s:e])
	}
	return ""
}

// identifierCols returns the start columns of up to max identifier runs on the
// line, nearest to cx first (ties resolve left-to-right). Runs starting with a
// digit are skipped — those are number literals, not names.
func identifierCols(line []rune, cx int, max int) []int {
	type run struct{ start, end int }
	var runs []run
	for i := 0; i < len(line); {
		if !isIdentRune(line[i]) {
			i++
			continue
		}
		start := i
		for i < len(line) && isIdentRune(line[i]) {
			i++
		}
		if !unicode.IsDigit(line[start]) {
			runs = append(runs, run{start, i})
		}
	}
	dist := func(r run) int {
		if cx >= r.start && cx <= r.end {
			return 0
		}
		if cx < r.start {
			return r.start - cx
		}
		return cx - r.end
	}
	sort.SliceStable(runs, func(a, b int) bool { return dist(runs[a]) < dist(runs[b]) })
	cols := make([]int, 0, min(max, len(runs)))
	for _, r := range runs[:min(max, len(runs))] {
		cols = append(cols, r.start)
	}
	return cols
}

// dedupeRanges drops empty and consecutive-duplicate ranges, preserving order.
// The input is ordered smallest→largest, so this yields the distinct expansion
// levels the progressive select steps through.
func dedupeRanges(rs []selRange) []selRange {
	out := make([]selRange, 0, len(rs))
	for _, r := range rs {
		if r.start == r.end && r.start == 0 { // keep an empty whole-line for empty lines
			if len(out) == 0 {
				out = append(out, r)
			}
			continue
		}
		if r.start == r.end {
			continue // skip a genuinely empty word
		}
		if len(out) > 0 && out[len(out)-1] == r {
			continue
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		out = append(out, selRange{0, 0})
	}
	return out
}
