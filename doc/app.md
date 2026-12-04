# internal/app

## Introduction

`internal/app` is the editor itself: one Bubble Tea model that owns the whole terminal UI. `cmd/ntee` builds a `Model` with `app.New(...)` and hands it to a Bubble Tea program; from then on everything the user sees and types flows through this package. The package deliberately holds no file-format, git, or LSP logic of its own — it orchestrates the sibling packages (`filetree` for jailed file access, `store` for persistence, `lsp` for language servers, `gitcmd` for git spawns, `syntax`/`view` for highlighting and search primitives) and turns their answers into a lipgloss-rendered screen.

Three design rules shape almost every function here:

- **The Model is a value.** Handlers receive a `Model` copy, mutate the copy, and return it. There is no shared mutable model — except for a few caches that deliberately ride behind pointer fields (`searchMC`/`previewMC`/`reviewMC` match caches, the `frames` frame cache, `grepPreviewRC`) so every copy shares the same memo. That's safe because Update and View both run on the program goroutine.
- **Anything slow runs as a `tea.Cmd`.** Git status polls, diff/blame computation, corpus walks, grep scans, LSP lookups, document rendering — all run off the UI goroutine and come back as messages. Every async family carries a generation counter (`diffGen`, `blameGen`, `grep.gen`/`grep.searchGen`, `preview.gen`, `review.gen`, `externalHistoryGen`) plus usually the file's rel path; the handler drops any result whose generation or file no longer matches, so a user who Esc'd or switched files never sees a stale answer land.
- **Modes are read-only by closed key switches.** Diff review, blame, conflict solving, the document previews, and review mode are made read-only not by guards on every edit path but by their key handlers only listing the keys they accept — anything unlisted falls through inert, so typing simply cannot reach the buffer.

## Architecture

**The Model.** One large struct (`app.go`) holding: config, the store backend, the LSP registry, and the project root; the open file and its edit session (`editor`); the tab list and per-file drafts; per-feature state blocks for search, diff, blame, conflict, preview, grep, fuzzy finder, completion, and the inspection dashboard; and the caches (highlight lines, corpus, match/frame caches). Comments in the struct are the best field-level reference — this document stays at the function level.

**Modes.** A `mode` enum drives dispatch:

| mode | what it is |
|---|---|
| `modeQuery` | the home screen: a path/fuzzy input bar driving the sidebar file tree |
| `modeEdit` | the text editor over the open file |
| `modeSearch` | in-file search over a frozen content snapshot |
| `modeCommand` | the bottom `:` command bar |
| `modeExec` | the `@exec >` editor-command bar (Ctrl+E from edit) |
| `modeSearchExec` | the replace bar layered on search (Ctrl+E from search) |
| `modeInspect` | the Ctrl+T inspection dashboard (store stats, LSP control, theme, op-commands table, keybinds, code style, external messages, agent edits) |
| `modeDiff` | read-only git-diff review of the buffer (`git diff` in @exec) |
| `modeConflict` | interactive merge-conflict resolution over the live buffer (`git scf`) |
| `modeOpenAPI` / `modeGraphQL` | read-only rendered document previews (`openapi` / `graphql`) |
| `modeBlame` | read-only git-blame annotation (`git blame`) |
| `modeReview` | read-only multi-file change review (an external `review` request) |
| `modeExternalHistory` | the saved external-message history (Ctrl+T › external › history) |

**The Update/View loop.** `Update` restarts a paused git-status poll on a key, mouse or focus event, then hands every message to `updateMessage`, and afterwards arms the ntee-db pane's refresh when it needs one (`withInspectConnectionsTick`). `updateMessage` handles non-key messages (window size, LSP diagnostics, async results, git status ticks, mouse, paste). For key presses it peels overlays in priority order — Ctrl+C (always quit), a pending keybind capture (so the capture can take any chord, quit included), the bound quit key, splash, the choice overlay (`:rm` confirm, external-request confirm), message overlay, fuzzy finder, definition picker, grep, the Ctrl+R op overlay — then the two list + detail views (review, message history), which own every key so the project-wide chords can't open files underneath them, then the global action chords (Ctrl+W/P/U/G/T/R, Shift+Tab, all suppressed while a text bar has focus via `inBarMode`), and finally dispatches on `m.mode` to the per-mode handler.

