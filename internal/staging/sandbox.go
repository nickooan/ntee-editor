package staging

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nickooan/ntee-editor/internal/filetree"
	"github.com/nickooan/ntee-editor/internal/store"
)

// sandboxCloner is how sandboxes are copied: whether a folder can be
// cloned into the sandbox folder, and the clone itself.
type sandboxCloner struct {
	supported func(source, targetDir string) error
	clone     func(source, target string) error
}

// sandboxTrashPrefix names a sandbox being deleted: renamed out of the way
// at once, removed in the background, swept at the next start if that was
// cut short.
const sandboxTrashPrefix = ".trash-"

// SandboxResult is what Sandbox built: the box (which mirrors the
// workspace), the units copied into it, how many staged files were put in
// place, and when it was first built.
type SandboxResult struct {
	Path    string
	Units   []string // workspace-relative repos (or top-level folders) in the box; "." is the whole workspace
	Placed  int
	BuiltAt time.Time
}

// sandboxState is one session's box. mu serializes building it, apart from
// the session's saveMu, so edits never wait on a clone. stale marks a box
// dropped while a build held mu: whoever takes mu next trashes it first.
type sandboxState struct {
	mu      sync.Mutex
	units   map[string]bool
	builtAt time.Time
	stale   atomic.Bool
}

// WithSandboxDir sets where sessions' sandboxes live; without it Sandbox is
// refused.
func (r *Registry) WithSandboxDir(dir string) *Registry {
	r.sandboxDir = dir
	return r
}

// WithSandboxCloner replaces how sandboxes are cloned — for tests on a
// filesystem that cannot clone. The editor always uses treeclone.
func (r *Registry) WithSandboxCloner(supported func(source, targetDir string) error, clone func(source, target string) error) *Registry {
	r.cloner = sandboxCloner{supported: supported, clone: clone}
	return r
}

// Sandbox builds or refreshes the session's sandbox: a copy of every repo
// the session's staged files are in (plus include, workspace-relative), laid
// out like the workspace, with the staged contents in place. fresh rebuilds
// it from the disk as it is now. It touches the disk: never call it on the
// UI goroutine.
func (r *Registry) Sandbox(session string, fresh bool, include []string) (SandboxResult, error) {
	if r.sandboxDir == "" {
		return SandboxResult{}, errors.New("this editor keeps no sandboxes")
	}
	if _, ok := r.pendingSet(session); !ok {
		return SandboxResult{}, r.noSession(session)
	}
	if err := os.MkdirAll(r.sandboxDir, 0o755); err != nil {
		return SandboxResult{}, fmt.Errorf("cannot make the sandbox folder: %w", err)
	}
	if err := r.cloner.supported(r.workspaceRoot, r.sandboxDir); err != nil {
		return SandboxResult{}, fmt.Errorf("this system cannot build sandboxes — %w; report the check as skip with that note", err)
	}
	state := r.sandboxStateFor(session)
	state.mu.Lock()
	defer state.mu.Unlock()
	record, ok := r.Snapshot(session)
	switch {
	case !ok:
		return SandboxResult{}, r.noSession(session)
	case len(record.Files) == 0:
		return SandboxResult{}, fmt.Errorf("edit session %s has no staged files yet", session)
	case record.Phase() == store.PhaseEditing:
		// Built from complete edits only: an agent still editing would leave
		// half its change in the copy another agent is testing.
		return SandboxResult{}, fmt.Errorf("edit session %s is still being edited (by %s) — its sandbox is built once every agent has sent end", session, AgentNames(record.WithAgents().EditingAgents()))
	}
	box, ok := r.sandboxPath(session)
	if !ok {
		return SandboxResult{}, fmt.Errorf("bad session id %s", session)
	}
	if state.stale.Swap(false) || fresh {
		r.trashSandbox(box)
		state.units, state.builtAt = map[string]bool{}, time.Time{}
	}

	var units []string
	for _, file := range record.Files {
		units = append(units, r.repoOf(file.Rel))
	}
	for _, extra := range include {
		extra = path.Clean(filepath.ToSlash(extra))
		info, err := os.Stat(filepath.Join(r.workspaceRoot, filepath.FromSlash(extra)))
		if err != nil || !filetree.IsContained(r.workspaceRoot, extra) {
			return SandboxResult{}, fmt.Errorf("cannot include %s: not a folder or file in the project", extra)
		}
		if info.IsDir() || extra != "." {
			units = append(units, extra)
		}
	}
	units = outermostUnits(units)
	for _, unit := range units {
		if state.units[unit] {
			continue
		}
		covered := false
		for existing := range state.units {
			if unitContains(existing, unit) {
				covered = true
				break
			}
			if unitContains(unit, existing) {
				return SandboxResult{}, fmt.Errorf("%s holds %s, already in the sandbox — rebuild it with fresh to take the whole of %s", unitName(unit), unitName(existing), unitName(unit))
			}
		}
		if covered {
			continue
		}
		if err := r.copyUnit(box, unit); err != nil {
			return SandboxResult{}, err
		}
		state.units[unit] = true
		if state.builtAt.IsZero() {
			state.builtAt = r.now()
		}
	}

	placed := 0
	for _, file := range record.Files {
		if file.Result != "" {
			continue // already written with a stacked session: the copy has it
		}
		if err := placeFile(filepath.Join(box, filepath.FromSlash(file.Rel)), file.Content); err != nil {
			return SandboxResult{}, fmt.Errorf("cannot place %s in the sandbox: %w", file.Rel, err)
		}
		placed++
	}
	all := make([]string, 0, len(state.units))
	for unit := range state.units {
		all = append(all, unit)
	}
	slices.Sort(all)
	return SandboxResult{Path: box, Units: all, Placed: placed, BuiltAt: state.builtAt}, nil
}

