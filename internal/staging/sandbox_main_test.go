package staging

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestMain lets the sandbox tests run where the temp folder cannot clone
// (CI's ext4): staging's logic is under test there, not the clone, so a
// plain copy stands in for treeclone.
func TestMain(m *testing.M) {
	if err := cloneSupported(os.TempDir(), os.TempDir()); err != nil {
		fmt.Fprintln(os.Stderr, "staging tests: copying instead of cloning —", err)
		cloneSupported = func(string, string) error { return nil }
		cloneTree = copyTreeForTests
	}
	os.Exit(m.Run())
}

// copyTreeForTests copies source to target exactly, .git and links
// included, as a clone would.
func copyTreeForTests(source, target string) error {
	return filepath.WalkDir(source, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(source, current)
		destination := filepath.Join(target, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
			return os.Mkdir(destination, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(current)
			if err != nil {
				return err
			}
			return os.Symlink(link, destination)
		}
		content, err := os.ReadFile(current)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, content, info.Mode().Perm())
	})
}