**Keys are bound, not hardcoded.** Every rebindable chord is matched through `m.keys` (an `internal/keymap.Keymap` resolved in `New` from `cfg.Keybinds`, with any warnings appended to the startup notice): `m.keys.ActionFor(k)` / `m.keys.Matches(action, k)` instead of `k == "ctrl+p"`. Key names in this document are the defaults. Navigation and text primitives (arrows, Enter, Esc, Tab, Backspace) and overlay-local chords (the multi-line inputs' Ctrl+J / Shift+Enter newline, the op inputs' Ctrl+A/Ctrl+E, the op table's Ctrl+S) stay fixed. Status-bar hints and notices that name a chord read it from the keymap too (`actionHints` in render.go). `View` (render.go) assembles header + sidebar pane + main pane + status rows, choosing the main body by the same overlay-then-mode priority.

**How async results land.** Each worker Cmd captures everything it needs by value (including a copy of the buffer lines where relevant), does its work, and returns a message tagged with `gen` and usually `rel`. The `handleXReady` handler compares `gen` against the Model's current counter, `rel` against the open file, and often the mode too; a mismatch means the result is stale and it is silently dropped. Generations stay monotonic across state clears precisely so in-flight results remain identifiable.

**How the files divide the work.** `app.go` is the hub: Model, `New`/`Init`/`Update`, corpus and git-status upkeep, file opening, highlight caches. `edit.go` is the pure editor struct; `keys_edit.go` its key handler; `history.go`/`drafts.go`/`tabs.go` the undo/draft/tab machinery. Each extra mode gets a `*_mode.go` (state + async compute), a `keys_*.go` (key handler), and usually a `render_*.go`. `render.go` holds View, the shared line renderers, and the whole color palette. `sidebarlist.go` is the one left-pane list: each mode supplies rows, and that file windows, paints, and hit-tests them. The read-only views share their moving parts instead of each carrying a copy — see *Shared read-only view building blocks* below. `jump.go` and `complete.go` are the LSP consumers; `keys_grep.go` and parts of `keys_command.go` are the overlays; `mouse.go` maps clicks and drags back through the same layout math the renderers use; `text_selection.go` is the one selection model edit and review share.

## Functions

### Query bar & sidebar

#### app.go (core & corpus)

- `New` constructs the Model: resolves the keymap (bad `keybinds:` entries become startup-notice warnings and keep their defaults), wires the store, LSP registry, and clipboard, picks the root to start in (the opened directory, or the Ctrl+W repo it was last rooted at if that repo still has a `.git`), and hands off to `enterRoot`. A cold cache shows the splash and lets `Init` build the index in the background.
- **Roots.** `workspaceRoot`/`workspaceDB` are the opened directory and its store; `root`/`db` are the *current* root — the workspace, or the nested repo Ctrl+W selected (`activeRepo`). Every root-relative feature (tree, query bar, Ctrl+P/U/G, git status, diff/blame, save, `:mkdir/:touch/:rm`) reads `root`/`db` and so needs no per-feature scoping: rooted at a repo, the editor behaves as if that repo had been opened directly. `db` is `store.Scoped(workspaceDB, activeRepo)`, so file records stay keyed by workspace path. `workspaceIsRepo` covers what is fixed by the opened directory (Ctrl+W's refusal, the nested-repo scan).
- `enterRoot` points `root`/`db`/`gitRepo` at `activeRepo`, resets all root-relative state, and restores that root's tabs, open file, and tree position (`rootSessionPosition`) plus its warm search index — only store reads and one `.gitignore`, no walk. `leaveRoot` persists the current root first: cursor, tabs, position, unsaved edits stashed as a draft, and every buffer-bound view (completion, diff, blame, conflict, preview, jump trail) ended. `switchRoot` (the Ctrl+W choice) runs leave → `rootGen++` → enter, then fires the index load/rebuild and git refresh in the background. The `rootGen` bump is what drops a corpus walk or git status still in flight for the old root — both messages carry the generation they ran for.
- `saveSession` read-modify-writes the workspace-level session: the Ctrl+W selection, plus the current root's last file and tree path (the workspace's own in `LastFile`/`Command`, a repo's in `Repos[repo]`), so every root keeps its own position.
- `applyWorkspaceRepos` takes a nested-repo scan (always run over `workspaceRoot`: inside the corpus walk when rooted at the workspace, via `scanWorkspaceReposCmd` otherwise). Rooted at the workspace it starts the git poll on the first repo found; if the repo the editor is rooted at has vanished from the scan, it switches back to the workspace with a notice.
- `Init` fires the startup Cmds: the corpus build (cold) or a background signature re-validation of the adopted index (warm), the splash ticker, — when the root is a git repo — the first status refresh plus the poll loop, and the nested-repo scan when the corpus walk won't run it (a warm start, or a start rooted inside a repo).
- `Update` is the dispatcher described above; `View`/`render` live in render.go.
- `ensureCorpus` keeps the file index fresh without ever walking on the UI goroutine: a cold cache or one older than the 2s TTL fires `rebuildCorpusCmd` in the background, and callers simply use whatever corpus is currently resident. This is the pattern that stopped large repos from lagging per keystroke. Caller contract: the returned Cmd must always reach the runtime — it marks the rebuild in flight (`corpusRebuilding`), and dropping it latches the flag and freezes the index for the rest of the session. Callers: the query-bar handler, the finder/grep openers, the `gitStatusMsg` handler when the dirty set changed, and `FocusMsg`.
- `rebuildCorpusCmd` does the actual walk off-goroutine (reloading `.gitignore` so external edits to it re-filter) and delivers a `corpusMsg`; the `Update` handler swaps it in and persists it so the next launch warm-starts. `validateCorpusCmd`/`signatureValidFor` are the warm-start check: an O(#dirs) stat sweep over the saved directory-mtime map, rebuilding only on a mismatch.
- `maybeGitRefresh` is the single gate for spawning `git status` — no-op outside a repo or while one is in flight, so Ctrl+S, `:refresh`, and the 3s poller can't stack child processes. `refreshGitStatusCmd` runs the spawn; the `gitStatusTickMsg` branch of Update pauses polling when the editor is idle (60s without input) or unfocused: the tick stops re-arming (`gitPollPaused`), so an idle editor does not wake and redraw every 3s, and `Update` re-arms it on the next key, mouse or focus event.
- `treeEntries` builds the sidebar entries — a stat per expanded directory plus gitignore matching — memoized through the shared `frameCache` until one of its inputs changes, so keystrokes, ticks and wheel events that change nothing in the tree reuse one walk. The memo is keyed by the driving path (`sidebarCommand`); `invalidateTreeEntries` drops it (and the suggestion memo) whenever another input changes: the root (`enterRoot`), a landed corpus or `.gitignore`, a changed git dirty set, focus regained, a save, `maybeGitRefresh` (called after writes and by the poll), and `:touch`/`:mkdir`/`:rm`. Changes nothing reports (another process writing in a non-git root) show within `treeEntriesMaxAge` (1 s). `fileTreeSidebarList` builds its rows lazily (`rowAt`), so a frame formats only the visible ones.
- `sidebarCommand` and `highlightedSidebarCommand` encode the query bar's three-way state split: the confirmed selection drives directory *expansion*, keyboard/popup navigation drives only the *highlight*, and an open fuzzy finder overrides both.
- `openFileAt` is the one deliberate-open path: stat-first (a missing file errors instead of becoming a tab), then `showOpenedFile` (`showFile` with no `jumpLanding`) does the rest — stashes the outgoing buffer as a draft, closes/opens LSP documents, clears any diff/conflict/preview state, starts a fresh edit session, restores a stashed draft and the remembered cursor, and lands in edit mode — saying so when the file has agent edits staged but not on disk (and clearing that notice on the next open of a file without).
- `openNewFileAt` opens a path that doesn't exist yet as an empty buffer through the same `showOpenedFile` (jailed like every open); the save path creates the file on the first Ctrl+S, like vim.
- `WithOnlyFile` (only_file.go) is single-file mode for `ntee <file>`: the sidebar tree (`filetree.BuildPathTreeEntries` over the one path), the search index behind Ctrl+P / Ctrl+G / Ctrl+U and the query popup all hold just that file. The index is set up front and `onlyFileCorpusCmd` keeps it so on rebuilds, so the folder is never walked and no nested-repo scan runs; Ctrl+W is refused. `cmd/ntee` also gives the file its own store (keyed by its path) so the folder's tabs and session never appear, and skips the external-message socket.
- `WithStartFile` is the `ntee <file>[#L<n>]` startup open: `openFileAtLine` for an existing file, `openNewFileAt` for a missing one. `SplitLineAnchor` exports the anchor parser so the command line reads `#L<n>` exactly like the query bar.
- `gitScopeFor` is the read counterpart for running git on a file: it returns the folder to run git in and the path relative to that repo. When the current root is a repo (opened directly, or rooted there by Ctrl+W) it returns the root and the unchanged path; rooted at a workspace it picks the deepest nested repo containing the file. An empty repo list that has not been scanned yet reports `loading` so callers can say "still loading" instead of "not a repository". It reads only the in-memory repo list, never the disk. `repoRelativePath` wraps it for the copy commands, and `gitScopeError` maps the failure to its status message.
- `refreshFileHighlights` rebuilds the line and syntax-highlight caches from the buffer (chroma is stateful across lines, so it's whole-buffer work — run at burst boundaries, never per keystroke); files over `MaxHighlightKB` render plain. It skips the whole rescan when the same file content is already highlighted, keyed by `hlPath` + a content hash (hash, not `edit.rev` — `newEditor` resets rev on reopen, so a rev compare could false-hit), so a save right after a flushed burst or an Esc with no edits costs nothing. `hlMarkLine`/`hlInsertLine`/`hlInsertLines`/`hlRemoveLine`/`hlRemoveLines` keep the per-line cache index-aligned between full rescans. `invalidateHighlightCaches` clears the content key first (same bytes, new colors) and recomputes everything after a theme switch.
- `handlePaste` routes bracketed-paste text to whichever input has focus, collapsing newlines for the single-line bars; the read-only modes take no paste at all.
- `quit` persists cursor, draft, and session, then shuts the language servers down inside the returned `tea.Cmd` (bounded in `ShutdownAll`) before yielding `tea.QuitMsg` — a wedged server must not freeze the UI on the way out.

*Plus small helpers: `versionTag`, `inBarMode`, `gitStatusTick`, `splashTick`, `truncatedNotice`, `keyText`, `pasteLine`, `saveSession`, `highlightedEntryIndex` — formatting, tick constructors, and thin lookups.*

- `topOverlay` (mouse.go) ranks the whole-pane overlays — choice, message, finder, definition picker, grep, op-commands — once, and keys, rendering, paste and the mouse (`overlayOpen`) all go by it, so the overlay on screen is always the one the keys reach.

#### matchcache.go

- `matchCache.get` memoizes `view.FindSearchMatches` per (content, query) — search mode re-derives the match list in the status line, the body, and every navigation key, so this turns 3–4 full-content regex scans per keystroke into one. Shared by pointer across Model copies.
- `matchCache.matchesByLine` / `matchCache.splitLines` memoize the render-side derivatives under the same keys: the per-line match buckets and the content split into lines. The search body (and the document previews) rebuilt both from scratch every frame — an O(file) split per render on a large buffer.
- `regexCache.multiline` does the same for one compiled regex (the grep overlay's preview would otherwise recompile per frame).

*Plus: `searchMatches` — the Model-level accessor over `searchMC`.*

#### keys_query.go

- `handleQueryKey` is the home-mode handler: typing edits the bar (expanding the tree), Shift+arrows walk the popup or sidebar highlight, plain arrows scroll the previewed file, Enter submits, Esc is layered — with the popup open it only dismisses it (`dismissQuerySuggestions`, dropping any popup navigation but keeping the typed text), otherwise it climbs to the parent directory with the popup kept hidden, so repeated Esc climbs one level per press. It calls `ensureCorpus` first so the fuzzy suggestions always have an index to read, then routes through `dispatchQueryKey` and batches the rebuild cmd with the branch's cmd at one return point — no branch can drop it (a dropped cmd used to latch `corpusRebuilding` and freeze the index). Suggestions are computed lazily — only the branches that read the popup pay for the corpus filter; typing branches leave it to View, which computes (and memoizes) the fresh one.
- `queryInputSuggestions` completes the typed bar text (exact/prefix over the visible tree, fuzzy over the full corpus). This is the dominant per-keystroke cost in home mode, so it's memoized through `frameCache`, keyed by the typed text, the tree build it ran over (`treeBuilds`) and the corpus (`corpusBuiltAt`, size) — the key handler and View share one filter pass instead of each running their own. It also gates on `suppressQuerySuggestions` (before the memo, so nothing suppressed is ever cached): a sidebar directory click or an Esc climb sets the bar text without being typing, and an Esc dismiss closes the popup outright, so in each case the popup stays hidden until the next keystroke edits the text and lifts the flag.
- `submitQuery` acts on Enter: inline fs commands first, then `:` commands, then the resolved target — a directory is confirmed (which is what drives expansion), a file opens straight into edit mode. A trailing GitHub-style line anchor (`scripts/build.sh#L8`, `#l8`, `#L8-L12`) is split off first and the file opens on that line via `openFileAtLine`; the popup (`queryInputSuggestions`) and the sidebar (`sidebarCommand`) match on the path part only, so the anchor never changes what is found.
- `parseInlineFs` recognizes the bar's filesystem commands (`<path> :mkdir <rel>`, `:touch`, `<path> :rm`), rejecting anything absolute or escaping the root; `inlineFsPathPrefix` lets the sidebar keep highlighting the target path while the command suffix is still being typed.
- `queryCreate` performs mkdir/touch and enters the result (a new file opens for editing). `armRemoveConfirm` opens the `:rm` confirmation modal — deletion is irreversible, so Enter alone never deletes. `queryRemove` deletes and then `dropRemovedPath` forgets every tab, draft, and cursor under the removed path (an open buffer over a deleted file would silently resurrect it on save, so the editor resets instead).
- `adoptPreview` promotes a navigated highlight into the editable text so the next keystroke continues from it — the glue between navigation and typing.

*Plus small helpers: `isInlineFsVerb`, `moveInputSuggestion`, `moveSidebarSelection`, `moveQueryToParentDirectory`, `dismissQuerySuggestions` — suggestion plumbing and highlight movement.*

### Editing & history

#### edit.go

The `editor` struct is a minimal multi-line buffer: `lines`, cursor, a `dirty` flag, and `rev` — a mutation counter every mutator must bump so the highlight cache knows when to rescan.

- `insert`, `newline`, `backspace`, `move` are the primitive mutations; typing over a selection replaces it because `insert` calls `deleteSelection` first. `insertLines` is the bulk multi-line splice paste uses — one `slices.Insert` regardless of line count, where per-line stitching was O(pasted × file lines).
- `contentJoined` joins the buffer at most once per `rev`, and `contentHashed` adds its hash, also memoized — burst boundaries need content+hash for dedupe, snapshot writes, and LSP sync, and without the memo each caller re-joined the whole file. Callers that need only the text (a completion sync, Ctrl+F, save) use `contentJoined` and never pay for the hash.
- The selection is the shared `textSelection` (text_selection.go) with the cursor as its moving end, so the two can never disagree. `expandSelection` is the progressive Ctrl+A: first press selects the word under a stable anchor, the next the whole line (which latches line-wise mode so Shift+↑/↓ can extend across lines via `extendLineSelection`); `selExpanding` marks a selection Ctrl+A made, so Ctrl+A after a mouse drag starts over from the cursor. `selectTo` is the drag's selection (mouse.go). `deleteSelection` handles a charwise span — one line or several: the head of the first line joins the tail of the last — and a line-wise selection (leaving one empty line) as one operation. `selectionText` is the exact selected text (`copy` in @exec); `selectedText` only a selection on the cursor line (the jump token).
- `wordRange`, `identifierAt`, `identifierCols` are the token finders shared with jump/complete: whitespace-word, identifier run, and nearest-identifier-columns respectively.

*Plus small helpers: `newEditor`, `content`, `line`, `lineText`, `clampCursor`, `cursorPosition`, `hasSelection`, `clearSelection`, `isEditSpace`, `identifierText`, `dedupeRanges` — accessors, clamps, and selection utilities.*

#### keys_edit.go

- `handleEditKey` is the edit-mode key handler. A file with staged agent edits is read-only (`stagedReadOnly`, agent_edits.go): keys that would change it are refused before anything else. The interesting choreography: the completion popup consumes its keys first; a bound action chord goes to `handleEditAction` (save, undo, redo, find, jump/back, expand selection, @exec); a visible session step takes every key first (Enter next, Backspace back, Esc end, moves pass through, edits are swallowed — external_session.go); Shift+↑/↓ scroll an external note too tall for its box, else extend a line selection; Esc peels state in order (an external note's box → signature pin → selection → the mode itself, where discarding unsaved edits deletes the draft and pushes a snapshot so one Ctrl+Z recovers the text); every buffer mutation marks its highlight line and sets `snapDirty`; and word boundaries (space, enter, cursor line change) call `flushBurst` so undo coalesces typing bursts.
- `saveEdit` (Ctrl+S and `:w`'s shared path) writes the buffer through `filetree.WriteViewFile`, pushes a "save" snapshot, deletes the now-obsolete draft, and notifies the language server.
- `pageEdit` pages with a one-line overlap, recomputing the viewport top from the cursor because `fileScrollY` goes stale during arrow navigation; `moveEditCursor` treats leaving a line as a burst boundary.
- A selection is acted on before the key: typing, Space, Tab, Enter and a paste replace it, Backspace and Delete only remove it (`editKeyReplacesSelection`). `deleteEditSelection` deletes it and drops the rows a multi-line delete removed from the highlight cache (`hlRemoveLines`), so `hlLines` stays row-aligned with the buffer.
- `editPaste` splits pasted text on newlines and splices the whole block in with one `insertLines` call (plus one bulk highlight-cache splice), as one undo step.

*Plus small helpers: `contentHeight`, `tabRows` — layout arithmetic.*

#### history.go

The undo timeline is a list of snapshot seqs plus a cursor; the content lives in the store, not the Model.

- `pushSnapshot` is the heart of undo: it dedupes against the current head by hash (a save right after a flushed burst upgrades the snapshot's kind instead of adding a no-op step), drops and deletes any orphaned redo branch, trims to `MaxSnapshots`, persists the new snapshot, and syncs the LSP. It runs on every burst boundary, so the hot path is hash-only — no store read — and the write itself goes to `store.AsyncWrites`' writer goroutine in the real editor.
- `flushBurst` checkpoints only when edits are pending; this is what makes one snapshot cover a whole typing burst.
- `undo`/`redo` move the cursor along the timeline and `loadSnapshot` swaps the buffer to that content, keeping (clamped) cursor position and forcing a highlight rescan.
- `beginEditSession` resets the timeline for a fresh open and records the on-disk baseline. `startEditSession(content, false)` is the same for `showFile`, which just sent the content with `DidOpen`, so the baseline checkpoint skips a second full-text `DidChange`.

*Plus: `nextSeqAfter` — a strictly-increasing millisecond seq.*

#### drafts.go

- `stashDraftIfDirty` persists an unsaved buffer (content, cursor, and up to 15 recent undo steps) before any switch-away or quit — the reason tab switching and jumping never lose work.
- `restoreDraft` rebuilds that state on reopen: draft steps stack on top of the disk baseline so undo can walk back down to the on-disk content; if the disk caught up with the draft (saved elsewhere) it self-heals by deleting it.

#### tabs.go

Every opened file becomes a tab; the list, active index, and per-tab cursors persist on every mutation.

- `activateTab` opens the i-th tab through `openFileAt` (so stash/restore happen for free) and lazily drops tabs whose files have vanished — except a never-saved new file that still has a stashed draft, which reopens through `openNewFileAt` so its work isn't lost. It serves Shift+Tab cycling, the `tab <name>` command, and tab-strip clicks alike.
- `closeTabsSide` implements `tab cl`/`cr`: closes the clean tabs on one side, but unsaved tabs refuse to close and stay red.
- `tabDirty` decides the red rendering: the active tab from the live buffer's dirty flag, inactive ones from having a stashed draft.

*Plus small helpers: `addTab`, `persistTabs`, `recordCursor`, `cycleTab`, `findTab`, `tabCommand` — list management and the name→index resolver.*

### Search & replace

#### line_input.go, list_window.go

Shared pieces of the bars and list overlays. `multiLineInput` (multiline_input.go) is the input that holds several lines, used by grep's query and the review's comment bar: `editKey` applies one editing key (←/→, Home/End of the cursor's line, Backspace, Delete, Space, typing, and a newline on Shift+Enter or Ctrl+J — `isNewlineKey`, since a legacy terminal sends Shift+Enter as a bare Enter), `movedLine` moves between lines (false at the first or last, so a caller can hand ↑/↓ on), and `rows` draws it windowed around the cursor; `pastedText` normalises a paste's newlines. `editLineInput` applies one editing key to a single-line input (←/→, Home/End, Ctrl+A/Ctrl+E, Backspace, Delete, typing); the command, @exec, search-replace and inspection bars and the op-command overlay all edit through it, so they take the same keys, and each handles its own Enter, Esc and list keys first. `listWindow` is the visible slice of a list that keeps the selected row on screen, used by the finder, the definition picker, grep, the op-command list and the query suggestions.

#### keys_search.go

- `enterSearch` freezes a snapshot of the content (and re-tokenizes its highlighting) so the search view is stable while the query is typed; the frozen string also keeps the match cache's key compare on the pointer-equality fast path.
- `handleSearchKey` types the query, cycles matches with ↑/↓ (the bound find key also steps forward), opens the replace bar with the bound exec key (Ctrl+E), and commits with Enter.
- `acceptSearch` lands the focused match: in edit mode the cursor jumps onto it (byte offset → rune column — the one offset bridge), otherwise the line is centered.
- `focusNearestMatch` starts a fresh query at the first match at/after the cursor line instead of the top of the file.
- `anchorScroll`/`anchorCursorLine` place a landed line ~30% from the top — the shared landing convention used by search, jump, grep, conflict, and preview alike.

- `freezeSearchSnapshot` freezes the search view's content and its highlight. `reusableHighlights` hands it a copy of `hlLines` when they are a complete rescan of the same content (a save or a replace just made one; `hlRowsPending` says rows were marked or spliced plain since), so Ctrl+F does not tokenize the whole file twice.

*Plus small helpers: `nextMatch` — wrap-around cycling.*

#### keys_search_exec.go

- `enterSearchExec`/`handleSearchExecKey` run the replace bar over the search view (the highlights stay visible behind it); Enter dispatches `runSearchExecCommand` — `c <text>` replaces the focused match, `mlc <text>` replaces all.
- `searchReplace` performs the replacement as one undoable snapshot, lands the edit cursor on the first replaced span, re-freezes the search snapshot, and returns to search mode where matches recompute.
- `buildSearchPreview` powers the live green preview while the command is typed: it splices the replacement over the target matches purely for display, tracking byte-offset shifts so surviving matches keep their highlights.
- `replaceInLines` is the commit-path splice, applied right-to-left within each line so earlier offsets stay valid.

*Plus: `searchExecPreview` — parses the bar into a preview spec.*

### Command bars

#### keys_command.go

- `executeCommand` dispatches the `:` bar: `jump` (line/top/end), `revert` (loads the last "save" snapshot as an undoable edit), `tab <name|cl|cr>`, and `refresh` (a forced corpus + git-status rebuild).
- `openFuzzy` (Ctrl+P) builds the finder corpus with recently-opened files moved to the front — an empty query is a recents list — and directories appended last. `openUncommitted` (Ctrl+U) is the same overlay over the corpus ∩ gitDirty intersection. `openRepoPicker` (Ctrl+W) is that overlay over nested git repo roots only (prompt `Repo: `), plus a first row named for the opened directory (`name/`) that selects the whole workspace. It refuses when the opened directory is already a git repository, and lists the same rows whichever root the editor is at. `selectWorkspaceRepo` hands the choice to `switchRoot` (app.go), which re-roots the whole editor there — tree, query bar, Ctrl+P/U/G, git views — so nothing outside the repo is reachable; picking the current root just closes the picker. Both file finders build their candidate lists via `fuzzyGotoCandidates`/`fuzzyUncommittedCandidates`; the Ctrl+P list reorders `queryPrepared` (the corpus prepared when it landed) with the recents moved first, instead of preparing every path again on each open. Both are shared with `refreshFuzzyCandidates`: when a corpus rebuild or a changed git dirty set lands while the finder is open, the list is re-derived in place — typed filter preserved, selection re-found by path — so externally created or deleted files appear/vanish without reopening (and no "refreshing" hint is needed). The grep overlay's snapshot is deliberately not re-derived (its results stream under `grep.gen`); reopening Ctrl+G re-snapshots. A workspace that is not itself a repo discovers nested roots with `FindNestedGitRepos` (see `applyWorkspaceRepos`) and, rooted at the workspace, polls `MergeRepoDirty` over all of them.
- `handleFuzzyKey` runs the overlay: Enter on a file opens it (flushing the burst first so the abandoned buffer stays in history) — on the line of an optional `#L<n>` anchor in the query — and Enter on a directory drills into it inside the finder. `fuzzySearchText` is the query without that anchor; filtering (`refreshFuzzy`), the sidebar mirror, and the overlay's match highlighting all use it. Esc or the bound goto/uncommitted/repo keys close it — except the repo key from a file finder, which switches to the repo picker.
- `fuzzySelectedPath` mirrors the finder's selection into the sidebar so the tree follows along.
- `closeFuzzy` releases the prepared corpus — it can be a few MB, and nothing keeps it useful between opens.

*Plus small helpers: `enterCommand`, `handleCommandKey`, `refreshFuzzy` — bar entry, standard bar editing, and filter refresh.*

#### keys_exec.go

- `runExecCommand` dispatches the `@exec >` bar: `copy`/`cp` variants, `cpfp`/`cpfpl`/`cpafp`, `jump`, `git scf|diff|blame`, `openapi`, `graphql`, and `tab`. Success returns to the previous mode; errors keep the bar so the input can be corrected. The git/preview verbs deliberately bypass `execPrevMode` on exit — Esc from those views lands in edit mode at the reviewed content.
- `execCopy` copies by argument: the selection, a 1-based line range, `all`, or `fpath` (the repo-relative path, falling back to the workspace path when the file is in no known repo); `execGit` fans out to the three git modes with argument validation. `cpfp` shares the repo-relative path via `repoRelativePath`; `cpfpl` appends the cursor line as `#L<n>` (the same anchor the query bar and finder accept, so a copied location pastes straight back); `cpafp` stays absolute.

*Plus small helpers: `enterExec`, `refreshExecSugs`, `handleExecKey`, `execCopyPath`, `execJump`, `parseJumpTarget`, `parseLineRange` — bar editing, suggestion refresh, and argument parsing.*

#### line_anchor.go

- `splitLineAnchor` separates a trailing GitHub-style line anchor (`#L8`, `#l8`, `#L8-L12`, `#L8-12`) from typed path text and returns the 1-based start line. Incomplete anchors (`#`, `#L`) are stripped too, so the popup and highlight stay steady while the anchor is typed.
- `openFileAtLine` is `openFileAt` plus a cursor jump to that line (clamped to the last line), overriding the remembered cursor/draft position. It only moves the cursor when the open actually succeeded, so a failed open from edit mode leaves the previous file's cursor alone.

*Plus: `jumpCursorToLine` — the clamp-and-anchor cursor move shared with `execJump`.*

#### exec_suggest.go

- `execSuggestions` completes the bar's trailing token from a fixed verb/argument table (plus live tab names), prefix-filtered case-insensitively; `acceptExecSuggestion` replaces the token and appends a space so multi-token completions chain (`git`⇥`diff`⇥).

*Plus: `splitTrailingToken`, `tabBaseNames` — tokenizing and candidate listing.*

#### keys_inspect.go

- `enterInspect` (Ctrl+T) opens the dashboard and fires `fetchDBInfoCmd` — store statistics involve real I/O (`BlobUsage` does per-record preads), so they load async.
- `runInspectCommand` dispatches the `@inspection >` bar: `db compact|relieve` (run via `maintCmd` in the background, guarded by `inspectBusy` against duplicates; completion re-fetches stats), `lsp enable|disable <lang|all>`, `syscolor <style>`, `keybind …` (keys_keybinds.go), `tab …` (keys_codestyle.go), `ext …` (keys_inspect_external.go), and `edits …` (keys_inspect_agent_edits.go).
- `inspectLSPCommand` persists the config change *first* (nothing half-applied on a failed write) and then applies it live through the registry — `m.cfg` itself is never mutated because its Languages map is shared with server goroutines.
- `inspectSyscolorCommand` validates against the curated style list, persists, applies via `syntax.SetStyle`, and invalidates every highlight cache so the new colors show immediately.

- `handleInspectKey` hands every key to whichever right-hand panel has focus: the op-commands table, the style picker, the lsp picker, the keybind picker, the external picker or the agent edits picker. `→` at the end of the bar input moves focus into the panel on the op-commands, system, lsp, keybinds, external and agent edits sections. `enterInspect` also loads the external settings and history count, and the agent edit sessions.
- The lsp verbs come in two kinds. `start`, `stop` and `restart` act on this session only and never touch the config: start is the registry's `Enable`, stop is `Stop` (the server starts again on demand), and restart is both. `enable` and `disable` also save the language's enable flag. `applyLSPAction` runs one verb for one language, and both the `lsp <verb> <lang|all>` bar command and the picker use it.
- `setLSPEnabled` is the persisting path behind enable/disable. It writes the config first, then calls the registry's `Enable`/`Disable`, and reports whether it was applied, so the bar is only cleared on success.
- The lsp picker (`lspPickerState`) is the lsp panel's language list:
  - `focusLSPPicker` only focuses when there are statuses (with LSP globally off the panel shows a message instead).
  - In `handleLSPPickerKey`, ↑/↓ choose a language and Enter opens a dropdown of the actions that fit its state (`lspActionsFor`), most likely first: running → stop · restart · disable; stopped → start · disable; disabled → start · enable. ↑/↓ choose the action, Enter applies it through `applyLSPAction` and closes the dropdown with focus kept on the row. Esc/← close the dropdown, then release the list. The action index is re-clamped every key because the list follows the live state.
  - Statuses are re-read on every key and frame, since a server can start or exit at any time.
  - `renderLSPState` draws a status line (marked `▸` on the selection bar when picked), and `renderLSPActions` the dropdown lines.
- The style picker (`stylePickerState`) is the system panel's colour-style list:
  - `focusStylePicker` starts on the current style.
  - In `handleStylePickerKey`, ↑/↓ browse and Enter calls `applySyntaxStyle`; focus stays, so you can keep trying styles. ←/Esc go back to the menu.
  - `refreshStylePreview` re-highlights a 4-line Go sample (`stylePreviewSample`) in the highlighted style with `syntax.HighlightLinesWithStyle`. It runs only when the selection moves, and never changes the active style.
  - `applySyntaxStyle` is shared with `syscolor`: it persists first, then calls `syntax.SetStyle`, sets `m.cfg.Theme.Syntax` and invalidates the highlight caches.
  - A sidebar click on another section releases the picker (and the lsp and keybind pickers).

*Plus small helpers: `inspectDBCommand`, `knownLanguages`, `inspectHint` (the status-bar hint for the current focus) — bar editing and validation.*

#### keys_keybinds.go / render_keybinds.go

The keybinds section of the dashboard: an ACTION | KEY | DESCRIPTION table over `keymap.Actions()` plus a closing "↺ reset all to defaults" row. Bindings live in the *user* config.yaml (portable across machines), never in ntee-db.

- `keybindPickerState` is the focused list: `index` runs over the actions plus the reset row (`keybindResetRow`); `capturing` arms key capture; `confirmReset` is the y/n prompt.
- `handleKeybindPickerKey`: ↑/↓ move, Enter arms capture on an action row (or asks to reset all on the reset row), `r` resets the row, `R` asks to reset all, ←/Esc release focus. While confirming, `y`/Enter reset and `n`/Esc keep.
- `captureKeybind` takes the next key press — Update routes it here before any chord fires, so even the bound quit key can be captured; only Ctrl+C still quits. Esc cancels. The key goes through `keymap.With`, so a non-chord or a key already bound to another action is rejected in the status bar and capture stays armed for another try.
- `resetKeybind` restores one default, refusing (instead of silently swapping) when another action has since taken that key. `beginKeybindResetAll` arms the confirmation, or says there is nothing to reset.
- `applyKeymap` is the one persisting path: it writes the *full* action→key map through `config.SetKeybinds` first (nothing half-applied on a failed write; the file stays self-describing), then swaps `m.keys` and replaces `m.cfg.Keybinds` wholesale.
- `inspectKeybindCommand` is the bar form: `keybind <action> <key>`, `keybind <action> default`, and `keybind reset` (typing it out is the confirmation).
- `renderInspectKeybinds` windows the one-line-per-action body around the selection so short terminals keep the reset row and selection visible, dropping the Commands legend first. A custom binding is highlighted and leads its description with its default. `renderKeybindResetRow` draws the reset row or its confirmation prompt.

#### keys_codestyle.go / render_codestyle.go

The code style section of the dashboard, laid out like keybinds: a LANGUAGE | TAB SIZE | DESCRIPTION table with an `all files` row (the editor-wide size), one row per `config.CodeStyleLanguages` entry, and a closing "↺ reset all to defaults" row. Sizes live in the *user* config.yaml.

- `codeStylePickerState` is the focused table: `index` 0 is `all files`, then the languages (`codeStyleRowLanguage`), then `codeStyleResetRow`. `editing` makes the row a number input holding `input`, and `confirmReset` is the y/n prompt.
- `handleCodeStylePickerKey`: ↑/↓ move. Enter edits the row's size (digits and Backspace; Enter saves, Esc cancels), or asks to reset all on the reset row. `+`/`-` step the size by one, `r` resets the row (a language inherits again, `all files` goes back to 4), `R` asks to reset everything, and ←/Esc release focus.
- `setTabWidth` / `resetTabWidth` refuse a size outside 1–16, and a size the project's `.ntee-editor.yaml` sets (`codeStyleProjectRefusal`), since that file would win on the next load anyway.
- `applyTabWidths` is the one persisting path: `config.SetTabWidths` first (nothing half-applied on a failed write), then `m.cfg.Editor`'s sizes are replaced wholesale with a fresh map, never mutated, because Model copies share it. The next frame draws with the new sizes. A review that is already open keeps the size its files were loaded with until it is reopened.
- `inspectTabCommand` is the bar form: `tab <size>`, `tab <language> <size|default>`, and `tab reset` (typing it out is the confirmation).
- `renderInspectCodeStyle` windows the rows around the selection like the keybinds panel. An inheriting language shows `4 · all files` dimmed; one with its own size is highlighted and its description starts with `instead of N`; a project-set row is tagged `project`. `renderCodeStyleResetRow` draws the reset row or its prompt.

#### keys_opcommands.go

The inspect dashboard's op-commands table: a KEY / TYPE / COMMAND list of saved shell command templates (`opTableState`) kept in the global `OpCommandStore` (`m.opStore`, swapped in by `WithOpCommandStore`). `m.opCommands` is the cached list, shared with the Ctrl+R overlay.

- `loadOpCommandsCmd` reloads the list off the UI goroutine. It runs when the dashboard opens, when Ctrl+R opens, and after every save or delete. The result lands as `opCommandsLoadedMsg`, which is dropped unless its `opCommandsGen` is current. It also refreshes the picker if the overlay is open.
- Rows are identified by their store key (`OpCommand.Key()`): the same name may exist once per file-type spec, so the edit (`originalKey`), the delete confirmation and the row re-selected after a reload (`selectKey`) all use keys.
- `handleOpTableKey`: ↑/↓ moves through the rows plus a trailing `+ new command` row. Enter edits the row. `d` asks `delete <name (types)>? y/n` before deleting (asynchronously). ←/Esc returns focus to the menu.
- `handleOpEditKey` is the inline editor over three fields (`activeField`): Tab / Shift+Tab cycle KEY → TYPE → COMMAND, Enter steps forward from KEY and TYPE, and the rest is cursor-aware typing. Ctrl+S calls `saveOpEdit`. Esc throws the buffer away, so the row shows its stored value again.
- Completion. `opSuggestions` derives the menu from the text and cursor, so it needs no stored list:
  - In COMMAND it asks `opcmd.Complete` for the placeholder fragment at the cursor (`{`, `{$`, `$`, `{$f`, …).
  - In TYPE it asks `opcmd.CompleteFileType` for the comma item at the cursor, with the open file's type preferred (`opPreferredFileType`). It stays closed on an empty item, so Tab through an empty TYPE never picks a type by accident, and when the item is already a complete type with nothing longer to offer.
  - While it is open, ↑/↓ choose a candidate, Tab/Enter call `acceptOpSuggestion`, and Esc hides the menu (`suggestHidden`) until the next edit, so the first Esc never reverts the row. `acceptOpSuggestion` replaces the fragment; in COMMAND it absorbs a `}` already typed after the cursor, and in TYPE it closes the menu so the next Enter moves on.
- `saveOpEdit` validates before writing anything:
  - The key must be non-empty, without spaces or `@` (the store's key separator).
  - TYPE goes through `opcmd.NormalizeFileTypes`; left empty it saves as an explicit `*`.
  - The name and types must not clash with another command (`opEditConflict`: same name and `opcmd.FileTypesOverlap`; the row's own saved entry is fine). A clash raises the editor's centred alert (`messageOverlay`) naming the types it clashes on; dismissing it keeps the edit open.
  - The value must be non-empty and pass `opcmd.Parse`. Other failures keep editing open with the error in the bar. The `PutOpCommand(originalKey, …)` write then runs in a Cmd.

*Plus small helpers: `startOpEdit`, `switchOpEditField`, `opEditPaste`, `describeFileTypes`, `opCommandLabel` (`test (go)`), `handleOpCommandsLoaded`, `handleOpCommandSaved`.*

### Shared read-only view building blocks

Diff, blame, the document previews, review mode and the message history are all "a list of rows you move through without editing". Their common parts live in one place each, so a fix or a new key lands everywhere at once.

#### row_cursor.go

- `rowCursor` (`row`, `column`, `scrollY`) is the cursor and viewport of a read-only row view, and `rowSpan` is what the view tells it about itself: row count, visible height, and — for views with a column cursor — each row's rune length. Every method is a pure value transform and a no-op on an empty span (still loading): `moved`, `paged` (one-line overlap, keeping the on-screen row), `toStart`/`toEnd`, `anchoredAt` (lands ~30% from the top, like every jump), `blockJump` (diff hunks, blame commit groups, review changes — the view supplies the block-start rule), `scrolled`/`scrolledBy` (viewport-only paging and line scrolling for text panels), and the click anchoring in mouse.go: `pressedAt` (move the cursor, freeze the window), `edgePageFlip` (a click on the top/bottom visible row pages), and `clickedAt` (both at once, for views without drag).
- `handleRowNavigationKey` applies the navigation keys every such view shares — ↑/↓, PgUp/PgDn, and ←/→/Home/End within the row when there is a column cursor, or Home/End to the document's ends when there isn't. Each view calls it first; its own closed switch then handles only what is special (Esc, Shift+↑/↓, Ctrl+J).

*Plus small helpers: `clampColumn`, `viewportTop`, `screenRow`, `textPosition` — column clamping and viewport math (the same window `fileViewportTop` gives the renderers).*

#### text_selection.go

- `textSelection` is the one selection model of edit mode (`editor.selection`) and review mode (`reviewState.textSelection`): an `anchor` (`textPosition`: row, rune column) and whether it is `lineWise`. The moving end is always the view's own cursor, passed into every method. Charwise selections are the Ctrl+A word, a completion's replaced prefix and a mouse drag (`draggedSelection`, none while back on the press); line-wise ones the Ctrl+A whole line, extended by Shift+↑/↓.
- `bounds` orders the ends, `rows` gives the row range, `columnsOn` the highlighted columns of one row (the first and last rows of a charwise selection partly, the rows between and every line-wise row whole), and `text` the exact selected text through a row accessor. Rendering (`renderSelectionRow`), copying, deleting and review comment anchors all go through these, so the views cannot disagree on what is selected.

#### diff_document.go

- `diffDocument` is one file's unified diff — rows plus the new side's lines and highlight cache, add/del counts, and new-file/deleted-file flags. Git diff mode holds one over the live buffer; review mode holds one per file.
- `buildDiffRows` converts the Myers edit script into rows: ctx/add rows index into the new side (no text duplication), del rows carry the removed text and point at their successor line — the anchor Esc and Ctrl+J use. `diffRowForBufLine` maps a line back to its row by binary search (bufLine is non-decreasing by construction).
- `computeDiffDocument` is the one place a working-tree side is diffed against a git base (it runs git, so off the UI goroutine): the base defaults to HEAD (an unborn HEAD means everything is new, not an error), a path absent in the base makes an all-green new file, and a path gone from the working tree makes an all-red deleted file. It is `resolveDiffRevision` (the `rev-parse` check, giving a `diffRevision`) then `diffAgainstRevision` (`git show` and the diff); review calls the two halves separately so one revision check serves every file of a repo.

*Plus small helpers: `rowText`, `rowWidth`, `rowHighlights`, `isHunkStart`, `firstChangeRow`, `span`, `diffRowBufLine` — row lookups and the cursor span.*

#### document_search.go

- `documentSearch` is the in-view search bar of a read-only document (previews, review): typing lands on the first match at/after the cursor, ↑/↓ (or the find key) cycle with wraparound, Enter commits, Esc closes. `handleKey` and `typed` (also used for paste) return the row to land on; the owning view supplies the match set from its own `matchCache` and moves its cursor. No replace — the documents are read-only. `renderDocumentSearchStatus` is the shared status row.

*Plus small helpers: `focusedFrom`, `cycled`, `focusedRow`.*

#### choice_overlay.go

- `choiceOverlay` is the editor's one modal decision box: title, styled body lines (`overlayLine`: plain, strong, dim, or a highlighted line the user must not miss), and choice buttons. ←/→ or Tab move, Enter picks, y/n pick the first/last, Esc picks the last (the safe choice); everything else is swallowed. Its keys come first in Update, and it counts in `overlayOpen` and the paste guard.
- `handleChoiceKey` closes it and dispatches on its `kind`: the `:rm` confirmation (`removePathChoice`, payload in `confirmRm`), an external request (`resolveExternalChoice`), or leaving a live review session (`quitReviewSessionChoice` → `quitReviewSession`, review_session.go).

### Git views

#### diff_mode.go

- `enterDiff` (from `git diff [rev]`) validates the revision (rejecting `-`-prefixed input that would reach git's argv as an option), bumps `diffGen`, and switches to diff mode while `computeDiffCmd` works. The file's own repo is resolved with `gitScopeFor`, so a file inside a nested repo of a workspace diffs against *its* repo, not the opened directory.
- `computeDiffCmd` snapshots the buffer lines and, off the UI goroutine, calls the shared `computeDiffDocument` from the file's repo folder with the repo-relative path; a repo with no commits or a path absent in the base becomes a "new file" (everything added) rather than an error. The stored document drops its line snapshot: `liveDiffDocument` binds the rows to the live buffer and highlight cache at use, valid because diff mode blocks edits.
- `handleDiffReady` lands the result behind the gen/rel/mode guard. A diff with no changes goes back to edit mode ("git diff: no changes") — except for a diff session's step, which keeps the all-context diff. A fresh entry keeps the user's exact place (same buffer line, same on-screen row — the exact inverse of `exitDiff`'s mapping); a Ctrl+O return restores the remembered review position instead.
*Plus small helpers: `clearDiffState`, `diffSpan`, `splitBufferLines`, `firstStderrLine` — state reset, the cursor span, and git error extraction.*

#### blame_mode.go

- `enterBlame`/`computeBlameCmd` mirror the diff pair, but blame runs with `--contents=-` so it annotates the *buffer*, not the worktree file — unsaved edits surface as "uncommitted" lines, the same "the buffer is the truth" rule diff mode follows. Like diff, blame resolves the file's own repo via `gitScopeFor` and runs `blame -- <repo-relative path>` from that repo.
- `parseBlamePorcelain` decodes `git blame --porcelain`: attributes arrive only on a sha's first appearance, so they're cached per sha; zero-sha lines become uncommitted rows, and contiguous same-commit runs get a group id (the Shift+↑/↓ jump target).
- `handleBlameReady` lands the rows (padded/clamped to reconcile git's line counting with the buffer's trailing empty element) with the same fresh-entry vs pending-restore positioning as diff.

*Plus small helpers: `clearBlameState`, `lastBlameGroup`, `isHexString`, `restStartsWithDigit`, `blameAuthorWidth`, `blameRowText` — parsing guards and width/text lookups.*

#### conflict_mode.go

Conflict mode has no display model of its own: it browses the live buffer through the edit session's cursor and scroll, so Esc needs no position mapping.

- `enterConflict` parses the buffer for well-formed conflict blocks (no git required — markers can come from patch output too) and flushes the burst so pending typing becomes the first apply's undo pre-state.
- `applyConflictChoice` is the only edit path in the mode: Enter on a marker line splices the chosen side in (diff3 base always dropped), as one undoable snapshot, then re-parses the remaining blocks since every index shifted.
- `syncConflictChoice` realigns the inline popup with the cursor after every move — landing on a new block resets the choice, leaving the markers closes it.
- `jumpConflictBlock` moves between blocks' `<<<<<<<` lines with the ~30% anchor.

*Plus small helpers: `clearConflictState`, `conflictBlockOnMarker`, `conflictOptionLabels` — state reset, marker hit-testing, and popup labels.*

#### gitconflict.go

Pure functions over line slices — no Model involved, which keeps them independently testable.

- `findConflictBlocks`/`parseBlockAt` scan for well-formed `<<<<<<< / ||||||| / ======= / >>>>>>>` regions, skipping malformed sequences silently (this drives an edit action, not a linter).
- `resolveConflicts` splices each block's chosen side back in, back-to-front so earlier indices stay valid, without mutating the input.

*Plus: `hasMarker`, `markerLabel` — marker predicates.*

#### keys_diff.go

- `handleDiffKey` is the closed read-only switch: a visible session step takes every key first (`handleSessionStepKey`, as in edit mode), then `handleRowNavigationKey` moves the review cursor, Shift+↑/↓ jump hunks (`rowCursor.blockJump` with `isHunkStart`) unless a step's note is too tall for its box and takes them, the bound jump/back keys (Ctrl+J/O) join the jump ladder, Esc exits — everything else is inert.
- `exitDiff` maps the cursor row back to its buffer line while preserving its on-screen row, so the page doesn't shift even when del rows compress away.
- `diffJumpToReference` syncs the edit cursor to the row's buffer position and reuses the whole jump ladder; del rows refuse (their text no longer exists in the buffer, so an LSP query there would silently resolve the wrong identifier).

#### keys_blame.go

- `handleBlameKey`, `exitBlame`, and `blameJumpToReference` mirror the diff versions but with the identity row↔line mapping (blame rows are buffer lines), which makes exit and jump trivial.

*Plus small helpers: `blameSpan`, `isBlameGroupStart` — the cursor span and the commit-group rule its Shift+↑/↓ `blockJump` uses.*

#### keys_conflict.go

- `handleConflictKey`: another closed switch — the only buffer edit is Enter on a marker (`applyConflictChoice`). On a marker line ←/→ cycle the popup option; elsewhere they move the cursor like edit mode.

*Plus small helpers: `exitConflict`, `moveConflictCursor` — exit (nothing to map back; resolutions already live in the buffer) and movement with popup realignment.*

#### Git status handling (app.go)

Covered above under the core section: `maybeGitRefresh`, `refreshGitStatusCmd`, and the `gitStatusTickMsg`/`gitStatusMsg`/`FocusMsg`/`BlurMsg` branches of `Update` form the background poll that keeps the sidebar's yellow "uncommitted" markers honest against changes made by other processes, with an idle/blur pause and a once-per-transition failure notice. The poll doubles as the search index's freshness signal: when the porcelain key-set changes (`dirtySetChanged`), the handler re-derives an open Ctrl+U list and runs `ensureCorpus` (TTL-gated), so files created or deleted externally surface in search within one poll interval without any keystroke; `FocusMsg` does the same nudge, which is the only passive trigger in a non-git root.

### Document previews

#### preview_mode.go

The shared engine for the OpenAPI and GraphQL previews. The two modes were byte-identical apart from three seams — detection, document production, and outline row shape — so each is a `previewKind` descriptor (a struct of function fields) driving one state machine and one `previewState` on the Model.

- `enterPreview` validates via the kind's `detect`, bumps `preview.gen`, and fires the kind's `produce` Cmd.
- `handlePreviewReady` lands the rendered document (guarded by mode+gen+rel, since both kinds share one generation counter) and positions the cursor on the row nearest the edit cursor's source line — so entering and Esc'ing straight back roughly round-trips.
- Every rendered row carries a `{file, line}` source anchor — including rows that came from cross-file `$ref`s or sibling schema files — which is what makes Esc a real source jump.

*Plus small helpers: `previewDesc`, `clearPreviewState`, `previewRowForSource`, `previewSrcAt`, `previewMatches`, `previewSpan` — descriptor lookup, state reset, and anchor/match/cursor plumbing.*

#### keys_preview.go

- `handlePreviewKey`: the closed read-only switch — `handleRowNavigationKey` for cursor movement, Shift+↑/↓ over the outline (`listSelection`), Enter jumping to the selected outline entry, `/` or the bound find key opening the in-preview search.
- `exitPreview` (Esc) jumps to the source of the row under the cursor via `jumpToLocation` — content from another file opens that file, and a Ctrl+O frame is pushed either way.
- `handlePreviewSearchKey` runs the shared `documentSearch` bar over the rendered rows and `landPreviewSearch` follows its landing; `syncPreviewSel` keeps the outline selection tracking the document cursor by binary search.

*Plus small helpers: `previewMatchesFor`, `jumpPreviewOutline` — the search's match source and the outline jump.*

#### openapi_mode.go

- `openapiKind` plugs OpenAPI into the engine: detection is content-based (any buffer declaring `openapi: 3.x`). `renderOpenAPICmd` parses and renders off the UI goroutine, resolving cross-file `$ref`s lazily through a reader jailed to the project root (`filetree.ReadViewFile`).

*Plus: `firstErrLine` — one-line yaml errors for the one-row status bar.*

#### graphql_mode.go

- `graphqlKind` plugs GraphQL in: detection is filename-based (`.graphql`/`.gql`/`.graphqls`). `renderGraphQLCmd` gathers the schema file set (directory listing, graphqlrc globs), parses all sources — the open file from the captured buffer snapshot so unsaved edits show, siblings from disk — and renders, all through root-jailed readers.

#### render_preview.go

- `renderPreview` windows over the rendered rows, tints the cursor row, and overlays search matches through the same `renderSearchLine` pipeline the search view uses. The outline itself is a `sidebarList` built by `previewSidebarList` (group headers plus badge+tail rows) and drawn by `renderSidebarList`.

*Plus: `renderPreviewStatus` — the search-or-position status row.*

### Review mode & external messages

#### review_mode.go / keys_review.go / render_review.go

Review mode shows a set of files — possibly spanning nested repos of the workspace — as a list on the left and the selected file's diff on the right. It is built from the shared blocks: `diffDocument` per file, `rowCursor`, `listSelection`, `documentSearch`, and the scoped grep/finder. It never touches `m.root`, the open file, or the edit session, which is why Esc can restore exactly where the user was and why no repo switch is ever needed.

- `enterReview` takes `reviewRequest`s (a path, plus the line and text of an optional note — a replayed review session brings its notes back; a path repeated with another anchor is another note on the same file, merged with `addReviewNote`), backs out to edit/query (`leaveToEditOrQuery`), remembers that mode, and fires `reviewPrepareCmd`, which runs `resolveReviewFile` per file on `forEachParallel`: repo resolution touches the disk (`filetree.FindRepoRoot`), so it runs off the UI goroutine and returns the list in the left pane's tree order (`inTreeOrder`), so Shift+↑/↓ walks files exactly as they are shown.
- `reviewLoadBatchCmd` computes diffs in batches of 32, each handler scheduling the next (the grep-batch pattern, guarded by `review.gen`); `handleReviewPrepared` loads the first (selected) file alone before the chain, so it shows without waiting for a batch. `reviewLoadCmd` skips files already loaded (the selected one may have been loaded ahead of its batch), resolves the base once per repo of the batch (`resolveReviewRevisions` — per batch, not cached longer, since an agent may commit during a review session), and loads the files on `forEachParallel`. Every load and revision check holds one of `reviewLoadSlots` (NumCPU, process-wide), so batch workers and a review session's one-file loads together never run more git/diff/highlight work at once than there are CPUs. `handleReviewLoaded` finds each result's file by path (a review session inserts files while loads are in flight) and drops a result whose `loadGen` is not the file's current one (a resent file reloaded meanwhile). A resent or refreshed file **reloads in place**: `reviewFile.reloading` keeps its previous document, status and corpus on screen until the newer load lands, so the pane never blanks to "computing diff…" (the flash a re-render used to cause); `reviewLoadCmd` loads reloading files too and, on its goroutine, compares the previous document with the new one (`compareReviewDocuments`) for the change animation. `loadReviewFile` reads the working tree through the *workspace* file jail (`filetree.ReadContainedFile`, so every nested repo is reachable and a missing file is a deletion, not an error), diffs it with `diffAgainstRevision` against its repo's resolved revision, and highlights it — it shares nothing, so loads run concurrently. Binary or >2 MB files get a placeholder; a file in no repo shows as all added. After the diff, `expandDocumentTabs` turns tabs into the file's tab size in spaces (resolved per file in `reviewLoadCmd`, before the goroutine starts) in the document's text and highlights (display only — the diff compared the real content), so tab-indented code fits the rune-based row windowing instead of being cut by the pane guard.
- The left pane is a folder tree laid out like the main file tree by `filetree.BuildPathTreeEntries` from the reviewed paths alone (no disk reads). `refreshReviewTree` rebuilds its rows, the row/file maps, and folded directories' hidden-file counts only when the file set or the fold state changes — never per frame. `toggleReviewFold` (a click on a directory row) replaces the `collapsed` map rather than mutating it, since Model copies share it.
- `selectReviewFile` (Shift+↑/↓, a click, the scoped Ctrl+P) reopens any folded directory above the file (`unfoldReviewAncestors`), so folding hides rows but never strands the keyboard, and lands on the file's active note's line, else its first change (`reviewFile.landingRow`); a file still loading is fetched ahead of the chain (`reviewLoadSelectedCmd`), and `handleReviewLoaded` keeps the first result so the cursor never jumps.
- `handleReviewKey` takes every key (no global chord reaches the project underneath): the comment bar first while it is open, then the comments pane while it is open (`handleThreadsPanelKey`), then the search bar, then — only in a live review that takes comments — Ctrl+H (or Backspace), Ctrl+A, Shift+↑/↓ over a line selection, Enter and Esc for comments (`handleReviewCommentingKey`, review_selection.go); any other key ends a selection. Then navigation, Shift+↑/↓ files, `n`/`p` change blocks, `]`/`[` the file's next/previous note (`stepReviewNote`, wrapping, cursor onto its line), the find key for `documentSearch`, Ctrl+P over the review files (`fuzzyPromptReview`), and Ctrl+G over their rows — removed lines included (`reviewGrepFiles`, `openGrepOver`).
- **Motion** (review_motion.go): `reviewState.motion` holds the page's animations — rows injected into the left list (`injected`, path → start frame) and the selected file's code change (`code`). `withReviewMotionTick` starts one 30 ms tick chain when a load, arrival or refresh starts one, or a review key, mouse event, paste or overlay key over the review (a Ctrl+P or grep pick pauses auto-drive, which flashes its switch); `handleReviewMotionTick` advances `frame`, drops finished animations and ends the chain when none runs (a stale `gen` tick is dropped), so an idle review never redraws. Durations are frame counts, kept short: an inject 6 frames (~180 ms), a code change 5 (~150 ms).
  - `injectReviewRows` marks the tree rows an insert added (a new file and any new folders above it — not rows a fold or unfold shows), and `injectingReviewRow` slides such a row in from 4 cells right while its green glow fades (`blendHex`, quantized to eighths so the style memos stay small).
  - `compareReviewDocuments` diffs the two versions' row texts (`internal/diff`, skipped past `maxMotionRows`) into a `rowMotion`: rows `inserted`, rows `recolored` (same text, another kind — a context line now removed), and `ghosts` (removed rows, keyed by the row they sat before). `handleReviewLoaded` starts it for the selected file (`startCodeMotion`) and drops it for the rest; a followed arrival gets `revealMotion` (every row comes in). `renderDiffDocument` draws a frame through `drawDiffMotionRows`: an inserted block grows a row at a time, paced to the window (a 500-line add is as quick as a 5-line one), removed rows collapse struck through from at most `maxGhostRows`, new and recolored rows glow and fade to their color, and the cursor's row always shows; the last frame is the settled render. Clicks and the note box use the settled layout — for the fraction of a second a frame runs they can be a row off.
- `renderReview` draws a one-line header (status badge, path, repo, counts) over `renderDiffDocument`. `reviewSidebarList` draws the cached tree lazily (`rowAt` = `reviewSidebarRow`, so a frame formats only the visible rows of a large review): directories with the main tree's `↓`/`→` markers (a folded one followed by how many reviewed files it hides), files with their status badge in the marker column, a space, then the name, `◆n` when the file has notes, and its change counts (`+n` green, `−n` red, like the diff). `reviewSelectedRow` highlights the selected file, or its nearest visible folder while that is folded; `activateReviewRow` folds a clicked directory or selects a clicked file.

- A file's notes (review_notes.go) are `reviewFile.notes`, one `reviewNote` per line in line order (line 0 = the file's first change), each a `lineNoteOverlay` with its own layout cache. `addReviewNote` keys a note by its line: one on a line that already has a note replaces it, any other is inserted, and either becomes `activeNote`; a request without a note leaves them alone. Only the active note is boxed — two boxes on nearby lines would overlap — by the shared note box: `reviewNoteBox` places it on its line's diff row (`noteRow`), or the first change, or under the placeholder of a file with no rows, and `withReviewNote` splices it after `renderDiffDocument`. The other notes' rows get a `◆` in the diff's +/- column (`noteMarkerRows`, passed to `renderDiffDocument`, which diff mode leaves nil). `reviewNoteLabels` titles the box `note 2/3 · L40`, plus a dimmed `· earlier` when the note was first shown with another content of the file: `loadReviewFile` hashes the content (`reviewContentHash`), `handleReviewLoaded` stamps notes not shown yet with it (`stampReviewNotes`, keeping the notes and active one the file has now — they may have moved on during the load), and `noteIsEarlier` compares. The status bar adds `[/] note` for a file with several. It can't be closed and only the wheel scrolls it (`reviewNoteHit`, `scrollReviewNote`), since Esc leaves the review and Shift+↑/↓ walk files. A file's `problem` is why it has no diff (binary, too large, failure).
- `finishReviewDocument` completes a loaded file from its diff — highlights, status, tab expansion, search corpus — shared by `loadReviewFile` and the agent edit review's `loadStagedReviewFile`; `reviewLoadCmd` picks the staged loader for a file with a `staged` source.

*Plus small helpers: `reviewInjectProgress`, `reviewCodeFrame`, `reviewCursorPaneRow`, `renderGhostRow`, `renderDiffRow`, `easeOut`, `parseHexColor`, `leaveToEditOrQuery`, `newReviewFile`, `activeReviewNote`, `noteRequests`, `reviewFileCount`, `reviewNoteLabels`, `selectReviewPath`, `reviewGoToGrepHit`, `reviewFuzzyCandidates`, `reviewSpan`, `reviewRowsHeight`, `exitReview`, `reviewBadge`, `reviewRepoName`, `reviewMatchesFor`, `landReviewSearch`, `renderReviewStatus`.*

#### review_session.go

A review session (`--review-session=`) is a live review an agent grows while it writes code: one file per request, with an optional note, into review mode; a file may collect several notes, one per line. Its session bookkeeping is the shared `externalSession` (kind `SessionReview`): the confirm, one session at a time, `end`, `wait`, and ended ids work as for the other kinds (external_session.go).

- `receiveReviewSessionFile` keeps the files in arrival order in `session.reviews`, one entry per (file, note line) through `withQueuedReview`: a note on a line the file has a note on replaces that entry, a file's first note takes its note-less entry's place, and a note-less resend adds nothing. Counts the agent hears are of distinct files (`reviewFileCount`). Once the user started the session it hands the file to the review; once the user started the session, hands the file to the review; the agent hears `file N queued` / `added` / `refreshed`. A later request that names a different base than the first one is refused.
- `enterReviewSession` opens an empty review (`review.session` set, `follow` on) and adds every file queued before the start, a file's queued notes together so it resolves and loads once. `addReviewSessionFile` refreshes a listed file (`refreshReviewFile`: the notes added, `loadGen` bumped, reloaded) or resolves a new one's repo off the UI goroutine (`reviewResolveCmd`); `handleReviewFileResolved` inserts it in tree order, keeping the selection on the file it was on — or, for a file listed while it resolved, refreshes that one with the resolved copy's notes (`noteRequests`).
- Following — **auto-drive** (review_auto_drive.go; `review.follow`): while it is on, `landReviewArrival` follows each arriving file: a reload of the file on screen loads in place, another loaded file is selected at once, a new one once it loaded (`review.followPending`, landed by `landFollowPending` from `handleReviewLoaded`), so the file on screen stays until the next one can draw. While it is off the arrival loads in the background, joins `review.unseen` (marked `•` in the list) and is announced in the status bar. `reviewLandingAfterLoad` places the cursor when the selected file's load lands: a first load on its note or first change; a reload, with auto-drive on, on a note the agent just anchored to a line, else on the change (`reviewFile.changeRow`, the top of the reload's `rowMotion.firstChangedRow`) — and with it off, on the line the user was reading, carried past added and removed rows (`rowMotion.carried` over `previousToNext`) with the viewport kept still.
  - Any user move in the review — the arrow/page keys, `n`/`p`, `[`/`]`, `Shift+↑/↓`, `{`/`}`, a find or grep landing, Ctrl+P, a click on a row or a file, the wheel — calls `pauseAutoDrive`, so the agent never moves a view the user is driving. Only the auto-drive key (`keymap.AutoDrive`, Ctrl+`) turns it back on: `toggleAutoDrive` jumps to the newest file and its latest change (`driveLandingRow`) and follows from there; pressed while on, it pauses. A selection on its own never turns it on (`reviewSessionSelected` only clears the unseen mark). Outside a live review (`reviewIsLive`: a review session, or a pending edit session's live review) the key only says so.
  - The switch floats in the review's panel (`reviewFloatPanel`): `autoDriveRows` draws a lit `◉ AUTO-DRIVE  ON ●` chip (its mark spinning while agents work) or a dim `○ AUTO-DRIVE  ○ OFF` one, with the key's hint below; a flip flashes the chip (`flashAutoDrive`, a short motion in `reviewMotion.switching`), and `autoDriveWidth` sizes the panel for both states so flipping never resizes it. A review session's panel is the switch alone, titled with the session; a staged review puts it above the decision, under a rule. Without room for the panel, the status line says `auto-drive on/off (Ctrl+`)` instead.
- Esc in a running review session opens `quitReviewSessionChoice` (**Quit / Stay**, Esc = Stay); `quitReviewSession` ends the session — `finished` when the agent had sent `end`, else `ended … the user quit the review` — and leaves the review. Quitting the editor does the same (`quit`).
- `saveReviewSession` writes the session's one history record (`reviewSessionRecord`: a `review` with one entry per note — a file with several repeats its path with each anchor — with `PathNotes`, the base and the session id) the first time the session completes (agent `end`, or the start of a session already ended), closes, or is declined (`ignored`) — never per file. Nothing is stored while it runs (the receiver keeps review-session requests out of the history) until the user comments: the first comment writes the record early, with status `running`, and every thread change rewrites it in place; the final save updates that same record (`writeReviewSessionRecord`, review_comments.go).
- While a review session runs, `handleExternalMessage` refuses plain requests (`reviewSessionRunning`): carrying one out would leave the review.

*Plus small helpers: `reviewLoadPathCmd`, `reviewSessionBadge` (render_review.go).*

#### review_comments.go / review_selection.go

The user's comments to the agent of a live review, and the agent's answers: a GitHub-like thread on lines of a reviewed file.

- **Where comments go.** `reviewThreadSource` is the session the review on screen belongs to: a running review session the user started, or a pending (not trace) edit session's live review. `reviewTakesComments` gates every comment key on it, so a plain review, a replay from the history and a finished session's trace keep Ctrl+A and Enter inert, with no hints. A session's threads are `store.ReviewThread`s: `externalSession.threads` for a review session, `agentEditsState.threads` for an edit session (falling back to its record's, so a restart keeps them). `threadsOf` reads them and `withThreads` replaces them (never mutated: Model copies share the slice), lays the notes out again and saves.
- **Selecting** (`reviewState.textSelection`, the shared `textSelection`). A mouse drag selects in every review (mouse.go); in a live one Ctrl+A is the editor's progressive select on diff rows: first the word under the column cursor (`wordRange`; the whole row when that is all there is), then the whole rows of the selection, latching line-wise mode, where Shift+↑/↓ extend it (`extendReviewSelection`) instead of walking files. Esc clears a selection before it means "leave", in any review (keys_review.go); any other key ends it. `reviewCommentAnchorAt` turns it into new-side lines (`diffRow.bufLine`), the quoted rows (a removed row as `- `) and, for a selection within one row, its column span and text. A selection across rows anchors on whole lines with no `selected` text (a drag ending at a row's start leaves that row out), since the comment protocol keeps column spans to one line. Columns count the displayed row, tabs expanded.
- **Writing** (`reviewCommentDraft`). Enter opens the comment bar on the selection, or on the cursor's line — as an answer when an open thread covers that line (`threadOnLine`). The bar is a `multiLineInput`: Shift+Enter or Ctrl+J for a newline, ↑/↓ between its lines, capped at `extmsg.MaxCommentBytes` and `maxCommentLines` (`commentTooLong`). The status area grows to a title row plus up to `commentBarMaxRows` rows (`statusRowCount`, `renderReviewCommentBar`). Enter sends at once — no confirm. Esc throws the text away and closes the bar; Enter on a thread's line always opens it empty, at the bottom, whatever draft the comments pane keeps for that thread.
- **Sending** (`sendReviewComment`). It starts a thread (`nextThreadID`: `c<n>`, unique among the live sessions for the whole run, so a reply names its thread alone) or adds to one, after `store.CheckReviewThreadRoom`. Then it gets it to the agent. In a review session, waiting agents hear it at once (`deliverReviewSessionComments`, which answers the waiters without ending the session), else the next `wait` does (`waitForSessionEnd`). An edit session tells its waiting agents at once (`deliverEditComments`), else its next `wait` (`handleAgentEditMessage`); the comments reply says where the session stands (`commentsReply`): still the user's to decide (`extmsg.PhraseStillUsers` — answer first, and edit only when a change is needed; the first edit sends it back to editing) or open for edits. An agent that is not waiting hears about unread comments in its other replies (`extmsg.WithUnreadComments`). A delivered thread is `delivered`.
- **Answers** (`receiveCommentReply`). An agent's `reply <id>` joins its thread (`findThread`, narrowed by the session it named), after the caps. With auto-drive on the review lands on it (`landOnThread`); with it off the file is marked unseen and a notice says where. The agent hears where its answer went.
- **The box.** Each thread is a `reviewNote` with `thread` set, laid out by `syncReviewThreadNotes` / `threadNotes` from the session's threads (unchanged notes keep their overlay, layout cache and scroll; the active one stays). It sits on its last line, beside the agent's notes, and an agent note never replaces it (`addReviewNote`). Its text (`threadNoteText`) is only the last message — cut by `threadBoxText` to `threadBoxMaxLines` (4) lines and `threadBoxMaxRunes` (280) runes, ending in `…` and a pointer to Ctrl+H — who wrote it (`> from: @you` / `> from: @agent`) and how many came before; the whole conversation is in the comments pane (Ctrl+H). Its title is orange (`reviewNoteLabels`, `threadBoxTitle`: `comment c3 · L15–30 · waiting for agent / ⠋ agent thinking… / agent read it / replied / outdated`), its state read live (`threadStatusText`), and the box is at least as wide as its longest title. The box keeps the cursor and the whole selection clear (`geometryClearOf`, line_note.go). `withThreadNotes` lays the notes out again after every message that rebuilds a review's files.
- **Outdated.** `reviewLoadCmd` maps a reloaded file's lines when it has open threads (`threadRels` → `newLineCarry`, `internal/diff`, on the load goroutine). `handleReviewLoaded` hands the map to `carryReviewThreads`: a thread whose lines all survived, still adjacent, moves with them; one with a changed line is `Outdated` (`carryThreads`), with a notice. An outdated thread's box stays closed under a gray ◆ until the user steps onto it with `]`/`[` (`reviewFile.revealOutdated`). Its conversation is kept, and a late answer still lands.
- **The agent at work.** Once the agent heard a comment (`DeliveredAt`) and until it answers, goes back to its wait (`agentWaitingOn`) or `threadThinkingIdle` (10 min) passes, the thread shows `⠋ agent thinking…` — in its box title, in the comments pane, and as `agent thinking on c3` after `@review` in the status line — so the user need not switch to the agent's terminal (`threadThinking`, `thinkingThread`). The spinner is a `threadsTickMsg` chain every `threadsTickInterval` (150 ms), started by `withThreadsTick` after a key, a choice, an external message or a save, and ended by `handleThreadsTick` once no agent works on a comment, so an idle review never ticks; `gen` drops a tick of an earlier review. An agent back in wait without answering reads `agent read it`.
- **The comments pane** (review_threads_panel.go). Ctrl+H — or Backspace, which a terminal without the enhanced keyboard protocol sends for it (`isThreadsPanelKey`; a fixed review key, since the keymap refuses an ambiguous chord) — opens a third pane on the right of the review, like the file tree on the left (`threadsPanelWidth`; `framePieces.asideBody`, `composeFrame` lays out the panes; `mainPaneWidth` is what the main pane and its click and note-box math get). It lists every thread of the session: where, its live state, and the last message's first line. ↑/↓ pick one and the review beside it lands on it (`landOnThread`); Enter or → opens its whole conversation (`renderThreadConversation`, `conversationLines`: the quoted code, then each message under `@you` / `@agent <id>` and its time, word-wrapped), scrolled from its end so the newest message is in view, over a chat input (`openPaneChat`: the comment draft with `inPane` set, drawn in the pane, not the status bar). The user keeps chatting there: typing, Shift+Enter/Ctrl+J newlines and Enter (sends at once) are the comment bar's; `handlePaneChatKey` takes the rest — PgUp/PgDn scroll, ↑/↓ move in the input and scroll past its edges, Ctrl+H closes the pane. After a send the input opens again, empty, on the same thread. Esc goes from the conversation back to the list, and from the list back to the review. Leaving a conversation — Esc, Ctrl+H, or leaving the review — keeps what was typed for that thread (`keepPaneDraft` → `Model.threadDrafts`, by thread id, live sessions only), and reopening the conversation brings it back. Drafts are in memory only, never in a record: a sent message clears its thread's, and the session's end — the user quitting a review session (`endSession`), an edit session applied or discarded (`releaseEditThreads`, with the finished record's threads) — releases them all (`releaseThreadDrafts`).
- **Saving, bounded.** Saves run on tea.Cmd goroutines, ordered by `threadSaveGate` (shared by every Model copy; an older snapshot landing after a newer one is skipped). A review session's threads go into its one history record (`writeReviewSessionRecord` → `SaveExternalRecord`: written with status `running` at the first comment, then in place under the same key; `saveReviewSession` saves it for good). An edit session's go into its record (`staging.SaveThreads`). Either way they live inside a record the user's limits evict, never under keys of their own. They leave memory with their session: `endSession` drops the review session's, and `releaseEditThreads` a finished edit session's.

*Plus small helpers: `liveThreadSources`, `commentsFor`, `threadPendingText`, `threadAnchor`, `commentsReply`, `markDelivered`, `markReviewUnseen`, `threadLinesLabel`, `threadStateLabel`, `activateThreadNote`, `boolRank`, `agentNamesOr`, `diffMarks`, `openReviewComment`, `handleReviewCommentKey`, `pasteReviewComment`, `reviewCommentBarRows`; in review_threads_panel.go `openThreadsPanel`, `reviewThreadsOf`, `threadsSpinner`, `threadAuthorLabel`, `shortPath`, `padRight`, `wrappedHint`.*

#### external_receiver.go

- `ExternalReceiver` is the socket server's handler (see [extmsg.md](extmsg.md)); it runs on connection goroutines. `Handle` checks the global switch per message (so a toggle in another window applies), parses, resolves each path to workspace-relative with `resolvePath` (absolute or relative, symlink spellings retried by `relativeToWorkspace`, the file jail enforced with `filetree.IsContained`; an `open` target must be an existing file), records the request as `pending` in the project history (with its base revision, `HEAD` when none was sent, and the sender's note in `LineNote`), and queues it for the UI. A note whose open path has no `#L<n>` anchor is refused here — it would have no line to sit next to. A session request (see external_session.go) is queued with its `sessionKind` (not stored: the raw text shows it, and a replay is never a session); a review session's note needs no line anchor (it then sits at the file's first change), and its requests are not recorded on arrival — the editor saves the whole session once it is over (review_session.go); only its `wait` is held long — answered only when the user finishes or closes the session — for up to `sessionWait` (`extmsg.MaxSessionWait`), or, when the sender gave a `--wait=` budget, `waitReplyMargin` (2 s) short of it (`waitFor`), so no connection outlives its sender; it then replies `ok waiting …`, naming the session's own flag (`sessionWaitingReply`). Steps, review-session files and `end` are answered at once by the UI, so they wait only the usual `replyWait` (3 s). The `wait`/`end` control commands are not recorded in the history. It then waits up to 3 s for the UI's outcome so the sender learns "opened …" or "waiting for the user to confirm" — never blocking on the user's answer itself.
- `SetSink` starts the single dispatcher goroutine that forwards queued requests to `program.Send` in arrival order; a full queue makes the sender hear "busy" instead of piling up goroutines. It also keeps the sink for `notify` (agent_edit_receiver.go) and starts `dispatchNotices`, the one goroutine that delivers notices in the order they were raised — a slow UI holds back only it, and a plain change notice already waiting for a session is not queued twice. A request refused as busy is marked failed in history (it was saved first). A wait that runs out returns an outcome that arrived just then, else tells the UI (`sessionWaitExpiredMsg` → `dropExpiredWait`) so the dead reply channel is forgotten and not counted as an agent listening.
- An edit session's requests (`SessionEdit`) never queue for the UI except `end` and `wait`: `write`, `replace`, `show`, `status` and `discard` are carried out right here (`handleAgentEdit`). Staging needs no UI, so the agent hears at once whether its edit applied. `end` is marked on the registry here first (`MarkAgentEnded`), then queued with the settings that decide what happens (`agentEditSettings`: policy and keep, read when the end arrived), and waits up to `agentEditEndWait` (40 s), since in agent-applies mode the reply comes once the files are written.

#### agent_edit_receiver.go

The socket side of agent edit sessions (see [staging.md](staging.md)).

- `handleAgentEdit` builds its replies with extmsg's edit-reply helpers (`WithVersion`, `ReadSourceDetail`, `WithStale`, `WithAlsoEditing`, `StagedReply`) and words staging's typed refusals for `ntee --msg` (`agentEditErrorText`: `StaleReadError`, `OldTextMissingError`, `OldTextAmbiguousError`). It resolves the path through the same jail as every request (`resolvePath`; a `#L<n>` anchor becomes a replace's line hint, and a write refuses one), stages through the registry, and answers with what changed (`agentEditReplyText`: the lines, the edit count, the files staged, and on the session's first edit how it works). `show` and `status` answer with a body (`extmsg.BodyReply`); `discard` drops the session as "the agent". `sandbox` builds, refreshes or drops the session's sandbox here on the socket goroutine (`handleSandbox`; include folders go through the jail) and answers its folder and what it holds. A read's detail and a new session's first reply name the other open sessions changing that repo (`repoSessionsDetail`, `editingText`). Edits carry `Message.Expect` to the registry; the reply adds the registry's notes (the file changed since the read, another agent's lines), what happened to the sessions built on this copy (replayed, or no longer applicable — those are told through `agentEditsLayerChangedMsg` → `handleAgentEditsLayerChanged`, which answers their waiting agents), and the new version. A read's detail names the version it read (`Remember`) and, for a session's own copy that can no longer be applied, why (`StaleNote`). `read` and `staged` come here too, with or without a session: `read` answers a file's latest content (`staging.Content`) with where it came from (`readDetail`, via `extmsg.BodyReplyWith`), refusing a disk file over `extmsg.MaxBodyBytes`; `staged` answers which session is on top of the file (`StagedIn`). An edit's reply says when it builds on another session's staged copy, and `status` names each file's base session or settled result. After a change it tells the UI with `notify` (`agentEditsChangedMsg`), without waiting: the sender already has its reply.

*Plus small helpers: `WithAgentEdits`, `agentEditStatusText` (with each agent's part, and a session taken back for comments), `agentState`, `agentEditPartEndedText`, `readDetail`, `lineRangeText`, `countText`.*

#### agent_edits.go, agent_edits_apply.go, agent_edits_choices.go, agent_edits_replies.go

The UI side is split by job: `agent_edits.go` holds the state, the header animation, the pending refresh, the finished list and the lifecycle handlers; `agent_edits_apply.go` applying and discarding; `agent_edits_choices.go` the decision dialogs and their resolution; `agent_edits_replies.go` an agent's `end`/`wait` and what it hears back.


The editor's side of agent edit sessions: `agentEditsState` holds the registry, the agents waiting on `wait` (replaced, never mutated, since Model copies share it), the sessions being applied, and the panel's lists (`pending` mirrors the registry as of the last change, so frames never take its locks; `finished` is loaded from the log off the UI goroutine). `stagedFiles` is built with `pending` (`stagedFilesOf`: each root-relative file with unsettled staged edits → a `stagedFile` with the session on top, from `staging.UnsettledTops` without touching the disk), so the tree marks those files with `✎` (`stagedFileTreeRow`) and opening one shows `stagedFileNotice` ("not on disk yet"), at a map lookup per row.
- **Stale stacks.** Whether a top is stale needs the disk, so `refreshAgentEditsPending`, focus, a change in git's dirty set and saving a staged file only set `stagedTopsDue` (`checkStagedTopsSoon`). `withStagedTopsCheck`, run after every `Update`, then starts one `staging.StagedTops` check off the UI goroutine. A check due while one runs starts when that one lands. `handleStagedTopsChecked` fills in `stale` and `reason`, but only for files still staged by the same session. A file that came or went since the check started waits for the next one, and a check for another root is dropped. A rebuilt map keeps the last verdict for a file whose top is unchanged, so its mark and lock don't flicker. A stale file keeps a dimmed `✎` (`staleStagedFileMarkStyle`), so the user can still find the session and discard it. It is not locked, since its copy can never be applied, and its notice says why.

- `handleAgentEditMessage` takes an edit session's `end` and `wait`. A `wait` is answered at once for a session finished this run (`agentEditOutcomeReply`: all applied → `ok finished …`, exit 0; some not applied → `error …` naming them, exit 1; discarded → `ended …`, exit 3), else held until the session is over. The receiver answers an `end` that leaves other agents editing itself (`agentEditPartEndedText`: whose part is done, who still edits) and only notifies the UI. The last agent's `end` finalises the session: the receiver starts its sandbox, answers with what finalising asks (`agentEditFinalisingText`), and tells the UI (`agentEditsFinalisingMsg` → `handleAgentEditsFinalising`, which answers the waiting agents "finalising — check it" via `answerAgentEditWaiters`). Checks before the last are answered by the receiver too; the last check — or an older session's last end — comes here, and the session is the user's: the ready prompt lists each check (`checkLines`). A fix during finalising sends `agentEditsReopenedMsg` (`handleAgentEditsReopened`: the waiting agents hear it is back to editing). Under the **agent applies** policy it applies at once and answers once the files are written — unless a check failed (`failedChecks`: the user decides, with a notice), or a file builds on another session still pending (`pendingBaseSessions`): applying would write that session's edits too, which the user never agreed to, so the session opens for review instead, with a notice and the reason in the agent's reply. Under **review first** it answers that the user is reviewing. A user already on the session's live review stays there, and it unlocks with a notice summing up each check (`agentEditsFinishedNotice`). Otherwise, when the user lets sessions start directly, the staged review opens at once with a notice. A user in the plain edit or query view (`canAutoJumpToAgentReview`) is taken back to the review too. Anywhere else it offers `agentEditsReadyChoice` (Review edits / Later); with another overlay or a review session up, only a notice points to Ctrl+T. **Later** answers any waiting agent with `deferAgentEdits`: `ok waiting — the user set edit session … aside for later` (exit 4). The session stays staged, so a new `wait` blocks until the real apply or discard. A `wait` on a session with comments it has not heard is answered at once with them (`deliverEditComments`). (A round an older editor logged as a plain change request and nobody answered yet is told the session is open for edits: `agentEditCommentsReopenedReply`.)
- **Live review from the start.** The receiver marks a session's first edit (`agentEditsChangedMsg.started`, with the policy read on arrival). Under review first, `handleAgentEditsChanged` then opens its review straight away, but only from the plain edit or query view (`canAutoJumpToAgentReview`), since leaving a bar, an overlay or another view would throw away what the user was doing. It also waits until the user has not typed for `typingPause` (1.5 s), so a keystroke meant for the editor never lands on the review's `a`/`x`/`r`. Elsewhere there is only a notice and the header label. Every later change to the session on screen refreshes the review (`refreshAgentEditReview`, agent_edit_review.go).
- **Questions and changes are comments.** There is no separate "request changes": the user comments on the staged lines (review_comments.go). A comment never takes the session from the user — a ready one stays ready, `a`/`x` still work, and plain questions and chat cost nothing. Its agent answers beside the lines; only when a change is needed (the user asks for one, or the agent sees one after answering) does the agent stage it, and that first edit sends the ready session back to editing (staging), locking the review again while it works.
- **The header label animates** while any session's agents edit or check it. `withAgentEditsTick` (wrapped around the agent-edit messages in `Update`, and started from `Init` for sessions left working by an earlier run) starts one `agentEditsTickMsg` chain. `handleAgentEditsTick` advances `agentEdits.frame` every 150 ms and stops once no agent works, so an idle editor never ticks. An agent blocked in `edit_wait` does not animate: the label, the review hint and the decision panel show the still `agentWaitingIcon` (💤) instead, since a wait can last hours and every tick redraws the whole editor. A wait that gives up schedules one redraw (`agentEditsWaitGraceMsg`) for when `agentEditWaitGrace` passes, so the label clears without a tick. A click on the label opens `openWorkingAgentEditReview`: the newest working session not on screen, else the newest ready one.
- **Read-only staged files.** `stagedReadOnly` is the open file with unsettled staged edits (`stagedFiles`) and a clean buffer. It is computed, not stored, so nothing goes stale when `m.edit` is replaced. `handleEditKey` (`editKeyChangesBuffer`: typing, Enter/Backspace/Delete/Tab/Space, save/undo/redo), `editPaste`, search-and-replace and the revert command refuse with `refuseStagedEdit`, while moving, selecting, copying, finding and jumping still work; the status line reads `read-only · staged agent edits`. A buffer already dirty when the file got staged stays editable (applying then asks to replace or skip it) and locks once saved; the lock lifts once nothing is staged for the file, or its stack turns stale.
- `startAgentEditApply` is the one apply path for both policies. It claims the session with `staging.BeginApply`, so no edit lands while its files are written. A draft the user chose to replace is dropped in `handleAgentEditsFinished`, and only for a file that was actually written (`agentEditsFinishedMsg.replacedDrafts`). It, and `askApplyAgentEdits` before it, refuse a session some agent still edits (`agentsStillEditingText`) — discarding stays possible. The panel's finished rows are summaries (`store.SummarizeAgentEdit`, loaded by `loadAgentEditsFinishedCmd`, numbered by `finishedGen` so only the newest load lands); opening one as a trace loads its whole record off the UI goroutine. The user can stop waiting from Ctrl+T › agent edits with `f` (`askForceEndAgentEdits`, then `staging.ForceEnd` off the UI goroutine; `handleAgentEditsForceEnded` offers the ready prompt). The panel's pending rows say how many agents still edit and each one's part (`agentState`), and `stillEditing` and `checking` (rebuilt with `pending`) drive the header's `✎ agent editing…` / `⚙ agents checking…` label (`headerAgentEditingLabel`, its own colour) and the review's hint: `agents still editing` (no apply), or `agents checking · a apply anyway` (the apply prompt then says whose checks it skips). `f` works in both stages: it stops waiting for the agents still editing, or skips the checks still to come. The panel row of a finalising session counts the checks in and shows each agent's result.
  - The open buffer's file is applied on the UI goroutine by `applyAgentEditToBuffer`: the staged content replaces the buffer as one undoable snapshot (the `applyConflictChoice` pattern), then `saveEdit`, so undo brings back what the user had. This happens only while `staging.ApplyCheck` allows it (the disk still matches the base, and every layer below still holds what this one built on); the layers below it are settled with the rest, off the UI goroutine.
  - A file built on a pending session is written with that session's edits in it. `agentEditApplyChoice` says so per file (`stackedAgentEditLines`) and its button reads **Apply both**. The lower session stays pending with that file settled.
  - Files already settled by a session stacked on this one are left alone.
  - Unsaved work — the dirty buffer, or another tab's draft — is skipped when the agent applies. When the user applies, a first step asks (`agentEditUnsavedChoice`): replace it (the draft is dropped; the buffer keeps it in undo) or skip those files. The apply popup then follows, saying which was chosen (`applyReplaceUnsaved`).
  - **The apply popup asks for a git follow-up.** `agentEditApplyChoice` offers **Apply only / Apply & commit / Apply & new PR / Cancel** when every staged file is in a git repo the editor knows of. `agentEditRepos` answers from `workspaceIsRepo` and `deepestRepoFor`, with no disk read. Otherwise the choices are Apply / Cancel. The follow-up behind each choice sits in `applyFollowUps`, parallel to the choices, and goes through `startAgentEditApply` to `staging.Finish`. The editor never runs git. `agentEditOutcomeReply` appends the request to the agent's outcome (`agentEditGitFollowUpText`), so a later `wait` hears it too:
    - commit only the applied files on the current branch, with no new branch and no push;
    - or ask the user for a branch name, then branch, commit, push and open the pull request.
    The file list is capped at 20. Apply only adds nothing, and the agent then leaves git alone. The status bar says what the agent was asked, and whether it hears it only on its next wait. The panel's finished row shows `commit asked` / `PR asked`. The agent-applies policy asks for none.
  - Every other file is written by `Registry.ApplyFiles` off the UI goroutine, which also records the outcome (`Finish`).
- `handleAgentEditsFinished` lands an applied or discarded session. The end and every waiter hear the outcome (`agentEditSessionOver`), a pending review of it closes, the status bar shows the outcome (an error line when files were not written), git status refreshes, and the panel's finished list reloads.
- `handleAgentEditsChanged` follows the socket side: the pending list refreshes, a staged edit shows in the status bar, and a session the agent discarded ends for its waiters.

*Plus small helpers: `WithAgentEdits`, `gitFollowUpLabel`, `agentsWorking`, `agentsAnimating` (the label animates only within `agentEditsAnimationIdle` of the working sessions' last activity, `sessionLastActivity`), `agentEditsTick`, `agentEditsPendingRecord`, `refreshAgentEditsPending`, `stagedFilesOf`, `stagedFileNotice`, `agentsStillEditingText`, `startAgentEditForceEnd`, `loadAgentEditsFinishedCmd`, `handleAgentEditsFinishedList`, `cloneWaiters`, `unsavedAgentEditFiles`, `agentEditFileIsOpen`, `rootRelOf`, `startAgentEditDiscard`, `agentEditKeep`, `agentEditDiscardChoice`, `agentEditFileLines`, `resolveAgentEditsChoice`, `askApplyAgentEdits`, `askDiscardAgentEdits`, `askLeaveAgentEditReview`, `agentEditLeaveChoice`, `deferAgentEdits`, `agentEditDeferredReply`.*

#### agent_edit_review.go

- `enterAgentEditReview` opens review mode over an agent edit session (`review.agentEdits`), leaving any bar or view first (`enterAgentEditReviewOver` keeps the Ctrl+T details page under it; both check `canEnterAgentEditReview`, then `startAgentEditReview`). Each file is a `reviewFile` with a `staged` source, diffed from its content before the agent's edits to the staged content (`loadStagedReviewFile`: no disk, no git). `agentEditReviewFiles` builds the files, their notes and the file edited last, off the UI goroutine.
  - A pending session's review is **live** (`review.agentEditsLive`, following like a review session). `refreshAgentEditReview` re-reads the session after each change, one refresh at a time: one asked for while another runs sets `agentEditsRefreshDue` and runs when it lands, so a burst of edits costs a reload (with its per-file `ApplyCheck` disk reads) per round, not per edit; only the newest lands (`agentEditsRefreshGen`). `handleAgentEditReviewRefreshed` inserts new files in tree order (injected into the list), reloads the ones whose content or note changed in place (`stagedReviewSource` compared whole, before laying out its note; `loadGen` bumped, the previous diff kept while `reloading`), and follows the file edited last through `landReviewArrival`.
  - While the agents edit or check the session (`agentEditReviewLocked`, from the `stillEditing`/`checking` mirrors), `a` and `x` are refused with a status line. The decision panel reads `⠋ agents working` / `editing · <agents>` / `a x unlock when done` (`agentEditDecisionPanel`, animated with the header; `agentEditReviewHint` is the status-line form), and Esc leaves at once. Discarding or stopping a runaway agent stays possible from Ctrl+T › agent edits.
  - Its note is the edit log (`agentEditFileNote`), naming each edit's agent when several share the session. A pending file that cannot be written (`staging.ApplyCheck`: changed on disk, or a layer below changed or was discarded) also gets a warning, a file built on pending sessions says so (its diff shows only this session's changes), and a settled file shows its result; the check runs off the UI goroutine.
  - `handleAgentEditReviewPrepared` lays the notes out and lands like any prepared review.
  - Once its agents finished, a pending session's review takes `a` (apply all, after `agentEditApplyChoice`) and `x` (discard, after `agentEditDiscardChoice`) through `handleAgentEditReviewKey`, in either case, since a terminal may report Shift+A without text; questions and changes go as comments (Enter).
  - Esc doesn't just leave: it asks with `agentEditLeaveChoice` (Apply all / Discard all / Keep for later, and a line pointing to comments for questions or changes; Esc again keeps it). Apply all goes through the same apply popup as `a` (`askApplyAgentEdits`), since the user picks the git follow-up there. Keep for later leaves the review and answers the waiting agent like the ready prompt's Later.
  - The session badge (`agentEditReviewBadge`) sits in the header next to the working repo. The decision floats over the code in the review's panel (`agentEditDecisionPanel`, under the auto-drive switch in `reviewFloatPanel`, on the shared `floatPanel`): `a apply all · x discard all · Enter comment · Esc leave…`, titled `decide`, or `💤 agent waiting for you` (orange, on the panel's own background) while an agent waits on it. `reviewPanelPlacement` puts it at the pane's bottom right, and at the top once the cursor is at or below 65% of the pane, so it never covers the line under review; `withReviewPanel` splices it last, over the note box. When the pane is too small for it (`reviewPanelShown`), the status bar leads with the choice instead, highlighted (`agentEditDecisionHint`), ahead of the navigation hints, so a narrow window cuts the hints, not the decision. For the same reason, every review's status line draws its notice and error right after `@review` — a session that opened without asking says so there.
  - A finished session opens as a read-only **trace** (`agentEditsTrace`): before → final content, each file's result in its note.

*Plus small helpers: `agentEditReviewBadge`.*

#### external.go

- `handleExternalMessage` routes an edit session's `end`/`wait` to `handleAgentEditMessage` (agent_edits_replies.go) and other session requests to `handleSessionMessage` (external_session.go), refuses anything else while a review session runs, then resolves the request (`resolveExternal`: for `open`, the file stays reachable from the current root when it lies under it, otherwise the editor re-roots at the deepest nested repo holding it) and acts at once only from the plain query view. Anywhere else — editing, a bar, a special view, an overlay — it opens the choice overlay (`externalChoice`: the target, a highlighted `switches repo: a/ → b/` line, the draft note for a dirty buffer, a warning for a running op-command). A newer request supersedes an unanswered one; an unanswered `:rm` is cancelled, never confirmed.
- `carryOutExternal` backs out to edit/query, switches repo with `switchRoot` when needed, then `openFileAtLine` — or enters review against the base. An `open` that names a revision, or a diff session's step (against `HEAD` when it names none), then enters the diff view of the file against it (`enterDiff`); if the diff is refused (no repo), the file stays open and the record notes why. The base comes from the record (`diffBaseOf` maps the stored `HEAD` to the views' `""`), so a replay compares against the same revision, always with the current files. `saveExternalStatusCmd` records the outcome (`opened`, `reviewed`, `ignored`, `superseded`, `error`); replays from the history view leave the stored record alone. An open with a note sets `m.lineNote` on the landed line (see line_note.go); the confirm overlay shows the note's first line, and the reply says "with a note". With a base revision the diff opens first and a plain note shows once the user leaves it for edit mode; a diff session's step shows its box in the diff (see external_session.go).

*Plus small helpers: `WithExternal`, `diffBaseOf`, `deepestRepoFor`, `externalOutcome`, `lineNoteOutcome`, `resolveExternalChoice`, `supersedePendingExternal` (drops an unanswered request for a newer one; a session waiting to start hears it never will), `repoDisplayName`, `sendExternalReply`.*

#### external_session.go

A session an agent runs through the editor under one id, of one `kind` (`extmsg.SessionKind`): a note or diff session walks the user through code as a queue of open-with-note steps; a review session grows a live review instead (review_session.go). The agent sends every step up front — each request returns at once — and the user walks them at their own pace, so moving on never waits for the agent. `handleExternalMessage` hands every non-replay request with a `Session` to `handleSessionMessage`.

Every agent session announces its kind the same way, in its start prompt and in the notice when it starts without asking: `sessionKindBanner` gives the title (`REVIEW ·`, `TOUR ·` or `EDITS · agent … session <id>`) and a highlighted first line saying what it means for the files — a review is of changes already on disk, a tour changes nothing, staged edits are not written until the user applies them.

A session has one of two kinds, fixed by its first step (`externalSession.diff`). A **note session** (`--session=`) shows each step's file in edit mode; its steps never carry a base (extmsg refuses one). A **diff session** (`--diff-session=`) shows each step in the diff view against the step's base, `HEAD` by default — `handleDiffReady` keeps that diff even when the file has no changes (`diffSessionStepOn`), so the view never flips between diff and file from step to step. A diff that can't be built (no repo, bad revision) falls back to the file with the note, the reason in the status bar. The editor runs one session at a time.

| Request | What happens |
|---|---|
| `open`, no session running, id never seen | the session is created with this as step 1, `sessionChoice` asks **Start tour / Decline** (**Start review** for a review session) even from the plain query view, and the sender hears `step 1 queued`. Steps sent before the user answers queue behind it. When the user chose **start directly** (Ctrl+T › external › agent sessions, `externalMessageMsg.sessionAutoStart`), `autoStartSession` starts it at once instead, with a notice like `▶ TOUR · agent note session walk1 started`, and the sender hears that it started. |
| `open`, the running session's id | appended to `steps` (`step N queued`). If the user is past the last step, waiting, it shows at once. A session that already got `end` refuses it. |
| `open`/`review`, an ended id / another id while one runs or waits to start | `ended … stop sending steps` / an error naming the running session and its `end` command |
| `open`/`review`, the running session's id as another kind | an error naming the session's kind and flag |
| `review` of a review session | `file N queued` before the start; afterwards the file joins the live review (`file N added …`, or `refreshed` for a resent file) |
| `end` | `complete`: no more steps will come. Enter on the last step then finishes the session; if the user is already past it, the session finishes now. A review session stays open for the user and is saved to history now. |
| `wait` | joins `waiters`, answered when the session is over: `finished …` (the user went through every step) or `ended …` (closed or declined) |

- `externalSession` holds its `kind`, the queued `steps` (resolved `pendingExternal`s, each carrying `diffSession`), `current` (the step on screen; `len(steps)` = past the last, waiting for the agent), `started`, `complete`, and the `waiters`.
- `showSessionStep` puts a step on screen: it clears any choice overlay (an unanswered request superseded, `:rm` cancelled), then `carryOutExternal` leaves whatever the user is in, re-roots when the file is in another repo, and opens it with the note. A step whose file can't open any more is dropped and the next one shows. Starting the session (`resolveSessionStart`) shows step 1; Decline ends it.
- Keys, through `handleSessionStepKey` while `sessionStepVisible` (the step's box over the file in edit mode, or over the diff — `handleEditKey` and `handleDiffKey` both hand it every key first): Enter is `nextSessionStep` (the next queued step, `finishSession` after the last step of a complete session, else `waitForNextSessionStep`, which closes the box until the agent's next step arrives), Backspace shows the previous step, Esc ends the session (in the diff the user stays there; a second Esc leaves it). Arrows, paging and Shift+↑/↓ pass through to the view, and everything else, a paste included, is swallowed as read-only, so the box never drifts off its line.
- `endSession` closes the session, answers the waiters (non-blocking: reply channels hold one answer, so a sender that gave up never blocks the UI), and remembers the id and how it ended (`endedSessions`, the last 16, replaced rather than mutated), so a later step for it is refused instead of starting it again.
- A step's box is the line note with `session` set: titled `<id> · step 2/5 · L<n>` in orange, hinted by `sessionBoxHints` (`enter next`, or `enter finish` on the last step of a complete session; `⌫ back` after the first; `esc end`), at least `lineNoteSessionMinWidth` wide, and it survives opening another file (it shows again whenever its file is in edit mode, or in the diff view). The header shows `sessionBadge` (`● session …` or `● diff session …`) next to the working repo, in every mode: the step on screen of those queued, waiting to start, or waiting for the agent's next step. `sessionChoice` titles a diff session "TOUR · agent diff session" and names the first step's base.
- A replay from the history is never a session: it opens as a plain note.

*Plus small helpers: `sessionStepHint`, `externalSession.kindName`/`flag`/`requestsName` (the kind as the user and the CLI name it), `sessionFlag`, `completeSession`, `waitForSessionEnd`, `rememberEndedSession`, `endedSessionFor`, `endedSession.reply`.*

#### line_note.go / render_line_note.go

An external open's note, drawn as a bordered box next to the line it explains — like a hover popup, but non-modal: arrows, paging, clicks elsewhere and the wheel keep driving the editor, and the box rides along with its buffer line as the view scrolls. Esc closes it (its own layer in `handleEditKey`), opening another file or a newer request drops it, and `lineNoteVisible` hides it as soon as the buffer changes (`editRevision` vs `m.edit.rev`), since an edit above would leave it pointing at the wrong line.

- The note box is a shared component: `lineNoteOverlay.geometry` places it, `renderLineNoteBox` draws it with its `noteBoxLabels` (title, orange for a session step, close and scroll hints — `lineNoteHints` leaves empty ones out), and `spliceNoteBox` lays it over rendered rows. The edit and diff views use it through `overlayLineNote`; review mode through `withReviewNote` (review_mode.go). `geometry` is the one placement both `overlayLineNote` (renderFile, and renderDiff for a session step) and the mouse (`lineNoteScreenBox`/`lineNoteHit`) use. It takes the anchor and cursor as viewport rows, so the same math serves the file view (buffer lines) and the diff view, where `diffNoteRows` maps the note's buffer line to its diff row (`diffRowForBufLine`) and supplies the diff's gutter width. Only a session step shows over the diff (`lineNoteVisibleInDiff`); a plain note waits for the user to leave it, since Esc there must still mean "leave". The box starts `lineNoteMargin` cells right of the gutter, so line numbers are never covered, and is as wide as the note's widest line needs, between `lineNoteMinWidth` and the remaining width (capped at `lineNoteMaxWidth` for readable prose). It goes under the line, above it when only that fits, or flips to the side that keeps the cursor visible; when neither side of the line does, it steps just below (or above) the cursor, so the code being read is never covered. `geometryClearOf` is the same placement keeping a range of rows clear (review mode passes its selection): when no place leaves the whole range clear, the box takes the place covering the fewest rows, and a selection running on below the note's row sends it up first — over the row, then over the selection — instead of back to the bottom. The body is capped at `lineNoteMaxBodyRows` (8) rows and a third of the pane, short enough to step aside; a taller note scrolls with Shift+↑/↓ (which otherwise extend a line selection — `lineNoteScrollableBox` hands them to the note only when it overflows) or the wheel over the box (`scrollLineNote`), its bottom border showing the rows above/below, and a click on the box is swallowed so the cursor never lands under it.
- `layoutLineNote` wraps the note to the box's inner width with light markdown: headings bold aqua, `-`/`*`/`+` bullets and numbered items with a hanging indent, `>` quotes, fenced code blocks on the editor background (hard-wrapped, never word-wrapped), inline `` `code` `` and `**bold**` (`parseNoteInline`, `wrapNoteSpans`), and pipe tables. A table starts at a line with a `|` whose next line is a `|---|` delimiter row (`isNoteTableStart`) and runs while lines keep a `|`; `layoutNoteTable` draws it with a bold header, a `─┼─` rule and `│` column bars, sizing each column to its content and, when the table is wider than the box, taking cells from the widest column first (`fitNoteTableColumns`) so its text word-wraps onto more lines while narrow columns stay intact (`splitNoteTableRow` keeps an escaped `\|`). Widths count terminal cells, so wide runes never overflow, and every line is padded to exactly the inner width. The result is memoized in the note's shared `lineNoteLayoutCache` per width, so a frame costs a slice lookup until the pane is resized.

*Plus small helpers: `newLineNote`, `dismissLineNote`, `lineNoteVisibleInDiff`, `diffNoteRows`, `renderLineNoteBox`, `lineNoteHints`, `takeCells`, `hardWrapCells`, `padStyled`, `expandTabs`.*

#### external_history.go

- The history view (`modeExternalHistory`) is the review layout over records: `externalHistorySidebarList` lists them newest first as status-colored command badges, and the right pane is an `infoPanel` (`externalDetailLines`) with the command, the **git hash** it compares against (`HEAD` dimmed when none was sent), time, status and note, the numbered paths (each with the first line of its note, for a saved review session), and the raw message. File counts, in the list and the detail, are of distinct files (`recordFileCount`): a saved review session repeats a file once per note. Focus starts on the list (↑/↓ pick a message, `moveExternalSelection`); → or a click on the right pane focuses the details (`detailFocused`), where ↑/↓ and the wheel scroll them a line at a time (`rowCursor.scrolledBy`) and ← or Esc return to the list. The title hint and the status line (with the visible line range) show which pane has focus. Shift+↑/↓, PgUp/PgDn and Home/End work from either pane. Enter replays the selected message through `handleExternalMessage` (from this view the user is busy, so it confirms first).
- `loadExternalHistoryCmd` reads the history off the UI goroutine for both the view and the Ctrl+T panel's saved count, guarded by `externalHistoryGen`.

*Plus small helpers: `enterExternalHistory`, `exitExternalHistory`, `selectedExternalRecord`, `activateExternalHistoryRow`, `externalStatusColor`, `externalDetailSpan`, `renderExternalHistoryStatus`, `pluralize`.*

#### keys_inspect_external.go / render_inspect_external.go

The Ctrl+T `external` section: the socket's status, the global on/off switch, whether agent sessions ask before they start, the history limit, and this project's saved count with the way into the history view.

- `handleExternalPickerKey`: ↑/↓ over the settable rows; Enter toggles messages, toggles **agent sessions** between ask first and start directly (`setExternalSessionAutoStart`), edits the limit in place (`handleExternalLimitKey`: digits only, 1–100, Esc keeps the old value), or opens the history.
- `saveExternalSettingsCmd` writes the global settings off the UI goroutine; a lowered limit also trims this project's history at once. `inspectExternalCommand` is the bar form: `ext on|off`, `ext sessions ask|direct`, `ext limit <n>`, `ext history`. In single-file mode the window never listens, so the panel shows **accept messages** as disabled and both the toggle and `ext on|off` are refused — the global switch, which folder windows share, stays as it was.

*Plus small helpers: `loadExternalSettingsCmd`, `handleExternalSettings`, `setExternalEnabled`, `setExternalSessionAutoStart`, `setExternalHistoryLimit`, `renderInspectExternal`.*

#### keys_inspect_agent_edits.go / render_inspect_agent_edits.go

The Ctrl+T `agent edits` section.

- **Tables.** The panel has two tables, and ↑/↓ run across both:
  - **settings**: what happens when an agent ends a session (**review first**, the default, or **agent applies**), and how many finished sessions each project keeps (1–100, default 20);
  - **history**: the sessions themselves, pending first, then finished, newest first.
- **Keys** (`handleAgentEditsPickerKey`):
  - Enter toggles the policy, or edits the keep limit in place (`handleAgentEditsKeepKey`).
  - Enter on a session opens its details page.
  - `a` / `x` apply / discard a pending session (a session an agent took back for comments reads `back to its agents for comments` until it ends it again). `agentEditSessionAction` handles these keys for the list and the details page.
- **Details page** (agent_edit_detail.go, render_agent_edit_detail.go). `agentEditsPicker.detail` (an `agentEditDetailState`, replaced, never mutated) replaces the list while it is open. It holds the whole session: a pending one from the `pending` mirror, re-read on every refresh (`syncAgentEditDetailWithPending`). A finished one is loaded from the log off the UI goroutine (`loadAgentEditDetail`, numbered by `agentEdits.detailGen` so only the newest load lands), since the list holds summaries. A session that finishes while its page is open shows its summary once the finished list lands, then its whole record (`syncAgentEditDetailWithFinished`). `agentEditFactsOf` counts the files, edits and lines once per record, in total and for each agent (`agentEditFacts`), so a frame never walks the edit logs. `renderAgentEditDetail` draws it without naming any file (the review lists those):
  - The first row (`agentEditReviewRow`) is the only one Enter acts on. It opens the review over the page (`enterAgentEditReviewOver`): live for a pending session, a read-only trace for a finished one. The review keeps `modeInspect` as its `previousMode`, so leaving it comes back to the page, and its hints say so (`reviewLeaveTarget`).
  - Then the status (`agentEditStatusBadge`), the stages timeline (`agentEditStageLines`: editing → checking → ready → applied or discarded, each with its time and how long it took; the stage the session is in counts its time so far, and a stage a finished session skipped is dimmed), the changes (`agentEditChangePieces`), the session built on, the policy that finished it, the times comments sent it back, with their threads (`agentEditRequestLines`, `reopenedFor`) and the git follow-up (`agentEditGitPieces`).
  - An agents table (`agentActivityLines`) gives each agent's state and time in the session, its share of the edits (`lineCountPieces`), and its check.
  - Esc or ← go back to the list, on the same row. A pending session takes `a` / `x` / `f` here too.
- **Saving.** `setAgentEditPolicy` and `setAgentEditKeep` save through `saveExternalSettingsCmd`; a lowered keep also trims the finished sessions at once.
- **Bar.** `inspectAgentEditsCommand` is the bar form: `edits review|apply`, `edits keep <n>`, `edits discard <session>`.
- **Rendering.** `renderInspectAgentEdits` draws the settings rows and the history as a `panelSection`. It windows the session rows around the selection: each takes two lines with its rule, under `agentEditsPanelChrome` lines of the rest (`agentEditSessionRow`, `agentEditPendingState`, `agentEditTime`).
- **Single-file mode** has no registry, and the panel says so.

*Plus small helpers: `agentEditsPickerRowCount`, `agentEditsSessionAt`, `openAgentEditDetail`, `closeAgentEditDetail`, `withDetailRecord`, `handleAgentEditDetailLoaded`, `handleAgentEditDetailKey`, `agentEditDuration`.*

### Overlays

#### float_panel.go

A shared floating panel any mode can lay over its content — the staged review's decision panel is the first user.

- `floatPanel` is a title on the top border plus key → label rows (a row without a key is plain text, one with `segments` is drawn as styled runs, a `rule` row divides sections with `├──┤`), drawn on the chrome background with the keys in one yellow column, padded inside the border (`floatPanelPaddingX` cells each side, `floatPanelPaddingY` blank rows above and below); `render` makes every row exactly `width()` cells — at least `minimumWidth`, so a panel whose rows change between states keeps its size.
- `floatPanelPlacement` puts it at the pane's right edge (2-cell margin), at the bottom — or at the top once the cursor's pane row is at or below `floatPanelFlipAt` (65%) of the pane, so the panel never sits on the line being read. It refuses a pane too small to float it and still read the code beside it; callers then fall back (the review puts its decision back in the status line).
- `spliceFloatPanel` draws it over rendered rows with `spliceOverlay`.

#### keys_grep.go

Repo-wide content search (Ctrl+G); its state is one `grepState` on the Model (`m.grep`). Everything expensive is async and generation-guarded: the file snapshot streams in per-batch Cmds, and searches are debounced then scanned in the background.

- `openGrep` opens the overlay immediately and starts the snapshot load; it refuses from a dirty edit buffer (Enter on a hit opens another file, which would silently discard edits) and from a cold corpus.
- `openGrepOver` is the scoped variant: the overlay over an in-memory file set (review mode's rows), searchable at once with no loading. `grepTarget` says where Enter on a hit goes — the project grep opens the file; the review grep hands the hit back to review (`reviewGoToGrepHit`). Both start from `beginGrep`, and `newGrepFile` prepares content for either source.
- `grepLoadBatchCmd` reads one 512-file batch of the corpus on `forEachParallel` (parallel.go: at most NumCPU workers taking the next index as they free up, each writing its own result slot so order is kept — the shared pool review loading uses too); `handleGrepBatch` appends it (capped at 10k files / 200MB), schedules the next batch, and re-searches the grown prefix when a query is active — completion always fires a final covering search, the guarantee that displayed results span the whole snapshot.
- `queueGrepSearch` registers a query change: a generation bump invalidates earlier debounce ticks so only the last keystroke's tick (100ms) fires a scan; old results stay displayed until new ones land, so no flicker.
- `grepSearchCmd` scans the snapshot with a worker pool sharing one compiled regex (regexp pools match state internally since Go 1.12), merging per-worker hits in corpus order.
- `appendGrepHits` scans whole content instead of line-at-a-time (regexp's literal-prefix fast path), resuming at the next line start after each hit so same-line matches dedupe and empty-width matches still terminate.
- `handleGrepKey` supports a *multi-line* query, edited through the shared `multiLineInput` (multiline_input.go): Ctrl+J or Shift+Enter inserts a newline, and ↑/↓ move within the query before falling through to the result list; Enter opens the selected hit at its line (or, for a review-scoped grep, lands on it in review).
- `closeGrep` releases the snapshot — it can hold hundreds of MB.
- `refreshGrepPreview` keeps the selected hit's preview current: the line split lands synchronously (the preview text must render this frame) and the whole-file tokenize runs in a `tea.Cmd`, landing as `grepPreviewMsg` guarded by `grep.gen` + the selected rel — a per-arrow-key synchronous tokenize stalled key handling on large files. Rows render plain until it lands.
- `grepSelectedFile` resolves the selection via `grep.fileIndex` (rel → snapshot index, maintained as batches land) — the renderer calls it every frame, so a linear scan over up to 10k files was per-frame work.

*Plus small helpers: `handleGrepTick`, `handleGrepResults`, `handleGrepPreview`, `buildLineStarts`, `lineForOffset`, `grepPaste`, `grepInsert`, `grepLineCol`, `grepOffsetAt`, `grepMoveCursorLine` — tick/result landing, offset math, and query-cursor plumbing.*

#### keys_opmode.go (Ctrl+R)

The operation overlay runs a saved op-command against the open file. It only opens while a file is open, because `{$fpath}` and `{$dpath}` need one. `opSystemValues` builds both from the *workspace*-relative path (`activeRepo` joined with `openRel`), not the Ctrl+W repo-relative one, because commands always run from the workspace directory. It moves through three stages (`opModeState.stage`):

- **pick**: fuzzy search over the commands for the open file (`opCommandsForOpenFile`): those whose TYPE matches it (`opcmd.MatchFileType`), where a command naming the type replaces a `*` command of the same name. When saved commands exist but none apply, the box says `no op-commands for <type> files` and how to fix it. The fuzzy search runs over command names. This reuses `fuzzy.Prepare`/`Filter`, and rows show the template dimmed. The query is `name [args…] [-- flags]`: `opQueryParts` splits it at the first space, and only the name part filters. `setOpQuery` re-filters and resets the selection only when the name part changes, so typing args never moves the chosen row. With inline args, the box previews the exact command line, or the error (`opInlinePreview`). Enter calls `selectOpCommand`:
  - With inline args that fit the template (`test 10`), the command runs at once. If they don't fit, the args stage opens pre-filled with them.
  - Without inline args, a template with no `{$n}` runs immediately; otherwise the overlay moves to the args stage.
- **args**: the user types the arguments. Under the template, `renderOpArgLines` describes the arguments with the same `opcmd.Bind` the command preview uses:
  - Once the typed values bind, it shows what each index receives: `$1 a · $2 master (default) · $3 b · $4 (omitted)`. This makes it visible whether the values filled only the required args or went in order. Words after `--` follow as `-- -v (appended)`.
  - Before that, it shows the spec (`$1 required · $2 = master`, and `$2 optional: -P $2` for an argument only a `{#"…"}` fragment uses). When the template mixes required and optional args, it adds `type 2 values for $1 $3, or up to 4 to fill $1…$4 in order`.
  - These lines, and errors (`renderOpError`), wrap rather than get cut off. `renderOpCommandLine` splits the typed args with `opcmd.SplitArgs` (the words after `--` are passed to `Render` as extras), adds the system values, and renders the template every frame with defaults filled in, so the box shows either the exact `$ command` or the error (`needs 1–2 args, got 0`). Enter runs it. Esc goes back to the picker with the query kept. A template whose arguments are all optional still opens this stage, and Enter on an empty line runs it with the defaults. Only a template with no arguments at all runs straight from the picker.
- **run**: `runOpCommand` bumps `opRunGen` and starts the process (see opmode_run.go). `handleOpRunMsg` appends output and re-arms the wait until the done event arrives. A message with an older generation is dropped, which also ends its wait chain. While the run view is open, ↑/↓/PgUp/PgDn/Home/End scroll back through the output; End returns to following the tail.

Every stage names its target, the open file (the active tab), not whatever the tree highlights. The pick and args boxes show `file <path>` with the same workspace-relative path `{$fpath}` receives (`opTargetPath`, cut from the left so the file name survives). The run box writes it on the divider under the command (`renderOpRunTargetDivider`, a label inside the divider row so `opRunLayout` and link clicks are unaffected). Commands read the file from disk, so `opTargetUnsaved` (the `tabDirty` signal that turns the tab red) adds a yellow "unsaved changes — the command reads the saved file" line. The run records `target` and `unsaved` at launch and marks the divider `· unsaved edits not included`.

Both text inputs, the pick query (`queryCursor`) and the args line (`argsCursor`), edit through `editLineInput` (line_input.go, shared with every bar): ←/→ move the cursor, Home/Ctrl+A and End/Ctrl+E jump to the ends, Backspace and Delete remove around the cursor, and typing or pasting inserts at it. A query edit goes through `setOpQuery`, so fixing a typo in the middle of the name re-filters and editing the args part leaves the selection alone.

`closeOpMode` (Esc, or `quit`) cancels a still-running process and bumps `opRunGen`, so the cancelled run's last messages are dropped.

*Plus small helpers: `openOpMode`, `refreshOpMatches`, `handleOpArgsKey`, `handleOpRunKey`, `opRunState.status` (the footer text, and whether it is green or red).*

#### opmode_links.go

Clickable links in the run output.

- `findOutputLinks` finds `http(s)://` URLs in a display line and returns their rune spans. Sentence punctuation after a URL is trimmed. A closing `)`, `]` or `}` is trimmed only when the URL didn't open it, so `(see https://x.dev/a)` loses the `)` but `…/Go_(language)` keeps it. It runs on the *tab-expanded* line (`opDisplayLine`, at the all-files tab size), so rune columns are screen columns.
- `handleOpMouse`: while the op overlay is open it owns the mouse (`handleMouse` routes to it before the generic overlay early return). Only a left click in the run stage acts. A click on a link sets the `opening <url>` notice and opens the URL through the injectable `m.openBrowser` (`browser.Open`) on a Cmd. A failure lands as `opLinkOpenedMsg` and shows in the status bar.
- `opRunLinkAt` maps a cell back to a link using the same `opRunLayout` the renderer draws with. The main pane starts at `(sidebarWidth+1, 2)`. The box is centred the way `lipgloss.Place` centres (floor of half the gap), then the border and padding are skipped. From there it finds the output row, the line through `visibleRange`, and the link span under the column. A link cut off at the box edge still opens its full URL.

#### opmode_run.go

- `opRunState.execute` runs `sh -c <command line>` in the workspace directory (`workspaceRoot`, never the Ctrl+W repo root). stdin is `/dev/null`, so an interactive tool can't hang. stdout and stderr are merged into one pipe. The process runs in its own process group, so cancelling SIGTERMs the shell's children too. `WaitDelay` limits how long a child that ignores the signal, or keeps the pipe open, can block.
- A reader goroutine sends output chunks into a bounded channel, so a fast producer is slowed down rather than buffered without limit. Sends give up once the run is cancelled, because nobody drains the channel after Esc and a blocked send would leak the goroutine.
- `next` blocks for one event, then folds whatever else is already queued into the same `opRunMsg` (up to 64 KB). A chatty process therefore costs a few frames, not one frame per write.
- `opRunOutput` turns raw output into display lines. It strips ANSI escapes and treats CRLF as a newline, including when the CR and LF arrive in different chunks. A bare CR rewinds the current line, so progress bars redraw in place. Only the last ~5,000 lines are kept, trimmed in batches.

*Plus small helpers: `newOpRun`, `startOpRunCmd`, `waitOpRunCmd`, `send`, `pushLine`, `displayLines`.*

#### jump.go (definition picker)

- `jumpToCandidates` handles the 0/1/many outcome shared by every lookup: zero errors, one jumps, many open the picker overlay (capped at 50) with a preview and a precompiled token-highlight regex.
- `refreshDefPickPreview` fires the selected candidate's preview load — a disk read plus whole-file tokenize — as a `tea.Cmd`, landing as `defPickPreviewMsg` guarded by `defPickGen` + the selected rel (each arrow key changing the file used to pay both synchronously in the key handler). Re-fires only when the selection changes file.

*Plus: `handleDefPickKey` — ↑/↓/Enter/Esc over the picker.*

#### render_overlay.go

- `renderGrepOverlay` is the largest overlay: top ~60% a syntax-colored preview of the selected hit, a divider, then the (possibly multi-line) query input and the result list, with loading/searching states in both panes.
- `renderPreviewRows` renders a highlighted code window with the target line ~40% down and regex matches overlaid — shared by the grep overlay and the definition picker, which is why the two previews look identical.
- `renderGrepInputRows` renders the multi-line grep query through `multiLineInput.rows`: the cursor on its own line/column, long queries windowed around the cursor.
- `renderFuzzyOverlay`/`renderFuzzyRow` draw the Ctrl+P/Ctrl+U finder (titled by `fuzzyPromptLabel`, which prefixes the Ctrl+U title with the number of uncommitted files listed, e.g. `32 uncommitted`), computing matched-rune bold positions only for the visible rows rather than during filtering, and rendering contiguous matched/unmatched runs in one lipgloss call each (a call per rune was width×rows ANSI emissions per frame).
- `renderSplash` is the cold-start page: name, version, and an animated indexing spinner while the index builds.

*Plus small helpers: `renderMessageOverlay`, `renderDefPickOverlay` — centered modal boxes. Decisions (`:rm`, external requests) go through the shared choice overlay instead.*

### LSP integration

#### complete.go

- `requestCompletion` syncs the server to the current buffer via a direct `DidChange` (not `flushBurst` — completion must not fragment the undo history mid-word; the content comes from the rev-keyed `contentJoined` memo, not a fresh join, and is not hashed) and fires an async `textDocument/completion`; `handleCompletion` drops the answer if the file, cursor line, or identifier start moved while it was in flight.
- `filterCompletions` narrows the server's raw list by the identifier prefix under the cursor, sorted by SortText; `acceptCompletion` replaces the prefix by selecting it and letting `insert` overwrite.
- `afterEditType` is the popup lifecycle after each typed rune: `.` and identifier chars (re)request or refilter, `(`/`)` manage the signature pin, anything else closes the popup and lifts an Esc suppression.
- `pinSignatureOnParen` implements the pinned signature row: typing `(` after a known function keeps a one-row label+signature overlay visible while arguments are typed, matching the word before the paren against the popup's candidates (or the just-accepted item). `sigCloseParen`, `sigAfterBackspace`, and `sigCheckCursor` track paren depth and cursor position so the pin drops exactly when the call is closed or left.

*Plus small helpers: `isIdentRune`, `identStart`, `isIdentifierText`, `completionDetail`, `completionOrigin`, `completionSortKey`, `completionKey`, `afterEditBackspace`, `dismissPopup`, `closeCompletion`, `sigUnpin`, `completionMatchesWord` — identifier predicates, column extraction, and popup/pin state resets.*

#### jump.go (Ctrl+J / Ctrl+O)

- `jumpToReference` (Ctrl+J) is a priority ladder: a path-shaped token that names a real file opens it (servers don't resolve bare paths); a cursor on an identifier queries `textDocument/definition`; a cursor on nothing tries a quoted path elsewhere on the line, then snaps to the nearest identifiers and retries (bounded at 4).
- `handleDefinition` lands the async answer — LSP-strict: when a server exists its answer is final, no plausible-but-wrong heuristic fallback. A definition resolving to the cursor's own line (or an empty answer on an identifier the cursor sits on, as kotlin-language-server produces on declarations) pivots to `requestReferences` — the "who uses this declaration?" question. `handleReferences` lands that, excluding the definition line itself. Both accept diff/blame modes too, since Ctrl+J there fires the same lookups, and both drop an answer whose tagged `rel` no longer matches the open file — a tab switch mid-flight would otherwise interpret it against the wrong buffer. Rooted at a Ctrl+W repo, a definition the server found only in another repo (`collectInRootCandidates` drops everything outside the root) reports "definition is outside repo x" rather than "not found".
- `resolveJumpPath` tries a token as a file path relative to the current file's directory then the root, stat-first and root-jailed, probing configured language extensions and `index.*` files for extensionless imports.
- `jumpLinePath` scans the cursor line's quoted spans for one that resolves to a real file — the fallback that makes Ctrl+J work on import lines even when no language server answers.
- `jumpToLocation` pushes the origin frame (including a diff/blame-review origin, base and position) and lands at the target — same-file jumps just move the cursor; cross-file jumps go through `openJumpFile`, and a failed jump leaves no stack residue.
- `jumpBack` (Ctrl+O) pops the trail; a frame that originated inside a diff or blame view *re-enters* that view, re-deriving it (the buffer may have changed at the jump target) with the pending position restored when the recomputed rows land.
- A review diff refuses a file larger than `maxReviewFileBytes` on either side: the working tree's, and the base's (`diffAgainstRevision`'s `maxBaseBytes`; the single-file diff view passes none).
- `openJumpFile` is `openFileAt`'s jump-flavored sibling: it goes through the same `showFile` (so LSP close/open, draft stash/restore and clearing diff/preview state are identical), but passes a `jumpLanding`, which keeps the jump stack intact and lands at an exact cursor and scroll.

*Plus small helpers: `jumpToken`, `looksLikePath`, `statRegular`, `probeExtensions`, `collectInRootCandidates`, `maxJumpTries`, `noServerError`, `requestDefinition`, `lspLookupError` — token extraction, path probing, candidate collection, and error wording.*

`renderSegmentsBg` writes each highlighted token through `renderSegmentRun`: the token's text between its style's escape sequences, cached per style (`segRunEnds`, cut from lipgloss's own rendering of a sentinel), instead of a `Style.Render` per token per frame, which re-measures, re-wraps and re-borders every run. Styles lipgloss draws differently from plain wrapping (underline and strikethrough style spaces apart) and text with line breaks still go through `renderRun`; a test pins the output byte for byte.

Diagnostics themselves land in `Update`'s `lsp.DiagnosticsMsg` branch (app.go), keyed by rel path, and are summarized there once (`indexDiagnostics` → `diagIndex`: error/warning counts, worst severity and first diagnostic per line), so the gutter dots and status-line counts (render.go's `diagSummary`/`diagAtLine`) read the summary instead of rescanning every frame.

### Rendering

#### render.go

- `View` wraps `render()` in a `tea.View` with alt-screen, mouse cell-motion, and focus reporting (which is what feeds the git-poll pause).
- `render` is `composeFrame(renderFramePieces())`. `renderFramePieces` renders the header, the sidebar body, the main body chosen by overlay-then-mode priority (with the tab strip), and the status rows; panes tile the full width so no terminal-default stripe shows. The sidebar body is always `renderSidebarList` over whatever `sidebarListForMode` built.
- `renderHeader` builds the top row from `headerLayout` (title and labels, shared with the click test `headerAgentLabelHit`, so a click on the animated agent label lands where it is drawn): the version and the opened directory, then, directly after the path (left side, where the eye already is, not pushed to the far edge of a wide terminal), a bold orange `working repo: x` label when Ctrl+W has rooted the editor at a nested repo, and the agent session the user is in (`headerSessionBadge`: the live review session's or agent edit review's badge in review mode, else the running note/diff/review session's). The badge lives here rather than in the status bar, which the mode's own counters and hints already fill. Styling the labels apart from the title means the row is padded by hand rather than through `Width()`, and a row wider than the terminal cuts the title first so the labels survive (then the labels from the end).
- `renderStatusLine` is the per-mode bottom bar; `renderEditStatus` the edit variant (filename, saved/editing, diagnostics, position, hints). `actionHints` builds chord hints from the live keymap: the compact "Ctrl+ S save, F find" form while every key is a plain Ctrl+letter, full labels ("F5 save · Ctrl+F find") otherwise. The `@exec`/`@inspection` bars pre-pad in their own background so the chrome padding doesn't repaint them.
- `renderFile` is the main file renderer: line-number gutter with diagnostic dots, viewport following the cursor via `fileViewportTop` (the shared function that keeps renderers, paging, and mouse math agreeing on what's on screen), the cursor line via `renderEditLine`, and — in edit mode — the completion dropdown or pinned signature spliced over the rows, then an external note's box (render_line_note.go).
- `renderRun` is how the line renderers emit a run of file text: tabs draw at the file's tab size (`tabWidthFor`, from `config.TabWidthFor`) instead of lipgloss's fixed 4, by setting the style's `TabWidth` only when the size differs and the run holds a tab, so the common path costs nothing; the run itself goes through `renderStyledRun`. `plainWindow(Styled)`, `renderSegments(Bg)`, `renderEditLine`, `renderSelectedLine`, `renderSearchLine`, `renderDiffCursorLine`, `renderHighlightedLine`, `renderDiffDocument` and `renderPreviewRows` all take that size; callers pass the open file's, or the previewed file's for the grep and definition previews. Row windowing still counts a tab as one column, and `fitPaneLines` cuts whatever a wide tab pushes past the pane.
- `renderSelectionRow` draws a row a selection covers, for edit (`renderFile`) and review (`renderDiffRow`) alike, from `textSelection.columnsOn`: the cursor row through `renderEditLine` with its share of the selection, a wholly selected row through `renderSelectedLine`, a partly selected one (a multi-row selection's other end) through `renderPartlySelectedLine` on the row's own `rowBackground` (`plainRowBackground`, or the diff row's tint via `diffRowBackground`). `renderEditLine` and `renderPartlySelectedLine` share one run renderer, `renderSelectableLine`, whose cursor is optional: without one there is no horizontal window, like every row but the cursor's. `editing` covers `modeExec`, so a selection stays drawn behind the Ctrl+E bar.
- `renderEditLine` draws the cursor line with a horizontal window that follows the cursor. The line keeps its syntax colours: each token is drawn in its own colour on the faint cursor-line tint (`hexLineHl`), or on the selection background (`hexSelection`) where selected, and only the cursor cell is inverted. Runs are cut where the region (line / selection / cursor) or the syntax segment changes, so it emits about one Render per token instead of one per column, a deliberate ANSI-call-count optimization repeated across the renderers. `editLineSegmentColumns` maps window columns to segments and ignores a row whose segments don't add up to the line (a stale row after an edit renders plain until the rescan). `lineSegments` is the shared accessor for a line's cached highlighting.
- `renderSearchLine` renders a line with syntax segments, match backgrounds, and replace-preview spans layered by priority (preview > matches > syntax), batching consecutive same-style columns into runs; it serves the search view, the previews, and both overlay code panes.
- `overlayCompletion`/`overlaySignature` splice the dropdown/signature box onto rendered rows with ANSI-aware slicing (`spliceOverlay`, shared with the conflict picker, the note box and the float panel: it keeps the row's cells on either side), anchored at the identifier/call column, flipping above the cursor when there's no room below; `completionLayout`/`completionRow` size and draw its label/signature/origin columns.
- `renderSegments`/`renderSegmentsBg` window styled segments through a rune range, threading a row background so diff/conflict tints cover text and EOL padding alike; `segStyleWithBg` memoizes the lipgloss style per (color, background, attrs) combination in the package-level `segStyles` map — renderSegments runs for every visible row of every frame.
- `renderSearch` draws the search body: scrolls to the focused match (or holds the edit position when there are no matches yet) and, in search-exec mode, splices the live replace preview in. The line split and per-line match buckets come from `matchCache`'s memos rather than being rebuilt per frame.
- The bottom of the file holds the entire Gruvbox-derived palette and every lipgloss style — the single place colors are defined.


*Plus small helpers: `padStatusRows`, `diagSummary`, `diagAtLine`, `withNotice`, `renderExecSugs`, `renderQueryMain`, `renderQuerySuggestions`, `renderTabStrip` (window math delegated to `tabStripWindow`/`tabLabel`, shared with the tab click hit-test), `fileViewportTop`, `renderContentLine`, `plainWindow`, `plainWindowStyled`, `renderSelectedLine`, `clampByte`, `renderInputLine`, `renderInputLineStyled`, `padTo`, `truncateRunes`, `pad`, `segStyleFor`, `colorFor` — row assembly, windows, input-line drawing, and padding/truncation utilities.*

#### pane_compose.go

- `composeFrame` lays out a frame exactly as `JoinVertical(header, JoinHorizontal(sidebar, main), status)` of the two `paneStyle`-rendered panes did, byte for byte, but writes the rounded borders and background fill itself into one builder. lipgloss measured, wrapped, aligned and bordered every line of the frame several times over (about 10 width passes per line, most of a frame's cost); now each body line is measured once. The border and background escape sequences (`paneChrome`) are cut once from `paneStyle`'s own output, so a theme change in `paneStyle` carries over. A pane too small for the fast path, or with a line wider than its inside, still goes through lipgloss. A test compares every case with the lipgloss composition.
- `fitPaneLines` cuts every line of a pane body to the pane's width in terminal cells and returns each line's width for `composeFrame`. Row renderers window text by runes, but a tab or a wide rune takes more than one cell; an over-wide row would wrap inside the pane and spill its tail into the next row's line-number gutter. Tabs become the 4 spaces the pane draws before the cut, so a tab line is measured as drawn.

*Plus small helpers: `framePieces`, `framePane` (`newFramePane`, `rowCount`, `writeRow`, `paneWidth`), `currentPaneChrome`, `joinedRows`, `maxOf`, `writeSpaces`.*

#### style_runs.go

- `renderStyledRun` is `style.Render(text)` for one line of text through cached escape ends, the `segRunEnds` idea for any plain text style: colours and text attributes only, no box (width, padding, margin, border), underline, strikethrough or link. Line gutters, diff marks, `renderRun` and the end-of-line fill use it; every visible row went through lipgloss's whole render pipeline 2–4 times a frame before. The cache (`styleRunEnds`, keyed by `styleRunKey`) is a `sync.Map` because previews and review documents render on `tea.Cmd` goroutines too. Anything else, and text with tabs or line breaks, falls back to `Render`. A test pins it byte for byte.

*Plus small helpers: `styleRunKeyOf`, `comparableColor`, `runEndsOfStyle` (shared with `runEndsOf`).*

#### sidebarlist.go

The left pane is one list. File tree, inspection menu, and preview outline each build rows; scrolling, the selection bar, and click-to-row live here so a new sidebar behavior is added once.

- `sidebarListForMode` picks the list: `inspectSidebarList` (the menu names), `previewSidebarList` (group headers, or a colored badge plus a tail), `reviewSidebarList` (the reviewed files' folder tree, built lazily), `externalHistorySidebarList` (command badges plus times), or `fileTreeSidebarList` (tree labels and the uncommitted / open / dimmed / directory colors, and the `✎` mark on files with staged agent edits). `selectedIndex` is whatever that mode already chose — the typed-path highlight, `inspectMenu`, or a `listSelection`.
- `sidebarHeaderRow` and `sidebarBadgeRow` build the two row shapes every two-pane view uses (a group header; an indent, a colored badge in a column sized to leave a gap, then a tail), and `listSelection` is the left-list selection those views move with Shift+↑/↓.
- A `sidebarList` holds its rows eagerly (`rows`), or lazily as `rowCount` plus `rowAt` for long lists, so a frame builds only the rows it draws; `renderSidebarList` and the click hit-test read it through `count`/`row`, so either form behaves the same.
- `renderSidebarList` draws the visible window. A selected row is one selection-bar label; an unselected row keeps each segment's own style, and the last segment fills the remaining width.
- `sidebarListClickIndex` maps a cell to a row with `sidebarWindowStart`, the same centering the renderer uses (a negative index starts at the top). `activateSidebarRow` then acts: query and edit open a file or expand a directory (popup stays hidden; a directory click from edit stashes the draft), inspection selects that menu row, a preview jumps via `jumpPreviewOutline`, review folds a clicked folder or selects a clicked file (`activateReviewRow`), and the history view selects the clicked message. Diff, blame, search, conflict, and the command bars draw the file tree but leave the click as a miss.

*Plus small helpers: `sidebarWindowStart`, `renderSidebarRow`, `sidebarRowPlain`, `sidebarSegmentText`, `fileTreeEntryStyle`, `activateFileTreeRow` — window math, row painting, tree colors, and the file-tree click itself.*

#### render_diff.go

- `renderDiffDocument` draws any `diffDocument` — git diff mode's and each review file's (one row at a time through `renderDiffRow`; a review's change animation through `drawDiffMotionRows`, see Review mode — diff mode passes a zero `diffMotionFrame`): new-side line numbers that advance only past ctx/add rows, `+`/`-` markers in the gutter spacer column, green/red row tints, ctx/add rows from the document's highlight cache, and (through `diffSearchOverlay`) a document search's matches. Review mode passes `diffRowMarks`: the gutter ◆ of notes and comments not on screen (`noteMarkStyle`: aqua for an agent's note, orange for a comment thread, gray once outdated), and the comment selection (`diffRowSelection`), drawn with the editor's `selectionStyle` — whole rows through `renderSelectedLine`, the cursor row (or a word span on it) through `renderEditLine`. Diff mode passes none. `renderDiff` passes it the live buffer's document and splices a session step's box onto the rows (`overlayLineNote` at `diffNoteRows`); `renderDiffStatus` adds the session badge and "Esc end session" while a step shows.
- `renderDiffCursorLine` is the cursor-row renderer shared with blame and conflict modes: renderEditLine's window walk in three style runs, with the row's own tint instead of an unconditional cursor-line repaint.

*Plus small helpers: `renderHighlightedLine`, `renderDiffBufLine` (the same over the edit session's cache, for blame and conflict), `diffGutterWidth` (shared with click hit-testing), `diffCursorRowStyle`, `renderDiffStatus` — cached-vs-plain row drawing, gutter width, cursor fill choice, and the status row.*

#### render_blame.go

- `renderBlame` draws the buffer with an author+date gutter instead of line numbers — authors in aqua, dates receding into gutter gray, uncommitted lines as a dimmed placeholder — reusing `renderDiffBufLine`/`renderDiffCursorLine` for the content.

*Plus small helpers: `blameGutterWidth`, `renderBlameStatus` — gutter width and status row.*

#### render_conflict.go

- `renderConflict` tints the live buffer by region — ours green, theirs blue (red would read as "removed"), diff3 base gray, marker lines bold yellow — and overlays the inline Use-ours/theirs/both picker on the cursor's marker row.
- `conflictLineKindAt` classifies a buffer line against the parsed blocks in one early-exit scan.
- `overlayConflictPopup` splices the one-row picker right after the marker text with the same ANSI-aware slicing as the completion overlay — on the row it acts on, so it can never fall off the viewport.

*Plus small helpers: `conflictCursorRowStyle`, `renderConflictStatus` — cursor fill and status row.*

#### render_inspect.go

- `renderInspectMain` routes to the selected panel. Each one is an `infoPanel` (render_panel.go) with the same layout as op-commands:
  - `renderInspectDB`: records; main log and blobs, each as a size, a 10-cell live/dead usage bar, and the live/waste split (`usageSummary`); generations, with a red warning when relieve is needed. Loading and the in-memory fallback replace the rows with one explanatory line. Under it, a **connections** section (inspect_connections.go) lists every db connection the editor has.
  - `renderInspectLSP`: one row per language from the registry, showing `● running` (green), `○ stopped` (yellow) or `⊘ disabled — reason` (dim). When LSP is off globally, a single line explains why.
  - `renderInspectSystem`: version, the current colour style, and the available styles, one per line. The current style is marked `● … current`. While the picker has focus, the highlighted style is a full-width `▸` selection bar, and a `preview` row shows the sample in that style. Unfocused, the title invites `press → to choose a style`.
- Each `renderInspect*` gets the pane height and passes it to `infoPanel.render`, so a panel never grows past the terminal.
  - `renderInspectOpCommands` lives in render_opcommands.go.
- The waste share in `usageSummary` turns yellow at 30% and red at 60%, the point where `db compact` or `db relieve` is worth running.

*Plus small helpers: `humanBytes`, `percent`/`percentValue` — number formatting. The left menu is `inspectSidebarList` in sidebarlist.go.*

#### inspect_connections.go

- `dbConnections` snapshots the connections of the project store, the agent edit log, the message history and the global settings db (`store.ConnectionReporter`). A store that doesn't report, the in-memory fallbacks, gets a `◌ in memory` row. The snapshots never wait on a db call, so the pane can read them on every frame.
- `connectionsSection`/`connectionPieces` draw one stacked row per connection:
  - the state, in green `● open`, dim `○ closed`, blue `◌ per call` or dim `◌ in memory`, with the times that matter for it: since start for the session-long project store, open / idle / a yellow `closes in` for an open lease, last used for a closed one;
  - for a lease, a reuse bar (`reuseLine`): the share of calls served without an open, full only when every call reused it, plus calls on opens and reconnects (yellow when any);
  - the settings cache note (green fresh, yellow stale) for the global db;
  - the last error in red.
- `withInspectConnectionsTick` — called from `Update` after every message. While the ntee-db pane is shown and a lease is open, it arms a 1 s `inspectConnectionsTick`, so idle and closes-in count. Each tick clears `inspectConnectionsTicking` and the next `Update` re-arms it only if both still hold, so leaving the pane, or the last lease closing, stops the chain. An agent's next request lands as a message, and that message re-arms it.

*Plus: `anyLeaseOpen`, `usedAgo`, `plural`, `compactDuration` (a duration in its two largest units: `4s`, `1m12s`, `2h05m`).*

#### render_panel.go

The shared panel kit, so every inspect panel reads as one design:
- **Heading**: `panelHeading`, a title and a word-wrapped subtitle.
- **Table**: a rounded table (`panelTable`) with a header row and soft `rowRule` separators between rows. It has two columns, or three with `middleWidth` set. A table can also have a marker column for `▸`/`✎`. Only op-commands uses the marker and the middle column.
- **Legend**: `panelLegend` lists commands or placeholders. Descriptions wrap under themselves, so the token column stays clear.

What it provides:
- `panelTable` holds the column widths and draws the `border`, `header`, `row`, `rowRule` and `spanning` lines; `row` and `header` take one cell or label per column. `newPanelTable` gives the value column whatever width the key (and middle) columns and overhead leave.
- `infoPanel.render(width, height)` builds a read-only panel from a description:
  - Title (plus an optional yellow `titleHint`), subtitle and headers.
  - Either `panelRow`s or a spanning `message`.
  - Optional `sections`: more titled tables under the first (`panelSection`), for example the ntee-db pane's connections. `table` sizes the key column over every section's labels, so the columns line up. `panelTable.lines` draws each table.
  - Notes and a Commands legend (`keyLegend` titles it Keys instead, for a page whose entries are keys rather than bar commands).
- A row's value is a list of pre-styled pieces. `wrapStyled` lays them side by side and moves them onto continuation lines when the value column is narrow. `stacked` puts one piece per line, and `selectedPiece` (1-based) pads that line in the selection colour (`panelCellFill`). `selected` puts the whole row on the selection bar: its label, the gaps and every line. The caller renders the pieces in `panelPicked` styles, which keep their colours on the selection background, as the agent edits panel does for its selected setting or session (`agentEditSessionRow`'s `picked`).
- When the panel is taller than `height`, it drops the least useful parts in order: the legend first (the status bar shows the keys too), then the spacing, then the subtitle. Anything still over is clipped.
- `panelCell` fits already-styled text to an exact width. It cuts with `ansi.Truncate` plus `…` and pads in the panel background, so a value can mix colours without breaking the table edge.
- `panelIndent`/`panelInnerWidth` add a one-column left margin, kept inside the width the panel was given.

*Plus small helpers: `wrapWords` (plain word wrap with hard breaks for overlong words), `wrapStyled`, `overhead`/`keySpan`/`contentWidth`/`spans`/`line`.*

#### render_opmode.go

- `renderOpOverlay` draws the Ctrl+R overlay for its stage.
  - **Pick:** a box like the fuzzy finder, with the template dimmed after each name.
  - **Args:** the template, the args input, and the live `$ command` preview in green, or the error in red. The preview wraps over a few lines so long paths stay readable.
  - **Run:** a large box with the command line, the output tail (or a scrolled-back window that never leaves empty space at the top), and a footer. Its geometry is `opRunLayout` (`newOpRunLayout`, `visibleRange`), shared with the click hit-test. Output lines draw links underlined in blue (`renderOpOutputLine`). When a visible line has a link, the divider above the footer reads `click a link to open it`. The footer is yellow while running, green `✓ finished (exit 0)`, or red with the exit status.
*Plus: `wrapRunes` — hard wrap with a trailing `…` past the line cap.*

#### render_opcommands.go

The op-commands panel in the inspect dashboard.

- `renderInspectOpCommands` draws the panel:
  - A title. The `press → to edit` hint shows until the table has focus.
  - A rounded-border table with KEY, TYPE and COMMAND columns: a `panelTable` (render_panel.go) with the marker column and a middle column, sized by `newOpTableLayout`. The key column fits the longest name, capped at a third of the width; TYPE fits the longest spec, capped at a fifth. A `*` type is drawn dim, specific types aqua (`renderOpTypeCell`), and an empty TYPE input shows a dim `*  all files` placeholder.
  - When there are no commands, the table body explains what op-commands are and shows an example.
  - A `+ New command` button row, which becomes a solid green pill when selected.
  - A placeholder legend.
  - The body scrolls so the selected row, and its dropdown, stay visible.
- Command rows are separated by `rowRule`: a quieter `├──┼──┤` drawn in the selection grey, joined to the table's own borders. A dropdown stays attached to its edit row, with no rule in between. While the typed key and types clash with another command, the key turns red and a line under the table says which types it clashes on.
- Each row uses one palette (`opRowStyles`): normal, selected (a solid selection bar marked `▸`), editing (dimmed, marked `✎`), or input (the active cell, drawn as a darker inset with a cursor block). Every text run carries the row's background, so a highlight is never broken by an inner style reset.
- `renderOpCell` renders a cell at an exact width, coloured by its `opCellKind` (key, file type, or template). Input cells scroll horizontally to keep the cursor visible; other cells end in `…` when cut. `opTokenClasses` colours placeholders per rune using `opcmd.Spans`, the parser's own scanner: a whole `{$n}` or `{$n or default}` is purple (not orange, which reads too close to the red error colour), system variables are blue, a `{#"-P $2"}` fragment is green with its `$2` in the argument purple (from the span's `ReferenceStart`/`ReferenceEnd`), so it is clear which argument switches it on, and broken or half-typed placeholders are red. The legend includes the `{$1 or x}` and `{#"-P $1"}` forms.
- `renderOpSuggestionRows` draws the completion menu as a dropdown under the active cell, styled like the LSP completion popup: in the COMMAND column for placeholders, and starting at the TYPE column (spanning into COMMAND, which is wider) for file types. It shows at most `opSuggestionMaxRows`, in a window that follows the selection.

*Plus small helpers: `opTableBody`, `renderOpEditRow`, `opTableEmptyLines`, `opNewButton`, `opLegend`, and the `panelLegend`-based `opLegend`. The inspect bar also hides its own cursor while the table has focus (`renderInspectInput`), so only one cursor is ever visible.*

### Mouse

#### mouse.go

- `handleMouse` routes mouse input: left-click (and Ctrl+click = jump-to-definition) places the cursor; a left drag in edit or review mode selects; the vertical wheel scrolls. Motion and release with no press of ours behind them, and the horizontal wheel, are deliberately ignored so a trackpad swipe never moves the cursor. Overlays own their own navigation, swallow everything, and end a drag. A click on the header's agent label opens the working session's review (`openWorkingAgentEditReview`). Tab-strip and sidebar clicks are checked next (they sit above the mode-specific content handlers); misses fall through untouched.
- `rowViewCellPosition` maps a terminal cell to a row and column by mirroring the renderers' exact layout math — header, borders, the rows drawn above (tab strip, view header), `sidebarWidth` (the single source of truth shared with View so click math can't drift), gutter, viewport, and the cursor row's horizontal window. A cell off the rows is clamped onto them (above the pane to the row above the window, below to the row below, the gutter to column 0, past a row's end to its end) so a drag keeps selecting outside the pane. `rowViewClickTarget` is it for a click, a miss when off the rows; every row view uses it, edit mode too, through `editRowSpan`/`editRowCursor`/`editGutterWidth` (`editClickTarget`).
- `handleEditClick` and `handleReviewClick` move the cursor with the window frozen (`rowCursor.pressedAt`); the click's edge paging — the top visible line pages up, the bottom one down (`edgePageFlip`, `editEdgePageFlip`) — waits for the release and only when the pointer did not move, so a drag that starts on an edge row is not yanked. Diff and blame clicks, which never drag, page at once (`clickedAt`); so do a conflict click and a Ctrl+click.
- **Drag to select.** A plain left press that lands in edit or review content arms `Model.drag` (`mouseDrag`, `armDrag`) at the cursor it placed. Each motion to a new cell (`handleMouseDrag`) maps through `dragCell` and moves the view's cursor with the selection from the press to it (`withDragSelection`: `editor.selectTo`, or the review's cursor and `draggedSelection`); the window stays put while the cursor is in it and follows a row per motion past an edge. Release ends the drag and keeps the selection, highlighted until a click, a move or Esc — nothing goes to the clipboard (`copy` in @exec does that). A new press ends a drag whose release never came; a mode change under the drag drops it.
- `handleSidebarClick` asks `sidebarListClickIndex` which row was hit, then `activateSidebarRow` (both in sidebarlist.go). Rows start at y=2 with no tab offset — the strip lives in the main pane — and the window is the same one the list was drawn with. A miss falls through to the main-pane handler.
- `tabClickTarget` maps a cell on the strip row to a tab index via `tabStripWindow`, honoring the sliding window and treating the trailing fill as a miss; `handleTabStripClick` switches through `activateTab` (draft stash/restore, so unsaved tabs stay red) and swallows a click on the already-active tab.
- `wheelScroll` dispatches a wheel notch per mode — moving the cursor where the viewport follows it (edit/diff/blame/preview/conflict), nudging the scroll offset in the query view.

*Plus the shared layout constants — `sidebarWidth`, `statusRowCount`/`bodyHeight`/`sidebarInnerHeight` (a pinned test keeps `statusRowCount` agreeing with `renderStatusLine`), `overlayOpen`, and `tabStripVisible` (hidden in the list + detail views) — one source of truth each for render() and the hit-testers.*

### Persistence & lifecycle

The store touchpoints are spread across the features but follow one pattern: everything a relaunch needs is written *when it changes*, not at exit.

- Session and tabs: `New` restores tabs (with cursors and drafts) or the legacy last-file; `persistTabs` (tabs.go) writes on every tab mutation; `saveSession` and `quit` (app.go) capture the final state, stash a dirty buffer as a draft, and shut the language servers down.
- Snapshots and drafts: `pushSnapshot` writes every undo checkpoint through `store.SnapshotPut` (deleting orphaned/trimmed ones); `stashDraftIfDirty`/`restoreDraft` round-trip unsaved work; `TouchOpened` records recent files, which is what seeds the Ctrl+P recents ordering.
- The corpus: the `corpusMsg` handler in `Update` persists each fresh walk (`SaveCorpus`) so the next launch warm-starts, with `validateCorpusCmd` re-checking the adopted index's directory signature in the background.
- Maintenance: the inspection dashboard's `db compact`/`db relieve` are the only user-facing store maintenance, run async with a busy latch.
