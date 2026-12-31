package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nickooan/ntee-editor/internal/store"
)

// countingBackend wraps a Backend and counts SnapshotGet calls — the burst
// dedupe must be hash-only (zero store reads).
type countingBackend struct {
	store.Backend
	gets int
}

func (c *countingBackend) SnapshotGet(seq int64) (store.Snapshot, bool) {
	c.gets++
	return c.Backend.SnapshotGet(seq)
}

func TestPushSnapshotDedupeReadsNothing(t *testing.T) {
	cb := &countingBackend{Backend: store.NewMemory()}
	m, _ := newTestModel(t, cb)
	m = m.openFileAt("main.go")

	cb.gets = 0
	// Identical content: repeated burst flushes must neither read the store
	// nor grow the timeline.
	before := len(m.undoSeqs)
	for i := 0; i < 5; i++ {
		m.snapDirty = true
		m = m.flushBurst()
	}
	if cb.gets != 0 {
		t.Fatalf("dedupe read the store %d times, want 0", cb.gets)
	}
	if len(m.undoSeqs) != before {
		t.Fatalf("no-op flushes grew the timeline: %d → %d", before, len(m.undoSeqs))
	}

	// A save on identical content upgrades the kind without a read.
	m = m.pushSnapshot("save")
	if cb.gets != 0 {
		t.Fatalf("kind upgrade read the store %d times, want 0", cb.gets)
	}
	if snap, ok := cb.SnapshotGet(m.undoSeqs[m.undoCursor]); !ok || snap.Kind != "save" {
		t.Fatalf("kind upgrade did not persist: %+v", snap)
	}
	cb.gets = 0 // that check was the test's own read

	// Real edits still append.
	m.edit.insert("x")
	m.snapDirty = true
	m = m.flushBurst()
	if len(m.undoSeqs) != before+1 {
		t.Fatalf("real edit did not snapshot: %d", len(m.undoSeqs))
	}
	if cb.gets != 0 {
		t.Fatalf("appending read the store %d times, want 0", cb.gets)
	}
}

func TestSnapshotTrimDeletesRecords(t *testing.T) {
	db := store.NewMemory()
	m, _ := newTestModel(t, db)
	m.cfg.Editor.MaxSnapshots = 3
	m = m.openFileAt("main.go")

	var all []int64
	for i := 0; i < 6; i++ {
		m.edit.insert(string(rune('a' + i)))
		m.snapDirty = true
		m = m.flushBurst()
		all = append(all, m.undoSeqs[m.undoCursor])
	}
	if len(m.undoSeqs) != 3 {
		t.Fatalf("timeline = %d, want trimmed to 3", len(m.undoSeqs))
	}
	kept := map[int64]bool{}
	for _, s := range m.undoSeqs {
		kept[s] = true
	}
	for _, s := range all {
		_, ok := db.SnapshotGet(s)
		if kept[s] && !ok {
			t.Fatalf("kept seq %d missing from store", s)
		}
		if !kept[s] && ok {
			t.Fatalf("trimmed seq %d leaked in store", s)
		}
	}
}

func TestContentHashedMemoizesPerRev(t *testing.T) {
	e := newEditor("a\nb")
	c1, h1 := e.contentHashed()
	if c1 != "a\nb" || h1 != store.ContentHash("a\nb") {
		t.Fatalf("contentHashed = %q, %q", c1, h1)
	}
	// Same rev: cached values (identical strings).
	c2, h2 := e.contentHashed()
	if c2 != c1 || h2 != h1 {
		t.Fatal("same-rev call must return the cached values")
	}
	// Mutation bumps rev → recompute.
	e.insert("x")
	c3, h3 := e.contentHashed()
	if c3 == c1 || h3 == h1 {
		t.Fatal("post-mutation call must recompute")
	}
	if c3 != e.content() || h3 != store.ContentHash(e.content()) {
		t.Fatalf("recomputed values wrong: %q %q", c3, h3)
	}
}

