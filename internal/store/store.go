// Package store persists editor state in ntee-db: recently opened files, edit
// snapshots (the undo timeline's content), and the per-project session. The
// store lives under ~/.ntee-editor/stores/<hash(projectRoot)>/ — per-project so
// ntee-db's single-writer flock only clashes when the same project is opened
// twice (Backend falls back to Memory then).
package store

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	nteedb "github.com/nickooan/ntee-db/nteedb-core"
)

// OpenedFile records one file the user opened, for the recents list.
type OpenedFile struct {
	Path         string `json:"path"` // relative to the project root
	LastOpenedAt int64  `json:"lastOpenedAt"`
	CursorLine   int    `json:"cursorLine"`
	ScrollY      int    `json:"scrollY"`
}

// Snapshot is one full-content undo checkpoint.
type Snapshot struct {
	Path    string `json:"path"` // relative to the project root
	Seq     int64  `json:"seq"`
	Kind    string `json:"kind"` // "edit" | "save"
	Content string `json:"content"`
	// Hash is ContentHash(Content), computed by SnapshotPut. Lets readers
	// compare contents without holding both around. Absent ("") on records
	// written before the field existed — fall back to hashing Content.
	Hash string `json:"hash,omitempty"`
	At   int64  `json:"at"`
}

// ContentHash is the canonical content fingerprint shared by the store and
// the editor's dedupe (they must agree for hash-only comparisons to work).
func ContentHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// Session is the state restored on relaunch. Command is the confirmed query
// path (drives sidebar expansion). Expanded/TreeIndex are legacy fields from
// the cursor-tree UI, kept so old session records still parse.
type Session struct {
	LastFile  string   `json:"lastFile"`
	Command   string   `json:"command"`
	Expanded  []string `json:"expanded,omitempty"`
	TreeIndex int      `json:"treeIndex,omitempty"`
	// WorkspaceRepo is the Ctrl+W selection: "" is the whole workspace,
	// otherwise the workspace-relative git repo directory the editor is
	// rooted at. Ignored when the opened directory is itself a git repository.
	WorkspaceRepo string `json:"workspaceRepo,omitempty"`
	// Repos remembers each repo's own position (keyed by WorkspaceRepo-style
	// path), so switching back with Ctrl+W — or relaunching — returns to it.
	// LastFile/Command above stay the workspace's own position.
	Repos map[string]RepoSession `json:"repos,omitempty"`
}

// RepoSession is one repo's remembered position. Paths are relative to the
// repo root, like everything the editor sees while rooted there.
type RepoSession struct {
	LastFile string `json:"lastFile"`
	Command  string `json:"command"`
}

// DraftStep is one undo checkpoint carried inside a Draft.
type DraftStep struct {
	Kind    string `json:"kind"` // "edit" | "save"
	Content string `json:"content"`
}

// Draft is a file's unsaved edit state, stashed when the user switches away and
// restored on reopen. Steps (oldest→newest, capped app-side) carry the undo
// history inline so a draft is self-contained.
type Draft struct {
	Path    string      `json:"path"` // relative to the project root
	Content string      `json:"content"`
	Cx      int         `json:"cx"`
	Cy      int         `json:"cy"`
	ScrollY int         `json:"scrollY"`
	Steps   []DraftStep `json:"steps"`
	At      int64       `json:"at"`
}

// DraftStash is a draft to save whose undo steps are still named by their
// snapshot seqs (oldest first): reading those snapshots is the slow part of
// a stash, so AssembleDraft does it where the save runs.
type DraftStash struct {
	Draft    Draft // Steps is left empty; AssembleDraft fills it
	StepSeqs []int64
}

// AssembleDraft reads the stash's snapshots through read and returns the
// draft to save: one step per snapshot found, then the live content as a
// last "edit" step unless the newest snapshot already holds it.
func AssembleDraft(read func(seq int64) (Snapshot, bool), stash DraftStash) Draft {
	draft := stash.Draft
	var steps []DraftStep
	for _, seq := range stash.StepSeqs {
		if snapshot, ok := read(seq); ok {
			steps = append(steps, DraftStep{Kind: snapshot.Kind, Content: snapshot.Content})
		}
	}
	if len(steps) == 0 || steps[len(steps)-1].Content != draft.Content {
		steps = append(steps, DraftStep{Kind: "edit", Content: draft.Content})
	}
	draft.Steps = steps
	return draft
}

// draftStasher is a Backend that saves a stash later, off the caller's
// goroutine (AsyncWrites, and Scoped over it).
type draftStasher interface {
	StashDraft(stash DraftStash) error
}

