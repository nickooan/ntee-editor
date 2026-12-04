package treeclone

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// system on macOS is APFS clonefile: a whole folder in one call, in about
// the time a listing takes.
var system adaptor = apfsAdaptor{}

type apfsAdaptor struct{}

func (apfsAdaptor) supports(source, targetDir string) error {
	var sourceStat, targetStat unix.Statfs_t
	if err := unix.Statfs(source, &sourceStat); err != nil {
		return err
	}
	if err := unix.Statfs(targetDir, &targetStat); err != nil {
		return err
	}
	if kind := unix.ByteSliceToString(sourceStat.Fstypename[:]); kind != "apfs" {
		return fmt.Errorf("the project is on %s — %s", kind, supportedFilesystems)
	}
	if kind := unix.ByteSliceToString(targetStat.Fstypename[:]); kind != "apfs" {
		return fmt.Errorf("the sandbox folder is on %s — %s", kind, supportedFilesystems)
	}
	if sourceStat.Fsid != targetStat.Fsid {
		return fmt.Errorf("the project and the sandbox folder are on different APFS volumes — a clone stays within one volume")
	}
	return nil
}

func (apfsAdaptor) clone(source, target string) error {
	return unix.Clonefile(source, target, unix.CLONE_NOFOLLOW)
}
