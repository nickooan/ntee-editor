package app

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/syntax"
	"github.com/nickooan/ntee-editor/internal/view"
)

// bigGoSource is Go source past synchronousHighlightLimitBytes, so it is
// tokenized by the background job.
func bigGoSource(seed int) string {
	var builder strings.Builder
	builder.WriteString("package main\n\n")
	for index := 0; builder.Len() <= synchronousHighlightLimitBytes+4096; index++ {
		fmt.Fprintf(&builder, "func helper%d_%d(value int) string { return \"text\" } // note %d\n", seed, index, index)
	}
	return builder.String()
}

// countTokenizes swaps the tokenizer for a counting one for the test.
func countTokenizes(t *testing.T) *int {
	t.Helper()
	calls := 0
	original := tokenizeHighlights
	tokenizeHighlights = func(fileName, content string) [][]view.HighlightSegment {
		calls++
		return syntax.HighlightLines(fileName, content)
	}
	t.Cleanup(func() { tokenizeHighlights = original })
	return &calls
}

// highlightJobs delivers m a no-op message so the Update hook starts any
// waiting job, and returns the job's command without running it.
func highlightJobs(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(highlightKickMsg{})
	return next.(Model), cmd
}

// landHighlights runs cmd and delivers every highlight result it produces,
// then any job those start, until none is left.
func landHighlights(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for cmd != nil {
		var next []tea.Cmd
		for _, msg := range execCmds(cmd) {
			if ready, ok := msg.(highlightReadyMsg); ok {
				model, followUp := m.Update(ready)
				m = model.(Model)
				next = append(next, followUp)
			}
		}
		cmd = tea.Batch(next...)
		if len(next) == 0 {
			cmd = nil
		}
	}
	return m
}

// assertRowsSpellTheirLines fails when a non-nil row would draw other text
// than its line.
func assertRowsSpellTheirLines(t *testing.T, rows [][]view.HighlightSegment, lines []string) {
	t.Helper()
	for index, row := range rows {
		if row != nil && (index >= len(lines) || !highlightRowSpells(row, lines[index])) {
			t.Fatalf("row %d draws %q over line %q", index, rowText(row), lines[min(index, len(lines)-1)])
		}
	}
}

func rowText(row []view.HighlightSegment) string {
	var builder strings.Builder
	for _, segment := range row {
		builder.WriteString(segment.Text)
	}
	return builder.String()
}

func nonNilRows(rows [][]view.HighlightSegment) int {
	count := 0
	for _, row := range rows {
		if row != nil {
			count++
		}
	}
	return count
}

func openBigFile(t *testing.T, name string, seed int) (Model, string) {
	t.Helper()
	m, root := newTestModel(t, nil)
	must(t, os.WriteFile(filepath.Join(root, name), []byte(bigGoSource(seed)), 0o644))
	m = m.openFileAt(name)
	if m.mode != modeEdit {
		t.Fatalf("fixture opens in edit mode, got %v", m.mode)
	}
	return m, root
}

func TestLargeFileHighlightsInTheBackground(t *testing.T) {
	calls := countTokenizes(t)
	m, _ := openBigFile(t, "big.go", 1)
	if *calls != 0 || !m.hlRowsPending || nonNilRows(m.hlLines) != 0 || m.highlightDue == nil {
		t.Fatalf("a big file opens plain with a job waiting: calls=%d pending=%v colored=%d", *calls, m.hlRowsPending, nonNilRows(m.hlLines))
	}
	m, cmd := highlightJobs(t, m)
	if !m.highlightRunning || cmd == nil {
		t.Fatal("the Update hook starts the job")
	}
	m = landHighlights(t, m, cmd)
	if m.hlRowsPending || m.highlightRunning || nonNilRows(m.hlLines) < len(m.edit.lines)/2 || *calls != 1 {
		t.Fatalf("the result lands whole: pending=%v colored=%d of %d calls=%d", m.hlRowsPending, nonNilRows(m.hlLines), len(m.edit.lines), *calls)
	}
	assertRowsSpellTheirLines(t, m.hlLines, m.edit.lines)
}