// StashDraft saves stash through backend: queued when backend queues its
// writes, else read and saved now.
func StashDraft(backend Backend, stash DraftStash) error {
	if stasher, ok := backend.(draftStasher); ok {
		return stasher.StashDraft(stash)
	}
	return backend.SaveDraft(AssembleDraft(backend.SnapshotGet, stash))
}

// TabCursor is a tab's last cursor position (rune line/column).
type TabCursor struct {
	Cy int `json:"cy"`
	Cx int `json:"cx"`
}

// Tabs is the persisted open-tab list. Cursors remembers each tab's last cursor
// so revisiting a tab restores the position (keyed by root-relative path).
type Tabs struct {
	Paths   []string             `json:"paths"` // relative to the project root, display order
	Active  int                  `json:"active"`
	Cursors map[string]TabCursor `json:"cursors,omitempty"`
}

// CorpusVersion is bumped when the CorpusIndex format changes, so a stale
// persisted index is discarded instead of misread.
const CorpusVersion = 1

// CorpusIndex is the persisted search corpus plus a directory-mtime signature.
// On boot the app stat-sweeps DirMtimes; if every directory still matches, the
// cached Files are reused and the full walk is skipped. Stored as a singleton
// (one record per project store), so it self-caps at one — no eviction needed.
type CorpusIndex struct {
	Version   int              `json:"version"`
	Files     []string         `json:"files"`     // relative paths, the pruned corpus
	DirMtimes map[string]int64 `json:"dirMtimes"` // rel dir path ("" = root) → mtime unix-nano
	Truncated bool             `json:"truncated"` // the walk hit MaxIndexFiles
}

// ErrNoStats marks a backend without maintenance support (the in-memory
// fallback has no on-disk store to inspect or compact).
var ErrNoStats = errors.New("store statistics unavailable")

// DBInfo is a point-in-time snapshot of the project store's disk usage.
type DBInfo struct {
	Records   int
	MainBytes int64 // main log on disk, incl. dead records
	LiveBytes int64 // what Compact would shrink the log to

	BlobTotalBytes int64
	BlobLiveBytes  int64
	BlobOrphaned   int64
	Generations    int // >1 means a crashed relieve left a stray file
}

// Backend is the persistence surface the app depends on. Store (ntee-db) and
// Memory (fallback when the store's flock is held) both satisfy it.
type Backend interface {
	Maintenance() (DBInfo, error) // ErrNoStats when unsupported
	Compact() error
	RelieveBlobs() error
	TouchOpened(f OpenedFile) error
	RecentFiles(limit int) []OpenedFile
	DeleteOpenedUnder(rel string) error
	SnapshotPut(path string, seq int64, kind, content string) error
	SnapshotGet(seq int64) (Snapshot, bool)
	SnapshotDelete(seqs []int64)
	LastSave(path string) (Snapshot, bool)
	SaveSession(s Session) error
	LoadSession() (Session, bool)
	SaveDraft(d Draft) error
	LoadDraft(path string) (Draft, bool)
	DeleteDraft(path string) error
	SaveTabs(t Tabs) error
	LoadTabs() (Tabs, bool)
	SaveCorpus(c CorpusIndex) error
	LoadCorpus() (CorpusIndex, bool)
	// The *For variants address one scope's singleton: "" is the project's
	// own record (what SaveTabs/SaveCorpus use), anything else a nested repo
	// the editor was re-rooted at with Ctrl+W (see Scoped).
	SaveTabsFor(scope string, t Tabs) error
	LoadTabsFor(scope string) (Tabs, bool)
	SaveCorpusFor(scope string, c CorpusIndex) error
	LoadCorpusFor(scope string) (CorpusIndex, bool)
	Close() error
}

const (
	openedPrefix  = "opened:"
	versionPrefix = "versions:"
	draftPrefix   = "draft:"
	sessionKey    = "session:current"
	tabsKey       = "tabs:current"
	corpusKey     = "corpus:current"
	tabsRepoKey   = "tabs:repo:"
	corpusRepoKey = "corpus:repo:"
)

func versionKey(seq int64) string { return fmt.Sprintf("%s%016d", versionPrefix, seq) }

// scopedKey picks a singleton key: the project's own for scope "", else the
// repo-keyed variant.
func scopedKey(projectKey, repoPrefix, scope string) string {
	if scope == "" {
		return projectKey
	}
	return repoPrefix + scope
}

// Store is the ntee-db-backed Backend.
type Store struct {
	db       *nteedb.DB
	openedAt time.Time

	// recents caches the opened-file records newest first, read from the db
	// once: this process is the store's only writer, so TouchOpened and
	// DeleteOpenedUnder keep it current and RecentFiles never re-decodes
	// every record.
	recentsMu     sync.Mutex
	recentsLoaded bool
	recents       []OpenedFile
}

