package store

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
)

// asyncWriteQueueSize bounds the writes waiting for the writer goroutine;
// past it a write waits for room, as it would have waited for the db.
const asyncWriteQueueSize = 64

// AsyncWrites is a Backend whose frequent writes — undo snapshots (the whole
// buffer, every typing burst), drafts (up to 16 copies of a file, on every
// switch away from unsaved edits), tabs, session, recent-file touches, and the
// search corpus (up to 50k paths) — are made by one writer goroutine, in the
// order they were asked for, so the UI goroutine never marshals or writes
// them. Reads see every write still queued: SnapshotGet, LoadDraft, LoadTabs,
// and LoadSession answer directly from pending in-memory entries without
// blocking on the queue, while scanning reads (LastSave, LoadCorpus,
// RecentFiles with pending opened writes, maintenance) wait for the queue to
// drain first. Every other call passes straight through.
type AsyncWrites struct {
	Backend
	queue  chan func()
	done   chan struct{}
	sendMu sync.RWMutex
	closed bool

	mu                  sync.Mutex
	pendingPuts         map[int64]pendingSnapshot
	pendingDeletes      map[int64]int // seq → deletes queued for it
	putVersion          int64
	pendingDrafts       map[string]pendingDraftEntry
	draftVersion        int64
	pendingTabs         map[string]pendingTabsEntry
	tabsVersion         int64
	pendingSession      *pendingSessionEntry
	sessionVersion      int64
	openedVersion       int64
	pendingOpened       map[string]pendingOpenedEntry
	pendingOpenedDelete map[string]int64
	corpusVersions      map[string]int64
}

type pendingOpenedEntry struct {
	file    OpenedFile
	version int64
}

// pendingSnapshot is a queued SnapshotPut; version tells a re-put of the
// same seq (a "save" upgrade) from the one being written.
type pendingSnapshot struct {
	snapshot Snapshot
	version  int64
}

type pendingDraftKind uint8

const (
	pendingDraftSaved pendingDraftKind = iota
	pendingDraftStashed
	pendingDraftDeleted
)

type pendingDraftEntry struct {
	kind    pendingDraftKind
	draft   Draft
	stash   DraftStash
	version int64
}

type pendingTabsEntry struct {
	tabs    Tabs
	version int64
}

type pendingSessionEntry struct {
	session Session
	version int64
}

// NewAsyncWrites wraps inner and starts its writer goroutine; Close drains
// the queue, then closes inner.
func NewAsyncWrites(inner Backend) *AsyncWrites {
	writes := &AsyncWrites{
		Backend:             inner,
		queue:               make(chan func(), asyncWriteQueueSize),
		done:                make(chan struct{}),
		pendingPuts:         map[int64]pendingSnapshot{},
		pendingDeletes:      map[int64]int{},
		pendingDrafts:       map[string]pendingDraftEntry{},
		pendingTabs:         map[string]pendingTabsEntry{},
		pendingOpened:       map[string]pendingOpenedEntry{},
		pendingOpenedDelete: map[string]int64{},
		corpusVersions:      map[string]int64{},
	}
	go writes.write()
	return writes
}

func (w *AsyncWrites) write() {
	defer close(w.done)
	for run := range w.queue {
		run()
	}
}

func (w *AsyncWrites) enqueue(run func()) bool {
	w.sendMu.RLock()
	if w.closed {
		w.sendMu.RUnlock()
		return false
	}
	w.queue <- run
	w.sendMu.RUnlock()
	return true
}

// Connections reports the wrapped store's connections.
func (w *AsyncWrites) Connections() []ConnectionStatus {
	if reporter, ok := w.Backend.(ConnectionReporter); ok {
		return reporter.Connections()
	}
	return nil
}

// flush waits until every write queued before it is in the db: the writer
// reaches its marker only after them. Safe from any goroutine, including
// concurrently with Close (returning false once closed).
func (w *AsyncWrites) flush() bool {
	reached := make(chan struct{})
	if !w.enqueue(func() { close(reached) }) {
		return false
	}
	<-reached
	return true
}

func cloneDraft(draft Draft) Draft {
	draft.Steps = slices.Clone(draft.Steps)
	return draft
}

func cloneTabs(tabs Tabs) Tabs {
	tabs.Paths = slices.Clone(tabs.Paths)
	tabs.Cursors = maps.Clone(tabs.Cursors)
	return tabs
}

