// Package filetree models the project sidebar: a cursor-driven directory tree
// plus a full-walk corpus for fuzzy file search. Directory listings are cached
// by mtime since the tree rebuilds on every keystroke/frame.
package filetree

import (
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// FileTreeEntry is one visible row of the tree. CommandValue is the path as it
// appears in the query input bar: `rel+"/"` for directories, `rel` for files.
type FileTreeEntry struct {
	Name         string
	RelativePath string
	CommandValue string
	Depth        int
	Type         string // "directory" | "file"
	IsExpanded   bool
	Dimmed       bool // shown in the tree but excluded from search (gitignore match or node_modules) — rendered gray
	Uncommitted  bool // has uncommitted git changes (or, for a dir, contains one) — rendered yellow
}

type dirChild struct {
	name   string
	isDir  bool
	isFile bool
}

type cachedDir struct {
	mtime   time.Time
	entries []dirChild
}

type cachedGitignore struct {
	mtime time.Time
	gi    *Gitignore
}

var (
	dirCacheMu sync.Mutex
	dirCache   = map[string]cachedDir{}

	gitignoreCacheMu sync.Mutex
	gitignoreCache   = map[string]cachedGitignore{}
)

// maxCachedDirs bounds both caches. They are keyed by absolute path, so
// every root the editor visits adds to them; past the bound one is dropped
// whole and refills from disk on the next walk (its mtime check makes a
// refill cost what a cold walk does).
var maxCachedDirs = 50_000

// ClearDirCache drops all cached directory listings and compiled nested
// .gitignore matchers so the next walk re-reads from disk. Used by the manual
// :refresh to pick up changes that mtime comparison would miss (e.g. a
// same-second external edit).
func ClearDirCache() {
	dirCacheMu.Lock()
	dirCache = map[string]cachedDir{}
	dirCacheMu.Unlock()
	gitignoreCacheMu.Lock()
	gitignoreCache = map[string]cachedGitignore{}
	gitignoreCacheMu.Unlock()
}

// scopedGitignore is one matcher in the chain applied during a walk. dir is the
// root-relative directory the matcher is rooted at ("" = root); paths are tested
// relative to it.
type scopedGitignore struct {
	dir string
	gi  *Gitignore
}

// chainIgnored reports whether a root-relative path is ignored by a chain of
// directory-scoped .gitignore matchers (shallow to deep). Each scope tests the
// path relative to its own directory; a deeper file's opinion overrides a
// shallower one (git's last-match-wins across levels, including `!` negation).
func chainIgnored(chain []scopedGitignore, rel string, isDir bool) bool {
	ignored := false
	for _, sc := range chain {
		sub := rel
		if sc.dir != "" {
			sub = strings.TrimPrefix(rel, sc.dir+"/")
		}
		if matched, ig := sc.gi.MatchState(sub, isDir); matched {
			ignored = ig
		}
	}
	return ignored
}

// loadNestedGitignore reads and compiles <absDir>/.gitignore, returning nil when
// absent. Compiled matchers are cached by path and the .gitignore file's own
// mtime (content edits do not bump the parent dir's mtime), so the per-keystroke
// tree walk does not re-read or recompile regexes while a directory sits open.
// Callers should invoke it only for directories whose listing actually contains
// a .gitignore, so a directory without one costs no syscall here.
func loadNestedGitignore(absDir string) (*Gitignore, time.Time) {
	p := filepath.Join(absDir, ".gitignore")
	info, err := os.Stat(p)
	if err != nil {
		return nil, time.Time{}
	}
	mtime := info.ModTime()

	gitignoreCacheMu.Lock()
	cached, ok := gitignoreCache[p]
	gitignoreCacheMu.Unlock()
	if ok && cached.mtime.Equal(mtime) {
		return cached.gi, mtime
	}

	data, err := os.ReadFile(p)
	if err != nil {
		return nil, time.Time{}
	}
	gi := CompileGitignore(strings.Split(string(data), "\n"))

	gitignoreCacheMu.Lock()
	if len(gitignoreCache) >= maxCachedDirs {
		gitignoreCache = map[string]cachedGitignore{}
	}
	gitignoreCache[p] = cachedGitignore{mtime: mtime, gi: gi}
	gitignoreCacheMu.Unlock()
	return gi, mtime
}

// hasGitignore reports whether a directory listing contains a regular
// .gitignore file, so the walk can skip loadNestedGitignore entirely for the
// overwhelming majority of directories that have none.
func hasGitignore(children []dirChild) bool {
	for _, c := range children {
		if c.isFile && c.name == ".gitignore" {
			return true
		}
	}
	return false
}

// extendChain appends a scope for dirPath's own .gitignore (when present in
// children) to chain, returning a chain safe to hand to child recursions. A
// full-slice-expression append keeps sibling recursions from aliasing a shared
// backing array, and allocates only at directories that actually have a
// .gitignore. dirPath "" (the root) is skipped: the root matcher is seeded by
// the caller from the passed-in gi. A non-nil gitignoreMtimes records the
// mtime of each .gitignore the chain read, keyed by its root-relative path.
func extendChain(chain []scopedGitignore, dirPath, absDir string, children []dirChild, gitignoreMtimes map[string]int64) []scopedGitignore {
	if dirPath == "" || !hasGitignore(children) {
		return chain
	}
	gi, mtime := loadNestedGitignore(absDir)
	if gi == nil {
		return chain
	}
	if gitignoreMtimes != nil {
		gitignoreMtimes[dirPath+"/.gitignore"] = mtime.UnixNano()
	}
	return append(chain[:len(chain):len(chain)], scopedGitignore{dir: dirPath, gi: gi})
}

func readDirectorySorted(path string) ([]dirChild, time.Time, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	mtime := info.ModTime()

	dirCacheMu.Lock()
	cached, ok := dirCache[path]
	dirCacheMu.Unlock()
	if ok && cached.mtime.Equal(mtime) {
		return cached.entries, mtime, nil
	}

	raw, err := os.ReadDir(path)
	if err != nil {
		return nil, time.Time{}, err
	}

	entries := make([]dirChild, 0, len(raw))
	for _, e := range raw {
		entries = append(entries, dirChild{
			name:   e.Name(),
			isDir:  e.IsDir(),
			isFile: e.Type().IsRegular(),
		})
	}
	// Directories first, then by name.
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].isDir != entries[j].isDir {
			return entries[i].isDir
		}
		return entries[i].name < entries[j].name
	})

	dirCacheMu.Lock()
	if len(dirCache) >= maxCachedDirs {
		dirCache = map[string]cachedDir{}
	}
	dirCache[path] = cachedDir{mtime: mtime, entries: entries}
	dirCacheMu.Unlock()
	return entries, mtime, nil
}

func isInsideRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return !IsEscapingRel(rel) && !filepath.IsAbs(rel)
}

// IsEscapingRel reports whether a relative path (a filepath.Rel result, OS
// or slash separated) climbs out of its base: ".." or a "../" prefix — not
// a name that merely starts with "..".
func IsEscapingRel(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// hardIgnore names are dropped by every walk — never shown in the tree and
// never indexed. Config tree.ignore ADDS to this set (see hardIgnored); it can
// never remove from it.
var hardIgnore = map[string]bool{
	".git": true,
}

// softIgnore names are shown in the tree (rendered gray, flagged Dimmed) but
// kept out of the search corpus — the dominant source of file-count blowup in
// dependency-heavy trees (one ~/workspace had 1200+ node_modules), yet still
// worth seeing in the sidebar.
var softIgnore = map[string]bool{
	"node_modules": true,
}

// IsGitRepo reports whether dir is a git repository root — it contains a .git
// entry (a directory for a normal clone, or a file for a worktree/submodule).
func IsGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// FindNestedGitRepos returns the root-relative paths of every directory under
// root that contains a .git entry, excluding root itself. The walk uses the
// same cached directory listings as the file tree, skips hard- and
// soft-ignored names (.git is seen so a repo is recorded, then not descended),
// and does not apply gitignore — a workspace of repos has no single ignore
// file covering them. Call it off the UI goroutine.
func FindNestedGitRepos(root string, ignore []string) []string {
	if root == "" {
		return nil
	}
	resolvedRoot, err := filepath.Abs(root)
	if err != nil {
		return nil
	}
	var repos []string
	var walk func(dirPath string, depth int)
	walk = func(dirPath string, depth int) {
		if depth > maxScanDepth {
			return
		}
		resolvedDir := filepath.Join(resolvedRoot, dirPath)
		if !isInsideRoot(resolvedRoot, resolvedDir) {
			return
		}
		children, _, err := readDirectorySorted(resolvedDir)
		if err != nil {
			return
		}
		for _, child := range children {
			if child.name == ".git" && dirPath != "" {
				repos = append(repos, dirPath)
				break
			}
		}
		for _, child := range children {
			if !child.isDir || hardIgnored(child.name, ignore) || softIgnored(child.name) {
				continue
			}
			rel := child.name
			if dirPath != "" {
				rel = dirPath + "/" + child.name
			}
			walk(rel, depth+1)
		}
	}
	walk("", 0)
	sort.Strings(repos)
	return repos
}

// FindRepoRoot returns the nearest ancestor of filePath — walking up to and
// including editorRoot — that IsGitRepo. If none is found, or filePath lies
// outside editorRoot, it returns the absolute editorRoot. Used to scope a
// language server to the file's own repo rather than the whole opened tree.
func FindRepoRoot(editorRoot, filePath string) string {
	er, err := filepath.Abs(editorRoot)
	if err != nil {
		return editorRoot
	}
	abs, err := filepath.Abs(filePath)
	if err != nil {
		return er
	}
	dir := abs
	if info, statErr := os.Stat(abs); statErr != nil || !info.IsDir() {
		dir = filepath.Dir(abs) // filePath is a file (or gone): search from its dir
	}
	if !isInsideRoot(er, dir) {
		return er // outside the opened tree → fall back to the editor root
	}
	for {
		if IsGitRepo(dir) {
			return dir
		}
		if dir == er {
			return er
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return er // filesystem root reached without a match
		}
		dir = parent
	}
}

// projectMarkers name a language project's root. FindProjectRoot returns the
// deepest ancestor containing one — for a monorepo that is the sub-project
// (e.g. a frontend's tsconfig/package.json), not the outer .git, so a language
// server scopes to hundreds of files instead of the whole repo.
var projectMarkers = []string{
	"tsconfig.json", "jsconfig.json", "package.json", // JS/TS
	"go.mod",                                  // Go
	"Cargo.toml",                              // Rust
	"pyproject.toml", "setup.py", "setup.cfg", // Python
	"pom.xml", "build.gradle", "build.gradle.kts", // JVM
	"Gemfile", // Ruby
	".git",    // repo boundary — the fallback marker
}

// FindProjectRoot returns the nearest ancestor of filePath (up to and including
// editorRoot) that holds a project marker, else editorRoot. Preferred over
// FindRepoRoot for scoping language servers: in a monorepo it lands on the
// sub-project rather than the outer repo.
func FindProjectRoot(editorRoot, filePath string) string {
	er, err := filepath.Abs(editorRoot)
	if err != nil {
		return editorRoot
	}
	abs, err := filepath.Abs(filePath)
	if err != nil {
		return er
	}
	dir := abs
	if info, statErr := os.Stat(abs); statErr != nil || !info.IsDir() {
		dir = filepath.Dir(abs)
	}
	if !isInsideRoot(er, dir) {
		return er
	}
	for {
		for _, m := range projectMarkers {
			if _, err := os.Stat(filepath.Join(dir, m)); err == nil {
				return dir
			}
		}
		if dir == er {
			return er
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return er
		}
		dir = parent
	}
}

// hardIgnored reports whether name is dropped from every walk: the built-in
// hardIgnore set plus any config tree.ignore entry.
func hardIgnored(name string, ignore []string) bool {
	if hardIgnore[name] {
		return true
	}
	for _, ig := range ignore {
		if name == ig {
			return true
		}
	}
	return false
}

// softIgnored reports whether name is shown-but-dimmed in the tree and kept out
// of the search corpus.
func softIgnored(name string) bool {
	return softIgnore[name]
}

// BuildFileTreeEntries walks the root, descending only into directories whose
// relative paths are in expanded. Hard-ignored names (.git, config tree.ignore)
// are skipped entirely. Entries matched by gi, nested under a dimmed directory,
// or soft-ignored (node_modules) are shown but flagged Dimmed (rendered gray and
// excluded from search); gi may be nil to disable gitignore matching. dirty is
// the GitDirtySet (paths with uncommitted changes plus their ancestor dirs, so
// a collapsed dir flags too); entries in it are flagged Uncommitted (rendered
// yellow). nil disables git-status flagging.
func BuildFileTreeEntries(root string, expanded map[string]bool, ignore []string, gi *Gitignore, dirty map[string]bool) []FileTreeEntry {
	if root == "" {
		return nil
	}
	resolvedRoot, err := filepath.Abs(root)
	if err != nil {
		return nil
	}

	// The chain of directory-scoped .gitignore matchers applying to the current
	// directory's children, seeded with the root .gitignore (gi may be nil).
	var rootChain []scopedGitignore
	if gi != nil {
		rootChain = []scopedGitignore{{dir: "", gi: gi}}
	}

	var entries []FileTreeEntry
	var appendDir func(dirPath string, depth int, parentIgnored bool, chain []scopedGitignore)
	appendDir = func(dirPath string, depth int, parentIgnored bool, chain []scopedGitignore) {
		resolvedDir := filepath.Join(resolvedRoot, dirPath)
		if !isInsideRoot(resolvedRoot, resolvedDir) {
			return
		}
		children, _, err := readDirectorySorted(resolvedDir)
		if err != nil {
			return
		}
		chain = extendChain(chain, dirPath, resolvedDir, children, nil)

		for _, child := range children {
			if hardIgnored(child.name, ignore) {
				continue
			}
			rel := child.name
			if dirPath != "" {
				rel = dirPath + "/" + child.name
			}
			// Once a directory is dimmed (gitignored or soft-ignored), everything
			// under it inherits it.
			dim := parentIgnored || softIgnored(child.name) || chainIgnored(chain, rel, child.isDir)

			if child.isDir {
				isExpanded := expanded[rel]
				entries = append(entries, FileTreeEntry{
					Name:         child.name,
					RelativePath: rel,
					CommandValue: rel + "/",
					Depth:        depth,
					Type:         "directory",
					IsExpanded:   isExpanded,
					Dimmed:       dim,
					Uncommitted:  dirty[rel],
				})
				if isExpanded {
					appendDir(rel, depth+1, dim, chain)
				}
				continue
			}
			if !child.isFile {
				continue
			}
			entries = append(entries, FileTreeEntry{
				Name:         child.name,
				RelativePath: rel,
				CommandValue: rel,
				Depth:        depth,
				Type:         "file",
				Dimmed:       dim,
				Uncommitted:  dirty[rel],
			})
		}
	}

	appendDir("", 0, false, rootChain)
	return entries
}

// BuildPathTreeEntries lays out a fixed set of slash paths (files) as the
// sidebar tree — directories first, then files, by name at every level: the
// order and FileTreeEntry shape BuildFileTreeEntries gives the real tree —
// without touching the disk. Directories are expanded unless collapsed holds
// them; a collapsed directory's subtree is left out. Review mode lays out its
// file set with it.
func BuildPathTreeEntries(paths []string, collapsed map[string]bool) []FileTreeEntry {
	children := map[string][]dirChild{}
	seen := map[string]bool{}
	for _, rawPath := range paths {
		cleaned := strings.Trim(path.Clean("/"+rawPath), "/")
		if cleaned == "" || seen[cleaned] {
			continue
		}
		parts := strings.Split(cleaned, "/")
		parent := ""
		for index, part := range parts {
			rel := part
			if parent != "" {
				rel = parent + "/" + part
			}
			isDir := index < len(parts)-1
			if !seen[rel] {
				seen[rel] = true
				children[parent] = append(children[parent], dirChild{name: part, isDir: isDir, isFile: !isDir})
			}
			parent = rel
		}
	}
	for _, list := range children {
		sort.Slice(list, func(i, j int) bool {
			if list[i].isDir != list[j].isDir {
				return list[i].isDir
			}
			return list[i].name < list[j].name
		})
	}

	entries := make([]FileTreeEntry, 0, len(seen))
	var appendDir func(dirPath string, depth int)
	appendDir = func(dirPath string, depth int) {
		for _, child := range children[dirPath] {
			rel := child.name
			if dirPath != "" {
				rel = dirPath + "/" + child.name
			}
			if child.isDir {
				expanded := !collapsed[rel]
				entries = append(entries, FileTreeEntry{
					Name: child.name, RelativePath: rel, CommandValue: rel + "/",
					Depth: depth, Type: "directory", IsExpanded: expanded,
				})
				if expanded {
					appendDir(rel, depth+1)
				}
				continue
			}
			entries = append(entries, FileTreeEntry{
				Name: child.name, RelativePath: rel, CommandValue: rel,
				Depth: depth, Type: "file",
			})
		}
	}
	appendDir("", 0)
	return entries
}

// maxScanDepth bounds how deep the walks go. They never follow a symlinked
// directory, so there is no loop to guard against: this only stops a
// pathological tree, and sits well past real nesting (deep Java packages
// reach the high teens).
const maxScanDepth = 48

// CorpusWalk is one WalkCorpus result: the corpus plus the signature that
// tells a later SignatureUnchanged whether walking again would give the same
// files.
type CorpusWalk struct {
	Files     []string
	Gitignore *Gitignore // the root .gitignore the walk applied
	// DirMtimes maps every visited directory (root = "") to its mtime in
	// unix-nano. Adding, removing or renaming an entry bumps it.
	DirMtimes map[string]int64
	// GitignoreMtimes maps each .gitignore the walk read (root-relative) to
	// its mtime: an edit in place does not bump its directory's mtime.
	GitignoreMtimes map[string]int64
	Truncated       bool
}

// WalkCorpus is BuildAllEntries with the root .gitignore loaded by the walk
// itself, so its mtime lands in the signature too.
func WalkCorpus(root string, ignore []string, maxFiles int) CorpusWalk {
	gitignoreMtimes := map[string]int64{}
	// Stat before reading: an edit landing between the two leaves an older
	// stamp than the content, which the next check reports as changed.
	if info, err := os.Stat(filepath.Join(root, ".gitignore")); err == nil {
		gitignoreMtimes[".gitignore"] = info.ModTime().UnixNano()
	}
	gi := LoadGitignore(root)
	files, dirMtimes, truncated := walkCorpus(root, ignore, gi, maxFiles, gitignoreMtimes)
	return CorpusWalk{Files: files, Gitignore: gi, DirMtimes: dirMtimes, GitignoreMtimes: gitignoreMtimes, Truncated: truncated}
}

// SignatureUnchanged stat-sweeps the walk's directories and .gitignore files
// and reports whether every stamp still matches — then a new walk would
// produce the same files. A truncated walk is never reported unchanged: its
// signature does not cover the directories it never reached.
func (walk CorpusWalk) SignatureUnchanged(root string) bool {
	if walk.Truncated || len(walk.DirMtimes) == 0 {
		return false
	}
	for dir, mtime := range walk.DirMtimes {
		info, err := os.Stat(filepath.Join(root, dir))
		if err != nil || !info.IsDir() || info.ModTime().UnixNano() != mtime {
			return false
		}
	}
	for path, mtime := range walk.GitignoreMtimes {
		info, err := os.Stat(filepath.Join(root, path))
		if err != nil || info.ModTime().UnixNano() != mtime {
			return false
		}
	}
	return true
}

// BuildAllEntries walks the whole root regardless of expansion state and
// returns every regular file's relative path. This is the fuzzy-search corpus:
// matching must find entries inside collapsed directories, hence the full walk.
// The ignore list is applied during the walk (load-bearing for big JS repos).
//
// maxFiles bounds the corpus (≤0 = unlimited); when hit, the walk stops and
// truncated is true. dirMtimes maps every visited directory's relative path
// (root = "") to its mtime (unix-nano) — a signature callers can persist and
// later stat-sweep to decide whether the corpus is still valid.
func BuildAllEntries(root string, ignore []string, gi *Gitignore, maxFiles int) (files []string, dirMtimes map[string]int64, truncated bool) {
	return walkCorpus(root, ignore, gi, maxFiles, nil)
}

func walkCorpus(root string, ignore []string, gi *Gitignore, maxFiles int, gitignoreMtimes map[string]int64) (files []string, dirMtimes map[string]int64, truncated bool) {
	dirMtimes = map[string]int64{}
	if root == "" {
		return nil, dirMtimes, false
	}
	resolvedRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, dirMtimes, false
	}

	var rootChain []scopedGitignore
	if gi != nil {
		rootChain = []scopedGitignore{{dir: "", gi: gi}}
	}

	var appendDir func(dirPath string, depth int, chain []scopedGitignore)
	appendDir = func(dirPath string, depth int, chain []scopedGitignore) {
		if truncated || depth > maxScanDepth {
			return
		}
		resolvedDir := filepath.Join(resolvedRoot, dirPath)
		if !isInsideRoot(resolvedRoot, resolvedDir) {
			return
		}
		children, mtime, err := readDirectorySorted(resolvedDir)
		if err != nil {
			return
		}
		dirMtimes[dirPath] = mtime.UnixNano()
		chain = extendChain(chain, dirPath, resolvedDir, children, gitignoreMtimes)
		for _, child := range children {
			// Hard- and soft-ignored names (.git, config tree.ignore, node_modules)
			// are both kept out of the search corpus.
			if hardIgnored(child.name, ignore) || softIgnored(child.name) {
				continue
			}
			rel := child.name
			if dirPath != "" {
				rel = dirPath + "/" + child.name
			}
			// Gitignored entries are kept out of the search corpus entirely; a
			// gitignored directory is not descended, so its subtree is excluded.
			if chainIgnored(chain, rel, child.isDir) {
				continue
			}
			if child.isDir {
				appendDir(rel, depth+1, chain)
				if truncated {
					return
				}
				continue
			}
			if child.isFile {
				files = append(files, rel)
				if maxFiles > 0 && len(files) >= maxFiles {
					truncated = true
					return
				}
			}
		}
	}

	appendDir("", 0, rootChain)
	return files, dirMtimes, truncated
}

