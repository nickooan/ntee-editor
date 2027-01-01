// Package app is the Bubble Tea model: one Model struct, mode-based key
// dispatch, and lipgloss rendering. The Model is passed by value; handlers
// return the updated copy.
package app

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/browser"
	"github.com/nickooan/ntee-editor/internal/clipboard"
	"github.com/nickooan/ntee-editor/internal/config"
	"github.com/nickooan/ntee-editor/internal/filetree"
	"github.com/nickooan/ntee-editor/internal/fuzzy"
	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/keymap"
	"github.com/nickooan/ntee-editor/internal/lsp"
	"github.com/nickooan/ntee-editor/internal/rexterm"
	"github.com/nickooan/ntee-editor/internal/store"
	"github.com/nickooan/ntee-editor/internal/syntax"
	"github.com/nickooan/ntee-editor/internal/view"
)

// Version is the release version, printed by --version and on the splash.
// Release builds inject the git tag via
// -ldflags "-X github.com/nickooan/ntee-editor/internal/app.Version=…";
// "dev" marks a plain `go build` / `go install`.
var Version = "dev"

// versionTag renders Version for chrome: "v0.3.1" for releases, "dev" as-is.
func versionTag() string {
	if Version == "dev" {
		return Version
	}
	return "v" + Version
}

type mode int

const (
	modeQuery mode = iota
	modeEdit
	modeSearch
	modeCommand
	modeExec            // "@exec >" editor-command bar (Ctrl+E from edit mode)
	modeSearchExec      // "@search … >" replace-command bar (Ctrl+E from search mode)
	modeInspect         // "@inspection >" dashboard (Ctrl+T): store stats + lsp control
	modeDiff            // read-only git-diff review of the open file ("git diff" in @exec)
	modeConflict        // interactive conflict resolution over the live buffer ("git scf" in @exec)
	modeOpenAPI         // read-only OpenAPI v3 preview of the open spec file ("openapi" in @exec)
	modeBlame           // read-only git-blame annotation of the open file ("git blame" in @exec)
	modeGraphQL         // read-only GraphQL SDL schema preview ("graphql" in @exec)
	modeReview          // read-only multi-file change review (an external "review" request)
	modeExternalHistory // the external-message history (Ctrl+T › external › history)
)

// inListDetailView reports whether the screen is a two-pane list + detail
// view that owns both panes (review, message history): the tab strip hides
// and the left pane is the view's own list.
func (m Model) inListDetailView() bool {
	return m.mode == modeReview || m.mode == modeExternalHistory
}

// inBarMode reports whether keystrokes are feeding a text-input bar, where
// the global action chords (goto, grep, inspect, …) must not fire.
func (m Model) inBarMode() bool {
	return m.mode == modeCommand || m.mode == modeSearch || m.mode == modeExec ||
		m.mode == modeSearchExec || m.mode == modeInspect ||
		((m.mode == modeOpenAPI || m.mode == modeGraphQL) && m.preview.search.active)
}

