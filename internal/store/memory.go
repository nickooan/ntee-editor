package store

import (
	"sort"
	"strings"
	"sync"
)

// Memory is the in-process fallback Backend used when the project's ntee-db
// store cannot be opened (typically: another editor instance holds the flock).
// Undo still works for the session; nothing survives exit. Guarded by mu so it
// is safe under AsyncWrites' background writer goroutine.
type Memory struct {
	mu        sync.RWMutex
	opened    map[string]OpenedFile
	snapshots map[int64]Snapshot
	session   *Session
	drafts    map[string]Draft
	tabs      map[string]Tabs        // by scope ("" = the project)
	corpus    map[string]CorpusIndex // by scope
}

func (m *Memory) Maintenance() (DBInfo, error) { return DBInfo{}, ErrNoStats }
func (m *Memory) Compact() error               { return ErrNoStats }
func (m *Memory) RelieveBlobs() error          { return ErrNoStats }

func NewMemory() *Memory {
	return &Memory{
		opened:    map[string]OpenedFile{},
		snapshots: map[int64]Snapshot{},
		drafts:    map[string]Draft{},
		tabs:      map[string]Tabs{},
		corpus:    map[string]CorpusIndex{},
	}
}

func (m *Memory) Close() error { return nil }

func (m *Memory) TouchOpened(f OpenedFile) error {
	m.mu.Lock()
	m.opened[f.Path] = f
	m.mu.Unlock()
	return nil
}

func (m *Memory) RecentFiles(limit int) []OpenedFile {
	m.mu.RLock()
	out := make([]OpenedFile, 0, len(m.opened))
	for _, f := range m.opened {
		out = append(out, f)
	}
	m.mu.RUnlock()
	sort.Slice(out, func(a, b int) bool { return out[a].LastOpenedAt > out[b].LastOpenedAt })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (m *Memory) DeleteOpenedUnder(rel string) error {
	m.mu.Lock()
	for p := range m.opened {
		if p == rel || strings.HasPrefix(p, rel+"/") {
			delete(m.opened, p)
		}
	}
	m.mu.Unlock()
	return nil
}

func (m *Memory) SnapshotPut(path string, seq int64, kind, content string) error {
	snap := Snapshot{Path: path, Seq: seq, Kind: kind, Content: content, Hash: ContentHash(content), At: seq}
	m.mu.Lock()
	m.snapshots[seq] = snap
	m.mu.Unlock()
	return nil
}

func (m *Memory) SnapshotGet(seq int64) (Snapshot, bool) {
	m.mu.RLock()
	snap, ok := m.snapshots[seq]
	m.mu.RUnlock()
	return snap, ok
}

func (m *Memory) SnapshotDelete(seqs []int64) {
	m.mu.Lock()
	for _, seq := range seqs {
		delete(m.snapshots, seq)
	}
	m.mu.Unlock()
}

func (m *Memory) LastSave(path string) (Snapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var best Snapshot
	found := false
	for _, snap := range m.snapshots {
		if snap.Path == path && snap.Kind == "save" && (!found || snap.Seq > best.Seq) {
			best, found = snap, true
		}
	}
	return best, found
}

func (m *Memory) SaveSession(s Session) error {
	cloned := cloneSession(s)
	m.mu.Lock()
	m.session = &cloned
	m.mu.Unlock()
	return nil
}

func (m *Memory) LoadSession() (Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.session == nil {
		return Session{}, false
	}
	return cloneSession(*m.session), true
}

func (m *Memory) SaveDraft(d Draft) error {
	cloned := cloneDraft(d)
	m.mu.Lock()
	m.drafts[cloned.Path] = cloned
	m.mu.Unlock()
	return nil
}

func (m *Memory) LoadDraft(path string) (Draft, bool) {
	m.mu.RLock()
	d, ok := m.drafts[path]
	m.mu.RUnlock()
	if !ok {
		return Draft{}, false
	}
	return cloneDraft(d), true
}

func (m *Memory) DeleteDraft(path string) error {
	m.mu.Lock()
	delete(m.drafts, path)
	m.mu.Unlock()
	return nil
}

func (m *Memory) SaveTabs(t Tabs) error           { return m.SaveTabsFor("", t) }
func (m *Memory) LoadTabs() (Tabs, bool)          { return m.LoadTabsFor("") }
func (m *Memory) SaveCorpus(c CorpusIndex) error  { return m.SaveCorpusFor("", c) }
func (m *Memory) LoadCorpus() (CorpusIndex, bool) { return m.LoadCorpusFor("") }

func (m *Memory) SaveTabsFor(scope string, t Tabs) error {
	cloned := cloneTabs(t)
	m.mu.Lock()
	m.tabs[scope] = cloned
	m.mu.Unlock()
	return nil
}

func (m *Memory) LoadTabsFor(scope string) (Tabs, bool) {
	m.mu.RLock()
	t, ok := m.tabs[scope]
	m.mu.RUnlock()
	if !ok {
		return Tabs{}, false
	}
	return cloneTabs(t), true
}

func (m *Memory) SaveCorpusFor(scope string, c CorpusIndex) error {
	m.mu.Lock()
	m.corpus[scope] = c
	m.mu.Unlock()
	return nil
}

func (m *Memory) LoadCorpusFor(scope string) (CorpusIndex, bool) {
	m.mu.RLock()
	c, ok := m.corpus[scope]
	m.mu.RUnlock()
	return c, ok
}
