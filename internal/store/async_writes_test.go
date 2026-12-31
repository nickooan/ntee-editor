package store

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// gatedMemory is a goroutine-safe Memory whose writes wait for gate, so a
// test can look at the writes still queued.
type gatedMemory struct {
	*Memory
	mu   sync.Mutex
	gate chan struct{}
}

func (g *gatedMemory) SnapshotPut(path string, seq int64, kind, content string) error {
	<-g.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.SnapshotPut(path, seq, kind, content)
}

func (g *gatedMemory) SnapshotGet(seq int64) (Snapshot, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.SnapshotGet(seq)
}

func (g *gatedMemory) SnapshotDelete(seqs []int64) {
	<-g.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Memory.SnapshotDelete(seqs)
}

func (g *gatedMemory) LastSave(path string) (Snapshot, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.LastSave(path)
}

func (g *gatedMemory) SaveCorpus(c CorpusIndex) error {
	<-g.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.SaveCorpus(c)
}

func (g *gatedMemory) LoadCorpus() (CorpusIndex, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.LoadCorpus()
}

func (g *gatedMemory) SaveDraft(d Draft) error {
	<-g.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.SaveDraft(d)
}

func (g *gatedMemory) DeleteDraft(path string) error {
	<-g.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.DeleteDraft(path)
}

func (g *gatedMemory) LoadDraft(path string) (Draft, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.LoadDraft(path)
}

func (g *gatedMemory) SaveTabsFor(scope string, t Tabs) error {
	<-g.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.SaveTabsFor(scope, t)
}

func (g *gatedMemory) LoadTabsFor(scope string) (Tabs, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.LoadTabsFor(scope)
}

func (g *gatedMemory) SaveSession(s Session) error {
	<-g.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.SaveSession(s)
}

func (g *gatedMemory) LoadSession() (Session, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.LoadSession()
}

func (g *gatedMemory) TouchOpened(f OpenedFile) error {
	<-g.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.TouchOpened(f)
}

func (g *gatedMemory) DeleteOpenedUnder(rel string) error {
	<-g.gate
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.DeleteOpenedUnder(rel)
}

func (g *gatedMemory) RecentFiles(limit int) []OpenedFile {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Memory.RecentFiles(limit)
}

func newGatedWrites() (*AsyncWrites, *gatedMemory) {
	inner := &gatedMemory{Memory: NewMemory(), gate: make(chan struct{})}
	return NewAsyncWrites(inner), inner
}

func TestAsyncWritesReadTheirOwnQueuedSnapshots(t *testing.T) {
	writes, inner := newGatedWrites()
	writes.SnapshotPut("a.go", 1, "edit", "one")
	writes.SnapshotPut("a.go", 2, "edit", "two")
	writes.SnapshotDelete([]int64{1})
	if snapshot, ok := writes.SnapshotGet(2); !ok || snapshot.Content != "two" {
		t.Fatalf("a queued put reads back at once: %+v %v", snapshot, ok)
	}
	if _, ok := writes.SnapshotGet(1); ok {
		t.Fatal("a queued delete hides the snapshot at once")
	}
	if _, ok := inner.SnapshotGet(2); ok {
		t.Fatal("nothing is written while the writer waits")
	}
	close(inner.gate)
	if snapshot, ok := writes.LastSave("a.go"); ok {
		t.Fatalf("no save yet: %+v", snapshot)
	}
	if snapshot, ok := inner.SnapshotGet(2); !ok || snapshot.Content != "two" {
		t.Fatal("a scanning read drains the queue first")
	}
	if _, ok := inner.SnapshotGet(1); ok {
		t.Fatal("writes land in order: the delete after its put")
	}
	if _, ok := writes.SnapshotGet(2); !ok {
		t.Fatal("a written snapshot still reads")
	}
	must(t, writes.Close())
}

func TestAsyncWritesKeepTheLatestPutOfASeq(t *testing.T) {
	writes, inner := newGatedWrites()
	writes.SnapshotPut("a.go", 1, "edit", "one")
	writes.SnapshotPut("a.go", 1, "save", "one")
	if snapshot, _ := writes.SnapshotGet(1); snapshot.Kind != "save" {
		t.Fatalf("the upgrade reads back: %+v", snapshot)
	}
	close(inner.gate)
	if snapshot, ok := writes.LastSave("a.go"); !ok || snapshot.Seq != 1 {
		t.Fatalf("the save lands: %+v %v", snapshot, ok)
	}
	must(t, writes.Close())
}