// DirsFromMtimes returns the visited directories of a walk signature as sorted
// root-relative paths with a trailing "/", root ("") excluded. The keys of
// dirMtimes are exactly the non-ignored directories BuildAllEntries descended,
// so the result matches the file corpus' ignore semantics for free.
func DirsFromMtimes(dirMtimes map[string]int64) []string {
	if len(dirMtimes) == 0 {
		return nil
	}
	dirs := make([]string, 0, len(dirMtimes))
	for dir := range dirMtimes {
		if dir == "" {
			continue
		}
		dirs = append(dirs, dir+"/")
	}
	sort.Strings(dirs)
	return dirs
}

// FileTreeViewport is the visible window of the tree.
type FileTreeViewport struct {
	Entries     []FileTreeEntry
	MaxScrollY  int
	SafeScrollY int
}

// BuildFileTreeViewport centers the highlighted entry within height rows.
func BuildFileTreeViewport(entries []FileTreeEntry, height, scrollY, highlightedIndex int) FileTreeViewport {
	maxScrollY := max(0, len(entries)-height)
	next := scrollY
	if highlightedIndex != -1 {
		next = highlightedIndex - max(1, height)/2
	}
	safe := min(max(next, 0), maxScrollY)
	end := min(safe+height, len(entries))
	return FileTreeViewport{
		Entries:     entries[safe:end],
		MaxScrollY:  maxScrollY,
		SafeScrollY: safe,
	}
}