// placeFile puts a staged file's content in the box. Agents may be building
// or testing there while another refreshes it, so a file already holding
// the content is left alone (its mtime too, so builds see nothing to redo),
// and a changed one is swapped in whole: written beside it, then renamed.
func placeFile(target, content string) error {
	if existing, err := os.ReadFile(target); err == nil && string(existing) == content {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return filetree.WriteFileAtomic(target, content, 0o644) // a copied executable stays one
}

// DropSandbox deletes the session's sandbox, if it has one. It never waits
// for a build in progress — callers hold the session's saveMu — but marks
// the box stale, and it is trashed as soon as that build lets go.
func (r *Registry) DropSandbox(session string) {
	if r.sandboxDir == "" {
		return
	}
	_, pending := r.pendingSet(session)
	r.sandboxMu.Lock()
	state := r.sandboxes[session]
	if !pending {
		delete(r.sandboxes, session) // finished: no build comes after this one
	}
	r.sandboxMu.Unlock()
	box, ok := r.sandboxPath(session)
	if !ok {
		return
	}
	if state == nil {
		r.trashSandbox(box)
		return
	}
	state.stale.Store(true)
	if state.mu.TryLock() {
		r.dropStaleSandbox(state, box)
		state.mu.Unlock()
		return
	}
	r.sandboxTrashWait.Add(1)
	go func() {
		defer r.sandboxTrashWait.Done()
		state.mu.Lock()
		defer state.mu.Unlock()
		r.dropStaleSandbox(state, box)
	}()
}

// WaitSandboxCleanup waits for any background sandbox removal goroutines to
// finish (so tests using t.TempDir never race with TempDir cleanup).
func (r *Registry) WaitSandboxCleanup() {
	r.sandboxTrashWait.Wait()
}

// dropStaleSandbox trashes a box marked stale; the caller holds state.mu.
func (r *Registry) dropStaleSandbox(state *sandboxState, box string) {
	if state.stale.Swap(false) {
		r.trashSandbox(box)
		state.units, state.builtAt = map[string]bool{}, time.Time{}
	}
}

// sweepSandboxes removes what an earlier run left behind: half-deleted
// sandboxes, and those of sessions no longer pending.
func (r *Registry) sweepSandboxes() {
	if r.sandboxDir == "" {
		return
	}
	entries, err := os.ReadDir(r.sandboxDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, sandboxTrashPrefix) {
			r.removeSandboxTrashAsync(filepath.Join(r.sandboxDir, name))
			continue
		}
		if _, ok := r.Snapshot(name); !ok {
			r.trashSandbox(filepath.Join(r.sandboxDir, name))
		}
	}
}

func (r *Registry) sandboxStateFor(session string) *sandboxState {
	r.sandboxMu.Lock()
	defer r.sandboxMu.Unlock()
	state, ok := r.sandboxes[session]
	if !ok {
		state = &sandboxState{units: map[string]bool{}}
		r.sandboxes[session] = state
	}
	return state
}

