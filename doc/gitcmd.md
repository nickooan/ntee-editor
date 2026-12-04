# internal/gitcmd

**Introduction**

`internal/gitcmd` is the one place the editor spawns git. Nothing else in the codebase calls `exec` for git directly — `internal/filetree`'s status detection and the blame feature both go through here. The reason is a single guarantee: every invocation runs as a short-lived child with a hard deadline, so a wedged git — an NFS-mounted root, `index.lock` contention, a hung fsmonitor hook — can never hang a worker goroutine, or the UI waiting on one, indefinitely.

**Architecture**

The package is two small files. `gitcmd.go` holds two public entry points that funnel into one private runner. `catfile.go` holds a batch reader for many objects. Each call builds a `git -C <root> <args...>` command under a `context.WithTimeout` deadline (`Timeout`, 10 seconds — generous against the worst legitimate cases like `status`/`blame --porcelain` on huge repos, and a var so tests can shrink it). A 2-second `WaitDelay` reclaims the stdout/stderr pipes even if a grandchild process inherited them, so a lingering hook can't keep the call alive past the kill. There is no caching and no state; every call is a fresh process.

**Functions**

### gitcmd.go

`Out` runs git with the given args against a root directory and returns stdout; stderr rides along on the `*exec.ExitError` for error reporting.

`OutIn` is `Out` with bytes supplied on the child's stdin — for `blame --contents=-`, which reads the unsaved buffer content from there.

`runIn` is the shared runner both wrap: it sets up the timeout context, the `-C root` invocation, and the `WaitDelay`, and rewrites a deadline-triggered failure into a clear "timed out after 10s" error instead of a generic kill message. The error names the subcommand (`subcommandOf` skips global options such as `--no-optional-locks`).

### catfile.go

`CatFileBatch` reads many objects (`HEAD:path/to/file`, `HEAD^{commit}`, …) through one `git cat-file --batch` child, under the same deadline and `WaitDelay`. Review mode uses it to read every file's old version with one process per repo instead of one `git show` per file. A blob comes back exactly as `git show <rev>:<path>` prints it: raw content, with no textconv or filters.

- The names are written from their own goroutine, because git answers while it reads, and writing everything first could fill its stdout pipe and deadlock.
- `readCatFileBatch` parses one record per name into a `CatFileObject` (type, size, content), or marks it Missing on a `missing`/`ambiguous` answer.
- An object larger than the caller's limit is streamed past through a 32 KB buffer without being kept (`skipScanningForNul`). It is still scanned for a NUL byte, so a caller can tell "binary" from "too large" in the same order as before.
- A name containing a line break is refused, since it would desync the answers.
- A wrong answer count, a parse error or a timeout fails the whole call, and the caller falls back to `git show` per file.