func TestSmallFileStillHighlightsAtOnce(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = m.openFileAt("main.go")
	if m.hlRowsPending || m.highlightDue != nil || nonNilRows(m.hlLines) == 0 {
		t.Fatal("a file under the limit is tokenized synchronously, as before")
	}
}

func TestStaleHighlightResultIsDropped(t *testing.T) {
	m, root := openBigFile(t, "first.go", 1)
	m, firstJob := highlightJobs(t, m)
	must(t, os.WriteFile(filepath.Join(root, "second.go"), []byte(bigGoSource(2)), 0o644))
	m = m.openFileAt("second.go")

	firstResult := execCmds(firstJob)
	next, secondJob := m.Update(firstResult[0])
	m = next.(Model)
	if nonNilRows(m.hlLines) != 0 {
		t.Fatal("the first file's rows must not land on the second")
	}
	if secondJob == nil || !m.highlightRunning {
		t.Fatal("the second file's job starts once the first is done")
	}
	m = landHighlights(t, m, secondJob)
	assertRowsSpellTheirLines(t, m.hlLines, m.edit.lines)
	if nonNilRows(m.hlLines) == 0 {
		t.Fatal("the second file's own result lands")
	}
}

func TestHighlightResultMergesEditsMadeWhileItRan(t *testing.T) {
	m, _ := openBigFile(t, "big.go", 1)
	m, job := highlightJobs(t, m)
	m.edit.cy, m.edit.cx = 2, 0
	m = key(m, typeRune('x')) // typed while the job runs
	m = landHighlights(t, m, job)
	assertRowsSpellTheirLines(t, m.hlLines, m.edit.lines)
	if m.hlLines[2] != nil || m.hlLines[3] == nil || !m.hlRowsPending {
		t.Fatalf("the typed row stays plain, the rest color: row2=%v row3=%v pending=%v", m.hlLines[2] != nil, m.hlLines[3] != nil, m.hlRowsPending)
	}
}

func TestRefreshCarriesOnlyRowsThatSpellTheirLine(t *testing.T) {
	m, _ := openBigFile(t, "big.go", 1)
	m, job := highlightJobs(t, m)
	m = landHighlights(t, m, job)
	colored := nonNilRows(m.hlLines)

	m.edit.cy, m.edit.cx = 0, 0
	m = runes(m, "// added")
	m = key(m, keyPress(tea.KeyEnter))
	m = key(m, ctrlKey('s')) // a save rescans: the big file goes to the job
	assertRowsSpellTheirLines(t, m.hlLines, m.edit.lines)
	if (m.highlightDue == nil && !m.highlightRunning) || nonNilRows(m.hlLines) < colored-2 {
		t.Fatalf("unchanged rows keep their colors while the job runs: %d of %d", nonNilRows(m.hlLines), colored)
	}

	// Undo back to the opened content: a result already seen lands at once.
	for range 4 {
		m = key(m, ctrlKey('z'))
		assertRowsSpellTheirLines(t, m.hlLines, m.edit.lines)
	}
	if m.edit.contentJoined() != bigGoSource(1) {
		t.Fatal("fixture: undo returns to the opened content")
	}
	if m.hlRowsPending || nonNilRows(m.hlLines) != colored {
		t.Fatalf("the cached result colors the undone state at once: pending=%v colored=%d of %d", m.hlRowsPending, nonNilRows(m.hlLines), colored)
	}
}

func TestHighlightJobsCoalesce(t *testing.T) {
	calls := countTokenizes(t)
	m, _ := openBigFile(t, "big.go", 1)
	m, job := highlightJobs(t, m)
	for index := range 5 {
		m.edit.cy, m.edit.cx = 0, 0
		m = key(m, typeRune(rune('a'+index)))
		m = key(m, ctrlKey('s'))
	}
	if !m.highlightRunning || m.highlightDue == nil {
		t.Fatal("one job runs, one waits")
	}
	_, wantHash := m.edit.contentHashed()
	if m.highlightDue.key.hash != wantHash {
		t.Fatal("the waiting request is the latest content")
	}
	m = landHighlights(t, m, job)
	if *calls != 2 {
		t.Fatalf("five saves while a job ran tokenize twice in all, got %d", *calls)
	}
	if m.hlRowsPending {
		t.Fatal("the latest content's result lands")
	}
	assertRowsSpellTheirLines(t, m.hlLines, m.edit.lines)
}