func (r *Registry) sandboxPath(session string) (string, bool) {
	if session == "" || strings.HasPrefix(session, ".") || strings.ContainsAny(session, `/\`) {
		return "", false
	}
	cleanDir := filepath.Clean(r.sandboxDir)
	box := filepath.Join(cleanDir, session)
	if filepath.Dir(box) != cleanDir {
		return "", false
	}
	return box, true
}

// trashSandbox renames a sandbox out of the way — instant even for a large
// one — and removes it in the background.
func (r *Registry) trashSandbox(box string) {
	if _, err := os.Lstat(box); err != nil {
		return
	}
	trash := filepath.Join(r.sandboxDir, sandboxTrashPrefix+filepath.Base(box)+"-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	if err := os.Rename(box, trash); err != nil {
		os.RemoveAll(box)
		return
	}
	r.removeSandboxTrashAsync(trash)
}

func (r *Registry) removeSandboxTrashAsync(path string) {
	r.sandboxTrashWait.Add(1)
	go func() {
		defer r.sandboxTrashWait.Done()
		os.RemoveAll(path)
	}()
}

// copyUnit clones one workspace unit into the box at the same relative
// path (treeclone: APFS or btrfs copy-on-write). It lands under a
// temporary name first, so a failed clone leaves nothing half-built.
func (r *Registry) copyUnit(box, unit string) error {
	source := filepath.Join(r.workspaceRoot, filepath.FromSlash(unit))
	target := filepath.Join(box, filepath.FromSlash(unit))
	if unit == "." {
		target = box
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("cannot make the sandbox: %w", err)
	}
	staging := target + ".building"
	os.RemoveAll(staging)
	if err := r.cloner.clone(source, staging); err != nil {
		os.RemoveAll(staging)
		return fmt.Errorf("cannot clone %s into the sandbox: %w", unitName(unit), err)
	}
	if err := os.Rename(staging, target); err != nil {
		os.RemoveAll(staging)
		return fmt.Errorf("cannot make the sandbox: %w", err)
	}
	return nil
}

// repoOf is the unit a file belongs to in a sandbox: its git repo inside
// the workspace (the nearest folder above it holding .git), else its
// top-level folder, else the file itself; "." when the workspace is the
// repo. Answers are cached: a file's repo does not move while it is staged.
func (r *Registry) repoOf(rel string) string {
	r.repoMu.Lock()
	if repo, ok := r.repoCache[rel]; ok {
		r.repoMu.Unlock()
		return repo
	}
	r.repoMu.Unlock()
	repo := r.findRepo(rel)
	r.repoMu.Lock()
	r.repoCache[rel] = repo
	r.repoMu.Unlock()
	return repo
}

func (r *Registry) findRepo(rel string) string {
	for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(r.workspaceRoot, filepath.FromSlash(dir), ".git")); err == nil {
			return dir
		}
	}
	if _, err := os.Lstat(filepath.Join(r.workspaceRoot, ".git")); err == nil {
		return "."
	}
	if top, _, found := strings.Cut(rel, "/"); found {
		return top
	}
	return rel
}

// RepoName names a unit in a sentence: its path, or "the project" for ".".
func RepoName(unit string) string {
	return unitName(unit)
}

func unitName(unit string) string {
	if unit == "." {
		return "the project"
	}
	return unit
}

func unitContains(outer, inner string) bool {
	return outer == "." || strings.HasPrefix(inner+"/", outer+"/")
}

// outermostUnits drops duplicates and units inside another one.
func outermostUnits(units []string) []string {
	slices.Sort(units)
	units = slices.Compact(units)
	var kept []string
	for _, unit := range units {
		inside := false
		for _, other := range units {
			if other != unit && unitContains(other, unit) {
				inside = true
				break
			}
		}
		if !inside {
			kept = append(kept, unit)
		}
	}
	return kept
}

// RepoSession is a pending session still open for edits that has staged
// files in a repo, with its agents still editing.
type RepoSession struct {
	Session string
	Editing []string
}

// SessionsInRepo lists the sessions still open for edits with staged files
// in the same repo (sandbox unit) as rel, but for except — the reader's own
// session or the one already named. An agent about to change that repo can
// join one of them instead of starting its own.
func (r *Registry) SessionsInRepo(rel string, except ...string) (repo string, sessions []RepoSession) {
	repo = r.repoOf(rel)
	for _, record := range r.Pending() {
		if !record.AgentEndedAt.IsZero() || slices.Contains(except, record.Session) {
			continue
		}
		if slices.ContainsFunc(record.Files, func(file store.AgentEditFile) bool { return r.repoOf(file.Rel) == repo }) {
			sessions = append(sessions, RepoSession{Session: record.Session, Editing: record.WithAgents().EditingAgents()})
		}
	}
	return repo, sessions
}