func cloneSession(session Session) Session {
	session.Expanded = slices.Clone(session.Expanded)
	session.Repos = maps.Clone(session.Repos)
	return session
}

func (w *AsyncWrites) TouchOpened(f OpenedFile) error {
	w.mu.Lock()
	w.openedVersion++
	version := w.openedVersion
	w.pendingOpened[f.Path] = pendingOpenedEntry{file: f, version: version}
	w.mu.Unlock()
	w.enqueue(func() {
		_ = w.Backend.TouchOpened(f)
		w.mu.Lock()
		if pending, ok := w.pendingOpened[f.Path]; ok && pending.version == version {
			delete(w.pendingOpened, f.Path)
		}
		w.mu.Unlock()
	})
	return nil
}

func (w *AsyncWrites) DeleteOpenedUnder(rel string) error {
	w.mu.Lock()
	w.openedVersion++
	version := w.openedVersion
	w.pendingOpenedDelete[rel] = version
	for path := range w.pendingOpened {
		if pathUnder(path, rel) {
			delete(w.pendingOpened, path)
		}
	}
	w.mu.Unlock()
	w.enqueue(func() {
		_ = w.Backend.DeleteOpenedUnder(rel)
		w.mu.Lock()
		if delVersion, ok := w.pendingOpenedDelete[rel]; ok && delVersion == version {
			delete(w.pendingOpenedDelete, rel)
		}
		w.mu.Unlock()
	})
	return nil
}

func (w *AsyncWrites) RecentFiles(limit int) []OpenedFile {
	if limit <= 0 {
		return nil
	}
	w.mu.Lock()
	hasPending := len(w.pendingOpened) > 0 || len(w.pendingOpenedDelete) > 0
	var touched []pendingOpenedEntry
	var deleted map[string]int64
	if hasPending {
		touched = make([]pendingOpenedEntry, 0, len(w.pendingOpened))
		for _, entry := range w.pendingOpened {
			touched = append(touched, entry)
		}
		if len(w.pendingOpenedDelete) > 0 {
			deleted = maps.Clone(w.pendingOpenedDelete)
		}
	}
	w.mu.Unlock()
	if !hasPending {
		return w.Backend.RecentFiles(limit)
	}
	fetchLimit := limit + len(touched)
	if len(deleted) > 0 {
		fetchLimit = max(fetchLimit, limit+200)
	}
	persisted := w.Backend.RecentFiles(fetchLimit)
	byPath := make(map[string]OpenedFile, len(persisted)+len(touched))
	for _, entry := range persisted {
		skip := false
		for rel := range deleted {
			if pathUnder(entry.Path, rel) {
				skip = true
				break
			}
		}
		if !skip {
			byPath[entry.Path] = entry
		}
	}
	for _, entry := range touched {
		byPath[entry.file.Path] = entry.file
	}
	merged := make([]OpenedFile, 0, len(byPath))
	for _, entry := range byPath {
		merged = append(merged, entry)
	}
	slices.SortFunc(merged, func(a, b OpenedFile) int {
		if c := cmp.Compare(b.LastOpenedAt, a.LastOpenedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.Path, b.Path)
	})
	if len(merged) > limit {
		merged = merged[:limit]
	}
	return merged
}

