# internal/outsidefiles

**Introduction**

Agents often change files outside the folder the editor has open: `~/.claude/settings.json`, a sibling repo, a dotfile. Everything else in ntee goes through the project jail (`filetree`) and edit sessions stage their edits ([staging.md](staging.md)); this package is the one place that reads and writes files *outside* the jail, for those agent edits. They are never staged or sandboxed: the editor writes them at once, or after the user allows it, and logs each one ([store.md](store.md), outside_actions.go). The socket side that decides and logs lives in the app (outside_edit_receiver.go).

**Architecture**

An edit is planned first, then applied. A plan (`Change`) reads the disk once and holds the content before and after, whether the file existed, the action (`created`, `modified`, `deleted`) and the line counts, so the user can be asked with the exact change in front of them. `Apply` reads the disk again and writes only if it still holds what the plan read: a file changed while the user was deciding is never overwritten (`StaleError`).

Every path must be absolute. ntee's own state, `~/.ntee-editor`, is refused (`IsProtected`, checked lexically and after resolving symlinks), so an agent can never rewrite the editor's settings, logs or sockets this way. Files follow staging's limits: text only (`filetree.LooksBinary`), at most `staging.MaxFileBytes` (2 MiB) before and after, no folders.

**Functions**

### outsidefiles.go

- `PlanWrite` — a whole-file write: `created` when the file is missing, else `modified`. With an expected version (`staging.Version` of the agent's last read) a changed or deleted file is refused as a stale read.
- `PlanReplace` — an exact-text replacement under staging's rules (`staging.ReplaceText`: one match, or the hint line's, or all), with its typed errors; the file must exist.
- `PlanDelete` — deleting an existing file; its content is kept in the plan (and so in the log).
- `ReadFile` — a file's content for `read_file`, under the same limits.
- `Apply` — re-checks the disk against the plan, then writes atomically (`filetree.WriteFileAtomic`, creating missing parent folders) or removes the file. A write through a symlink writes its target and keeps the link (`writeTarget`); a delete removes the link itself.
- `IsProtected` — whether a path is inside ntee's own `~/.ntee-editor`.

*Plus: `newChange` (line counts from `staging.LineChanges`), `readForChange`, `readCurrent`, `writeTarget` / `resolveTargetPath` (walks ancestors and follows dangling symlinks), `isWithin` (case-insensitive on macOS/Windows), `ErrProtected`, `StaleError`.*