func TestHighlightResultFromAnOldStyleIsDropped(t *testing.T) {
	m, _ := openBigFile(t, "big.go", 1)
	m, job := highlightJobs(t, m)
	m = m.invalidateHighlightCaches() // a theme switch while the job runs
	stale := execCmds(job)[0].(highlightReadyMsg)
	next, _ := m.Update(stale)
	m = next.(Model)
	if nonNilRows(m.hlLines) != 0 {
		t.Fatal("rows in the old style must not land")
	}
	if _, cached := m.highlightResults.get(stale.request.key); cached {
		t.Fatal("rows in the old style must not be cached")
	}
}

func TestSearchSharesThePendingHighlightJob(t *testing.T) {
	calls := countTokenizes(t)
	m, _ := openBigFile(t, "big.go", 1)
	m, job := highlightJobs(t, m)
	m = landHighlights(t, m, job)
	m.edit.cy, m.edit.cx = 0, 0
	m = key(m, typeRune('x'))
	next, saveJob := m.Update(ctrlKey('s'))
	m = next.(Model)
	if saveJob == nil || !m.highlightRunning {
		t.Fatal("the save's rescan runs as a job")
	}
	next, searchJob := m.Update(ctrlKey('f'))
	m = next.(Model)
	if m.mode != modeSearch || m.searchHl == nil || m.highlightSearchDue != nil {
		t.Fatalf("search reuses the running job for the same content: mode=%v searchDue=%v", m.mode, m.highlightSearchDue != nil)
	}
	assertRowsSpellTheirLines(t, m.searchHl, m.searchMC.splitLines(m.searchContent))
	m = landHighlights(t, m, tea.Batch(saveJob, searchJob))
	if *calls != 2 {
		t.Fatalf("open and save tokenize once each, got %d", *calls)
	}
	assertRowsSpellTheirLines(t, m.searchHl, m.searchMC.splitLines(m.searchContent))
	if nonNilRows(m.searchHl) < len(m.searchHl)/2 {
		t.Fatalf("the job's result lands on the search snapshot: %d of %d", nonNilRows(m.searchHl), len(m.searchHl))
	}
}

// TestSearchOverNewContentRunsItsOwnJob: a search snapshot no hlLines
// request covers gets a job of its own.
func TestSearchOverNewContentRunsItsOwnJob(t *testing.T) {
	m, _ := openBigFile(t, "big.go", 1)
	m, job := highlightJobs(t, m)
	m = landHighlights(t, m, job)
	m.edit.cy, m.edit.cx = 0, 0
	m = key(m, typeRune('x')) // typing rescans nothing
	next, searchJob := m.Update(ctrlKey('f'))
	m = next.(Model)
	if searchJob == nil {
		t.Fatal("the search snapshot's own job starts")
	}
	m = landHighlights(t, m, searchJob)
	assertRowsSpellTheirLines(t, m.searchHl, m.searchMC.splitLines(m.searchContent))
	if m.searchHl[0] == nil {
		t.Fatal("the typed row colors once the job lands")
	}
}

func TestTabSwitchBackReusesTheHighlight(t *testing.T) {
	calls := countTokenizes(t)
	m, root := newTestModel(t, nil)
	must(t, os.WriteFile(filepath.Join(root, "other.go"), []byte("package main\n\nvar other = 1\n"), 0o644))
	m = m.openFileAt("main.go")
	m = m.openFileAt("other.go")
	before := *calls
	m = m.openFileAt("main.go")
	if *calls != before {
		t.Fatalf("switching back tokenizes again: %d calls, was %d", *calls, before)
	}
	if nonNilRows(m.hlLines) == 0 || m.hlRowsPending {
		t.Fatal("the cached rows color main.go")
	}
	m = m.invalidateHighlightCaches()
	if *calls != before+1 {
		t.Fatal("a theme switch tokenizes afresh")
	}
}