// ResolveNextFileTreeSelectionIndex moves the keyboard selection by direction,
// clamped. A -1 highlighted index starts at an end.
func ResolveNextFileTreeSelectionIndex(entries []FileTreeEntry, highlightedIndex, direction int) int {
	if len(entries) == 0 {
		return -1
	}
	if highlightedIndex == -1 {
		if direction == 1 {
			return 0
		}
		return len(entries) - 1
	}
	return min(max(highlightedIndex+direction, 0), len(entries)-1)
}

func splitNonEmpty(s, sep string) []string {
	parts := strings.Split(s, sep)
	out := parts[:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// BuildExpandedDirectoryPaths derives the directories to expand from a typed
// command path: every ancestor of the path, plus the last segment itself when
// the path ends in "/".
func BuildExpandedDirectoryPaths(command string) map[string]bool {
	out := map[string]bool{}
	parts, depth := expandedDirectoryParts(command)
	for i := 1; i <= depth; i++ {
		out[strings.Join(parts[:i], "/")] = true
	}
	return out
}

// ExpandedDirectoryKey is the deepest directory BuildExpandedDirectoryPaths
// expands for command ("" for none). Every expanded directory is a prefix of
// it, so two commands with the same key expand the same tree.
func ExpandedDirectoryKey(command string) string {
	parts, depth := expandedDirectoryParts(command)
	return strings.Join(parts[:depth], "/")
}

func expandedDirectoryParts(command string) (parts []string, depth int) {
	norm := strings.ReplaceAll(strings.TrimSpace(command), "\\", "/")
	parts = splitNonEmpty(norm, "/")
	depth = len(parts) - 1
	if strings.HasSuffix(norm, "/") {
		depth = len(parts)
	}
	return parts, max(depth, 0)
}

// FindFileTreeMatchIndex returns the best match for input over
// CommandValue/Name, or -1: an exact full path, then an exact name, then a
// prefix, then a substring. The full path outranks the name so a root-level
// "main.go" is not shadowed by an earlier nested ".../main.go".
func FindFileTreeMatchIndex(entries []FileTreeEntry, input string) int {
	normalized := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(input), "\\", "/"))
	if normalized == "" {
		return -1
	}

	exactName := -1
	startsWith := -1
	includes := -1
	for i, entry := range entries {
		if strings.EqualFold(entry.CommandValue, normalized) {
			return i
		}
		if exactName == -1 && strings.EqualFold(entry.Name, normalized) {
			exactName = i
			continue
		}
		if startsWith == -1 && (hasPrefixFoldASCII(entry.CommandValue, normalized) || hasPrefixFoldASCII(entry.Name, normalized)) {
			startsWith = i
			if includes == -1 {
				includes = i
			}
			continue
		}
		if includes == -1 && (containsLower(entry.CommandValue, normalized) || containsLower(entry.Name, normalized)) {
			includes = i
		}
	}

	if exactName != -1 {
		return exactName
	}
	if startsWith != -1 {
		return startsWith
	}
	return includes
}