type Model struct {
	cfg  config.Config
	keys keymap.Keymap // effective bindings: defaults ← cfg.Keybinds
	lsp  lsp.Registry

	// root is the current root: every file path, the tree, the search index,
	// git status, and the store view (db) are relative to it. It is the opened
	// directory (workspaceRoot), or — after Ctrl+W picks a nested repo
	// (activeRepo) — that repo's directory. db is workspaceDB scoped to the
	// same root (store.Scoped), so records stay keyed by workspace path.
	// rootGen is bumped on every switch; async results tagged with an older
	// generation (corpus walks, git status) belong to the previous root and
	// are dropped.
	root            string
	db              store.Backend
	workspaceRoot   string // absolute directory the editor was opened on
	onlyFile        string // single-file mode (`ntee <file>`): the one root-relative file the editor shows
	workspaceDB     store.Backend
	workspaceIsRepo bool // the opened directory is itself a git repository
	rootGen         int

	// copyClipboard writes to the system clipboard; injectable so tests can
	// observe copies without touching the real clipboard.
	copyClipboard func(string) error
	// openBrowser opens a clicked op-command output link; injectable like
	// copyClipboard.
	openBrowser func(string) error
	// Rex terminal integration (rex.go): active only when rexEnv.Detected is
	// true. focusRex is injectable for tests like copyClipboard/openBrowser.
	rexEnv              rexterm.Environment
	rexTargets          *RexSessionTargets
	rexJumpPending      *rexterm.Location
	rexJumpBack         *rexJumpBack
	rexUserBack         map[string]bool // sessions whose agent has yet to hear the user came back (replaced, never mutated)
	rexJumpGeneration   int
	rexJumpTickInterval time.Duration
	focusRex            func(rexterm.Location) error

	// gitignore matches the project's .gitignore; matched sidebar entries render
	// gray. nil when the project has no .gitignore.
	gitignore *filetree.Gitignore

	// Git working-tree status for the sidebar: gitDirty holds every uncommitted
	// path plus its ancestor dirs (rendered yellow, folded dirs included). It is
	// refreshed by a background poll (gitStatusTickMsg) so changes made by
	// external processes — another terminal, an agent, a build — surface without
	// any editor input. gitRepo is true when the current root is a repository
	// (the opened directory is one, or a nested repo is selected). A workspace
	// (opened directory is not a repo, but contains nested ones) lists those
	// roots, workspace-relative, in workspaceRepos; workspaceReposScanned flips
	// once that list has been calculated, so a not-yet-scanned workspace can
	// say "still loading" rather than "not a repository". activeRepo is the
	// Ctrl+W selection ("" = rooted at the workspace itself). gitPollArmed
	// keeps the 3s loop from being started twice.
	gitRepo               bool
	workspaceRepos        []string
	workspaceReposScanned bool
	activeRepo            string
	gitPollArmed          bool
	// gitPollPaused: the poll loop stopped re-arming while the editor was
	// idle or blurred, so an idle editor does not wake (and redraw) every
	// 3s; the next key, mouse or focus event restarts it (see Update).
	gitPollPaused    bool
	gitDirty         map[string]bool
	gitStatusRunning bool
	gitStatusFailed  bool // latch: notice fires once per healthy→failed transition

	// Idle/focus tracking for the status poll: no input for gitIdleThreshold
	// (or a blurred terminal) pauses the 3s git status loop.
	lastInputAt time.Time
	termFocused bool

	width, height int
	ready         bool
	mode          mode

	notice         string               // transient status note, cleared on the next keypress
	errText        string               // transient error, cleared on the next keypress
	messageOverlay string               // dismissible centered message (e.g. binary file)
	statusMessage  statusMessageOverlay // full bottom-bar message/error modal opened on click

	// :rm confirmation modal — armed by the query bar's rm command, resolved
	// by enter/y (delete) or esc/n (cancel). "" = closed.
	confirmRm    string
	confirmRmDir bool
	choice       choiceOverlay // the open modal decision box, if any
	// quitConfirm asks before quitting, above every other overlay
	// (quit_confirm.go).
	quitConfirm choiceOverlay

	// External messages (a per-project unix socket, Ctrl+T › external):
	// the stores and socket status, the history view, and the request
	// waiting for confirmation. externalHistoryGen drops superseded loads.
	external           externalState
	externalHistory    externalHistoryState
	externalHistoryGen int
	externalPicker     externalPickerState

	// Agent edit sessions (agent_edits.go): edits an agent staged over the
	// socket, applied or reviewed when it ends; Ctrl+T › agent edits.
	agentEdits       agentEditsState
	agentEditsPicker agentEditsPickerState

	// Agents' edits to files outside the project (outside_edits.go): the
	// asks waiting for the user, and the log the review's pane shows.
	outsideEdits outsideEditsState

	// Agents' Ctrl+R op-command changes awaiting confirmation (opcommand_asks.go).
	opCommandAsks opCommandAsksState

	// Review mode (an external "review" request): read-only diffs of a file
	// set that may span nested repos.
	review reviewState

	// Query input bar (home mode). Three-way state split, ported from
	// r1quest: `command` is the editable typed text; `selectedCommand` is the
	// CONFIRMED selection (set on Enter / parent-dir) and is the only thing
	// that drives directory EXPANSION; `keyboardSelectedCommand` is the
	// sidebar HIGHLIGHT (moved by Shift+arrows / popup nav) and never
	// expands. `commandPreview` is a display-only reflection of the
	// navigated entry in the bar — typing adopts it into `command`.
	command                 string
	qCursor                 int
	commandPreview          string
	selectedCommand         string
	keyboardSelectedCommand string
	inputSuggestIndex       int
	// Set when the bar text changes without typing (sidebar directory click,
	// Esc climbing to the parent) or when Esc dismisses the popup: the
	// completion popup stays hidden until a keystroke edits the text again.
	suppressQuerySuggestions bool

	// Open file. openRel is the root-relative path — the store key.
	openFile    *filetree.OpenViewFile
	openRel     string
	fileScrollX int
	fileScrollY int
	fileLines   []string // view-mode line cache (rebuilt by refreshFileHighlights)

	// drag is a left press held in edit or review mode (mouse.go).
	drag mouseDrag

	// Open tabs (persisted): rels in display order, plus which is active.
	// draftSet caches which rels have a stashed unsaved draft (inactive tabs
	// render red from it; the active tab's redness comes from edit.dirty).
	tabs      []string
	tabActive int
	draftSet  map[string]bool
	cursorMem map[string]store.TabCursor // per-tab last cursor, restored on revisit

	edit editor

	// Diff review mode ("git diff [hash]" in the @exec bar): a read-only
	// unified view of the edit buffer vs a git base. diffDocument is the
	// display model (ctx/add rows index into edit.lines, which
	// liveDiffDocument binds at use; del rows carry the removed text); it is
	// computed once per entry by an async computeDiffCmd and guarded against
	// staleness by diffGen. diffPending carries a Ctrl+O restore position,
	// applied when the recomputed diff lands.
	diffDocument diffDocument
	diffPosition rowCursor // column is the rune column within the cursor row (Ctrl+J targeting)
	diffBase     string    // "" = HEAD; else the user-typed revision
	diffLoading  bool
	diffGen      int
	diffPending  pendingPosition

	// Blame mode ("git blame" in the @exec bar): a read-only view of the edit
	// buffer with a per-line author+date gutter (no line numbers). blameRows
	// map 1:1 to buffer lines; computed once per entry by an async
	// computeBlameCmd and guarded against staleness by blameGen.
	// blamePending carries a Ctrl+O restore position.
	blameRows     []blameRow
	blamePosition rowCursor // row == buffer line; column is the rune column (Ctrl+J targeting)
	blameAuthorW  int       // author column width: min(longest author, blameAuthorCap)
	blameNewFile  bool      // untracked path or empty repo: everything uncommitted
	blameLoading  bool
	blameGen      int
	blamePending  pendingPosition

	// Document preview modes ("openapi"/"graphql" in the @exec bar): one
	// read-only rendered document shared by both modes (they are mutually
	// exclusive; the active previewKind descriptor derives from m.mode).
	// preview.position.row is the highlighted document row — the Esc source-jump
	// target; every rendered row carries a {file, line} anchor back into its
	// source, including rows from cross-file $refs / sibling schema files.
	preview previewState

	// Conflict-solving mode ("git scf" in the @exec bar): browses and mutates
	// the LIVE edit buffer, so cursor and scroll are the edit session's own
	// (m.edit.cy/cx, m.fileScrollY) — Esc needs no position mapping.
	// conflictBlocks is re-parsed from the buffer after every apply.
	conflictBlocks    []conflictBlock
	conflictChoice    int // popup option: 0 ours, 1 theirs, 2 both
	conflictChoiceIdx int // block index the choice belongs to; -1 = none

	// Undo timeline: snapshot seqs only; content lives in the store. snapMeta
	// remembers each written snapshot's content hash + kind (a reference type,
	// shared by Model copies like draftSet) so the burst-boundary dedupe never
	// re-reads the store; reset per edit session.
	undoSeqs   []int64
	undoCursor int
	snapMeta   map[int64]snapMetaEntry
	nextSeq    int64
	snapDirty  bool // edits since the last snapshot

	// In-file search. searchContent is frozen at enterSearch time; searchHl is
	// its syntax highlighting (nil → plain), tokenized fresh on entry because
	// the edit-mode hlLines cache may hold nil rows between burst rescans.
	searchPrevMode mode
	searchContent  string
	searchInput    string
	searchFocused  int
	searchHl       [][]view.HighlightSegment
	// Shared by all Model copies (pointer): per-(content,query) match memos
	// for search mode and the openapi/graphql preview searches.
	searchMC      *matchCache
	previewMC     *matchCache
	reviewMC      *matchCache
	frames        *frameCache
	grepPreviewRC *regexCache

	// Search-exec command bar (Ctrl+E from search mode): "c <text>" replaces the
	// focused match's span, "mlc <text>" replaces every match. Always returns to
	// modeSearch; searchPrevMode stays untouched for the eventual search exit.
	searchExecInput  string
	searchExecCursor int

	// Jump trail (Ctrl+J/Ctrl+O in edit mode): origin frames to return to.
	// Lives only within one continuous edit session.
	jumpStack []jumpFrame

	// Bottom command bar (: commands).
	cmdInput    string
	cmdCursor   int
	cmdPrevMode mode

	// Bottom "@exec >" editor-command bar (Ctrl+E). Only entered from edit
	// mode; the editor is paused (m.edit untouched) so its selection stays
	// visible behind the bar.
	execInput    string
	execCursor   int
	execPrevMode mode
	// Inline suggestions for the bar's trailing token (execSuggestions);
	// execSugIndex is the ↑/↓-cycled candidate that Tab accepts.
	execSugs     []string
	execSugIndex int

	// Inspection dashboard (Ctrl+T): left menu (ntee-db / lsp / system),
	// right info pane, "@inspection >" command bar. Store stats are fetched
	// async on entry and after maintenance ops (BlobUsage does I/O).
	inspectPrevMode mode
	inspectMenu     int // indexes inspectMenuItems
	inspectInput    string
	inspectCursor   int
	inspectInfo     store.DBInfo
	inspectInfoErr  error  // store.ErrNoStats → in-memory fallback text
	inspectLoading  bool   // stats fetch in flight
	inspectBusy     string // "" | "compact" | "relieve" — blocks duplicate runs
	// inspectConnectionsTicking: the ntee-db pane's 1 s refresh is armed.
	inspectConnectionsTicking bool
	stylePicker               stylePickerState
	lspPicker                 lspPickerState
	keybindPicker             keybindPickerState
	codeStylePicker           codeStylePickerState

	// Op-commands: user-saved shell command templates in the global store
	// (opStore), edited in the inspect dashboard's table and run from the
	// Ctrl+R overlay. opCommands is the cached list both share; opRunGen tags
	// streamed run output and is never reset, so a closed run's messages drop.
	opStore           store.OpCommandStore
	opCommands        []store.OpCommand
	opCommandsGen     int
	opCommandsLoading bool
	opCommandsErr     error
	opTable           opTableState
	opMode            opModeState
	opRunGen          int

	// Fuzzy file finder overlay: Ctrl+P (whole project) and Ctrl+U (uncommitted
	// files only) share it; fuzzyPrompt labels which source is showing.
	fuzzyOpen      bool
	fuzzyQuery     string
	fuzzyLastQuery string // search text behind fuzzyMatches, for incremental narrowing
	fuzzyIndex     int
	fuzzyPrompt    string           // overlay title: "goto " (Ctrl+P), "uncommitted " (Ctrl+U), or "Repo: " (Ctrl+W)
	fuzzyCorpus    []fuzzy.Prepared // candidates with matching data precomputed once per open
	fuzzyMatches   []fuzzy.Match
	// repoRels aligns with the Ctrl+W corpus: "" is the workspace itself,
	// otherwise the workspace-relative git repo the row selects.
	repoRels []string

	// Search corpus: the full project file walk (BuildAllEntries), shared by the
	// query bar, the Ctrl+P finder, and Ctrl+G grep. Built once and reused —
	// walking it per keystroke is what made large repos lag. Kept fresh against
	// external changes by a background rebuild (see ensureCorpus/rebuildCorpusCmd).
	// corpusBuiltAt zero means "never built" (cold cache).
	corpus    []string
	dirCorpus []string // "/"-suffixed rel dirs from the same walk (dirMtimes keys)
	// queryPrepared is PrepareCorpus(corpus, dirCorpus), refreshed at the same
	// two points those slices are assigned, so the query bar's fuzzy stage
	// doesn't re-prepare up to 50k candidates per keystroke (the Ctrl+P finder
	// caches the same way in fuzzyCorpus). Unlike fuzzyCorpus it stays
	// resident: the query bar is the home mode.
	queryPrepared    []fuzzy.Prepared
	corpusBuiltAt    time.Time
	corpusRebuilding bool
	// corpusVerifiedAt is when a rebuild last found the signature unchanged
	// and skipped the walk: it restarts the TTL without touching
	// corpusBuiltAt, which memos key on as the corpus' identity.
	corpusVerifiedAt time.Time
	// corpusSignature is what the last full walk saw; nil forces a walk.
	corpusSignature *corpusSignature
	corpusTruncated bool               // the walk hit Tree.MaxIndexFiles — index is partial
	pendingValidate *store.CorpusIndex // warm-adopted index awaiting a background signature check

	// Opening splash: shown on a cold-cache start while the index builds in
	// the background. Any key skips it; a minimum display avoids a flash.
	splash      bool
	splashStart time.Time
	splashFrame int

	// Per-line highlight cache. A nil row renders plain; rows are spliced on
	// line insert/join so indices stay aligned between full rescans. hlPath +
	// hlHash key the cache: refreshFileHighlights skips the whole-buffer
	// re-tokenize when the same file content is already highlighted. Hash, not
	// rev — newEditor resets rev, so a reopened file could false-hit on rev.
	hlLines [][]view.HighlightSegment
	hlHash  string
	hlPath  string
	// hlRowsPending: some hlLines rows were marked or spliced plain since the
	// last full rescan, so they are no complete highlight of hlHash's content.
	hlRowsPending bool

	// Background highlighting (highlight_async.go) for files past
	// synchronousHighlightLimitBytes. highlightGeneration bumps with every
	// request for hlLines, so only the latest lands there; a waiting request
	// is replaced by a newer one, and one job runs at a time.
	highlightGeneration        int
	highlightStyleEpoch        int // bumped by a theme switch: older results are dropped
	highlightDue               *highlightRequest
	highlightSearchDue         *highlightRequest // for a search snapshot no hlLines request covers
	highlightRunning           bool
	highlightRunningKey        highlightKey
	highlightRunningGeneration int
	highlightResults           *highlightResultCache // shared by every Model copy
	searchContentHash          string                // the hash of searchContent, for landing results there

	// LSP diagnostics, keyed by root-relative path.
	diags map[string][]lsp.Diagnostic
	// diagIndex is diags summarized per file when they land, so a frame
	// reads counts and per-line severities instead of rescanning them.
	diagIndex map[string]diagnosticIndex

	// Definition/reference picker (Ctrl+J with multiple hits). The preview
	// caches the selected candidate's file (re-read on file change only);
	// defPickGen guards its async load messages across picker sessions.
	defPickGen   int
	defPickOpen  bool
	defPickTitle string
	defPickToken string
	// defPickRe highlights the token in the preview; compiled once when the
	// picker opens (QuoteMeta'd, so compilation cannot fail) instead of once
	// per rendered frame. nil = no highlight.
	defPickRe        *regexp.Regexp
	defPickItems     []defCandidate
	defPickIndex     int
	defPickPrevRel   string
	defPickPrevLines []string
	defPickPrevHl    [][]view.HighlightSegment

	// LSP autocomplete popup (edit mode). completionAll is the server's raw
	// list; completionItems is it filtered by the identifier prefix under the
	// cursor and sorted. completionStart is that identifier's start rune-column.
	completionOpen  bool
	completionAll   []lsp.CompletionItem
	completionItems []lsp.CompletionItem
	// completionSorted is completionAll sorted once per answer, with each
	// item's lowercased filter key beside it (sortCompletions).
	completionSorted          []lsp.CompletionItem
	completionSortedLowerKeys []string
	completionIndex           int
	completionStart           int
	completionPending         bool // a request is in flight
	completionDismissed       bool // Esc'd — suppress auto-reopen until a word boundary

	// Pinned signature row: typing "(" after a known function keeps a one-row
	// overlay (label + signature) visible while the arguments are typed.
	// sigDepth counts parens opened since the pin — the pin drops when the
	// matching ")" lands. sigLine/sigCol locate the opening "(" (leaving them
	// unpins); sigAnchor is the function name's start column (render anchor).
	// sigLastAccepted remembers the just-accepted completion so a "(" typed
	// right after accepting (the popup already closed) can still pin it.
	sigPinned       *lsp.CompletionItem
	sigDepth        int
	sigLine, sigCol int
	sigAnchor       int
	sigLastAccepted *lsp.CompletionItem

	// An external open's note, boxed next to the line it explains.
	lineNote lineNoteOverlay
	// The guided session an agent is running (external_session.go), and the
	// sessions that ended, so their agents are told to stop.
	session       externalSession
	endedSessions []endedSession

	// Review comment threads (review_comments.go): saves run on tea.Cmd
	// goroutines and threadSaves (shared by every Model copy) drops one
	// older than the last written, threadSaveGeneration numbering them;
	// lastThreadNumber keeps thread ids rising for the whole run.
	threadSaves          *threadSaveGate
	threadSaveGeneration int
	lastThreadNumber     int
	// threadDrafts are the unsent texts of the comments pane's
	// conversations, by thread id: in memory only, released with their
	// session (releaseThreadDrafts). Replaced, never mutated.
	threadDrafts map[string]multiLineInput

	// Repo-wide content search overlay (Ctrl+G).
	grep grepState
}

