package outsidefiles

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickooan/ntee-editor/internal/staging"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestOutsideFilePlans(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	t.Run("should mark a missing file as created when writing it", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "new", "notes.md")
		change, err := PlanWrite(path, "one\ntwo\n", "")
		if err != nil {
			t.Fatal(err)
		}
		if change.Action != ActionCreated || change.BeforeExists || change.Added != 2 || change.Removed != 0 {
			t.Fatalf("a new file is created with two added lines: %+v", change)
		}
		if err := Apply(change); err != nil {
			t.Fatal(err)
		}
		if got := readTestFile(t, path); got != "one\ntwo\n" {
			t.Fatalf("the new file holds the content: %q", got)
		}
	})

	t.Run("should modify the file when the old text matches once", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		writeTestFile(t, path, "a\nb\nc\n")
		change, err := PlanReplace(path, staging.Replacement{Old: "b\n", New: "B\n"})
		if err != nil {
			t.Fatal(err)
		}
		if change.Action != ActionModified || change.After != "a\nB\nc\n" || change.Added != 1 || change.Removed != 1 {
			t.Fatalf("one line is changed: %+v", change)
		}
		if err := Apply(change); err != nil {
			t.Fatal(err)
		}
		if got := readTestFile(t, path); got != "a\nB\nc\n" {
			t.Fatalf("the file holds the replacement: %q", got)
		}
	})

	t.Run("should refuse a replace when the old text is missing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "file.txt")
		writeTestFile(t, path, "a\n")
		_, err := PlanReplace(path, staging.Replacement{Old: "zzz", New: "y"})
		var missing *staging.OldTextMissingError
		if !errors.As(err, &missing) {
			t.Fatalf("a missing old text is refused: %v", err)
		}
	})

	t.Run("should refuse a replace when the old text matches twice without a line", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "file.txt")
		writeTestFile(t, path, "x\nx\n")
		_, err := PlanReplace(path, staging.Replacement{Old: "x", New: "y"})
		var ambiguous *staging.OldTextAmbiguousError
		if !errors.As(err, &ambiguous) {
			t.Fatalf("an ambiguous old text is refused: %v", err)
		}
	})

	t.Run("should refuse a replace when the file does not exist", func(t *testing.T) {
		_, err := PlanReplace(filepath.Join(t.TempDir(), "missing.txt"), staging.Replacement{Old: "a", New: "b"})
		if err == nil || !strings.Contains(err.Error(), "does not exist") {
			t.Fatalf("a replace needs an existing file: %v", err)
		}
	})

	t.Run("should refuse a write when the file changed since the expected version", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "file.txt")
		writeTestFile(t, path, "now\n")
		_, err := PlanWrite(path, "next\n", staging.Version("before\n"))
		var stale *StaleError
		if !errors.As(err, &stale) {
			t.Fatalf("a stale read is refused: %v", err)
		}
	})

	t.Run("should accept a write when the expected version matches the disk", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "file.txt")
		writeTestFile(t, path, "now\n")
		if _, err := PlanWrite(path, "next\n", staging.Version("now\n")); err != nil {
			t.Fatalf("a current read is accepted: %v", err)
		}
	})

	t.Run("should refuse binary files when reading them", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "image.bin")
		writeTestFile(t, path, "a\x00b")
		if _, err := PlanWrite(path, "text", ""); err == nil || !strings.Contains(err.Error(), "binary") {
			t.Fatalf("a binary file is refused: %v", err)
		}
	})

	t.Run("should refuse new content when it is over the size limit", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "big.txt")
		if _, err := PlanWrite(path, strings.Repeat("a", staging.MaxFileBytes+1), ""); err == nil {
			t.Fatal("oversize content is refused")
		}
	})

	t.Run("should refuse a folder when it is named as the file", func(t *testing.T) {
		if _, err := PlanWrite(t.TempDir(), "text", ""); err == nil || !strings.Contains(err.Error(), "folder") {
			t.Fatalf("a folder is refused: %v", err)
		}
	})

	t.Run("should refuse a relative path when planning", func(t *testing.T) {
		if _, err := PlanWrite("relative/file.txt", "text", ""); err == nil {
			t.Fatal("a relative path is refused")
		}
	})

	t.Run("should refuse ntee's own state folder when planning", func(t *testing.T) {
		home, _ := os.UserHomeDir()
		path := filepath.Join(home, ".ntee-editor", "global", "settings")
		if _, err := PlanWrite(path, "text", ""); !errors.Is(err, ErrProtected) {
			t.Fatalf("ntee's own state is refused: %v", err)
		}
	})

	t.Run("should delete the file when the disk still holds the planned content", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "old.txt")
		writeTestFile(t, path, "a\nb\n")
		change, err := PlanDelete(path)
		if err != nil {
			t.Fatal(err)
		}
		if change.Action != ActionDeleted || change.Removed != 2 {
			t.Fatalf("a delete removes every line: %+v", change)
		}
		if err := Apply(change); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("the file is gone: %v", err)
		}
	})

	t.Run("should refuse a delete when the file does not exist", func(t *testing.T) {
		if _, err := PlanDelete(filepath.Join(t.TempDir(), "missing.txt")); err == nil {
			t.Fatal("deleting a missing file is refused")
		}
	})

	t.Run("should refuse to apply when the disk changed after planning", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "file.txt")
		writeTestFile(t, path, "a\n")
		change, err := PlanWrite(path, "b\n", "")
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, path, "changed\n")
		var stale *StaleError
		if err := Apply(change); !errors.As(err, &stale) {
			t.Fatalf("a changed file is not overwritten: %v", err)
		}
		if got := readTestFile(t, path); got != "changed\n" {
			t.Fatalf("the file is left as it was: %q", got)
		}
	})

	t.Run("should write through a symlink when the file is a link", func(t *testing.T) {
		folder := t.TempDir()
		target := filepath.Join(folder, "real.txt")
		link := filepath.Join(folder, "link.txt")
		writeTestFile(t, target, "a\n")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		change, err := PlanWrite(link, "b\n", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := Apply(change); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("the link stays a link: %v", err)
		}
		if got := readTestFile(t, target); got != "b\n" {
			t.Fatalf("the linked file holds the content: %q", got)
		}
	})

	t.Run("should refuse writes into ~/.ntee-editor through a symlink with missing subdirectories", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		nteeDir := filepath.Join(home, ".ntee-editor")
		if err := os.MkdirAll(nteeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(nteeDir, link); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(link, "newsub", "pwn.json")
		if !IsProtected(target) {
			t.Fatalf("IsProtected(%q) = false, want true", target)
		}
		if _, err := PlanWrite(target, "bad\n", ""); !errors.Is(err, ErrProtected) {
			t.Fatalf("PlanWrite(%q) err = %v, want ErrProtected", target, err)
		}
	})
}