func hasPrefixFoldASCII(text, lowerPrefix string) bool {
	if len(text) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		c := text[i]
		p := lowerPrefix[i]
		if c >= 0x80 || p >= 0x80 {
			return strings.HasPrefix(strings.ToLower(text), lowerPrefix)
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != p {
			return false
		}
	}
	return true
}

func containsLower(text, lowerNeedle string) bool {
	if len(text) < len(lowerNeedle) {
		return false
	}
	for i := 0; i < len(text); i++ {
		if text[i] >= 0x80 {
			return strings.Contains(strings.ToLower(text), lowerNeedle)
		}
	}
	for i := 0; i < len(lowerNeedle); i++ {
		if lowerNeedle[i] >= 0x80 {
			return strings.Contains(strings.ToLower(text), lowerNeedle)
		}
	}
	first := lowerNeedle[0]
	limit := len(text) - len(lowerNeedle)
	for i := 0; i <= limit; i++ {
		c := text[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		match := true
		for j := 1; j < len(lowerNeedle); j++ {
			b := text[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// ResolveHighlightedEntry returns the entry to highlight for input: the best
// match, else the nearest expanded ancestor directory, else -1.
func ResolveHighlightedEntry(entries []FileTreeEntry, input string) int {
	if matched := FindFileTreeMatchIndex(entries, input); matched != -1 {
		return matched
	}

	normalized := strings.ReplaceAll(strings.TrimSpace(input), "\\", "/")
	parts := splitNonEmpty(normalized, "/")
	for i := len(parts) - 1; i > 0; i-- {
		parentCommand := strings.Join(parts[:i], "/") + "/"
		for index, entry := range entries {
			if entry.Type == "directory" && entry.CommandValue == parentCommand {
				return index
			}
		}
	}
	return -1
}

// ResolveSidebarCommand picks the path that drives the sidebar: the typed
// input unless it is empty or a ":" editor command, in which case the
// confirmed selection.
func ResolveSidebarCommand(inputCommand, selectedCommand string) string {
	trimmed := strings.TrimSpace(inputCommand)
	if trimmed == "" || strings.HasPrefix(trimmed, ":") {
		return selectedCommand
	}
	return inputCommand
}

// ResolveParentDirectoryCommand returns the parent directory command of the
// given path (with a trailing slash), or ok=false when there is no parent.
func ResolveParentDirectoryCommand(commandValue string) (string, bool) {
	normalized := strings.ReplaceAll(strings.TrimSpace(commandValue), "\\", "/")
	if normalized == "" {
		return "", false
	}
	parts := splitNonEmpty(normalized, "/")
	if len(parts) == 0 {
		return "", false
	}
	parts = parts[:len(parts)-1]
	if len(parts) == 0 {
		return "", true
	}
	return strings.Join(parts, "/") + "/", true
}

// FormatFileTreeEntryLabel renders an entry line padded/truncated to width.
func FormatFileTreeEntryLabel(entry FileTreeEntry, width int) string {
	marker := "  "
	if entry.Type == "directory" {
		if entry.IsExpanded {
			marker = "↓ "
		} else {
			marker = "→ "
		}
	}
	indentWidth := 2 * entry.Depth
	nameRunes := utf8.RuneCountInString(entry.Name)
	totalRunes := indentWidth + 2 + nameRunes
	var builder strings.Builder
	builder.Grow(max(width, totalRunes) + 4)
	for range entry.Depth {
		builder.WriteString("  ")
	}
	builder.WriteString(marker)
	builder.WriteString(entry.Name)
	if totalRunes > width {
		runes := []rune(builder.String())
		cut := max(0, width-1)
		return padRight(string(runes[:cut]), width)
	}
	for range width - totalRunes {
		builder.WriteByte(' ')
	}
	return builder.String()
}

func padRight(s string, width int) string {
	if pad := width - utf8.RuneCountInString(s); pad > 0 {
		return s + strings.Repeat(" ", pad)
	}
	return s
}