// pendingPosition is a view position to restore once the view's async
// content lands (a Ctrl+O back into a diff or blame view); set is false when
// there is none.
type pendingPosition struct {
	cursor, scroll int
	set            bool
}

// grepState is the Ctrl+G overlay. All heavy work is async: the snapshot
// loads via grepLoadedMsg (guarded by gen), searches are debounced via
// grepTickMsg and land via grepResultsMsg (guarded by searchGen).
// resultsGen == searchGen means the displayed results are current.
type grepState struct {
	open       bool
	target     grepTarget // where Enter on a hit goes
	query      string
	cursor     int // rune offset into query
	index      int
	results    []grepHit
	corpus     []string       // snapshot of m.corpus at openGrep; released on close
	files      []grepFile     // streams in per grepBatchMsg; released on close
	fileIndex  map[string]int // rel → files index; the renderer looks up per frame
	loading    bool           // snapshot batches still arriving
	loadBytes  int            // bytes loaded so far, for the maxGrepBytes cap
	gen        int            // bumped per openGrep; drops stale loads
	searchGen  int            // bumped per query change; tags ticks + results
	resultsGen int            // searchGen of the displayed results
	// resultsCoverFiles is how many snapshot files the displayed results
	// were searched over, so a loading batch scans only the files after it.
	resultsCoverFiles int
	// latestSearchGen mirrors searchGen for the scan goroutines, so a
	// superseded scan stops. Shared by every Model copy.
	latestSearchGen *atomic.Int64
	prevLines       []string // selected file's lines, derived on demand
	hlRel           string
	hl              [][]view.HighlightSegment
}

func New(cfg config.Config, db store.Backend, root, notice string, reg lsp.Registry) Model {
	syntax.SetStyle(cfg.Theme.Syntax)
	applyUIPalette(uiPaletteFor(cfg.Theme.Syntax))
	if reg == nil {
		reg = lsp.NewNoopRegistry()
	}
	m := Model{
		threadSaves:      &threadSaveGate{},
		cfg:              cfg,
		lsp:              reg,
		root:             root,
		db:               db,
		workspaceRoot:    root,
		workspaceDB:      db,
		workspaceIsRepo:  filetree.IsGitRepo(root),
		notice:           notice,
		mode:             modeQuery,
		copyClipboard:    clipboard.Copy,
		openBrowser:      browser.Open,
		searchMC:         &matchCache{},
		previewMC:        &matchCache{},
		reviewMC:         &matchCache{},
		frames:           &frameCache{},
		grepPreviewRC:    &regexCache{},
		grep:             grepState{latestSearchGen: &atomic.Int64{}},
		highlightResults: &highlightResultCache{},
		opStore:          store.NewMemoryOpCommands(),
		outsideEdits:     outsideEditsState{renderCache: newOutsideLogRenderCache()},
		lastInputAt:      time.Now(),
		termFocused:      true,
	}
	var keymapWarnings []string
	m.keys, keymapWarnings = keymap.Resolve(cfg.Keybinds)
	if len(keymapWarnings) > 0 {
		if notice != "" {
			keymapWarnings = append([]string{notice}, keymapWarnings...)
		}
		m.notice = strings.Join(keymapWarnings, " · ")
	}
	// Relaunch into the repo the user was rooted at, if it still exists (one
	// stat — the nested-repo scan itself runs later, off the UI goroutine).
	if sess, ok := db.LoadSession(); ok && !m.workspaceIsRepo {
		repo := strings.Trim(filepath.ToSlash(sess.WorkspaceRepo), "/")
		if repo != "" && filetree.IsGitRepo(filepath.Join(root, filepath.FromSlash(repo))) {
			m.activeRepo = repo
		}
	}
	m = m.enterRoot()
	m.gitPollArmed = m.gitRepo // Init starts the poll loop for a repo root
	if m.corpusBuiltAt.IsZero() {
		// Cold cache: Init fires the background walk; the splash covers it.
		m.corpusRebuilding = true
		m.splash = true
		m.splashStart = time.Now()
	}
	return m
}

// enterRoot roots the editor at activeRepo ("" = the opened directory): it
// points root/db/gitRepo at that root, resets every root-relative piece of
// state, and restores the root's remembered tabs, open file, tree position,
// and (warm) search index. New calls it once; switchRoot calls it after
// leaveRoot has persisted the previous root. It does no directory walk — only
// the root's .gitignore and a few store reads — so it is safe on the UI
// goroutine; the caller fires the background index/git refresh.
func (m Model) enterRoot() Model {
	if m.activeRepo == "" {
		m.root = m.workspaceRoot
		m.db = m.workspaceDB
		m.gitRepo = m.workspaceIsRepo
	} else {
		m.root = filepath.Join(m.workspaceRoot, filepath.FromSlash(m.activeRepo))
		m.db = store.Scoped(m.workspaceDB, m.activeRepo)
		m.gitRepo = true
	}
	m.gitignore = filetree.LoadGitignore(m.root)
	m.gitDirty = nil
	m.gitStatusRunning = false
	m.gitStatusFailed = false
	m.diags = map[string][]lsp.Diagnostic{}
	m.diagIndex = map[string]diagnosticIndex{}

	m.openFile, m.openRel = nil, ""
	m.fileScrollX, m.fileScrollY = 0, 0
	m.fileLines, m.hlLines, m.hlRowsPending = nil, nil, false
	m.hlPath, m.hlHash = "", ""
	m = m.cancelHighlightRequest()
	m.highlightSearchDue = nil
	m.edit = newEditor("")
	m.undoSeqs, m.undoCursor, m.snapDirty = nil, 0, false
	m.tabs, m.tabActive = nil, 0
	m.draftSet = map[string]bool{}
	m.cursorMem = map[string]store.TabCursor{}
	m.jumpStack = nil

	m.command, m.qCursor = "", 0
	m.commandPreview, m.selectedCommand, m.keyboardSelectedCommand = "", "", ""
	m.inputSuggestIndex = 0
	m.suppressQuerySuggestions = false

	m.corpus, m.dirCorpus, m.queryPrepared = nil, nil, nil
	m.corpusBuiltAt = time.Time{}
	m.corpusRebuilding = false
	m.corpusVerifiedAt = time.Time{}
	m.corpusSignature = nil
	m.corpusTruncated = false
	m.pendingValidate = nil
	m.mode = modeQuery
	m.invalidateTreeEntries() // same text, different root: rebuild the rows

	lastFile, savedCommand := m.rootSessionPosition()
	m.selectedCommand = savedCommand
	if t, ok := m.db.LoadTabs(); ok && len(t.Paths) > 0 {
		// Tabs win over the legacy single LastFile. Activating the tab opens it
		// and restores its draft, so unsaved work survives a relaunch.
		m.tabs = t.Paths
		for rel, c := range t.Cursors {
			m.cursorMem[rel] = c
		}
		for _, rel := range m.tabs {
			if _, ok := m.db.LoadDraft(rel); ok {
				m.draftSet[rel] = true
			}
		}
		m = m.activateTab(input.Clamp(t.Active, 0, len(m.tabs)-1))
		m.mode = modeQuery // start on the query bar, active file visible
	} else if lastFile != "" {
		m = m.openFileAt(lastFile)
		m.mode = modeQuery
	}
	// Opening the file points the tree at that file. Put back the directory
	// the user had confirmed so both the file and the tree position return.
	if savedCommand != "" {
		m.selectedCommand = savedCommand
	}

	// Warm start: adopt the persisted corpus optimistically — no stat sweep on
	// the startup path, so the first frame paints immediately even on a huge
	// tree. The caller re-checks the signature in the background and rebuilds
	// on a mismatch (the 2s-TTL refresh already tolerates a brief stale window).
	if idx, ok := m.db.LoadCorpus(); ok && idx.Version == store.CorpusVersion {
		m.corpus = idx.Files
		m.dirCorpus = filetree.DirsFromMtimes(idx.DirMtimes)
		m.queryPrepared = filetree.PrepareCorpus(m.corpus, m.dirCorpus)
		m.corpusTruncated = idx.Truncated
		m.corpusBuiltAt = time.Now()
		m.pendingValidate = &idx
	}
	return m
}

// rootSessionPosition reads the current root's remembered last file and
// confirmed tree path from the workspace-level session.
func (m Model) rootSessionPosition() (lastFile, command string) {
	sess, ok := m.workspaceDB.LoadSession()
	if !ok {
		return "", ""
	}
	if m.activeRepo == "" {
		return sess.LastFile, sess.Command
	}
	position := sess.Repos[m.activeRepo]
	return position.LastFile, position.Command
}

// leaveRoot persists the current root before a switch: its cursor, tabs, and
// position, with unsaved edits stashed as a draft (like a tab switch, never
// discarded). Every buffer-bound view — completion, diff, blame, conflict,
// preview, the jump trail — ends with the buffer.
func (m Model) leaveRoot() Model {
	m = m.recordCursor()
	m = m.flushBurst()
	m = m.stashDraftIfDirty()
	if m.openFile != nil {
		if client, ok := m.lsp.ClientFor(m.openFile.Path); ok {
			client.DidClose(m.openFile.Path)
		}
	}
	m = m.closeCompletion()
	m = m.sigUnpin()
	m = m.clearDiffState()
	m = m.clearBlameState()
	m = m.clearConflictState()
	m = m.clearPreviewState()
	m.jumpStack = nil
	m.saveSession()
	return m
}

// switchRoot re-roots the editor at repo ("" = the opened directory) — the
// Ctrl+W choice. The previous root is persisted first, results still in
// flight for it are orphaned by the rootGen bump, and the new root's index
// and git status are refreshed in the background.
func (m Model) switchRoot(repo string) (Model, tea.Cmd) {
	m = m.leaveRoot()
	m.activeRepo = repo
	m.rootGen++
	m = m.enterRoot()
	m.saveSession()

	var cmds []tea.Cmd
	if m.corpusBuiltAt.IsZero() {
		m.corpusRebuilding = true
		cmds = append(cmds, m.rebuildCorpusCmd())
	} else if m.pendingValidate != nil {
		cmds = append(cmds, m.validateCorpusCmd(*m.pendingValidate))
	}
	if m.gitStatusEnabled() && !m.gitPollArmed {
		m.gitPollArmed = true
		cmds = append(cmds, gitStatusTick())
	}
	var gitCmd tea.Cmd
	m, gitCmd = m.maybeGitRefresh()
	cmds = append(cmds, gitCmd)
	return m, tea.Batch(cmds...)
}