// Dir returns the store directory for a project root.
func Dir(projectRoot string) (string, error) {
	return projectDir("stores", projectRoot)
}

// projectDir is ~/.ntee-editor/<area>/<project hash>: every per-project
// directory is keyed by the same hash of the absolute project root.
func projectDir(area, projectRoot string) (string, error) {
	abs, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(abs))
	return filepath.Join(home, ".ntee-editor", area, hex.EncodeToString(sum[:])[:16]), nil
}

// Open opens (creating if needed) the project's store. maxSnapshotsPerFile caps
// the per-file version history via the secondary index's MaxPerValue eviction.
func Open(projectRoot string, maxSnapshotsPerFile int) (*Store, error) {
	dir, err := Dir(projectRoot)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	db, err := nteedb.Open(nteedb.Options{
		Dir: dir,
		Indexes: []nteedb.IndexDef{
			{Name: "file", Kind: nteedb.KindString, MaxPerValue: maxSnapshotsPerFile},
		},
	})
	if err != nil {
		return nil, err
	}
	return &Store{db: db, openedAt: time.Now()}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Connections reports the project store's connection, held from start to
// quit: only this window writes it.
func (s *Store) Connections() []ConnectionStatus {
	return []ConnectionStatus{{Name: "project store", Mode: ConnectionSessionLong, Open: true, Opens: 1, OpenedAt: s.openedAt}}
}

// Maintenance gathers disk-usage statistics. BlobUsage does O(records) preads,
// so this is only ever called from a tea.Cmd goroutine, never during render.
func (s *Store) Maintenance() (DBInfo, error) {
	st := s.db.Stats()
	info := DBInfo{Records: st.Records, MainBytes: st.MainBytes, LiveBytes: s.db.LiveBytes()}
	u, err := s.db.BlobUsage()
	if err != nil {
		return info, err
	}
	info.BlobTotalBytes, info.BlobLiveBytes = u.TotalBytes, u.LiveBytes
	info.BlobOrphaned, info.Generations = u.OrphanedBytes, u.Generations
	return info, nil
}

func (s *Store) Compact() error      { return s.db.Compact() }
func (s *Store) RelieveBlobs() error { return s.db.BlobsRelieve() }

func (s *Store) TouchOpened(f OpenedFile) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := s.db.Put(openedPrefix+f.Path, data); err != nil {
		return err
	}
	s.recentsMu.Lock()
	if s.recentsLoaded {
		s.recents = slices.DeleteFunc(s.recents, func(opened OpenedFile) bool { return opened.Path == f.Path })
		at, _ := slices.BinarySearchFunc(s.recents, f, func(cached, target OpenedFile) int { return cmp.Compare(target.LastOpenedAt, cached.LastOpenedAt) })
		s.recents = slices.Insert(s.recents, at, f)
	}
	s.recentsMu.Unlock()
	return nil
}

// RecentFiles returns opened-file records, most recent first (limit 0 = all),
// from the cache the first call fills.
func (s *Store) RecentFiles(limit int) []OpenedFile {
	s.recentsMu.Lock()
	defer s.recentsMu.Unlock()
	if !s.recentsLoaded {
		s.recents, s.recentsLoaded = s.loadRecentFiles(), true
	}
	count := len(s.recents)
	if limit > 0 {
		count = min(count, limit)
	}
	return slices.Clone(s.recents[:count])
}

// loadRecentFiles prefix-scans the opened-file records rather than relying on
// secondary-index recency semantics: the record count is bounded by the
// project's file count, and sorting in memory is unambiguous.
func (s *Store) loadRecentFiles() []OpenedFile {
	out, err := decodePrefix[OpenedFile](s.db, openedPrefix)
	if err != nil {
		return nil
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].LastOpenedAt > out[b].LastOpenedAt })
	return out
}

// DeleteOpenedUnder drops the recent-visit records for rel and everything
// beneath it — called when a file or directory is removed from disk, so the
// dead paths don't linger in the store. The scan prefix alone is not enough:
// "lib" must not also match "library/…", hence the path-boundary filter.
func (s *Store) DeleteOpenedUnder(rel string) error {
	keys, err := s.db.PrefixScan(openedPrefix + rel)
	if err != nil {
		return err
	}
	exact, dirPrefix := openedPrefix+rel, openedPrefix+rel+"/"
	for _, k := range keys {
		if k == exact || strings.HasPrefix(k, dirPrefix) {
			_ = s.db.Delete(k)
		}
	}
	s.recentsMu.Lock()
	s.recents = slices.DeleteFunc(s.recents, func(opened OpenedFile) bool {
		return opened.Path == rel || strings.HasPrefix(opened.Path, rel+"/")
	})
	s.recentsMu.Unlock()
	return nil
}

