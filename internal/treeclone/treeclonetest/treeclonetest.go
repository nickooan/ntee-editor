// Package treeclonetest stands in for treeclone in tests that build
// sandboxes on a filesystem that cannot clone (CI's ext4): the code under
// test is the sandbox's, not the clone, so an exact copy will do. Only
// _test.go files import it.
package treeclonetest

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/nickooan/ntee-editor/internal/treeclone"
)

// Cloner returns treeclone's Supported and Clone when dir's filesystem
// clones, else a stand-in that accepts every folder and copies it exactly,
// logging "copying instead of cloning" (CI's btrfs job fails on that line).
func Cloner(t testing.TB, dir string) (supported func(source, targetDir string) error, clone func(source, target string) error) {
	t.Helper()
	if err := treeclone.Supported(dir, dir); err != nil {
		t.Logf("copying instead of cloning — %v", err)
		return func(string, string) error { return nil }, CopyTree
	}
	return treeclone.Supported, treeclone.Clone
}

// CopyTree copies source to target exactly — .git, links and modes
// included — as a clone would.
func CopyTree(source, target string) error {
	return filepath.WalkDir(source, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, current)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch mode := info.Mode(); {
		case mode.IsDir():
			return os.Mkdir(destination, mode.Perm()|0o700)
		case mode&fs.ModeSymlink != 0:
			link, err := os.Readlink(current)
			if err != nil {
				return err
			}
			return os.Symlink(link, destination)
		case !mode.IsRegular():
			return nil
		}
		content, err := os.ReadFile(current)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, content, info.Mode().Perm())
	})
}