// Init warms the search corpus in the background when there is no valid
// persisted index (a warm start instead re-validates the adopted index off the
// UI goroutine) and, in a git repo, kicks off the git-status poll loop.
func (m Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	if m.corpusBuiltAt.IsZero() {
		cmds = append(cmds, m.rebuildCorpusCmd())
	} else if m.pendingValidate != nil {
		cmds = append(cmds, m.validateCorpusCmd(*m.pendingValidate))
	}
	if m.splash {
		cmds = append(cmds, splashTick())
	}
	if m.highlightDue != nil || m.highlightSearchDue != nil {
		cmds = append(cmds, func() tea.Msg { return highlightKickMsg{} })
	}
	if m.agentEdits.ticking {
		cmds = append(cmds, agentEditsTick()) // agents at work since an earlier run
	}
	if m.gitRepo {
		cmds = append(cmds, m.refreshGitStatusCmd(), gitStatusTick())
	}
	// Nested repo roots are not part of the index cache. Rooted at the
	// workspace, a cold start discovers them inside the corpus rebuild; a warm
	// start, or a start rooted inside a repo (whose walk never covers the
	// workspace), scans for them now.
	if !m.workspaceIsRepo && m.onlyFile == "" && (m.activeRepo != "" || !m.corpusBuiltAt.IsZero()) {
		cmds = append(cmds, m.scanWorkspaceReposCmd())
	}
	return tea.Batch(cmds...)
}

// gitStatusEnabled is true when the sidebar should track uncommitted paths:
// the opened directory is a repo, or it is a workspace with nested repos.
func (m Model) gitStatusEnabled() bool {
	return m.gitRepo || len(m.workspaceRepos) > 0
}

// gitStatusInterval paces the background `git status` poll. Polling (rather
// than an fs watcher) is what surfaces changes made by external processes —
// another terminal, an agent editing files, a build — while the editor idles.
const gitStatusInterval = 3 * time.Second

// gitStatusTickMsg drives the poll loop; gitStatusMsg delivers a fresh dirty
// set from the worker goroutine.
type gitStatusTickMsg struct{}

type gitStatusMsg struct {
	dirty map[string]bool
	ok    bool
	// rootGen is the root the scan ran for; a result for a root the user has
	// since switched away from is dropped (its paths are relative to it).
	rootGen int
}

// workspaceReposMsg delivers nested git repo roots found under a non-repo
// workspace directory (always scanned from workspaceRoot, so it is valid for
// whichever root is current).
type workspaceReposMsg struct {
	repos []string
}

func gitStatusTick() tea.Cmd {
	return tea.Tick(gitStatusInterval, func(time.Time) tea.Msg { return gitStatusTickMsg{} })
}

// splashTickInterval paces the splash spinner; splashMinDisplay keeps the
// splash up long enough not to flash on a fast index build.
const (
	splashTickInterval = 100 * time.Millisecond
	splashMinDisplay   = 800 * time.Millisecond
)

// splashTickMsg advances the splash animation frame.
type splashTickMsg struct{}

func splashTick() tea.Cmd {
	return tea.Tick(splashTickInterval, func(time.Time) tea.Msg { return splashTickMsg{} })
}

// refreshGitStatusCmd runs the `git status` child process off the UI goroutine
// and delivers the parsed dirty set. The process is short-lived — one spawn per
// call, no daemon.
func (m Model) refreshGitStatusCmd() tea.Cmd {
	root, rootGen := m.root, m.rootGen
	if m.gitRepo {
		return func() tea.Msg {
			dirty, ok := filetree.GitDirtySet(root)
			return gitStatusMsg{dirty: dirty, ok: ok, rootGen: rootGen}
		}
	}
	// Rooted at a workspace that is not a repo: every nested repo's changes.
	repos := append([]string(nil), m.workspaceRepos...)
	return func() tea.Msg {
		dirty, ok := filetree.MergeRepoDirty(root, repos)
		return gitStatusMsg{dirty: dirty, ok: ok, rootGen: rootGen}
	}
}

// scanWorkspaceReposCmd finds nested git repositories off the UI goroutine.
func (m Model) scanWorkspaceReposCmd() tea.Cmd {
	root := m.workspaceRoot
	ignore := append([]string(nil), m.cfg.Tree.Ignore...)
	return func() tea.Msg {
		return workspaceReposMsg{repos: filetree.FindNestedGitRepos(root, ignore)}
	}
}

// maybeGitRefresh is the one gate for spawning a git status refresh: no-op
// outside a repo or while one is already in flight (previously Ctrl+S,
// :refresh, and Ctrl+U bypassed the in-flight guard and could stack spawns
// against the poller).
func (m Model) maybeGitRefresh() (Model, tea.Cmd) {
	m.invalidateTreeEntries() // its callers just wrote files, or poll for others' writes
	if !m.gitStatusEnabled() || m.gitStatusRunning {
		return m, nil
	}
	m.gitStatusRunning = true
	return m, m.refreshGitStatusCmd()
}

// gitIdleThreshold pauses the status poll when the editor has seen no input
// for this long (or the terminal is unfocused) — an idle editor should not
// run `git status` every 3 seconds forever. The tick keeps re-arming, so the
// first input after an idle stretch resumes polling within one interval.
const gitIdleThreshold = 60 * time.Second

// signatureValid stat-sweeps a persisted index's directory-mtime map against
// the current tree. It returns false on the first missing or changed directory
// — any external add/remove/rename bumps the containing directory's mtime — so a
// true result means the cached file list is still accurate. O(#dirs) stats,
// far cheaper than the full walk's per-entry gitignore regex.
func signatureValidFor(root string, idx store.CorpusIndex) bool {
	if len(idx.DirMtimes) == 0 {
		return false
	}
	for dir, mtime := range idx.DirMtimes {
		info, err := os.Stat(filepath.Join(root, dir))
		if err != nil || !info.IsDir() || info.ModTime().UnixNano() != mtime {
			return false
		}
	}
	return true
}

// validateCorpusCmd re-checks a warm-adopted index's directory signature off
// the UI goroutine — the stat sweep is O(#dirs) and would stall the first
// frame on a huge tree. A valid signature yields no message; a mismatch runs
// the full walk and delivers a fresh corpusMsg that swaps the corpus in.
func (m Model) validateCorpusCmd(idx store.CorpusIndex) tea.Cmd {
	root := m.root
	rebuild := m.rebuildCorpusCmd()
	return func() tea.Msg {
		if signatureValidFor(root, idx) {
			return nil
		}
		return rebuild()
	}
}

// dirtySetChanged compares two git dirty sets by key membership (only present
// keys are stored, so equal sizes plus containment means equal sets).
func dirtySetChanged(previous, next map[string]bool) bool {
	if len(previous) != len(next) {
		return true
	}
	for rel := range next {
		if _, ok := previous[rel]; !ok {
			return true
		}
	}
	return false
}

// corpusTTL bounds how stale the cached corpus may be before a use triggers a
// background rebuild. External file/dir changes surface within this window.
const corpusTTL = 2 * time.Second

// corpusSignature is the last full walk's stamps (directory and .gitignore
// mtimes) plus the inputs that are not on disk. While a stat sweep finds the
// stamps unchanged and the inputs equal, a new walk would return the same
// corpus.
type corpusSignature struct {
	walk         filetree.CorpusWalk
	ignore       []string
	maxFiles     int
	scannedRepos bool
	repos        []string
}

// corpusUnchangedMsg reports a rebuild that found the signature unchanged and
// skipped the walk.
type corpusUnchangedMsg struct {
	verifiedAt time.Time
	rootGen    int
}

// corpusMsg delivers a freshly walked corpus (reloaded .gitignore, directory
// signature, and truncation flag) from the background rebuild goroutine.
type corpusMsg struct {
	files        []string
	dirs         []string         // DirsFromMtimes(dirMtimes), computed off the UI goroutine
	prepared     []fuzzy.Prepared // PrepareCorpus(files, dirs), likewise
	gi           *filetree.Gitignore
	dirMtimes    map[string]int64
	repos        []string
	scannedRepos bool
	truncated    bool
	builtAt      time.Time
	rootGen      int // the root the walk ran for; stale after a switch
	signature    *corpusSignature
}

// ensureCorpus keeps m.corpus fresh without ever walking on the UI goroutine.
// On a cold cache it fires the background build (unless Init's, or a prior
// keystroke's, is already in flight) — callers see an empty corpus until the
// corpusMsg lands, so a huge tree never freezes a keystroke. On a warm cache
// older than corpusTTL it fires a background rebuild the same way.
// (Persistence happens only in the corpusMsg handler.)
func (m Model) ensureCorpus() (Model, tea.Cmd) {
	if m.corpusBuiltAt.IsZero() {
		if m.corpusRebuilding {
			return m, nil // a build is already in flight
		}
		m.corpusRebuilding = true
		return m, m.rebuildCorpusCmd()
	}
	if !m.corpusRebuilding && time.Since(m.corpusFreshAt()) > corpusTTL {
		m.corpusRebuilding = true
		return m, m.rebuildCorpusCmd()
	}
	return m, nil
}

// corpusFreshAt is when the corpus was last known current: built, or found
// unchanged by a signature check.
func (m Model) corpusFreshAt() time.Time {
	if m.corpusVerifiedAt.After(m.corpusBuiltAt) {
		return m.corpusVerifiedAt
	}
	return m.corpusBuiltAt
}

// rebuildCorpusCmd walks the project off the UI goroutine and delivers a fresh
// corpus via corpusMsg. .gitignore is reloaded so external edits to it re-filter
// the corpus. Safe to run concurrently: dirCache is mutex-guarded and the
// captured root/ignore are read-only. When the last walk's signature still
// holds, it delivers corpusUnchangedMsg instead of walking.
func (m Model) rebuildCorpusCmd() tea.Cmd {
	if m.onlyFile != "" {
		return m.onlyFileCorpusCmd()
	}
	root, rootGen := m.root, m.rootGen
	ignore := m.cfg.Tree.Ignore
	maxFiles := m.cfg.Tree.MaxIndexFiles
	// Only a walk of the workspace itself covers every nested repo.
	scanRepos := !m.workspaceIsRepo && m.activeRepo == ""
	previous := m.corpusSignature
	if previous != nil && (!slices.Equal(previous.ignore, ignore) || previous.maxFiles != maxFiles || previous.scannedRepos != scanRepos) {
		previous = nil
	}
	return func() tea.Msg {
		if previous != nil && previous.walk.SignatureUnchanged(root) {
			// The repo scan descends gitignored directories the signature
			// does not cover, so it runs again (stats over cached listings).
			if !scanRepos || slices.Equal(filetree.FindNestedGitRepos(root, ignore), previous.repos) {
				return corpusUnchangedMsg{verifiedAt: time.Now(), rootGen: rootGen}
			}
		}
		walk := filetree.WalkCorpus(root, ignore, maxFiles)
		files, dirMtimes, truncated, gi := walk.Files, walk.DirMtimes, walk.Truncated, walk.Gitignore
		dirs := filetree.DirsFromMtimes(dirMtimes)
		var repos []string
		if scanRepos {
			// The walk above warmed the directory cache, so this is a second
			// pass over cached listings, not a second disk walk.
			repos = filetree.FindNestedGitRepos(root, ignore)
		}
		walk.Files = nil // the signature needs only the stamps
		return corpusMsg{
			files:        files,
			dirs:         dirs,
			prepared:     filetree.PrepareCorpus(files, dirs),
			gi:           gi,
			dirMtimes:    dirMtimes,
			repos:        repos,
			scannedRepos: scanRepos,
			truncated:    truncated,
			builtAt:      time.Now(),
			rootGen:      rootGen,
			signature:    &corpusSignature{walk: walk, ignore: ignore, maxFiles: maxFiles, scannedRepos: scanRepos, repos: repos},
		}
	}
}