func (s *Store) SnapshotPut(path string, seq int64, kind, content string) error {
	snap := Snapshot{Path: path, Seq: seq, Kind: kind, Content: content, Hash: ContentHash(content), At: seq}
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	return s.db.PutIndexed(versionKey(seq), data, nteedb.IndexValues{"file": path})
}

func (s *Store) SnapshotGet(seq int64) (Snapshot, bool) {
	data, ok, err := s.db.Get(versionKey(seq))
	if err != nil || !ok {
		return Snapshot{}, false
	}
	var snap Snapshot
	if json.Unmarshal(data, &snap) != nil {
		return Snapshot{}, false
	}
	return snap, true
}

func (s *Store) SnapshotDelete(seqs []int64) {
	for _, seq := range seqs {
		_ = s.db.Delete(versionKey(seq))
	}
}

// LastSave returns the newest snapshot of path with Kind "save" — powers :revert.
func (s *Store) LastSave(path string) (Snapshot, bool) {
	keys, err := s.db.ByIndex("file", path, -1000) // newest-first
	if err != nil {
		return Snapshot{}, false
	}
	for _, key := range keys {
		data, ok, err := s.db.Get(key)
		if err != nil || !ok {
			continue
		}
		var snap Snapshot
		if json.Unmarshal(data, &snap) == nil && snap.Kind == "save" {
			return snap, true
		}
	}
	return Snapshot{}, false
}

func (s *Store) SaveSession(sess Session) error {
	data, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	return s.db.Put(sessionKey, data)
}

func (s *Store) LoadSession() (Session, bool) {
	data, ok, err := s.db.Get(sessionKey)
	if err != nil || !ok {
		return Session{}, false
	}
	var sess Session
	if json.Unmarshal(data, &sess) != nil {
		return Session{}, false
	}
	return sess, true
}

// Drafts use plain (non-indexed) keys on purpose: the file index's MaxPerValue
// eviction must never delete a stashed draft.
func (s *Store) SaveDraft(d Draft) error {
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return s.db.Put(draftPrefix+d.Path, data)
}

func (s *Store) LoadDraft(path string) (Draft, bool) {
	data, ok, err := s.db.Get(draftPrefix + path)
	if err != nil || !ok {
		return Draft{}, false
	}
	var d Draft
	if json.Unmarshal(data, &d) != nil {
		return Draft{}, false
	}
	return d, true
}

func (s *Store) DeleteDraft(path string) error {
	return s.db.Delete(draftPrefix + path)
}

func (s *Store) SaveTabs(t Tabs) error  { return s.SaveTabsFor("", t) }
func (s *Store) LoadTabs() (Tabs, bool) { return s.LoadTabsFor("") }

func (s *Store) SaveTabsFor(scope string, t Tabs) error {
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return s.db.Put(scopedKey(tabsKey, tabsRepoKey, scope), data)
}

func (s *Store) LoadTabsFor(scope string) (Tabs, bool) {
	data, ok, err := s.db.Get(scopedKey(tabsKey, tabsRepoKey, scope))
	if err != nil || !ok {
		return Tabs{}, false
	}
	var t Tabs
	if json.Unmarshal(data, &t) != nil {
		return Tabs{}, false
	}
	return t, true
}

// Corpus is a singleton per scope (fixed key): each save overwrites the
// previous, so the store holds one index for the project plus one per repo the
// editor has been rooted at. A large Files/DirMtimes JSON (≥64 KiB)
// auto-offloads to ntee-db's blob side-file, out of the heap.
func (s *Store) SaveCorpus(c CorpusIndex) error  { return s.SaveCorpusFor("", c) }
func (s *Store) LoadCorpus() (CorpusIndex, bool) { return s.LoadCorpusFor("") }

func (s *Store) SaveCorpusFor(scope string, c CorpusIndex) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.db.Put(scopedKey(corpusKey, corpusRepoKey, scope), data)
}

func (s *Store) LoadCorpusFor(scope string) (CorpusIndex, bool) {
	data, ok, err := s.db.Get(scopedKey(corpusKey, corpusRepoKey, scope))
	if err != nil || !ok {
		return CorpusIndex{}, false
	}
	var c CorpusIndex
	if json.Unmarshal(data, &c) != nil {
		return CorpusIndex{}, false
	}
	return c, true
}