func TestAsyncWritesSaveTheCorpusOffTheCaller(t *testing.T) {
	writes, inner := newGatedWrites()
	must(t, writes.SaveCorpus(CorpusIndex{Version: CorpusVersion, Files: []string{"a.go"}}))
	close(inner.gate)
	if corpus, ok := writes.LoadCorpus(); !ok || len(corpus.Files) != 1 {
		t.Fatalf("a load sees the queued save: %+v %v", corpus, ok)
	}
	must(t, writes.Close())
}

// draftStepContents lists a draft's step contents, oldest first.
func draftStepContents(draft Draft) []string {
	contents := make([]string, len(draft.Steps))
	for index, step := range draft.Steps {
		contents[index] = step.Content
	}
	return contents
}

func TestAsyncWritesStashDraftOffTheCaller(t *testing.T) {
	writes, inner := newGatedWrites()
	writes.SnapshotPut("a.go", 1, "edit", "one")
	writes.SnapshotPut("a.go", 2, "save", "two")
	// The writer is held at the gate: a stash that read its snapshots on the
	// caller would still return, but nothing may be saved yet.
	must(t, writes.StashDraft(DraftStash{Draft: Draft{Path: "a.go", Content: "three"}, StepSeqs: []int64{1, 2}}))
	if _, ok := inner.LoadDraft("a.go"); ok {
		t.Fatal("nothing is saved while the writer waits")
	}
	close(inner.gate)
	draft, ok := writes.LoadDraft("a.go")
	if !ok || !slices.Equal(draftStepContents(draft), []string{"one", "two", "three"}) || draft.Steps[1].Kind != "save" {
		t.Fatalf("the stash reads the snapshots queued before it: %+v %v", draft, ok)
	}
	must(t, writes.Close())
}

func TestAsyncWritesDeleteAfterQueuedStashKeepsTheDraftDeleted(t *testing.T) {
	writes, inner := newGatedWrites()
	must(t, writes.StashDraft(DraftStash{Draft: Draft{Path: "a.go", Content: "dirty"}}))
	must(t, writes.DeleteDraft("a.go"))
	close(inner.gate)
	if draft, ok := writes.LoadDraft("a.go"); ok {
		t.Fatalf("a delete queued after a stash lands after it: %+v", draft)
	}
	must(t, writes.Close())
}

func TestScopedStashDraftKeepsTheRepoPrefix(t *testing.T) {
	writes, inner := newGatedWrites()
	scoped := Scoped(writes, "repo")
	must(t, StashDraft(scoped, DraftStash{Draft: Draft{Path: "a.go", Content: "dirty"}}))
	close(inner.gate)
	if _, ok := scoped.LoadDraft("a.go"); !ok {
		t.Fatal("the scoped view reads its stash back")
	}
	// LoadDraft answers from pendingDrafts without flushing, so drain before
	// inspecting the inner store directly.
	writes.flush()
	if draft, ok := inner.LoadDraft("repo/a.go"); !ok || draft.Path != "repo/a.go" {
		t.Fatalf("the record is keyed by the workspace path: %+v %v", draft, ok)
	}
	must(t, writes.Close())
}

func TestStashDraftWithoutAQueueSavesAtOnce(t *testing.T) {
	memory := NewMemory()
	must(t, memory.SnapshotPut("a.go", 1, "edit", "one"))
	must(t, StashDraft(memory, DraftStash{Draft: Draft{Path: "a.go", Content: "one"}, StepSeqs: []int64{1, 7}}))
	draft, ok := memory.LoadDraft("a.go")
	if !ok || !slices.Equal(draftStepContents(draft), []string{"one"}) {
		t.Fatalf("missing seqs are skipped and equal live content adds no step: %+v %v", draft, ok)
	}
}

func TestAsyncWritesLoadDraftAnswersWithoutFlushing(t *testing.T) {
	writes, inner := newGatedWrites()
	must(t, writes.SnapshotPut("a.go", 1, "edit", "one"))
	must(t, writes.StashDraft(DraftStash{Draft: Draft{Path: "a.go", Content: "two"}, StepSeqs: []int64{1}}))
	// Gate is still closed: LoadDraft must assemble from pending state without blocking.
	draft, ok := writes.LoadDraft("a.go")
	if !ok || !slices.Equal(draftStepContents(draft), []string{"one", "two"}) {
		t.Fatalf("queued stash should read without flushing: %+v %v", draft, ok)
	}
	must(t, writes.SaveDraft(Draft{Path: "b.go", Content: "saved", Steps: []DraftStep{{Kind: "edit", Content: "saved"}}}))
	saved, ok := writes.LoadDraft("b.go")
	if !ok || saved.Content != "saved" {
		t.Fatalf("queued SaveDraft should read without flushing: %+v %v", saved, ok)
	}
	must(t, writes.DeleteDraft("b.go"))
	if _, ok := writes.LoadDraft("b.go"); ok {
		t.Fatal("queued DeleteDraft should hide draft immediately without flushing")
	}
	close(inner.gate)
	must(t, writes.Close())
}