// truncatedNotice tells the user the index is partial and how to widen it.
func truncatedNotice(cap int) string {
	return fmt.Sprintf("search index capped at %d files — add ignores (tree.ignore) or open a subdirectory", cap)
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	resumeGitPoll := false
	if m.gitPollPaused {
		switch msg.(type) {
		case tea.KeyPressMsg, tea.MouseMsg, tea.FocusMsg:
			m.gitPollPaused, resumeGitPoll = false, true
		}
	}
	rawModel, cmd := m.updateMessage(msg)
	if resumeGitPoll {
		cmd = tea.Batch(cmd, gitStatusTick())
	}
	next, ok := rawModel.(Model)
	if !ok {
		return rawModel, cmd
	}
	changed := false
	var hookChanged bool
	cmd, hookChanged = withStagedTopsCheck(&next, cmd)
	changed = changed || hookChanged
	cmd, hookChanged = withHighlightJob(&next, cmd)
	changed = changed || hookChanged
	cmd, hookChanged = withReviewStyleRefresh(&next, cmd)
	changed = changed || hookChanged
	cmd, hookChanged = withInspectConnectionsTick(&next, cmd)
	changed = changed || hookChanged
	cmd, hookChanged = withOutsideEditAsks(&next, cmd)
	changed = changed || hookChanged
	cmd, hookChanged = withOpCommandAsks(&next, cmd)
	changed = changed || hookChanged
	cmd, hookChanged = withRexJumpBack(&next, cmd)
	changed = changed || hookChanged
	if !changed {
		return rawModel, cmd
	}
	return next, cmd
}

func (m Model) updateMessage(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		wasReady := m.ready
		m.width, m.height = msg.Width, msg.Height
		m.ready = true
		if !wasReady && m.openFile != nil {
			// The startup-restored cursor was anchored with height 0; redo it
			// now that the real pane size is known.
			m = m.anchorCursorLine()
		}
		return m, nil

	case lsp.DiagnosticsMsg:
		// Servers are workspace-wide; a repo root only keeps its own files.
		if rel, err := filepath.Rel(m.root, msg.Path); err == nil && !filetree.IsEscapingRel(rel) {
			rel = filepath.ToSlash(rel)
			if len(msg.Items) == 0 {
				delete(m.diags, rel)
				delete(m.diagIndex, rel)
			} else {
				m.diags[rel] = msg.Items
				m.diagIndex[rel] = indexDiagnostics(msg.Items)
			}
		}
		return m, nil

	case TerminationSignalMsg:
		m.quitConfirm = choiceOverlay{}
		return m.quit()

	case lsp.NoticeMsg:
		m.notice = msg.Text
		return m, nil

	case agentEditDetailLoadedMsg:
		return m.handleAgentEditDetailLoaded(msg)

	case stagedTopsCheckedMsg:
		return m.handleStagedTopsChecked(msg)

	case inspectStatsMsg:
		m.inspectLoading = false
		m.inspectInfo, m.inspectInfoErr = msg.info, msg.err
		return m, nil

	case opCommandsLoadedMsg:
		return m.handleOpCommandsLoaded(msg)

	case opCommandSavedMsg:
		return m.handleOpCommandSaved(msg)

	case opRunMsg:
		return m.handleOpRunMsg(msg)

	case opLinkOpenedMsg:
		if msg.err != nil {
			m.errText = "open link: " + msg.err.Error()
		}
		return m, nil

	case rexJumpCountdownMsg:
		return m.handleJumpBackCountdown(msg)

	case rexJumpResultMsg:
		if msg.err != nil {
			m.errText = "rex jump: " + msg.err.Error()
		} else {
			m.notice = "jumped to agent tab in Rex"
		}
		return m, nil

	case rexFocusEditorResultMsg:
		if msg.err != nil {
			reason := msg.reason
			if reason == "" {
				reason = "an agent's request waits for you here"
			}
			m.errText = "rex focus: " + msg.err.Error() + " — " + reason
		}
		return m, nil

	case outsideEditAskMsg:
		return m.handleOutsideEditAsk(msg), nil

	case outsideAskExpiredMsg:
		return m.handleOutsideAskExpired(msg), nil

	case opCommandAskMsg:
		return m.handleOpCommandAsk(msg), nil

	case opCommandAskExpiredMsg:
		return m.handleOpCommandAskExpired(msg), nil

	case opCommandsChangedMsg:
		return m.handleOpCommandsChanged(msg)

	case outsideActionLoggedMsg:
		return m.handleOutsideActionLogged(msg), nil

	case outsideLogLoadedMsg:
		return m.handleOutsideLogLoaded(msg), nil

	case agentEditOutsideActionsLoadedMsg:
		return m.handleAgentEditOutsideActionsLoaded(msg), nil

	case inspectMaintMsg:
		// Landing after Esc is harmless: only cached fields and the transient
		// notice are touched (same contract as lsp.NoticeMsg).
		m.inspectBusy = ""
		if msg.err != nil {
			m.errText = "db " + msg.op + ": " + msg.err.Error()
			return m, nil
		}
		m.notice = "db " + msg.op + " done"
		m.inspectLoading = true
		return m, m.fetchDBInfoCmd() // re-fetch so the pane shows the shrink

	case corpusMsg:
		// A background rebuild landed: swap in the fresh corpus and the reloaded
		// .gitignore (keeps the sidebar's graying consistent with the corpus),
		// then persist it so the next launch is a warm start. Persisting here (on
		// the main goroutine) keeps all DB writes off the rebuild goroutine.
		if msg.rootGen != m.rootGen {
			return m, nil // walked the root the user has since switched away from
		}
		m.corpus = msg.files
		m.dirCorpus = msg.dirs
		m.queryPrepared = msg.prepared
		m.gitignore = msg.gi
		m.corpusBuiltAt = msg.builtAt
		m.corpusRebuilding = false
		m.corpusSignature = msg.signature
		m.corpusTruncated = msg.truncated
		m.invalidateTreeEntries()      // a fresh walk and .gitignore
		m = m.refreshFuzzyCandidates() // an open finder tracks the fresh corpus
		_ = m.db.SaveCorpus(store.CorpusIndex{
			Version:   store.CorpusVersion,
			Files:     msg.files,
			DirMtimes: msg.dirMtimes,
			Truncated: msg.truncated,
		})
		if msg.truncated {
			m.notice = truncatedNotice(m.cfg.Tree.MaxIndexFiles)
		}
		if msg.scannedRepos {
			var repoCmd tea.Cmd
			m, repoCmd = m.applyWorkspaceRepos(msg.repos)
			return m, repoCmd
		}
		return m, nil

	case corpusUnchangedMsg:
		if msg.rootGen != m.rootGen {
			return m, nil // switchRoot already cleared corpusRebuilding
		}
		m.corpusRebuilding = false
		m.corpusVerifiedAt = msg.verifiedAt
		return m, nil

	case splashTickMsg:
		if !m.splash {
			return m, nil // dead tick after a skip/dismiss
		}
		m.splashFrame++
		if !m.corpusBuiltAt.IsZero() && time.Since(m.splashStart) >= splashMinDisplay {
			m.splash = false
			return m, nil // index landed and the minimum display elapsed
		}
		return m, splashTick()

	case gitStatusTickMsg:
		// Poll heartbeat: refresh unless one is already in flight. Idle or
		// unfocused, the loop pauses instead of re-arming; input resumes it.
		if !m.termFocused || time.Since(m.lastInputAt) > gitIdleThreshold {
			m.gitPollPaused = true
			return m, nil
		}
		m, cmd := m.maybeGitRefresh()
		return m, tea.Batch(cmd, gitStatusTick())

	case tea.FocusMsg:
		// Regaining focus counts as activity, and external processes may have
		// changed the tree while we were away — refresh git status and the
		// search index now (the only passive index trigger in a non-git root).
		m.termFocused = true
		m.lastInputAt = time.Now()
		m.invalidateTreeEntries()
		m = m.checkStagedTopsSoon() // a staged file may have changed on disk
		var gitCmd, corpusCmd tea.Cmd
		m, gitCmd = m.maybeGitRefresh()
		m, corpusCmd = m.ensureCorpus()
		return m, tea.Batch(gitCmd, corpusCmd)

	case tea.BlurMsg:
		m.termFocused = false
		return m, nil

	case workspaceReposMsg:
		return m.applyWorkspaceRepos(msg.repos)

	case gitStatusMsg:
		if msg.rootGen != m.rootGen {
			return m, nil // switchRoot already cleared gitStatusRunning
		}
		m.gitStatusRunning = false
		if msg.ok {
			changed := dirtySetChanged(m.gitDirty, msg.dirty)
			m.gitDirty = msg.dirty
			m.gitStatusFailed = false
			if changed {
				m.invalidateTreeEntries() // the rows' uncommitted colours
				m = m.checkStagedTopsSoon()
				// The porcelain key-set changing is the "files appeared,
				// vanished, or changed state" signal: re-derive an open Ctrl+U
				// list and nudge the search index (TTL-gated, so 3s-poll
				// bursts coalesce into at most one background walk).
				m = m.refreshFuzzyCandidates()
				var corpusCmd tea.Cmd
				m, corpusCmd = m.ensureCorpus()
				return m, corpusCmd
			}
		} else if !m.gitStatusFailed {
			// Surface a git-status failure once per healthy→failed transition
			// (not per 3s tick); the previous dirty set is kept rather than
			// blanked, so the sidebar shows stale markers instead of none.
			m.gitStatusFailed = true
			m.notice = "git status failed — sidebar change markers may be stale"
		}
		return m, nil

	case diffReadyMsg:
		return m.handleDiffReady(msg)

	case blameReadyMsg:
		return m.handleBlameReady(msg)

	case previewReadyMsg:
		return m.handlePreviewReady(msg)

	case reviewPreparedMsg:
		return withThreadNotes(m.handleReviewPrepared(msg))

	case reviewLoadedMsg:
		return withReviewMotionTick(withThreadNotes(m.handleReviewLoaded(msg)))

	case reviewFileResolvedMsg:
		return withReviewMotionTick(withThreadNotes(m.handleReviewFileResolved(msg)))

	case reviewMotionTickMsg:
		return m.handleReviewMotionTick(msg)

	case externalMessageMsg:
		return withThreadsTick(m.handleExternalMessage(msg))

	case threadsTickMsg:
		return m.handleThreadsTick(msg)

	case externalStatusSavedMsg:
		if msg.err != nil {
			m.errText = "external history: " + msg.err.Error()
		}
		if m.mode == modeExternalHistory || m.mode == modeInspect {
			return m.loadExternalHistoryCmd()
		}
		return m, nil

	case externalHistoryLoadedMsg:
		return m.handleExternalHistoryLoaded(msg)

	case externalSettingsMsg:
		return m.handleExternalSettings(msg)

	case agentEditsChangedMsg:
		return withAgentEditsTick(m.handleAgentEditsChanged(msg))

	case agentEditsFinishedMsg:
		next, cmd := m.handleAgentEditsFinished(msg)
		if msg.err == nil {
			next = next.(Model).releaseEditThreads(msg.session, msg.record.Threads)
		}
		return withAgentEditsTick(next, cmd)

	case agentEditsForceEndedMsg:
		return withAgentEditsTick(m.handleAgentEditsForceEnded(msg))

	case agentEditsFinalisingMsg:
		return withAgentEditsTick(m.handleAgentEditsFinalising(msg))

	case agentEditsReopenedMsg:
		return withAgentEditsTick(m.handleAgentEditsReopened(msg))

	case agentEditsLayerChangedMsg:
		return withAgentEditsTick(m.handleAgentEditsLayerChanged(msg))

	case sessionWaitExpiredMsg:
		// The waiting icon is still, so no tick redraws the label once the
		// grace passes without a new wait: redraw it then.
		return m.dropExpiredWait(msg.reply), tea.Tick(agentEditWaitGrace, func(time.Time) tea.Msg { return agentEditsWaitGraceMsg{} })

	case agentEditsWaitGraceMsg:
		return m, nil
	case inspectConnectionsTickMsg:
		m.inspectConnectionsTicking = false // Update re-arms it while still needed
		return m, nil                       // redraw only

	case agentEditsSeenMsg:
		return withAgentEditsTick(m.handleAgentEditsSeen(msg))

	case agentEditsFinishedListMsg:
		return m.handleAgentEditsFinishedList(msg)

	case agentEditsReportedMsg:
		return m.handleAgentEditsReported(msg)

	case agentEditReviewPreparedMsg:
		return withThreadNotes(m.handleAgentEditReviewPrepared(msg))

	case agentEditReviewRefreshedMsg:
		return withReviewMotionTick(withThreadNotes(m.handleAgentEditReviewRefreshed(msg)))

	case editThreadsSavedMsg:
		return withThreadsTick(m.handleEditThreadsSaved(msg))

	case agentEditsTickMsg:
		return m.handleAgentEditsTick()

	case grepBatchMsg:
		return m.handleGrepBatch(msg)

	case grepTickMsg:
		return m.handleGrepTick(msg)

	case grepResultsMsg:
		return m.handleGrepResults(msg)

	case highlightReadyMsg:
		return m.handleHighlightReady(msg)

	case highlightKickMsg:
		return m, nil // the Update hook starts the pending job

	case grepPreviewMsg:
		return m.handleGrepPreview(msg)

	case defPickPreviewMsg:
		return m.handleDefPickPreview(msg)

	case definitionMsg:
		return m.handleDefinition(msg)

	case referencesMsg:
		return m.handleReferences(msg)

	case completionMsg:
		return m.handleCompletion(msg)

	case tea.MouseMsg:
		m.lastInputAt = time.Now()
		if m.splash {
			return m, nil
		}
		return withReviewMotionTick(m.handleMouse(msg)) // a click may flip auto-drive

	case tea.PasteMsg:
		if m.splash {
			return m, nil
		}
		if m.sessionStepVisible() {
			m.notice = "session step is read-only — Enter next · Esc end session"
			return m, nil
		}
		return withReviewMotionTick(m.handlePaste(msg.Content)) // a paste may land a review search

	case tea.KeyPressMsg:
		m.lastInputAt = time.Now()
		k := msg.String()
		if m.isQuitChord(k) {
			return m.askToQuit()
		}
		if m.quitConfirm.open() {
			// Ahead of keybind capture too: the answer is not a new binding.
			return m.handleQuitConfirmKey(k)
		}
		if m.keybindPicker.capturing {
			// Ahead of every chord below, so any of them (quit included)
			// can be captured as a new binding.
			return m.captureKeybind(k)
		}
		if m.splash {
			// Any key skips the splash and is consumed — it must not leak
			// into the query bar as typed text.
			m.splash = false
			return m, nil
		}
		if m.topOverlay() == overlayStatusMessage {
			return m.handleStatusMessageKey(k)
		}
		m.notice = ""
		m.errText = ""

		// Overlays over a review can land in it (a Ctrl+P or grep pick
		// pauses auto-drive), which starts the switch's flash animation.
		switch m.topOverlay() {
		case overlayChoice:
			return withThreadsTick(withReviewMotionTick(m.handleChoiceKey(k)))
		case overlayMessage:
			if k == "enter" || k == "esc" {
				m.messageOverlay = ""
			}
			return m, nil
		case overlayFuzzy:
			return withReviewMotionTick(m.handleFuzzyKey(msg))
		case overlayDefinitionPicker:
			return withReviewMotionTick(m.handleDefPickKey(msg))
		case overlayGrep:
			return withReviewMotionTick(m.handleGrepKey(msg))
		case overlayOpCommands:
			return withReviewMotionTick(m.handleOpKey(msg))
		}
		// The list + detail views own every key: the project-wide chords would
		// open files or switch repos underneath them (review scopes its own
		// Ctrl+P / Ctrl+G to the reviewed files).
		switch m.mode {
		case modeReview:
			return withThreadsTick(withReviewMotionTick(m.handleReviewKey(msg)))
		case modeExternalHistory:
			return m.handleExternalHistoryKey(msg)
		}
		if action, bound := m.keys.ActionFor(k); bound && !m.inBarMode() {
			switch action {
			case keymap.RepoPicker:
				return m.openRepoPicker()
			case keymap.GotoFile:
				return m.openFuzzy()
			case keymap.Uncommitted:
				return m.openUncommitted()
			case keymap.Grep:
				return m.openGrep()
			case keymap.Inspect:
				return m.enterInspect()
			case keymap.OpMode:
				return m.openOpMode()
			case keymap.NextTab:
				return m.cycleTab(), nil
			}
		}

		switch m.mode {
		case modeQuery:
			return m.handleQueryKey(msg)
		case modeEdit:
			return m.handleEditKey(msg)
		case modeSearch:
			return m.handleSearchKey(msg)
		case modeCommand:
			return m.handleCommandKey(msg)
		case modeExec:
			return m.handleExecKey(msg)
		case modeSearchExec:
			return m.handleSearchExecKey(msg)
		case modeInspect:
			return m.handleInspectKey(msg)
		case modeDiff:
			return m.handleDiffKey(msg)
		case modeBlame:
			return m.handleBlameKey(msg)
		case modeConflict:
			return m.handleConflictKey(msg)
		case modeOpenAPI, modeGraphQL:
			return m.handlePreviewKey(msg)
		}
	}
	return m, nil
}

