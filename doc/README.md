# ntee-editor — internal packages documentation

ntee-editor is a Sublime-style terminal text editor built on [Bubble Tea](https://github.com/charmbracelet/bubbletea): a file tree on the left, highlighted content on the right, a command bar at the bottom, and per-project state (recent files, undo history, unsaved drafts) persisted in ntee-db. Everything interesting lives under `internal/`; `cmd/ntee` is a thin entry point that loads config, opens the store, wires the language-server manager, and starts the Bubble Tea program. It takes SIGINT, SIGTERM and SIGHUP itself (`signals.go`): the first is forwarded to the editor as `app.TerminationSignalMsg`, so quitting saves unsaved edits as drafts, and a second quits at once. The exit code is 128 plus the signal number.

This directory contains one document per internal package. Each follows the same shape: an **Introduction** (what the package is for), an **Architecture** section (main types, data flow, concurrency where it matters), and a **Functions** tour grouped by source file — important functions explained in plain language, trivial helpers rolled up in a single line.

## Packages

| Package | Job | Doc |
|---|---|---|
| `internal/app` | The editor itself: the Bubble Tea Model, all modes (query, edit, search, diff, blame, conflict, previews), key/mouse handling, rendering | [app.md](app.md) |
| `internal/browser` | Opens clicked http(s) links in the default browser (`open` / `xdg-open`, http(s) only, time-bounded) | [browser.md](browser.md) |
| `internal/clipboard` | Writing to the system clipboard (OSC52 + platform tools) | [clipboard.md](clipboard.md) |
| `internal/config` | YAML config loading and editing, with a trust rule: project-local config can never name executables | [config.md](config.md) |
| `internal/diff` | Myers line diff with a bounded memory trace — feeds the diff review mode | [diff.md](diff.md) |
| `internal/extmsg` | The external-message channel: a per-project unix socket, its plain-text request format, and the `ntee --msg` client | [extmsg.md](extmsg.md) |
| `internal/filetree` | Sidebar tree, project file walk (search corpus), the symlink-aware file jail, atomic saves, gitignore + git status | [filetree.md](filetree.md) |
| `internal/fuzzy` | The Goto-Anything matcher: subsequence scoring, basename bonuses, directory-browse ordering | [fuzzy.md](fuzzy.md) |
| `internal/gitcmd` | The single place git is spawned — every call has a hard timeout | [gitcmd.md](gitcmd.md) |
| `internal/graphql` | Gathers, merges, and renders GraphQL SDL schemas for the preview mode | [graphql.md](graphql.md) |
| `internal/input` | Small cursor-aware text-input helpers for the command bars | [input.md](input.md) |
| `internal/keymap` | Rebindable editor actions, their default chords, and resolving/validating the user's `keybinds:` config | [keymap.md](keymap.md) |
| `internal/lsp` | Language-server manager: lazy per-language servers, a writer queue that can't freeze the UI, Vue↔TypeScript hybrid bridging | [lsp.md](lsp.md) |
| `internal/lspsetup` | The `--prepare-lsp` installer: pinned per-language recipes via brew/go/npm/gem | [lspsetup.md](lspsetup.md) |
| `internal/mcpserver` | `ntee --mcp`: the agent edit sessions as MCP tools on stdio, each call forwarded to the running editor's socket | [mcpserver.md](mcpserver.md) |
| `internal/opcmd` | Op-command templates: parses `{$1}`/`{$fpath}`/`{$dpath}` placeholders and renders a shell-quoted command line | [opcmd.md](opcmd.md) |
| `internal/openapi` | Parses OpenAPI v3 YAML (order-preserving), resolves cross-file `$ref`s, renders the spec preview | [openapi.md](openapi.md) |
| `internal/outsidefiles` | Agents' edits to files outside the opened folder: planned against the disk, re-checked and written at once (never staged), with ntee's own state refused | [outsidefiles.md](outsidefiles.md) |
| `internal/rexterm` | Superlogical Rex terminal detection and time-bounded tab/block focusing via the `rex` CLI | [rexterm.md](rexterm.md) |
| `internal/staging` | Agent edit sessions: edits staged on a copy of each file, saved as one traceable record per session, stacked across sessions (any agent reads the latest content), applied all at once unless a file changed on disk | [staging.md](staging.md) |
| `internal/store` | Per-project persistence on ntee-db: recents, undo snapshots, drafts, session, corpus cache | [store.md](store.md) |
| `internal/syntax` | Syntax highlighting: tokenizers and themes producing per-line styled segments | [syntax.md](syntax.md) |
| `internal/treeclone` | Copy-on-write folder clones for agent sandboxes: one API, an APFS (macOS) and a btrfs (Linux) adaptor, refused elsewhere | [treeclone.md](treeclone.md) |
| `internal/view` | Shared view primitives: search regexes, match finding, highlight segment types | [view.md](view.md) |

## How the pieces fit

```
cmd/ntee ──▶ config.Load ──▶ store.Open ──▶ lsp.NewManager ──▶ app.New ──▶ extmsg.Listen ──▶ Bubble Tea
```

- **`app` is the hub.** Its `Model` is copied by value through every update; long-lived caches ride behind pointer fields so all copies share them. Every keystroke flows through `Update`, every frame through `View`.
- **Slow work never blocks the UI.** Directory walks, git commands, diffs, blame, document rendering, and LSP queries all run on `tea.Cmd` goroutines and land back as messages, guarded by generation counters so stale results are dropped.
- **All file access is jailed.** Creating, reading, writing, and deleting files goes through `filetree`'s symlink-aware containment check — a path (or symlink) that resolves outside the project root is refused. Saves are atomic (temp file + rename). The one exception is an agent's edit to an absolute path outside the opened folder (`outsidefiles`): it is never staged, it is written only after the user allows it (or always, if they chose so in Ctrl+T › external › ext file edits), it is logged under the agent's edit session, and ntee's own `~/.ntee-editor` is refused. An in-project symlink pointing outside is still refused.
- **All git access is bounded.** `gitcmd` wraps every git spawn with a 10-second deadline, so a hung `git status` (network filesystem, lock contention) degrades gracefully instead of wedging a goroutine forever.
- **Language servers are decoupled.** `lsp` starts one server per language on first use. Document sync goes through a bounded writer queue per server — if a server stops reading its stdin, edits coalesce and the editor keeps typing. Crashes restart with a budget; repeated crash-loops disable the language for the session.
- **Trust boundaries are explicit.** `config` merges defaults ← user config ← project config, but strips anything from the project file that could name an executable — cloning a repo can never hand it code execution. `lspsetup` installs only pinned versions.
- **Op-commands are user-authored only.** The shell command templates run from Ctrl+R live in a global ntee-db under `~/.ntee-editor/global/` that only the editor writes, on the user's behalf — never in project config — so the config trust rule still holds. Values substituted into a template are shell-quoted (`opcmd`), and runs stream through a cancellable process group.
- **Keys are configurable, and portable.** Every editor action chord (Ctrl+P goto, Ctrl+S save, …) is looked up through `keymap` rather than hardcoded. Bindings are edited in the Ctrl+T keybinds pane and written to the *user* `config.yaml` — never ntee-db — so they travel with the file; the project config can't override them.
- **Outside programs can drive the editor, on the user's terms.** Each editor listens on a private per-project unix socket (`extmsg`) for `open <file>#L<n>` and `review <files…>` requests from agents and scripts. Messages are off until the user enables them in Ctrl+T, every named path is jailed to the opened folder, and a busy user is asked before anything moves. Review mode shows the files' diffs across nested repos without touching the user's open file or root. An agent can also stage its file edits in the editor (`staging`) instead of writing them: nothing reaches disk until the session is applied — at once, or after the user reviews it, as the user chose in Ctrl+T › agent edits. Every agent reads a file's latest content through the editor — staged edits included — and edits to a file another agent staged build on them, so parallel agents never work from stale files. In a live review the user can also select lines and comment on them; the agent hears the comments on its next wait and answers into the same thread beside the code (`reply`), and every thread is kept inside its session's record, so the user's history limits release it. Agents get the same reads and edits as MCP tools from `ntee --mcp` (`mcpserver`), a stdio server that forwards each call to that socket and teaches the agent the flow; the optional `ntee --hook` stops Claude Code's own file tools on staged files.
- **State survives restarts.** `store` keeps recents, tabs, session, the walk corpus (for instant warm starts), undo snapshots (content-hashed for cheap dedupe), and unsaved drafts, all in a per-project ntee-db.
