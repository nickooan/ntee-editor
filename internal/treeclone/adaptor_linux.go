package treeclone

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// system on Linux is btrfs: it has no whole-folder clone, so the folder is
// walked and every file cloned with FICLONE (cloneFiles) — no byte copied.
var system adaptor = btrfsAdaptor{}

type btrfsAdaptor struct{}

func (btrfsAdaptor) supports(source, targetDir string) error {
	for _, side := range []struct{ path, name string }{{source, "the project"}, {targetDir, "the sandbox folder"}} {
		var stat unix.Statfs_t
		if err := unix.Statfs(side.path, &stat); err != nil {
			return err
		}
		if magic := uint32(stat.Type); magic != unix.BTRFS_SUPER_MAGIC {
			return fmt.Errorf("%s is on %s — %s", side.name, linuxFilesystemName(magic), supportedFilesystems)
		}
	}
	// Subvolumes of one btrfs report different fsids yet clone between
	// each other, so a pair on different filesystems is left to FICLONE's
	// EXDEV (ficloneFile).
	return nil
}

func (btrfsAdaptor) clone(source, target string) error {
	return cloneFiles(source, target, ficloneFile)
}

// ficloneFile makes target a clone of the regular file source, sharing its
// extents.
func ficloneFile(source, target string, mode fs.FileMode) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	cloneErr := unix.IoctlFileClone(int(out.Fd()), int(in.Fd()))
	closeErr := out.Close()
	switch {
	case errors.Is(cloneErr, unix.EXDEV):
		return fmt.Errorf("%w: the project and the sandbox folder are on different btrfs filesystems", ErrUnsupported)
	case cloneErr != nil:
		return fmt.Errorf("cannot clone %s: %w", source, cloneErr)
	}
	return closeErr
}

// linuxFilesystemName names the common filesystems a refusal mentions.
func linuxFilesystemName(magic uint32) string {
	switch magic {
	case unix.EXT4_SUPER_MAGIC:
		return "ext4"
	case unix.XFS_SUPER_MAGIC:
		return "XFS"
	case unix.TMPFS_MAGIC:
		return "tmpfs"
	case unix.OVERLAYFS_SUPER_MAGIC:
		return "overlayfs"
	case unix.NFS_SUPER_MAGIC:
		return "NFS"
	case 0x2fc12fc1:
		return "ZFS"
	}
	return fmt.Sprintf("an unsupported filesystem (type %#x)", magic)
}