// handlePaste routes bracketed-paste text to whichever input has focus (v1
// delivered pastes as one multi-rune KeyRunes message; v2 sends tea.PasteMsg).
// Only the grep query and the edit buffer are multi-line — the single-line
// bars take the paste with newlines collapsed to spaces.
func (m Model) handlePaste(text string) (tea.Model, tea.Cmd) {
	switch m.topOverlay() {
	case overlayMessage, overlayStatusMessage, overlayDefinitionPicker, overlayChoice, overlayQuitConfirm:
		return m, nil
	case overlayFuzzy:
		m.fuzzyQuery += pasteLine(text)
		return m.refreshFuzzy(), nil
	case overlayGrep:
		return m.grepPaste(text)
	case overlayOpCommands:
		if m.opMode.stage == opStageArgs {
			m.opMode.args, m.opMode.argsCursor = input.InsertAtCursor(m.opMode.args, m.opMode.argsCursor, pasteLine(text))
		} else if m.opMode.stage == opStagePick {
			var query string
			query, m.opMode.queryCursor = input.InsertAtCursor(m.opMode.query, m.opMode.queryCursor, pasteLine(text))
			m = m.setOpQuery(query)
		}
		return m, nil
	}
	// modeDiff, modeBlame, and modeConflict have no case: all are read-only to
	// typing (conflict mode edits only through Enter on a marker), so pastes
	// are inert.
	switch m.mode {
	case modeQuery:
		m = m.adoptPreview()
		m.command, m.qCursor = input.InsertAtCursor(m.command, m.qCursor, pasteLine(text))
		m.inputSuggestIndex = 0
		m.keyboardSelectedCommand = ""
	case modeEdit:
		return m.editPaste(text)
	case modeSearch:
		m.searchInput += pasteLine(text)
		m = m.focusNearestMatch()
	case modeCommand:
		m.cmdInput, m.cmdCursor = input.InsertAtCursor(m.cmdInput, m.cmdCursor, pasteLine(text))
	case modeExec:
		m.execInput, m.execCursor = input.InsertAtCursor(m.execInput, m.execCursor, pasteLine(text))
		m = m.refreshExecSugs()
	case modeSearchExec:
		m.searchExecInput, m.searchExecCursor = input.InsertAtCursor(m.searchExecInput, m.searchExecCursor, pasteLine(text))
	case modeInspect:
		switch {
		case m.opTable.focused && m.opTable.editing:
			m = m.opEditPaste(text)
		case !m.opTable.focused:
			m.inspectInput, m.inspectCursor = input.InsertAtCursor(m.inspectInput, m.inspectCursor, pasteLine(text))
		}
	case modeOpenAPI, modeGraphQL:
		if m.preview.search.active {
			m = m.landPreviewSearch(m.preview.search.typed(pasteLine(text), m.previewMatchesFor, m.preview.position.row))
		}
	case modeReview:
		switch {
		case m.review.comment.open:
			m = m.pasteReviewComment(text)
		case m.review.search.active:
			m = m.landReviewSearch(m.review.search.typed(pasteLine(text), m.reviewMatchesFor, m.review.position.row))
		}
	}
	return m, nil
}

// keyText returns the printable text of a key press, or "" when the press is
// a chord rather than typing. Shift and the lock states count as typing —
// under the enhanced keyboard protocol Shift+d arrives as Text "D" with
// ModShift set, and CapsLock/NumLock report as modifiers too. Ctrl, Alt, and
// the other real chord modifiers do not produce text input.
func keyText(msg tea.KeyPressMsg) string {
	if msg.Mod&^(tea.ModShift|tea.ModCapsLock|tea.ModNumLock|tea.ModScrollLock) != 0 {
		return ""
	}
	return msg.Text
}

