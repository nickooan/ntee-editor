# internal/treeclone

**Introduction**

Makes copy-on-write clones of folders: an exact copy (`.git`, dependencies and links included) that shares the source's disk blocks, so it takes no extra space and only costs the time to make. Staging uses it to build an agent edit session's sandbox (see [staging.md](staging.md)). The package supports exactly two filesystems, APFS on macOS and btrfs on Linux. Everywhere else it refuses with `ErrUnsupported` and never falls back to a byte copy, which on a large repo is slow and can fill the disk.

**Architecture**

Callers see only `Clone` and `Supported`. Each system has an **adaptor** (`adaptor` in adaptor.go: `supports` answers first, then `clone` does the work), chosen at compile time by file name. `system` is the one built for this OS:

| File | System | How it clones |
|---|---|---|
| `adaptor_darwin.go` | macOS, APFS | `clonefile`: the whole folder in one call |
| `adaptor_linux.go` | Linux, btrfs | btrfs has no whole-folder clone: `cloneFiles` walks the folder and clones each file with the `FICLONE` ioctl |
| `adaptor_other.go` | anything else | refuses |

`supports` costs a `statfs` per path. On macOS both paths must be APFS and on one volume (same `fsid`). On Linux both must be btrfs. Subvolumes of one btrfs report different fsids but clone between each other, so a pair on two different btrfs filesystems is caught by `FICLONE`'s `EXDEV` instead.

**Functions**

### treeclone.go

- `Supported` — whether a folder can be cloned into a target folder: nil, or an error wrapping `ErrUnsupported` that names the reason (`the project is on ext4 — sandboxes need APFS (macOS) or btrfs (Linux)`, or different volumes).
- `Clone` — `Supported` first, so a refusal touches nothing, then the adaptor's clone. A failure partway may leave part of the target, so callers build under a temporary name and rename it in (staging's `copyUnit` does).

### clone_files.go

- `cloneFiles` — the folder walk for a filesystem that clones files but not folders. It has no build tag, so it is tested on every OS with a stand-in `fileCloner`. One `filepath.WalkDir` makes the folders inline (parents before children) and recreates symlinks as links. Sockets, devices and pipes are skipped. Every regular file goes to a pool of `min(NumCPU, 8)` workers. The first error is kept once and closes `failed`; the walk then stops and the workers drain without working. The pool is waited for before returning, so no goroutine outlives the call.

### adaptor_linux.go

- `ficloneFile` — opens the source, creates the target exclusively with the source's mode, and clones the extents with `unix.IoctlFileClone`; no byte is copied. `EXDEV` becomes an `ErrUnsupported` refusal (two different btrfs filesystems).

### treeclonetest

A helper package that only `_test.go` files import. `Cloner(t, dir)` returns treeclone's `Supported`/`Clone` where `dir` can clone. Otherwise it returns a stand-in that accepts every folder and copies it exactly (`CopyTree`: `.git`, links and modes included), logging `copying instead of cloning — <reason>`. Staging's and app's sandbox tests pass it to `Registry.WithSandboxCloner`, so they still run on CI's ext4. CI's `linux-btrfs` job fails if that line appears on its btrfs.

*Plus: `linuxFilesystemName` (names ext4, XFS, tmpfs, overlayfs, NFS and ZFS in a refusal), and the adaptors' `supports` / `clone`.*
