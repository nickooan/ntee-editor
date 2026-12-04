package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/view"
)

func TestMatchCacheMemoizes(t *testing.T) {
	c := &matchCache{}
	content, query := "foo bar\nfoo baz\n", "foo"

	first := c.get(content, query)
	if len(first) != 2 {
		t.Fatalf("matches = %d, want 2", len(first))
	}
	second := c.get(content, query)
	if len(first) != 0 && &first[0] != &second[0] {
		t.Fatal("repeat call should return the cached slice, not recompute")
	}

	// Either key changing recomputes.
	if got := c.get(content, "baz"); len(got) != 1 {
		t.Fatalf("query change: matches = %d, want 1", len(got))
	}
	if got := c.get("foo\n", "foo"); len(got) != 1 {
		t.Fatalf("content change: matches = %d, want 1", len(got))
	}

	// An empty query is cached like any other key (no stale carry-over).
	if got := c.get(content, ""); len(got) != 0 {
		t.Fatalf("empty query: matches = %d, want 0", len(got))
	}
}

func TestMatchCacheNilReceiverFallsBack(t *testing.T) {
	var c *matchCache
	if got := c.get("foo\n", "foo"); len(got) != 1 {
		t.Fatalf("nil cache should still compute: %d matches", len(got))
	}
}

func TestTreeEntriesMemoizedUntilTheirInputsChange(t *testing.T) {
	m, root := newTestModel(t, nil)
	must(t, os.WriteFile(filepath.Join(root, "a.go"), []byte("x"), 0o644))

	first := m.treeEntries()
	if len(first) == 0 {
		t.Fatal("fixture tree should have entries")
	}
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	m.selectedCommand = ""
	m.command = ""
	if second := m.treeEntries(); &first[0] != &second[0] {
		t.Fatal("a message that changes no tree input must not rebuild the tree")
	}

	// Explicit invalidation (root, corpus, git, focus, :touch…) rebuilds.
	m.invalidateTreeEntries()
	rebuilt := m.treeEntries()
	if &first[0] == &rebuilt[0] || len(rebuilt) != len(first) {
		t.Fatal("invalidateTreeEntries should force an identical rebuild")
	}

	// So does age: changes nothing reports still show up.
	m.frames.treeBuiltAt = time.Now().Add(-treeEntriesMaxAge)
	if aged := m.treeEntries(); &aged[0] == &rebuilt[0] {
		t.Fatal("an old memo is rebuilt")
	}

	// A nil frames pointer (zero-value Model in tests) still works.
	m.frames = nil
	if got := m.treeEntries(); len(got) != len(first) {
		t.Fatalf("nil frames fallback: %d entries, want %d", len(got), len(first))
	}
}

// TestTreeEntriesMemoKeyedByExpansion: typing a name inside an open
// directory expands nothing new, so the rows are reused; typing "/" expands.
func TestTreeEntriesMemoKeyedByExpansion(t *testing.T) {
	m, root := newTestModel(t, nil)
	must(t, os.MkdirAll(filepath.Join(root, "src", "inner"), 0o755))
	must(t, os.WriteFile(filepath.Join(root, "src", "foo.go"), []byte("x"), 0o644))
	must(t, os.WriteFile(filepath.Join(root, "src", "inner", "deep.go"), []byte("x"), 0o644))

	m.command = "src/fo"
	first := m.treeEntries()
	m.command = "src/foo"
	if second := m.treeEntries(); &first[0] != &second[0] {
		t.Fatal("typing within src/ must reuse the rows")
	}
	m.command = "src/inner/"
	expanded := m.treeEntries()
	if &expanded[0] == &first[0] || len(expanded) <= len(first) {
		t.Fatalf("typing / must expand inner: %d rows, was %d", len(expanded), len(first))
	}
}