// The stash reads only the kept window of the timeline; a long editing
// session must still produce the same trailing draftMaxSteps steps.
func TestStashDraftWindowMatchesOldLogic(t *testing.T) {
	backends := map[string]func() store.Backend{
		"memory":       func() store.Backend { return store.NewMemory() },
		"async writes": func() store.Backend { return store.NewAsyncWrites(store.NewMemory()) },
	}
	for name, newBackend := range backends {
		t.Run(name, func(t *testing.T) {
			db := newBackend()
			m, _ := newTestModel(t, db)
			m = m.openFileAt("main.go")

			for i := 0; i < draftMaxSteps+5; i++ {
				m.edit.insert(string(rune('a' + i%26)))
				m.snapDirty = true
				m = m.flushBurst()
			}
			m = m.stashDraftIfDirty()

			d, ok := db.LoadDraft(m.openRel)
			if !ok {
				t.Fatal("no draft stashed")
			}
			if len(d.Steps) != draftMaxSteps {
				t.Fatalf("steps = %d, want %d", len(d.Steps), draftMaxSteps)
			}
			// The trailing step is the live buffer, and steps replay the newest
			// snapshots in order (old logic: read everything, keep the last 15).
			if d.Steps[len(d.Steps)-1].Content != m.edit.content() {
				t.Fatal("last step must be the live buffer")
			}
			want := m.undoSeqs[m.undoCursor+1-draftMaxSteps : m.undoCursor+1]
			for i, seq := range want {
				snap, _ := db.SnapshotGet(seq)
				if d.Steps[i].Content != snap.Content {
					t.Fatalf("step %d does not match snapshot %d", i, seq)
				}
			}
		})
	}
}

// snapshotReadCounter counts SnapshotGet calls made through it. It forwards
// StashDraft, which embedding the Backend interface would not promote.
type snapshotReadCounter struct {
	store.Backend
	reads int
}

func (counter *snapshotReadCounter) SnapshotGet(seq int64) (store.Snapshot, bool) {
	counter.reads++
	return counter.Backend.SnapshotGet(seq)
}

func (counter *snapshotReadCounter) StashDraft(stash store.DraftStash) error {
	return store.StashDraft(counter.Backend, stash)
}

// TestStashDraftReadsNoSnapshotsOnTheCaller: switching away from unsaved
// edits hands the snapshot reads (a full file copy each) to the store's
// writer instead of reading them on the UI goroutine.
func TestStashDraftReadsNoSnapshotsOnTheCaller(t *testing.T) {
	counter := &snapshotReadCounter{Backend: store.NewAsyncWrites(store.NewMemory())}
	m, _ := newTestModel(t, counter)
	m = m.openFileAt("main.go")
	for i := range 5 {
		m.edit.insert(string(rune('a' + i)))
		m.snapDirty = true
		m = m.flushBurst()
	}
	counter.reads = 0
	m = m.stashDraftIfDirty()
	if counter.reads != 0 {
		t.Fatalf("the stash read %d snapshots on the caller", counter.reads)
	}
	if d, ok := counter.LoadDraft(m.openRel); !ok || len(d.Steps) != 5 {
		t.Fatalf("the queued stash lands whole: %+v %v", d, ok)
	}
}

func TestUndoBackToBaselineClearsDirtyOnCRLFFile(t *testing.T) {
	m, root := newTestModel(t, store.NewMemory())
	if err := os.WriteFile(filepath.Join(root, "win.txt"), []byte("one\r\ntwo\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m = m.openFileAt("win.txt")
	m.edit.insert("X")
	m.snapDirty = true
	m = m.flushBurst()
	if !m.edit.dirty {
		t.Fatal("expected dirty after edit")
	}
	m = m.undo()
	if m.edit.dirty {
		t.Fatal("undoing back to CRLF baseline must clear dirty flag")
	}
}