func pathUnder(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func (w *AsyncWrites) SnapshotPut(path string, seq int64, kind, content string) error {
	w.mu.Lock()
	w.putVersion++
	version := w.putVersion
	w.pendingPuts[seq] = pendingSnapshot{snapshot: Snapshot{Path: path, Seq: seq, Kind: kind, Content: content, At: seq}, version: version}
	w.mu.Unlock()
	w.enqueue(func() {
		_ = w.Backend.SnapshotPut(path, seq, kind, content)
		w.mu.Lock()
		if pending, ok := w.pendingPuts[seq]; ok && pending.version == version {
			delete(w.pendingPuts, seq)
		}
		w.mu.Unlock()
	})
	return nil
}

func (w *AsyncWrites) SnapshotDelete(seqs []int64) {
	if len(seqs) == 0 {
		return
	}
	seqs = append([]int64(nil), seqs...)
	w.mu.Lock()
	for _, seq := range seqs {
		delete(w.pendingPuts, seq)
		w.pendingDeletes[seq]++
	}
	w.mu.Unlock()
	w.enqueue(func() {
		w.Backend.SnapshotDelete(seqs)
		w.mu.Lock()
		for _, seq := range seqs {
			if w.pendingDeletes[seq]--; w.pendingDeletes[seq] <= 0 {
				delete(w.pendingDeletes, seq)
			}
		}
		w.mu.Unlock()
	})
}

func (w *AsyncWrites) SnapshotGet(seq int64) (Snapshot, bool) {
	w.mu.Lock()
	pending, queued := w.pendingPuts[seq]
	deleted := w.pendingDeletes[seq] > 0
	w.mu.Unlock()
	switch {
	case queued:
		return pending.snapshot, true
	case deleted:
		return Snapshot{}, false
	}
	return w.Backend.SnapshotGet(seq)
}

// StashDraft queues the stash. The writer reads its snapshots when it gets
// to it: every snapshot write queued before is in the db by then, and none
// queued after has run, so it reads exactly what the caller saw. Superseded
// stashes for the same path are skipped before touching disk.
func (w *AsyncWrites) StashDraft(stash DraftStash) error {
	stash.StepSeqs = slices.Clone(stash.StepSeqs)
	path := stash.Draft.Path
	w.mu.Lock()
	w.draftVersion++
	version := w.draftVersion
	w.pendingDrafts[path] = pendingDraftEntry{kind: pendingDraftStashed, stash: stash, version: version}
	w.mu.Unlock()
	w.enqueue(func() {
		if w.isDraftSuperseded(path, version) {
			return
		}
		_ = w.Backend.SaveDraft(AssembleDraft(w.Backend.SnapshotGet, stash))
		w.clearPendingDraft(path, version)
	})
	return nil
}

// SaveDraft and DeleteDraft are queued too, so they land in order with a
// queued stash: a delete can never run before a stash queued ahead of it and
// see the draft come back.
func (w *AsyncWrites) SaveDraft(draft Draft) error {
	cloned := cloneDraft(draft)
	path := cloned.Path
	w.mu.Lock()
	w.draftVersion++
	version := w.draftVersion
	w.pendingDrafts[path] = pendingDraftEntry{kind: pendingDraftSaved, draft: cloned, version: version}
	w.mu.Unlock()
	w.enqueue(func() {
		if w.isDraftSuperseded(path, version) {
			return
		}
		_ = w.Backend.SaveDraft(cloned)
		w.clearPendingDraft(path, version)
	})
	return nil
}

func (w *AsyncWrites) DeleteDraft(path string) error {
	w.mu.Lock()
	w.draftVersion++
	version := w.draftVersion
	w.pendingDrafts[path] = pendingDraftEntry{kind: pendingDraftDeleted, version: version}
	w.mu.Unlock()
	w.enqueue(func() {
		if w.isDraftSuperseded(path, version) {
			return
		}
		_ = w.Backend.DeleteDraft(path)
		w.clearPendingDraft(path, version)
	})
	return nil
}

func (w *AsyncWrites) LoadDraft(path string) (Draft, bool) {
	w.mu.Lock()
	entry, hasPending := w.pendingDrafts[path]
	needsFlush := false
	if hasPending && entry.kind == pendingDraftStashed {
		// If a snapshot referenced by the stash was deleted after the stash
		// was queued, flushing preserves queue-order semantics.
		for _, seq := range entry.stash.StepSeqs {
			if w.pendingDeletes[seq] > 0 {
				needsFlush = true
				break
			}
		}
	}
	w.mu.Unlock()
	if hasPending {
		if needsFlush {
			w.flush()
			return w.Backend.LoadDraft(path)
		}
		switch entry.kind {
		case pendingDraftDeleted:
			return Draft{}, false
		case pendingDraftSaved:
			return cloneDraft(entry.draft), true
		case pendingDraftStashed:
			return AssembleDraft(w.SnapshotGet, entry.stash), true
		}
	}
	return w.Backend.LoadDraft(path)
}

func (w *AsyncWrites) isDraftSuperseded(path string, version int64) bool {
	w.mu.Lock()
	superseded := w.pendingDrafts[path].version != version
	w.mu.Unlock()
	return superseded
}

func (w *AsyncWrites) clearPendingDraft(path string, version int64) {
	w.mu.Lock()
	if pending, ok := w.pendingDrafts[path]; ok && pending.version == version {
		delete(w.pendingDrafts, path)
	}
	w.mu.Unlock()
}

func (w *AsyncWrites) SaveTabs(t Tabs) error  { return w.SaveTabsFor("", t) }
func (w *AsyncWrites) LoadTabs() (Tabs, bool) { return w.LoadTabsFor("") }

func (w *AsyncWrites) SaveTabsFor(scope string, t Tabs) error {
	cloned := cloneTabs(t)
	w.mu.Lock()
	w.tabsVersion++
	version := w.tabsVersion
	w.pendingTabs[scope] = pendingTabsEntry{tabs: cloned, version: version}
	w.mu.Unlock()
	w.enqueue(func() {
		w.mu.Lock()
		superseded := w.pendingTabs[scope].version != version
		w.mu.Unlock()
		if superseded {
			return
		}
		_ = w.Backend.SaveTabsFor(scope, cloned)
		w.mu.Lock()
		if pending, ok := w.pendingTabs[scope]; ok && pending.version == version {
			delete(w.pendingTabs, scope)
		}
		w.mu.Unlock()
	})
	return nil
}

func (w *AsyncWrites) LoadTabsFor(scope string) (Tabs, bool) {
	w.mu.Lock()
	pending, ok := w.pendingTabs[scope]
	w.mu.Unlock()
	if ok {
		return cloneTabs(pending.tabs), true
	}
	return w.Backend.LoadTabsFor(scope)
}

func (w *AsyncWrites) SaveSession(s Session) error {
	cloned := cloneSession(s)
	w.mu.Lock()
	w.sessionVersion++
	version := w.sessionVersion
	w.pendingSession = &pendingSessionEntry{session: cloned, version: version}
	w.mu.Unlock()
	w.enqueue(func() {
		w.mu.Lock()
		superseded := w.pendingSession == nil || w.pendingSession.version != version
		w.mu.Unlock()
		if superseded {
			return
		}
		_ = w.Backend.SaveSession(cloned)
		w.mu.Lock()
		if w.pendingSession != nil && w.pendingSession.version == version {
			w.pendingSession = nil
		}
		w.mu.Unlock()
	})
	return nil
}

func (w *AsyncWrites) LoadSession() (Session, bool) {
	w.mu.Lock()
	pending := w.pendingSession
	w.mu.Unlock()
	if pending != nil {
		return cloneSession(pending.session), true
	}
	return w.Backend.LoadSession()
}

func (w *AsyncWrites) LastSave(path string) (Snapshot, bool) {
	w.flush()
	return w.Backend.LastSave(path)
}

func (w *AsyncWrites) SaveCorpus(c CorpusIndex) error {
	return w.SaveCorpusFor("", c)
}

func (w *AsyncWrites) SaveCorpusFor(scope string, c CorpusIndex) error {
	w.mu.Lock()
	version := w.corpusVersions[scope] + 1
	w.corpusVersions[scope] = version
	w.mu.Unlock()
	w.enqueue(func() {
		w.mu.Lock()
		superseded := w.corpusVersions[scope] != version
		w.mu.Unlock()
		if superseded {
			return
		}
		if scope == "" {
			_ = w.Backend.SaveCorpus(c)
		} else {
			_ = w.Backend.SaveCorpusFor(scope, c)
		}
	})
	return nil
}

func (w *AsyncWrites) LoadCorpus() (CorpusIndex, bool) {
	w.flush()
	return w.Backend.LoadCorpus()
}

func (w *AsyncWrites) LoadCorpusFor(scope string) (CorpusIndex, bool) {
	w.flush()
	return w.Backend.LoadCorpusFor(scope)
}

func (w *AsyncWrites) Maintenance() (DBInfo, error) {
	return w.Backend.Maintenance() // stats only: a queued write changes nothing it relies on
}

func (w *AsyncWrites) Compact() error {
	if !w.flush() {
		return errors.New("store closed")
	}
	return w.Backend.Compact()
}

func (w *AsyncWrites) RelieveBlobs() error {
	if !w.flush() {
		return errors.New("store closed")
	}
	return w.Backend.RelieveBlobs()
}

// Close writes what is queued, stops the writer, and closes the inner
// backend. Safe to call alongside in-flight background maintenance.
func (w *AsyncWrites) Close() error {
	w.sendMu.Lock()
	if !w.closed {
		w.closed = true
		close(w.queue)
	}
	w.sendMu.Unlock()
	<-w.done
	return w.Backend.Close()
}