// pasteLine flattens pasted text for the single-line input bars: CR/CRLF
// normalize to \n, then newlines collapse to single spaces.
func pasteLine(text string) string {
	s := strings.ReplaceAll(text, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.ReplaceAll(s, "\n", " ")
}

func (m Model) quit() (tea.Model, tea.Cmd) {
	m = m.closeOpMode()       // a running op-command must not outlive the editor
	m = m.recordCursor()      // persist the active file's cursor for next launch
	m = m.stashDraftIfDirty() // unsaved edits survive a relaunch
	m.saveSession()
	// Quitting the editor quits a live review too: it is saved and its agent
	// hears it is over.
	var saveReview tea.Cmd
	if m.reviewSessionRunning() {
		m, saveReview = m.quitReviewSession()
	}
	// The LSP shutdown handshake runs on the cmd goroutine (bounded inside
	// ShutdownAll), not in the key handler — a wedged server must not be able
	// to freeze the UI on its way out.
	return m, func() tea.Msg {
		if saveReview != nil {
			saveReview()
		}
		m.lsp.ShutdownAll()
		return tea.QuitMsg{}
	}
}

// saveSession records the current root's position (last file, confirmed tree
// path) and the Ctrl+W selection in the workspace-level session. Other repos'
// remembered positions are carried over, hence the read-modify-write.
func (m Model) saveSession() {
	sess, _ := m.workspaceDB.LoadSession()
	sess.Expanded, sess.TreeIndex = nil, 0 // legacy fields, no longer written
	sess.WorkspaceRepo = ""
	if !m.workspaceIsRepo {
		sess.WorkspaceRepo = m.activeRepo
	}
	if m.activeRepo == "" {
		sess.LastFile, sess.Command = m.openRel, m.selectedCommand
	} else {
		if sess.Repos == nil {
			sess.Repos = map[string]store.RepoSession{}
		}
		sess.Repos[m.activeRepo] = store.RepoSession{LastFile: m.openRel, Command: m.selectedCommand}
	}
	_ = m.workspaceDB.SaveSession(sess)
}

// applyWorkspaceRepos stores a freshly scanned nested-repo list and, rooted at
// the workspace, starts the git-status poll the first time any repo is found.
// If the repo the editor is rooted at has vanished, it switches back to the
// workspace.
func (m Model) applyWorkspaceRepos(repos []string) (Model, tea.Cmd) {
	if m.workspaceIsRepo {
		return m, nil
	}
	m.workspaceRepos = repos
	m.workspaceReposScanned = true
	var cmds []tea.Cmd
	if m.activeRepo != "" && !slices.Contains(repos, m.activeRepo) {
		gone := m.activeRepo
		var switchCmd tea.Cmd
		m, switchCmd = m.switchRoot("")
		m.notice = "repo " + gone + " is gone — back to the workspace"
		cmds = append(cmds, switchCmd)
	}
	m = m.refreshFuzzyCandidates()
	if m.activeRepo != "" || len(repos) == 0 {
		// Inside a repo, git status covers that repo alone and is already armed.
		return m, tea.Batch(cmds...)
	}
	if !m.gitPollArmed {
		m.gitPollArmed = true
		cmds = append(cmds, gitStatusTick())
	}
	if !m.gitStatusRunning {
		var refresh tea.Cmd
		m, refresh = m.maybeGitRefresh()
		cmds = append(cmds, refresh)
	}
	return m, tea.Batch(cmds...)
}

// pathUnderRepo reports whether a root-relative path (file or directory,
// optional trailing slash) sits at or inside repo. An empty repo matches
// everything.
func pathUnderRepo(path, repo string) bool {
	if repo == "" {
		return true
	}
	path = strings.TrimSuffix(strings.Trim(filepath.ToSlash(path), "/"), "/")
	return path == repo || strings.HasPrefix(path, repo+"/")
}

// gitScopeFor resolves where to run a git command for a root-relative path.
// When the current root is a repo (the opened directory is one, or Ctrl+W
// rooted the editor at a nested repo) that is the root and the path is
// unchanged. Rooted at a workspace, it picks the deepest nested repo that
// contains the path (so libs/core/nested beats libs/core) and returns that
// repo's folder plus the path relative to it — git resolves `show rev:path`
// and `blame -- path` against the repo it runs in, not the workspace.
//
// ok is false when no known repo contains the path. loading is true when the
// nested-repo scan has not finished, so callers can say "still loading"
// instead of "not a git repository". The lookup reads only the in-memory repo
// list, never the disk, so it is safe on the UI goroutine.
func (m Model) gitScopeFor(rel string) (root, repoRel string, ok, loading bool) {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if m.gitRepo {
		return m.root, rel, true, false
	}
	if rel == "" {
		return "", "", false, false
	}
	if !m.workspaceReposScanned {
		return "", "", false, true
	}
	best := ""
	for _, repo := range m.workspaceRepos {
		if len(repo) > len(best) && pathUnderRepo(rel, repo) {
			best = repo
		}
	}
	if best == "" {
		return "", "", false, false
	}
	return filepath.Join(m.root, filepath.FromSlash(best)), strings.TrimPrefix(rel, best+"/"), true, false
}

// gitScopeError is the status message for a path gitScopeFor could not place.
func gitScopeError(loading bool) string {
	if loading {
		return "git repos still loading"
	}
	return "file is not in a git repository"
}

// repoRelativePath maps a workspace-relative path to the path git would use in
// its repo, falling back to rel when the file is not in any known repo.
func (m Model) repoRelativePath(rel string) string {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if _, repoRel, ok, _ := m.gitScopeFor(rel); ok {
		return repoRel
	}
	return rel
}

// frameCache memoizes per-message derived state. Update bumps seq once per
// inbound message, so entries computed for one Update+View cycle (the key
// handler, the sidebar renderer, and the query popup each call treeEntries)
// are shared within the cycle and recomputed on the next message — freshness
// is identical to the uncached walk. Shared by all Model copies (pointer);
// Update and View run on the program goroutine, so no locking is needed.
type frameCache struct {
	// The sidebar tree memo, kept until its inputs change: the driving path
	// (treeKey), or anything invalidateTreeEntries is called for. Disk
	// changes nothing reports are picked up within treeEntriesMaxAge.
	treeOk      bool
	treeKey     string
	treeBuiltAt time.Time
	treeBuilds  int // bumped on every rebuild: the suggestion memo keys on it
	entries     []filetree.FileTreeEntry

	// Query-bar suggestion memo (keyed by the typed bar text, the tree build
	// and the corpus): the fuzzy filter over the whole corpus is the dominant
	// per-keystroke cost in home mode, and the key handler and View must not
	// both pay it.
	sugOk         bool
	sugKey        string
	sugTreeBuild  int
	sugCorpusAt   time.Time
	sugCorpusSize int
	suggestions   []filetree.InputSuggestion

	// Sidebar highlighted-row index memo, keyed by the tree build and the
	// command driving the highlight, avoiding a per-frame linear scan over all
	// visible file-tree entries.
	hlIndexOk        bool
	hlIndexTreeBuild int
	hlIndexCommand   string
	hlIndex          int

	// Wrapped thread conversation lines memo, avoiding per-frame ansi.Wordwrap
	// + lipgloss rendering during thinking-spinner ticks.
	convOk         bool
	convThreadID   string
	convWidth      int
	convStyleEpoch int
	convCodeCount  int
	convSelected   string
	convMsgCount   int
	convLastMsgLen int
	convLastMsgAt  int64
	convCanJump    bool
	convLines      []string
	convLinkRows   map[int]bool
}

// treeEntriesMaxAge bounds how stale the sidebar memo may get when no event
// says the tree changed (another process writing files in a non-git root).
const treeEntriesMaxAge = time.Second

// invalidateTreeEntries drops the tree memo. Called when an input of the
// tree changes: the root, the corpus or .gitignore, the git dirty set, focus
// regained, or the user's own :touch/:mkdir/:rm. The suggestion memo keys on
// treeBuilds, which the rebuild bumps only when the rows changed.
func (m Model) invalidateTreeEntries() {
	if m.frames != nil {
		m.frames.treeOk = false
	}
}

// treeEntries builds the sidebar: expansion is a pure function of the path
// driving the sidebar (typed input, else the confirmed selection). The walk
// (a stat per expanded directory plus gitignore matching per child) is
// memoized via frameCache, keyed by the deepest expanded directory, so
// typing a file name inside an open directory reuses the rows.
func (m Model) treeEntries() []filetree.FileTreeEntry {
	key := filetree.ExpandedDirectoryKey(m.sidebarCommand())
	f := m.frames
	if f != nil && f.treeOk && f.treeKey == key && time.Since(f.treeBuiltAt) < treeEntriesMaxAge {
		return f.entries
	}
	if m.onlyFile != "" {
		// Single-file mode: the tree is that file alone.
		entries := filetree.BuildPathTreeEntries([]string{m.onlyFile}, nil)
		f.remember(key, entries)
		return entries
	}
	entries := filetree.BuildFileTreeEntries(
		m.root,
		filetree.BuildExpandedDirectoryPaths(key+"/"),
		m.cfg.Tree.Ignore,
		m.gitignore,
		m.gitDirty,
	)
	f.remember(key, entries)
	return entries
}

func (f *frameCache) remember(key string, entries []filetree.FileTreeEntry) {
	if f == nil {
		return
	}
	// A rebuild that found the same rows (the max-age refresh, a git poll)
	// keeps the build count, so the suggestion memo keyed on it survives.
	if f.entries == nil || !slices.Equal(f.entries, entries) {
		f.treeBuilds++
	}
	f.treeOk, f.treeKey, f.treeBuiltAt, f.entries = true, key, time.Now(), entries
}

// sidebarCommand is the path that drives directory EXPANSION.
func (m Model) sidebarCommand() string {
	if p := m.fuzzySelectedPath(); p != "" {
		return p
	}
	typed := m.command
	// A pending inline command ("lib/util.ts :rm") still targets its path:
	// strip the suffix so the sidebar keeps highlighting the target instead
	// of falling back to an ancestor directory.
	if base, ok := inlineFsPathPrefix(strings.TrimSpace(typed)); ok {
		typed = base
	}
	typed, _ = splitLineAnchor(typed)
	return filetree.ResolveSidebarCommand(typed, m.selectedCommand)
}

// highlightedSidebarCommand is the path that drives the sidebar HIGHLIGHT:
// the open finder owns the sidebar, then keyboard/popup navigation, then
// the typed path.
func (m Model) highlightedSidebarCommand() string {
	if p := m.fuzzySelectedPath(); p != "" {
		return p
	}
	if m.keyboardSelectedCommand != "" {
		return m.keyboardSelectedCommand
	}
	return m.sidebarCommand()
}

func (m Model) highlightedEntryIndex(entries []filetree.FileTreeEntry) int {
	command := m.highlightedSidebarCommand()
	f := m.frames
	if f != nil && f.treeOk && len(entries) == len(f.entries) &&
		(len(entries) == 0 || &entries[0] == &f.entries[0]) {
		if f.hlIndexOk && f.hlIndexTreeBuild == f.treeBuilds && f.hlIndexCommand == command {
			return f.hlIndex
		}
		index := filetree.ResolveHighlightedEntry(entries, command)
		f.hlIndexOk = true
		f.hlIndexTreeBuild = f.treeBuilds
		f.hlIndexCommand = command
		f.hlIndex = index
		return index
	}
	return filetree.ResolveHighlightedEntry(entries, command)
}

// openFileAt loads a root-relative path straight into an edit session.
func (m Model) openFileAt(rel string) Model {
	f, ok := filetree.ReadViewFile(m.root, rel)
	if !ok {
		m.errText = "cannot open " + rel
		return m
	}
	// Stat-first (like openJumpFile): a missing target errors cleanly instead
	// of opening an error buffer — and must never become a tab.
	if _, err := os.Stat(f.Path); err != nil {
		m.errText = "cannot open " + rel
		return m
	}
	if f.Binary {
		m.messageOverlay = f.FileName + " looks like a binary file."
		return m
	}
	return m.showOpenedFile(rel, f)
}

// openNewFileAt opens rel — a path that does not exist yet — as an empty
// buffer, like vim: the save path creates the file on the first Ctrl+S. A
// stashed draft (the user switched away before saving) is restored by
// showOpenedFile. The path is jailed like every other open.
func (m Model) openNewFileAt(rel string) Model {
	if !filetree.IsContained(m.root, rel) {
		m.errText = "cannot open " + rel
		return m
	}
	m = m.showOpenedFile(rel, filetree.OpenViewFile{
		FileName: path.Base(rel),
		Path:     filepath.Join(m.root, filepath.FromSlash(rel)),
	})
	m.notice = "new file — saved on first " + m.keys.Label(keymap.Save)
	return m
}

// showOpenedFile puts a loaded file in front of the user: the buffer being
// left is stashed, the new one gets an edit session, its draft, a tab, and
// its remembered cursor. Shared by openFileAt and openNewFileAt.
func (m Model) showOpenedFile(rel string, f filetree.OpenViewFile) Model {
	return m.showFile(rel, f, nil)
}

// jumpLanding is where a jump (openJumpFile) puts the cursor and scroll of
// the file it opens, instead of the file's remembered cursor.
type jumpLanding struct {
	cy, cx, scrollY int
}

// showFile is showOpenedFile for both kinds of open: a deliberate one
// (landing nil) starts a fresh jump trail and restores the remembered
// cursor; a jump keeps the trail and lands where it says.
func (m Model) showFile(rel string, f filetree.OpenViewFile, landing *jumpLanding) Model {
	m = m.rememberCursor()    // remember where we were; addTab below persists tabs once
	m = m.stashDraftIfDirty() // the old buffer's unsaved edits become a draft
	if m.openFile != nil && m.openFile.Path != f.Path {
		if client, ok := m.lsp.ClientFor(m.openFile.Path); ok {
			client.DidClose(m.openFile.Path)
		}
	}
	m = m.sigUnpin() // the pin belongs to the buffer being left
	if rel != m.lineNote.rel && m.lineNote.session == "" {
		m = m.dismissLineNote()
	}
	m.openFile = &f
	m.openRel = rel
	m.fileScrollX, m.fileScrollY = 0, 0
	m.selectedCommand = rel // sidebar keeps tracking the open file
	if landing == nil {
		m.jumpStack = nil // a deliberate open starts a fresh navigation trail
	}
	m = m.clearDiffState()     // and ends any diff review of the file being left
	m = m.clearConflictState() // likewise any conflict-solving session
	m = m.clearPreviewState()  // and any OpenAPI/GraphQL preview
	_ = m.db.TouchOpened(store.OpenedFile{Path: rel, LastOpenedAt: time.Now().UnixMilli()})
	if client, ok := m.lsp.ClientFor(f.Path); ok {
		client.DidOpen(f.Path, f.Content)
	}
	m.mode = modeEdit
	m = m.initEditSession(f.Content, false) // DidOpen just sent this content
	// Reuse the LF-normalized string newEditorAtRevision already built so
	// undo/redo, draft restore, and :revert can compare directly without
	// re-scanning or re-allocating on large files.
	m.openFile.Content = m.edit.contentJoined()
	if d, ok := m.db.LoadDraft(rel); ok {
		m = m.restoreDraftState(d)
	}
	m = m.addTab(rel)
	switch p, remembered := m.cursorMem[rel]; {
	case landing != nil:
		m.edit.cy, m.edit.cx = landing.cy, landing.cx
		m.edit.clampCursor()
		m.fileScrollY = landing.scrollY
	case remembered:
		// Restore the remembered cursor and anchor its line ~30% from the top.
		m.edit.cy = input.Clamp(p.Cy, 0, len(m.edit.lines)-1)
		m.edit.cx = p.Cx
		m.edit.clampCursor()
		m = m.anchorCursorLine()
	}
	m = m.refreshFileHighlights()
	if notice := m.stagedFileNotice(); notice != "" || m.notice == m.agentEdits.openNotice {
		m.notice, m.agentEdits.openNotice = notice, notice
	}
	return m
}

// refreshFileHighlights rebuilds the line and highlight caches from the
// current buffer (edit mode) or the opened file. Whole-buffer tokenization —
// chroma is stateful across lines — so this runs at file events (open, save,
// Esc, undo), never per keystroke. A cached result lands at once, a small
// file is tokenized here, and a larger one by the background job
// (highlight_async.go), keeping meanwhile only rows that still spell their
// line.
func (m Model) refreshFileHighlights() Model {
	if m.openFile == nil {
		m.fileLines, m.hlLines, m.hlRowsPending = nil, nil, false
		m.hlPath, m.hlHash = "", "" // a later reopen must not skip on the stale key
		return m.cancelHighlightRequest()
	}
	content := m.openFile.Content
	tracksBuffer := m.highlightTracksBuffer()
	var hash string
	if tracksBuffer {
		content, hash = m.edit.contentHashed()
	} else {
		hash = store.ContentHash(content)
	}
	key := m.highlightKeyFor(hash)
	// Identical content already highlighted (save right after a flushed burst,
	// Esc with no edits, undo back to a rendered state), or on its way: skip
	// the whole-buffer re-tokenize.
	if m.hlPath == m.openRel && m.hlHash == hash && (!m.hlRowsPending || m.highlightPendingFor(key)) {
		return m
	}
	previousRows, sameFile := m.hlLines, m.hlPath == m.openRel
	if tracksBuffer {
		m.fileLines = slices.Clone(m.edit.lines)
	} else {
		m.fileLines = view.NormalizeLines(content)
	}
	m.hlHash = hash
	m.hlPath = m.openRel
	if kb := m.cfg.Editor.MaxHighlightKB; kb > 0 && len(content) > kb*1024 {
		m.hlLines, m.hlRowsPending = nil, false // too big: render plain
		return m.cancelHighlightRequest()
	}
	if rows, ok := m.highlightResults.get(key); ok {
		m.hlLines, m.hlRowsPending = rows, false
		return m.cancelHighlightRequest()
	}
	if len(content) <= synchronousHighlightLimitBytes {
		rows := tokenizeHighlights(m.openFile.FileName, content)
		m.highlightResults.put(key, rows, len(content))
		m.hlLines, m.hlRowsPending = rows, false
		return m.cancelHighlightRequest()
	}
	lines := m.fileLines
	if tracksBuffer {
		lines = m.edit.lines
	}
	if sameFile {
		m.hlLines = carriedHighlightRows(previousRows, lines)
	} else {
		// Another file's rows could spell a line ("}") in the wrong colors.
		m.hlLines = make([][]view.HighlightSegment, len(lines))
	}
	m.hlRowsPending = true
	viewportHeight := max(m.contentHeight(), 60)
	viewportTop := input.Clamp(m.fileScrollY, 0, max(0, len(lines)-viewportHeight))
	if tracksBuffer {
		viewportTop = fileViewportTop(m.edit.cy, m.fileScrollY, viewportHeight, len(lines))
	}
	return m.requestHighlight(key, content, viewportTop+viewportHeight)
}

// invalidateHighlightCaches recomputes or clears every cached highlight
// segment after a syntax.SetStyle switch, so the new colors show immediately.
// segStyles (render.go) needs no reset — it is keyed by color hex — and the
// syntax package's entry cache is reset by SetStyle itself.
func (m Model) invalidateHighlightCaches() Model {
	m.highlightStyleEpoch++
	m.highlightResults.clear()
	m.highlightSearchDue = nil
	m.hlHash = "" // content is unchanged but its colors are not: force the rescan
	m = m.refreshFileHighlights()
	if m.searchHl != nil && m.openFile != nil { // frozen at enterSearch
		m = m.withSearchHighlights(m.searchContent, m.searchContentHash, m.searchHl)
	}
	m.grep.hlRel, m.grep.hl = "", nil // refreshGrepPreview recomputes on next selection
	m.defPickPrevRel, m.defPickPrevLines, m.defPickPrevHl = "", nil, nil
	m.outsideEdits.renderCache.clear()
	return m
}

// hlMarkLine invalidates one cached highlight row (renders plain until the
// next full rescan).
func (m Model) hlMarkLine(i int) Model {
	if i >= 0 && i < len(m.hlLines) {
		m.hlLines[i] = nil
		m.hlRowsPending = true
	}
	return m
}

// hlInsertLine splices a plain row at i so cached rows below a new line keep
// their indices until the next full rescan.
func (m Model) hlInsertLine(i int) Model {
	return m.hlInsertLines(i, 1)
}

// hlInsertLines splices n plain rows at i in one pass (bulk paste).
func (m Model) hlInsertLines(i, n int) Model {
	if m.hlLines == nil || i < 0 || i > len(m.hlLines) || n < 1 {
		return m
	}
	m.hlLines = slices.Insert(m.hlLines, i, make([][]view.HighlightSegment, n)...)
	m.hlRowsPending = true
	return m
}

// hlRemoveLine drops row i after a line join.
func (m Model) hlRemoveLine(i int) Model {
	return m.hlRemoveLines(i, 1)
}

// hlRemoveLines drops n rows from i in one pass (a multi-line selection
// delete).
func (m Model) hlRemoveLines(i, n int) Model {
	if m.hlLines == nil || i < 0 || i >= len(m.hlLines) || n < 1 {
		return m
	}
	m.hlLines = slices.Delete(m.hlLines, i, min(i+n, len(m.hlLines)))
	return m
}