func TestAsyncWritesQueueTabsSessionAndOpened(t *testing.T) {
	writes, inner := newGatedWrites()
	tabs := Tabs{Paths: []string{"a.go", "b.go"}, Active: 1, Cursors: map[string]TabCursor{"a.go": {Cy: 5, Cx: 2}}}
	must(t, writes.SaveTabs(tabs))
	// Mutating the caller's slice/map must not corrupt the queued write.
	tabs.Paths[0] = "mutated.go"
	tabs.Cursors["a.go"] = TabCursor{Cy: 99, Cx: 99}

	loadedTabs, ok := writes.LoadTabs()
	if !ok || !slices.Equal(loadedTabs.Paths, []string{"a.go", "b.go"}) || loadedTabs.Cursors["a.go"] != (TabCursor{Cy: 5, Cx: 2}) {
		t.Fatalf("queued tabs should read back immediately and be isolated from caller mutations: %+v %v", loadedTabs, ok)
	}
	if _, ok := inner.LoadTabs(); ok {
		t.Fatal("tabs must not hit inner backend while writer waits")
	}

	session := Session{LastFile: "a.go", Repos: map[string]RepoSession{"r1": {LastFile: "x.go"}}}
	must(t, writes.SaveSession(session))
	session.Repos["r1"] = RepoSession{LastFile: "mutated.go"}
	loadedSession, ok := writes.LoadSession()
	if !ok || loadedSession.LastFile != "a.go" || loadedSession.Repos["r1"].LastFile != "x.go" {
		t.Fatalf("queued session should read back immediately and be isolated: %+v %v", loadedSession, ok)
	}
	if _, ok := inner.LoadSession(); ok {
		t.Fatal("session must not hit inner backend while writer waits")
	}

	must(t, writes.TouchOpened(OpenedFile{Path: "a.go", LastOpenedAt: 10}))
	must(t, writes.TouchOpened(OpenedFile{Path: "b.go", LastOpenedAt: 20}))
	must(t, writes.DeleteOpenedUnder("a.go"))
	// Gate is still closed: RecentFiles must answer from the pending overlay
	// without flushing the writer queue.
	recentsBeforeFlush := writes.RecentFiles(10)
	if len(recentsBeforeFlush) != 1 || recentsBeforeFlush[0].Path != "b.go" {
		t.Fatalf("RecentFiles should answer without flushing while writer waits: %+v", recentsBeforeFlush)
	}
	close(inner.gate)

	recents := writes.RecentFiles(10)
	if len(recents) != 1 || recents[0].Path != "b.go" {
		t.Fatalf("RecentFiles should observe queued touches and deletes in order: %+v", recents)
	}
	must(t, writes.Close())
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestAsyncWritesMaintenanceAfterCloseDoesNotPanic(t *testing.T) {
	writes := NewAsyncWrites(NewMemory())
	must(t, writes.Close())
	if err := writes.Compact(); err == nil {
		t.Fatal("Compact after Close should return an error")
	}
	if err := writes.RelieveBlobs(); err == nil {
		t.Fatal("RelieveBlobs after Close should return an error")
	}
}

// BenchmarkDraftStashOnCaller is what switching away from a 1 MB buffer with
// 15 undo steps costs the UI goroutine: reading and saving the draft there,
// against queueing it on AsyncWrites.
func BenchmarkDraftStashOnCaller(b *testing.B) {
	b.Setenv("HOME", b.TempDir())
	opened, err := Open(b.TempDir(), 100)
	if err != nil {
		b.Fatal(err)
	}
	content := strings.Repeat("0123456789abcdef", 1<<16) // 1 MB
	seqs := make([]int64, 15)
	for index := range seqs {
		seqs[index] = int64(index + 1)
		if err := opened.SnapshotPut("big.txt", seqs[index], "edit", content+strconv.Itoa(index)); err != nil {
			b.Fatal(err)
		}
	}
	stash := DraftStash{Draft: Draft{Path: "big.txt", Content: content}, StepSeqs: seqs}
	b.Run("read and save on the caller", func(b *testing.B) {
		for b.Loop() {
			if err := opened.SaveDraft(AssembleDraft(opened.SnapshotGet, stash)); err != nil {
				b.Fatal(err)
			}
		}
	})
	writes := NewAsyncWrites(opened)
	b.Run("queued", func(b *testing.B) {
		for b.Loop() {
			if err := writes.StashDraft(stash); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		writes.flush()
	})
	if err := writes.Close(); err != nil {
		b.Fatal(err)
	}
}
