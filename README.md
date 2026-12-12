<div align="center">

```
╔╗╔ ╔═╗ ╦ ╦    ╔╦╗ ╦ ╦ ╔═╗ ╔═╗    ╔═╗ ╔╦╗ ╦ ╔╦╗ ╔═╗ ╦═╗
║║║ ║╣  ║║║     ║  ╚╦╝ ╠═╝ ║╣     ║╣   ║║ ║  ║  ║ ║ ╠╦╝
╝╚╝ ╚═╝ ╚╩╝     ╩   ╩  ╩   ╚═╝    ╚═╝ ═╩╝ ╩  ╩  ╚═╝ ╩╚═
```

# ntee-editor

**ntee** */en·tee/* — **N**ew **T**ype **E**ditor

### The terminal code editor your AI agent works *through*, not around.

Stage agent edits before they hit disk · Test in instant copy-on-write sandboxes · Highlight code to ask questions inline · Jump seamlessly between tabs in **Superlogical Rex**

<br />

[![License](https://img.shields.io/badge/License-Apache%202.0-2F81F7?style=for-the-badge)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26.10+-00ADD8?style=for-the-badge&logo=go&logoColor=white)](go.mod)
[![Platform](https://img.shields.io/badge/macOS%20%7C%20Linux-supported-4B5563?style=for-the-badge)](#quick-start)
[![MCP](https://img.shields.io/badge/MCP-Native-8A2BE2?style=for-the-badge)](#mcp-toolbelt)
[![Rex Terminal](https://img.shields.io/badge/Rex%20Terminal-Tab%20Jumping-FF6B35?style=for-the-badge)](#superlogical-rex-tab-jumping)

<br />

[Quick Start](#quick-start) · [Agent Loop](#the-agent-first-workflow) · [Highlight & Ask](#highlight-code-ask-your-agent) · [Rex Integration](#superlogical-rex-tab-jumping) · [MCP Toolbelt](#mcp-toolbelt) · [Editor Features](#beyond-ai-a-real-terminal-editor) · [Keybindings](#essential-keybindings) · [Reference](#reference)

</div>

<br />

```text
┌ ntee-editor · ~/my-app ─────────────── EDITS · agent session mcp-1 · ✎ agent editing… ┐
│ ↓ internal/            │ @@ -40,6 +40,9 @@ func Load(path string) (*Config, error) {  │
│  ↓ app/                │  40   data, err := os.ReadFile(path)                         │
│    A cache.go       +64│  41 - if err != nil { return nil, err }                      │
│    M app.go ◆    +12 −4│  41 + if errors.Is(err, fs.ErrNotExist) {   ◀ highlighted    │
│  ↓ config/             │  42 +     return Defaults(), nil                             │
│    M config.go ◆  +9 −2│  43 + }                                                      │
│                        │       ┌ comment c1 · L41 ──────────────────────────────┐     │
│                        │       │ you: should permission errors also fall back?  │     │
│                        │       │ agent: no — only ErrNotExist; other errors     │     │
│                        │       │ still surface so broken configs aren't hidden. │     │
│                        │       │ ↗ Back to agent                                │     │
│                        │       └────────────────────────────────────────────────┘     │
│                        │  44   return parse(data)                                     │
│                        │             ┌ decide ───∼∼╲[•]_────────────────────────────┐ │
│                        │             │ ◉ AUTO-DRIVE ON ●    ✓ check: go test ok     │ │
│                        │             │ a apply · x discard · Enter comment · Esc …  │ │
│                        │             ├──────────────────────────────────────────────┤ │
│                        │             │ ↧ ext file edits · 1                      L  │ │
│                        │             └──────────────────────────────────────────────┘ │
└────────────────────────┴──────────────────────────────────────────────────────────────┘
 @review > internal/config/config.go       n/p change · ]/[ note · Ctrl+H chats · Esc …
```

> [!IMPORTANT]
> **Nothing touches your files until you press `a`.** Agent edits live in staged sessions, build & test in an isolated sandbox first, and open as a live PR-style diff right inside your terminal.

---

## Quick Start

### 1. Install `ntee`

```sh
# macOS (universal binary: Apple Silicon + Intel)
brew install --cask nickooan/tap/ntee

# Linux or from source (Go 1.26.10+)
go install github.com/nickooan/ntee-editor/cmd/ntee@latest

# Optional: install language servers (gopls, tsserver, pyright, ruby-lsp, jdtls, kotlin, vue)
ntee --prepare-lsp
```

Launch in any project or multi-repo workspace:

```sh
ntee                  # open current folder
ntee ~/workspaces     # open a multi-repo workspace (switch repos with Ctrl+W)
ntee src/app.go#L42   # jump straight to a file and line
```

### 2. Connect your AI agent in 30 seconds

1. **Turn on external messages** in `ntee`: press `Ctrl+T` → **external** → **accept messages** (or type `ext on`). Off by default; listens only on a private per-project unix socket (`0600`).
2. **Register `ntee --mcp`** in your MCP client (e.g. Claude Code):

   ```sh
   claude mcp add ntee -- ntee --mcp
   ```

3. *(Optional)* **Guard staged files** from Claude Code's built-in file tools in `.claude/settings.json`:

   ```json
   {
     "hooks": {
       "PreToolUse": [
         { "matcher": "Read|Edit|MultiEdit|Write", "hooks": [{ "type": "command", "command": "ntee --hook" }] }
       ]
     }
   }
   ```

---

## The Agent-First Workflow

Most AI workflows overwrite files behind your back and dump walls of text into a chat scrollback. **ntee** turns your editor into the shared surface between you and your agents:

```mermaid
flowchart LR
    A["🤖 Agent edits<br/>(edit_replace / edit_write)"] --> B["📋 Staged in ntee<br/>(disk untouched, files ✎ read-only)"]
    B --> C["🧪 Instant CoW Sandbox<br/>(APFS / btrfs clone + tests)"]
    C --> D["👀 Live Multi-Repo Diff<br/>(Auto-drive + Highlight & Ask)"]
    D -->|"drag / Ctrl+A + Enter"| E["💬 Inline Q&A Thread<br/>(comment_reply + follow-up fixes)"]
    E --> D
    D -->|"a — Apply"| F["✅ Written to Disk<br/>(optional Commit / Commit & PR)"]
    D -->|"x — Discard"| G["🗑️ Dropped Cleanly"]
```

<table>
<tr>
<td width="50%" valign="top">

### 🧪 Verify in a Sandbox Before Disk
When every agent ends its edit session, `ntee` creates an instant **copy-on-write clone** of every touched repo (**APFS** on macOS, **btrfs** on Linux) with staged changes applied. Agents run builds & tests there and report **pass / fail** before you decide. *(On filesystems without CoW such as ext4, the agent skips cleanly and notes why.)*

</td>
<td width="50%" valign="top">

### 👥 Multi-Agent Stacking
Multiple agents can work on the same repository concurrently without overwriting each other. `read_file` always returns the **latest staged content**, edits stack cleanly with automatic stale-read checks, and shared sessions wait until every agent ends and checks.

</td>
</tr>
<tr>
<td width="50%" valign="top">

### 🚀 Apply, Commit, or Commit & PR
Pressing `a` offers **Apply only**, **Apply & commit**, or **Apply & commit & PR**. The editor never runs git itself — it hands the exact applied file list back to the agent, which checks for an open PR on your current branch (confirming before pushing) or asks to create a new branch and open a PR, then reports the commit SHA / PR URL back into history.

</td>
<td width="50%" valign="top">

### 🛡️ Guardrails Outside & Inside
- **Staged files** lock **read-only** (`✎`) until applied or discarded.
- **Outside-workspace edits** (`~/.claude/settings.json`, sibling repos) are never staged — they show a **diff approval prompt** (configurable) and log under `L` in review; `~/.ntee-editor` is always protected.
- **`Ctrl+R` shell scripts** can be generated or updated by your agent via MCP with syntax validation and an **Allow / Reject** preview.

</td>
</tr>
</table>

### Why a CoW Sandbox Instead of `git worktree`?

Each edit session gets its own **independent copy-on-write sandbox** (`~/.ntee-editor/external/<hash>/sandboxes/<session>/`), isolated from other sessions and from your working tree. `ntee` uses CoW clones instead of `git worktree` because they solve different jobs:

| Dimension | `ntee` CoW Sandbox (APFS / btrfs) | `git worktree` |
|---|---|---|
| **Speed & disk usage** | Instant (`clonefile` on macOS, `FICLONE` on btrfs); zero extra disk blocks until written | Checks out tracked files from `.git`; slower on large repos and duplicates bytes |
| **Untracked deps & config** | Includes `node_modules`, `.venv`, `target/`, `.env`, and build caches at zero cost — tests run immediately | Tracked files only — every worktree needs dependency installs and `.env` setup |
| **Uncommitted local edits** | Preserved — tests run against your real workspace + the session's staged edits | Checks out `HEAD` only, ignoring dirty edits already in your working tree |
| **Multi-repo & parallel sessions** | Mirrors multi-repo workspaces (`Ctrl+W`) and non-git folders; no git branch or index locks; stacked sessions stay isolated | Per-repo only; two worktrees cannot share a branch; shares `.git` metadata |
| **Filesystem portability** | Requires APFS (macOS) or btrfs (Linux); gracefully skips on `ext4` | Works on any filesystem and OS |

- **Choose `ntee`'s CoW sandbox** for **human-in-the-loop review on your active branch** — including multiple agents collaborating or running independent sessions in parallel without touching disk until you approve.
- **Choose `git worktree`** for **autonomous, long-running background workers on separate git branches** where each agent needs its own checked-out branch on disk from minute one to run generators, make multi-step commits, and open independent PRs without switching your active branch.

---

## Highlight Code, Ask Your Agent

Skip copying file paths, line numbers, and code blocks into a terminal prompt. In any live review — **staged agent edits** *or* **guided code walkthroughs** — ask directly on the code:

```text
  40   data, err := os.ReadFile(path)
  41 + if errors.Is(err, fs.ErrNotExist) {      ◀── drag to highlight exact span, or Ctrl+A for lines
  42 +     return Defaults(), nil
       ┌ ask the agent · L41C4–C36 ──────────────────────────────────────┐
       │ Should we log a warning when falling back to defaults here?     │
       └─────────────────────────────────────────────────────────────────┘
```

- **Pinpoint precision:** **Mouse-drag** to highlight an exact character/column span (`#L41C4-C36`) or press **`Ctrl+A`** + `Shift+↑/↓` for whole lines (`#L41-L43`).
- **Ask inline:** Press **`Enter`**, type your question or change request (`Shift+Enter` or `Ctrl+J` for newlines), and press **`Enter`** to send.
- **Live replies & follow-up edits:** The agent receives the absolute path, exact line/column anchor, quoted code, and your question via `edit_wait` / `walkthrough_wait`. While it thinks (`⠋ agent thinking…`), the UI stays live; its `comment_reply` appears right beside the code, and any follow-up edit touching those lines automatically marks the thread **outdated**.
- **Full chat pane (`Ctrl+H`):** Press `Ctrl+H` — or **click any comment box** — to open the right-hand thread panel for back-and-forth conversation.
- **Non-blocking:** Commenting never locks the review; `a` / `x` stay available until the agent actually stages a new change.

---

## Superlogical Rex Tab Jumping

Running inside **[Superlogical Rex](https://www.superlogical.com/rex/docs)**? `ntee` and `ntee --mcp` detect Rex automatically (`TERM_PROGRAM=rex`, `REX_BLOCK`, `rex` CLI) and coordinate focus between your **agent tab** and **editor tab** with zero configuration:

```mermaid
sequenceDiagram
    participant Agent as "Agent Tab (Rex)"
    participant Editor as "ntee Editor Tab (Rex)"

    Agent->>Editor: Stage edits / start walkthrough / ask prompt
    Note over Agent,Editor: Auto-focuses editor tab when ready or asking for OK
    Editor->>Agent: Apply / Discard / Finish tour
    Note over Editor,Agent: 3s jump-back countdown ("Jump now" / "Stay")
    Agent->>Editor: recall_user (e.g. Commit & PR check or rejected outside edit)
    Note over Editor,Agent: Brings user to agent tab — open review stays alive
    Agent->>Editor: focus_editor
    Note over Agent,Editor: Returns user straight to the open review
```

- **Auto-focus the editor:** Jumps to the `ntee` tab when a review is ready, a walkthrough begins, an auto-mode agent starts editing, or an outside-project edit / `Ctrl+R` op-command prompt awaits your OK.
- **3-second jump-back countdown:** After you apply/discard a session or finish a tour, a 3-second countdown (**Jump now** / **Stay**) returns you to the agent's tab automatically.
- **`recall_user` & `focus_editor`:** Under Rex, the agent can bring you back to its terminal with a one-line reason (for example, to confirm **Commit & PR** on an existing open PR vs. a new branch, or explain a longer answer) without closing your open review — and jump you right back with `focus_editor` when ready.
- **Clickable `↗ Back to agent` links:** When an inline comment answer needs more room in your terminal, the agent attaches a clickable **`↗ Back to agent`** link to `comment_reply`. Clicking it switches tabs and tells the agent (`the user came back to your tab`) so it chats immediately instead of waiting.

> [!NOTE]
> Switching visible tabs in Rex.app requires **Remote Control** enabled in Rex.app settings. Outside Superlogical Rex, all Rex features stay dormant — `recall_user` and `focus_editor` are not listed, no subprocesses run, and the agent simply asks directly in your terminal.

---

## MCP Toolbelt

All tools are served over stdio by `ntee --mcp` and routed to the nearest running `ntee` editor for your workspace:

| Group | Tools | Purpose |
|---|---|---|
| **Staged Edits** | `read_file` · `edit_replace` · `edit_write` · `edit_delete` | Read latest content (including any agent's staged edits); stage exact replacements or full files; `edit_delete` removes files outside the project |
| **Session Control** | `edit_end` · `edit_sandbox` · `edit_check` · `edit_wait` · `edit_status` · `edit_discard` · `edit_report` | Finalise edits, create CoW sandboxes, report test checks, receive apply/discard/comment outcomes, and report commit/PR results |
| **Tours & Q&A** | `show_code` · `walkthrough_step` · `walkthrough_end` · `walkthrough_wait` · `comment_reply` | Open a file at a line with a markdown note, drive multi-file walkthroughs, and reply inline to highlighted-code comments |
| **`Ctrl+R` Scripts** | `op_command_list` · `op_command_create` · `op_command_update` · `op_command_delete` | Let your agent list, generate, edit, or delete global `Ctrl+R` shell templates with `opcmd` syntax validation and configurable confirmation |
| **Rex Terminal** *(Rex only)* | `recall_user` · `focus_editor` | Bring the user back to the agent's Rex tab with a reason, or return them to the editor tab |

> [!TIP]
> **No MCP client?** Every open, review, tour, and staging action also works from any shell script or git hook via `ntee --msg` (run `ntee --msg help` for the full CLI guide).

---

## Beyond AI: A Real Terminal Editor

<table>
<tr>
<td width="50%" valign="top">

### ⚡ Instant Navigation
- **`Ctrl+P`** Sublime-style fuzzy finder (supports `file.go#L42`)
- **`Ctrl+U`** Jump straight to git-dirty files
- **`Ctrl+G`** Repo-wide grep with live syntax preview
- **`Ctrl+W`** Scope a multi-repo workspace to a single nested repo

</td>
<td width="50%" valign="top">

### 🧠 Strict, Lazy LSP (7 Families)
- **Go** (`gopls`), **TS/JS/React**, **Python** (`pyright`), **Ruby**, **Java**, **Kotlin**, **Vue**
- Starts on first file open, scoped to the nearest project root
- Gutter diagnostics, ranked autocomplete, `Ctrl+J` definition / references, `Ctrl+O` jump-back trail

</td>
</tr>
<tr>
<td width="50%" valign="top">

### 🔍 Editing & Git Built In
- **Live-preview find & replace** (`Ctrl+F` → `Ctrl+E` → `c` / `mlc`)
- **Interactive conflict solver** (`git scf`: Use HEAD / branch / both)
- **Read-only `git diff [rev]` & `git blame`** with hunk jumps and `Ctrl+J`
- **OpenAPI v3 & GraphQL previews** with `$ref` resolution & outline

</td>
<td width="50%" valign="top">

### 🛠️ `Ctrl+R` Scripts & Persistence
- Global parameterized shell templates (`{$1}`, `{$1 or default}`, `{#"-p $2"}`, `{$fpath}`, `{$dpath}`) with live streaming output and clickable `http(s)://` links
- Tabs, unsaved drafts, undo history, and agent session traces stored per project in [ntee-db](https://github.com/nickooan/ntee-db)
- **Every chord rebindable** in `Ctrl+T` → **keybinds**

</td>
</tr>
</table>

---

## Essential Keybindings

| Key | Action | | Key | Action |
|---|---|---|---|---|
| `Ctrl+P` | Goto file (fuzzy, supports `#L42`) | | `Ctrl+S` | Save file |
| `Ctrl+U` | Goto **uncommitted** file | | `Ctrl+Z` / `Ctrl+Y` | Undo / redo (persisted across restarts) |
| `Ctrl+G` | Grep across the repo | | `Ctrl+F` | Find & live-preview replace |
| `Ctrl+W` | Switch nested git repo | | `Ctrl+J` / `Ctrl+O` | Jump to definition/refs · Jump back |
| `Ctrl+R` | Run saved shell op-command | | `Ctrl+A` | Progressive select (word → line) |
| `Ctrl+T` | Inspection dashboard | | `Ctrl+E` | `@exec` bar (copy, git diff/blame, previews) |
| `Shift+Tab` | Cycle tabs *(right-click strip to clear)* | | `Esc` | Step back one layer at a time |

**In a live review:** `n`/`p` change · `]`/`[` note (across files) · `Shift+↑/↓` file · `{`/`}` repo · ``Ctrl+` `` auto-drive · **drag** / `Ctrl+A` + `Enter` highlight & ask · `Ctrl+H` comments pane · `L` outside edits log · `a` / `x` apply / discard.

---

## Reference

Click any section below to expand the full documentation:

<details>
<summary><strong>⌨️ Full Keymap, Find & Replace, Exec Bar & Command Bar</strong></summary>

### Everywhere

| Key | Action |
|---|---|
| `Ctrl+P` | **Goto file**: fuzzy finder; an empty query lists recent files. Append `#L<line>` (e.g. `build.sh#L8`) to open on that line |
| `Ctrl+U` | Goto **uncommitted** file: the same finder, limited to git-dirty paths |
| `Ctrl+W` | **Workspace repo**: re-root the editor at a nested git repo under the opened directory (pick the top `name/` row to go back to the whole workspace). Each repo remembers its own tabs, open file, and tree position across relaunch, stashing unsaved edits as a draft. Refused when the opened directory is already a git repo |
| `Ctrl+G` | **Grep the repo**: colored preview on top, results below; `↑/↓` + `Enter` jumps |
| `Ctrl+T` | **Inspection dashboard**: DB stats & connections, LSP control, op-commands, keybinds, code style, external messages, agent edits |
| `Ctrl+R` | **Run an op-command** on the open file: fuzzy-find a saved command, fill `{$1}` args, watch output stream live |
| `Shift+Tab` | Cycle the focused tab (wraps); right-click the tab strip to close other clean tabs |
| `Ctrl+Q` / `Ctrl+C` | Quit after a **Quit / Cancel** box (press again to quit at once). Unsaved edits persist as drafts. `SIGHUP`/`SIGTERM`/`SIGINT` quit cleanly the same way |

### Query bar (home)

| Key | Action |
|---|---|
| type a path / fragment | expand directories · highlight best match · suggest completions |
| `↑/↓` (popup open / closed) | move popup selection (previews in bar) / scroll open file |
| `Shift+↑/↓` | walk sidebar tree row by row without expanding |
| `Enter` | directory → enter · file → edit mode · `:cmd` → run command |
| `path#L<line>` | GitHub-style line anchor (`scripts/build.sh#L8`, `#L8-L12`) |
| `Tab` / `Ctrl+F` / `Esc` | edit open file · find in file · climb one directory |

### Edit mode

| Key | Action |
|---|---|
| **click** / **drag** | place cursor (gutter → col 0) / character-wise selection (hold `Shift` for native terminal copy) |
| **`Ctrl`+click** / `Ctrl+J` | jump to definition (or references on a definition line); multiple hits open a live preview picker |
| `Ctrl+O` | jump back (20-deep trail restoring file, cursor, scroll) |
| `Ctrl+S` / `Ctrl+Z` / `Ctrl+Y` | save (clears draft) · persisted undo / redo |
| `Ctrl+A` + `Shift+↑/↓` | grow selection: word → line → multi-line |
| `Ctrl+F` / `Ctrl+E` | find & replace · `@exec` bar |
| `PgUp` / `PgDn` / `Home` / `End` / `Esc` | page · line bounds · clear selection → revert unsaved & leave edit mode |

### Find & replace (`Ctrl+F`)

Case-insensitive regex search (falling back to literal). `↑/↓` cycles the focused match (orange), `Enter` jumps, `Esc` exits. Press **`Ctrl+E` while matches are highlighted** to replace with a live green preview:

| Command | Action |
|---|---|
| `c <text>` | replace the focused match and advance to the next (bare `c` deletes) |
| `mlc <text>` | **m**ulti-**l**ine **c**ursor: replace all matches in one `Ctrl+Z` step |

### Exec bar (`Ctrl+E`) & Command bar (`:`)

| Command | Action |
|---|---|
| `copy` (`cp`) `[a-b\|all\|fpath]` | copy selection, line range, whole buffer, or repo-relative path |
| `cpfp` / `cpafp` / `cpfpl` | copy repo-relative path / absolute path / `path#L<line>` |
| `jump` (`jp`) `<line\|top\|end>` | jump to line (~30% from top) |
| `git scf` | interactive conflict solver (`↑/↓` move, `Shift+↑/↓` blocks, `←/→` Use HEAD / branch / both, `Enter` apply) |
| `git diff [rev]` | read-only GitHub-style hunk diff (`Shift+↑/↓` hunks, `Ctrl+J` definition, `Esc` return) |
| `git blame` | read-only author/date gutter blame (`Shift+↑/↓` commit groups, `Ctrl+J` definition) |
| `openapi` / `graphql` | rendered OpenAPI v3 (`$ref`-resolved) or GraphQL schema preview with outline & search |
| `tab <name\|cl\|cr>` | switch tab / close-left / close-right |
| `:revert` / `:refresh` / `:mkdir` / `:touch` / `:rm` | revert to saved · rescan tree · create/delete files & folders (`:rm` confirms) |

</details>

<details>
<summary><strong>🎛️ Inspection Dashboard (<code>Ctrl+T</code>)</strong></summary>

Press `Ctrl+T` to inspect and configure live state (`Shift+↑/↓` switches sections, `→` focuses a pane, `Esc` returns):

- **ntee-db:** Live store stats (records, main-log size, dead-space %, blobs) and live **connections** table (session-long project store, session-lease agent edit/history DBs with reuse bars and idle countdowns, and per-call global DB).
- **lsp:** Live per-language status (`running`, `stopped`, `disabled`). `start` / `stop` / `restart` apply to this session; `enable` / `disable` persist to `config.yaml`.
- **system:** Editor version and live syntax theme browser with instant code preview.
- **op-commands:** KEY / TYPE / COMMAND table for `Ctrl+R` templates (`Enter` edit/add, `Tab` switch fields, `Ctrl+S` save, `d` delete, color-coded placeholders with live completion).
- **keybinds:** Rebind any chord interactively (`Enter` + press chord, `r` reset one, `R` reset all).
- **code style:** Global and per-language tab sizes (`1–16`), applied across editor, diffs, reviews, previews, and notes.
- **external:** Socket path, **accept messages** (`on`/`off`), **ext file edits** (`ask first`/`allow`), **op-commands** (`ask first`/`allow`), **agent sessions** (`ask first`/`start directly`), **history limit** (`1–100`), and replayable message history.
- **agent edits:** Apply policy (**review first** / **agent applies**), kept history (`1–100`), pending & finished session details/traces (`Enter` review/trace, `a` apply, `x` discard, `f` stop waiting).

#### `@inspection >` bar commands

| Command | Action |
|---|---|
| `db compact` / `db relieve` | reclaim dead main-log space / orphaned blobs in background |
| `lsp start\|stop\|restart <lang\|all>` | control language servers for this session |
| `lsp enable\|disable <lang\|all>` | control language servers and persist to `config.yaml` |
| `keybind <action> <key\|default>` / `keybind reset` | customize or reset keybindings |
| `tab <size>` / `tab <lang> <size\|default>` / `tab reset` | set global or per-language tab width |
| `ext on\|off` | enable or disable external messages globally |
| `ext files ask\|allow` | confirm or auto-allow agent edits to files outside the workspace |
| `ext opcmd ask\|allow` | confirm or auto-allow agent changes to global `Ctrl+R` op-commands |
| `ext sessions ask\|direct` | ask before starting agent sessions or open directly |
| `ext limit <n>` / `ext history` | set per-project history cap (1–100) / open history view |
| `edits review\|apply` / `edits keep <n>` / `edits discard <id>` | configure agent edit policy, retention, or drop a session |

</details>

<details>
<summary><strong>⚡ Op-Commands (<code>Ctrl+R</code>) Placeholder Reference</strong></summary>

Saved globally in `~/.ntee-editor/global/` (shared across all projects) and editable via `Ctrl+T` → **op-commands** or via MCP (`op_command_list`, `op_command_create`, `op_command_update`, `op_command_delete`):

| Placeholder | Replaced with |
|---|---|
| `{$1}`, `{$2}`, … | 1st, 2nd, … required user argument |
| `{$1 or master}` | argument 1, defaulting to `master` when omitted (`{$2 or "a b"}` for spaces, `{$3 or ""}` disappears cleanly) |
| `{#"-P $2"}` | conditional flag fragment — emits `-P <arg2>` only when `$2` is provided, nothing when omitted (`{#"--parallel=$2"}` also works) |
| `{$fpath}` | open file path relative to the workspace root |
| `{$dpath}` | open file directory relative to the workspace root (`.` at top level) |

- **Smart binding:** Required arguments fill first when you pass the minimum count; extra flags after `--` (e.g. `test 10 -- -v`) are quoted and appended verbatim.
- **Auto shell-quoting:** Write placeholders bare (`git commit -m {$1}`, never `"{$1}"`) — values are POSIX-quoted automatically at run time.
- **File-type scoping:** Commands scoped to specific types (e.g. `go`, `tf,tfvars`, `Dockerfile`) override `*` commands of the same name when that file type is open.
- **Live streaming & links:** Commands run via `sh -c` from the workspace root; stdout/stderr stream live, `Esc` kills a running command, and `http(s)://` URLs in output are clickable.

</details>

<details>
<summary><strong>📡 External Messages, Reviews &amp; <code>ntee --msg</code> CLI</strong></summary>

Each folder-mode editor listens on `~/.ntee-editor/external/<project-hash>/ntee.sock` (`0600`). `ntee --msg` walks upward from the current directory to find the nearest enclosing editor (`--msg-root <dir>` overrides).

```sh
ntee --msg open internal/app/app.go#L120                                           # jump to a line
ntee --msg --msg-note "why this matters" open internal/app/app.go#L120             # …with a markdown note
git diff --name-only | ntee --msg review                                           # multi-file diff review
ntee --msg --msg-base HEAD~3 review $(git diff --name-only HEAD~3)                 # diff against any revision
ntee --msg --msg-review-session impl-1 review internal/app/app.go                  # live review that grows
ntee --msg --msg-session tour1 --msg-note "start here" open cmd/ntee/main.go#L40   # guided tour step
ntee --msg --msg-session tour1 end                                                 # finish tour
ntee --msg --msg-session tour1 wait                                                # wait until user finishes
```

- **Auto-drive** (``Ctrl+` ``) tracks the agent's newest file/line in live reviews, pausing automatically the moment you navigate and resuming when toggled back on.
- **Safety:** Files inside the workspace are jailed to the project root; busy editors ask **Jump / Ignore**; `Esc` returns you to your exact previous file and repo.
- **Non-MCP agent prompt:** If your agent does not support MCP, run `ntee --msg help` or point it at `ntee --msg open` / `review` / `--msg-session` in your `AGENTS.md` / `CLAUDE.md`.

</details>

<details>
<summary><strong>🧠 Language Servers (LSP) Setup &amp; Toggling</strong></summary>

Built-in recipes: **go** (`gopls`) · **typescript/js/react** (`typescript-language-server`) · **python** (`pyright`) · **ruby** (`ruby-lsp`) · **java** (`jdtls`) · **kotlin** (`kotlin-language-server`) · **vue** (`@vue/language-server`).

```sh
ntee --prepare-lsp                        # plan, confirm, install all & update config
ntee --prepare-lsp python ruby            # install specific languages only
ntee --prepare-lsp --yes go java          # non-interactive install
ntee --disable-lsp typescript vue         # persist enable: false
ntee --enable-lsp typescript              # persist enable: true
```

Servers start lazily per language on first open, scoped to the file's nearest project root, with non-blocking coalesced document sync and crash-loop protection.

</details>

<details>
<summary><strong>⚙️ Configuration &amp; Custom Keybindings</strong></summary>

Merged in order: built-in defaults ← `~/.config/ntee-editor/config.yaml` ← `<project>/.ntee-editor.yaml` (project configs can never name executables or remap keybinds):

```yaml
version: 1
editor: { tab_width: 4, language_tab_widths: { go: 8, yaml: 2 }, max_snapshots: 50, max_highlight_kb: 512 }
tree:   { ignore: [".git"] }
theme:  { syntax: "gruvbox" }   # any chroma theme name (monokai, dracula, catppuccin-mocha, …)
languages:
  go:         { extensions: [".go"], lsp: { command: "gopls" } }
  typescript: { extensions: [".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"],
                lsp: { command: "typescript-language-server", args: ["--stdio"] } }
lsp: { enabled: true }
keybinds:
  goto_file: ctrl+p
  save: ctrl+s
```

Rebindable actions: `quit`, `repo_picker`, `goto_file`, `uncommitted`, `grep`, `inspect`, `op_mode`, `next_tab`, `save`, `undo`, `redo`, `find`, `jump_to_reference`, `jump_back`, `expand_selection`, `exec`, `auto_drive`. Every binding must be a `ctrl+…` / `alt+…` chord, `f1`–`f12`, or `shift+tab` (`ctrl+c` is reserved).

</details>

<details>
<summary><strong>💾 Persistence, Storage Layout &amp; Maintenance</strong></summary>

| Store | Path | Contents | Connection |
|---|---|---|---|
| **Project store** | `~/.ntee-editor/stores/<hash>/` | Recents, undo snapshots, drafts, tabs, session, search corpus | Session-long |
| **External & agent logs** | `~/.ntee-editor/external/<hash>/` | Unix socket (`ntee.sock`), message history, agent edit sessions, outside actions, sandboxes | Session lease (30s idle close) |
| **Global DB** | `~/.ntee-editor/global/` | `Ctrl+R` op-commands, global external/agent switches | Per-call |

Opening the same project twice safely falls back to in-memory persistence for the second window. Run `db compact` or `db relieve` in `Ctrl+T` to reclaim dead log/blob space.

</details>

---

## Architecture & Docs

Every `internal/` package has a dedicated design doc under [`doc/`](doc/). Start with [`doc/README.md`](doc/README.md) for the full package map — covering the Bubble Tea model, non-blocking UI rules, symlink-aware file jail, LSP manager, agent staging layers, copy-on-write sandboxes, [Superlogical Rex integration](doc/rexterm.md), and the [MCP server](doc/mcpserver.md).

## License

Apache License 2.0 — see [LICENSE](LICENSE). Copyright 2026 Nick An.
