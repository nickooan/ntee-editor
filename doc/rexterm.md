# internal/rexterm

**Introduction**

Detects when `ntee-editor` (or `ntee --mcp`) is running inside [Superlogical Rex](https://www.superlogical.com/rex/docs) and drives the `rex` CLI to jump focus between the editor's tab/pane and an AI agent's tab/pane. Every Rex feature in the editor and MCP server is gated on this package's detection: outside Rex, nothing is enabled and no subprocess is ever spawned.

**Architecture**

Rex injects `TERM_PROGRAM=rex`, `REX_BLOCK`, `REX_SERVER`, and `REX_BIN_DIR` into every terminal pane it hosts — not the pane's session or window. Detection is pure environment + executable inspection at startup (zero subprocesses) and needs only `TERM_PROGRAM=rex`, a valid `REX_BLOCK` and a `rex` binary.

`Focus` first runs `rex block inspect <block> --json` to look up the target block's live `session_id`, `window_id` and owning app client, then `rex block focus <block>`, then `rex [--client <owner>] do session.select session_id=<session> [window_id=<window>]` — all under a hard 5-second timeout (`focusTimeout`) and argv-only execution (never a shell, never `rex://` URLs). Looking the IDs up at jump time stays right when a tab moves. `session.select` is required so the Rex.app GUI visibly switches tabs (it needs Remote Control on in Rex.app), while `block focus` focuses the exact split pane inside that tab. The app calls `Focus` from a `tea.Cmd` goroutine and never blocks the UI; `ntee --mcp` calls it on the tool call's goroutine.

All resource identifiers and server strings are validated (`ValidateID`, `ValidateServer`) before being stored or passed to `rex`, rejecting leading `-` or whitespace so an untrusted socket message can never inject CLI flags.

**Functions**

### rexterm.go

- `Detect` / `DetectFrom` — inspects `TERM_PROGRAM`, `REX_BLOCK`, `REX_SERVER`, and locates the `rex` binary (preferring `REX_BIN_DIR`, falling back to `PATH`). Returns `Environment{Detected: false}` if any check fails.
- `Environment.SameServer` / `Environment.ResolveTarget` — checks that a remote target belongs to the same Rex server as this process, validates its block, and defaults an omitted server to this process's server.
- `Environment.InspectBlock` — runs `rex block inspect --json` to look up a block's current session, window and owning app client (`BlockInfo`); IDs that fail `ValidateID` are dropped.
- `Environment.Focus` — inspects the target, focuses its block, and runs `rex do session.select` so Rex.app visibly switches to that tab, bounded by `focusTimeout`. An inspect failure or a block with no session stops it before anything is focused.
- `ValidateID` / `ValidateServer` — strict allow-list validation for Rex resource IDs and server endpoints.

*Plus: `Environment.WithRunner`, `baseArgs`, `defaultRunCommand`, `formatCommandError`, `resolveBinary`, `isExecutableFile`.*
