# internal/rexterm

**Introduction**

Detects when `ntee-editor` (or `ntee --mcp`) is running inside [Superlogical Rex](https://www.superlogical.com/rex/docs) and drives the `rex` CLI to jump focus between the editor's tab/pane and an AI agent's tab/pane. Every Rex feature in the editor and MCP server is gated on this package's detection: outside Rex, nothing is enabled and no subprocess is ever spawned.

**Architecture**

Rex injects `TERM_PROGRAM=rex`, `REX_SESSION`, `REX_BLOCK`, `REX_SERVER`, and `REX_BIN_DIR` into every terminal pane it hosts. Detection is pure environment + executable inspection at startup (zero subprocesses).

`Focus` runs `rex block focus --session <session> <block>`, inspects the target block (`rex block inspect --json`) to discover its current `window_id` and owning app client, and runs `rex do session.select session_id=<session> window_id=<window_id>` — all under a hard 5-second timeout (`focusTimeout`) and argv-only execution (never a shell, never `rex://` URLs). Calling `session.select` is required so the Rex.app GUI visibly switches tabs, while `block focus` focuses the exact split pane inside that tab. The app always invokes `Focus` from a `tea.Cmd` goroutine and never blocks the UI.

All resource identifiers and server strings are validated (`ValidateID`, `ValidateServer`) before being stored or passed to `rex`, rejecting leading `-` or whitespace so an untrusted socket message can never inject CLI flags.

**Functions**

### rexterm.go

- `Detect` / `DetectFrom` — inspects `TERM_PROGRAM`, `REX_SESSION`, `REX_BLOCK`, `REX_SERVER`, and locates the `rex` binary (preferring `REX_BIN_DIR`, falling back to `PATH`). Returns `Environment{Detected: false}` if any check fails.
- `Environment.SameServer` / `Environment.ResolveTarget` — checks that a remote target belongs to the same Rex server as this process, validates its IDs, and defaults an omitted session to this process's session.
- `Environment.InspectBlock` — runs `rex block inspect --json` to look up a block's current `window_id` and owning app client ID.
- `Environment.Focus` — focuses the target block, inspects its current window and owner, and runs `rex do session.select` so Rex.app visibly switches to that tab/session, bounded by `focusTimeout`.
- `FocusCommand` — formats the exact `rex block focus && rex do session.select` command string returned to an agent so it can switch Rex.app to the editor tab.
- `ValidateID` / `ValidateServer` — strict allow-list validation for Rex resource IDs and server endpoints.

*Plus: `Environment.WithRunner`, `baseArgs`, `defaultRunCommand`, `formatCommandError`, `resolveBinary`, `isExecutableFile`.*