// TestUnchangedTreeRebuildKeepsSuggestionMemo: a rebuild that finds the same
// rows (the max-age refresh) keeps treeBuilds, which the query-bar
// suggestion memo keys on; a rebuild with new rows bumps it.
func TestUnchangedTreeRebuildKeepsSuggestionMemo(t *testing.T) {
	m, root := newTestModel(t, nil)
	m.treeEntries()
	builds := m.frames.treeBuilds
	m.invalidateTreeEntries()
	m.treeEntries()
	if m.frames.treeBuilds != builds {
		t.Fatal("identical rows must not bump treeBuilds")
	}
	must(t, os.WriteFile(filepath.Join(root, "new.go"), []byte("x"), 0o644))
	m.invalidateTreeEntries()
	m.treeEntries()
	if m.frames.treeBuilds != builds+1 {
		t.Fatal("new rows bump treeBuilds")
	}
}

// TestReplacePreviewMemoized: the search-exec preview is built once per
// (matches, focused, all, replacement) and equals the unmemoized build.
func TestReplacePreviewMemoized(t *testing.T) {
	content := "foo bar foo\nnone\nfoo\n"
	cache := &matchCache{}
	var unmemoized *matchCache
	for _, all := range []bool{false, true} {
		lines, spans, byLine := cache.replacePreview(content, "foo", 1, all, "X")
		wantLines, wantSpans, wantByLine := unmemoized.replacePreview(content, "foo", 1, all, "X")
		if !reflect.DeepEqual(lines, wantLines) || !reflect.DeepEqual(spans, wantSpans) || !reflect.DeepEqual(byLine, wantByLine) {
			t.Fatalf("all=%v: memoized preview differs: %q %v %v", all, lines, spans, byLine)
		}
	}
	first, _, _ := cache.replacePreview(content, "foo", 0, true, "X")
	if again, _, _ := cache.replacePreview(content, "foo", 0, true, "X"); &again[0] != &first[0] {
		t.Fatal("an unchanged preview is reused")
	}
	if changed, _, _ := cache.replacePreview(content, "foo", 0, true, "Y"); changed[0] != "Y bar Y" {
		t.Fatalf("a new replacement rebuilds: %q", changed[0])
	}
	if focused, _, _ := cache.replacePreview(content, "foo", 2, false, "Y"); focused[2] != "Y" || focused[0] != "foo bar foo" {
		t.Fatalf("a new focus rebuilds: %q", focused)
	}
	if fresh, _, _ := cache.replacePreview("foo\n", "foo", 0, true, "Y"); len(fresh) != 2 || fresh[0] != "Y" {
		t.Fatalf("new content rebuilds: %q", fresh)
	}
}

func TestRegexCacheMemoizes(t *testing.T) {
	c := &regexCache{}
	first := c.multiline("foo")
	if first == nil || !first.MatchString("a foo b") {
		t.Fatalf("compiled regex broken: %v", first)
	}
	if second := c.multiline("foo"); second != first {
		t.Fatal("same query should return the cached regex")
	}
	if third := c.multiline("bar"); third == first || !third.MatchString("bar") {
		t.Fatalf("query change should recompile: %v", third)
	}
	var nilCache *regexCache
	if re := nilCache.multiline("foo"); re == nil || !re.MatchString("foo") {
		t.Fatal("nil cache should still compile")
	}
}

// BenchmarkReplacePreviewFrame is one search-exec frame's preview work on a
// 50k-line buffer: memoized (steady state) against a rebuild per frame.
func BenchmarkReplacePreviewFrame(b *testing.B) {
	content := strings.Repeat("value := compute(foo, bar) // foo\n", 50000)
	b.Run("memoized", func(b *testing.B) {
		cache := &matchCache{}
		for b.Loop() {
			cache.replacePreview(content, "foo", 3, false, "X")
		}
	})
	b.Run("rebuilt", func(b *testing.B) {
		// What renderSearch did on every frame before the memo.
		cache := &matchCache{}
		matches, lines := cache.get(content, "foo"), cache.splitLines(content)
		for b.Loop() {
			_, _, rest := buildSearchPreview(lines, matches, 3, false, "X")
			view.BuildMatchesByLine(rest)
		}
	})
}
