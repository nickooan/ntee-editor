# internal/rexterm

**Introduction**

Detects when `ntee-editor` (or `ntee --mcp`) is running inside [Superlogical Rex](https://www.superlogical.com/rex/docs) and drives the `rex` CLI to jump focus between the editor's tab/pane and an AI agent's tab/pane. Every Rex feature in the editor and MCP server is gated on this package's detection: outside Rex, nothing is enabled and no subprocess is ever spawned.

**Architecture**

Rex injects `TERM_PROGRAM=rex`, `REX_SESSION`, `REX_BLOCK`, `REX_SERVER`, and `REX_BIN_DIR` into every terminal pane it hosts. Detection is pure environment + executable inspection at startup (zero subprocesses).

`Focus` runs `rex block focus --session <session> <block>` with a hard 5-second timeout (`focusTimeout`) and argv-only execution (never a shell, never `rex://` URLs). Rex's `session.focus_block` API both switches to the target block's window (tab) and focuses that pane, working within a session even when Rex client Remote Control is disabled. When the target lives in another session on the same Rex server, `Focus` follows up with `rex do session.select session_id=<session>`. The app always invokes `Focus` from a `tea.Cmd` goroutine and never blocks the UI.

All resource identifiers and server strings are validated (`ValidateID`, `ValidateServer`) before being stored or passed to `rex`, rejecting leading `-` or whitespace so an untrusted socket message can never inject CLI flags.

**Functions**

### rexterm.go

- `Detect` / `DetectFrom` — inspects `TERM_PROGRAM`, `REX_SESSION`, `REX_BLOCK`, `REX_SERVER`, and locates the `rex` binary (preferring `REX_BIN_DIR`, falling back to `PATH`). Returns `Environment{Detected: false}` if any check fails.
- `Environment.SameServer` / `Environment.ResolveTarget` — checks that a remote target belongs to the same Rex server as this process, validates its IDs, and defaults an omitted session to this process's session.
- `Environment.Focus` — switches Rex focus to the target block (and selects its session via `rex do session.select` when switching across sessions on the same server), bounded by `focusTimeout`.
- `FocusCommand` — formats the exact `rex block focus` (and cross-session `session.select`) command string returned to an agent so it can jump the user to the editor tab.
- `ValidateID` / `ValidateServer` — strict allow-list validation for Rex resource IDs and server endpoints.

*Plus: `Environment.WithRunner`, `baseArgs`, `defaultRunCommand`, `formatCommandError`, `resolveBinary`, `isExecutableFile`.*