func TestCachedRowsAreCopiesTheEditorMayRewrite(t *testing.T) {
	cache := &highlightResultCache{}
	key := highlightKey{path: "/a.go", hash: "h"}
	cache.put(key, [][]view.HighlightSegment{{{Text: "a"}}, {{Text: "b"}}}, 3)
	first, _ := cache.get(key)
	first[0] = nil // hlMarkLine
	if second, _ := cache.get(key); second[0] == nil {
		t.Fatal("an edit to handed-out rows must not reach the cache")
	}
}

func TestHighlightCacheStaysWithinItsBudget(t *testing.T) {
	cache := &highlightResultCache{}
	rows := [][]view.HighlightSegment{{{Text: "x"}}}
	for index := range 10 {
		cache.put(highlightKey{hash: fmt.Sprint(index)}, rows, highlightCacheBudgetBytes/4)
	}
	if cache.sourceBytes > highlightCacheBudgetBytes || len(cache.entries) != 4 {
		t.Fatalf("%d entries, %d bytes", len(cache.entries), cache.sourceBytes)
	}
	if _, ok := cache.get(highlightKey{hash: "0"}); ok {
		t.Fatal("the least recently used entry goes first")
	}
	if _, ok := cache.get(highlightKey{hash: "9"}); !ok {
		t.Fatal("the newest entry stays")
	}
}

// TestCarriedRowsAlwaysSpellTheirLine: whatever the edit, a carried row
// never draws text other than its line's.
func TestCarriedRowsAlwaysSpellTheirLine(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 4))
	words := []string{"a", "b", "}", "", "func x()", "\treturn", "// c"}
	randomLines := func(count int) []string {
		lines := make([]string, count)
		for index := range lines {
			lines[index] = words[random.IntN(len(words))]
		}
		return lines
	}
	segmentsFor := func(lines []string) [][]view.HighlightSegment {
		rows := make([][]view.HighlightSegment, len(lines))
		for index, line := range lines {
			if line == "" {
				continue
			}
			cut := random.IntN(len(line) + 1)
			rows[index] = []view.HighlightSegment{{Text: line[:cut]}, {Text: line[cut:]}}
		}
		return rows
	}
	for range 2000 {
		previousLines := randomLines(random.IntN(12))
		lines := randomLines(random.IntN(12))
		if random.IntN(2) == 0 && len(previousLines) > 0 { // an edit of the same text
			lines = append(append([]string{}, previousLines...), randomLines(random.IntN(3))...)
			lines[random.IntN(len(lines))] = "changed"
		}
		carried := carriedHighlightRows(segmentsFor(previousLines), lines)
		if len(carried) != len(lines) {
			t.Fatalf("carried %d rows for %d lines", len(carried), len(lines))
		}
		assertRowsSpellTheirLines(t, carried, lines)
	}
}

// BenchmarkSaveRescanOnTheUI is what a save's rescan of a ~128 KB Go file
// costs the UI goroutine: the background path (carry the rows, queue the
// job) against tokenizing there, as every save did before.
func BenchmarkSaveRescanOnTheUI(b *testing.B) {
	var builder strings.Builder
	builder.WriteString("package main\n\n")
	for index := 0; builder.Len() < 128<<10; index++ {
		fmt.Fprintf(&builder, "func helper%d(value int) string { return \"text\" } // note %d\n", index, index)
	}
	content := builder.String()
	lines := strings.Split(content, "\n")
	rows := syntax.HighlightLines("big.go", content)
	b.Run("background", func(b *testing.B) {
		for b.Loop() {
			carriedHighlightRows(rows, lines)
		}
	})
	b.Run("tokenize on the UI", func(b *testing.B) {
		for b.Loop() {
			syntax.HighlightLines("big.go", content)
		}
	})
}
