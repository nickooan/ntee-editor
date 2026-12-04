package treeclone

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestCloneOnThisSystem clones with the real adaptor where the temp folder
// supports it (APFS on macOS, btrfs on Linux), and checks the refusal
// everywhere else.
func TestCloneOnThisSystem(t *testing.T) {
	source := sampleTree(t)
	targetDir := t.TempDir()
	target := filepath.Join(targetDir, "clone")
	if err := Supported(source, targetDir); err != nil {
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("a refusal wraps ErrUnsupported: %v", err)
		}
		if err := Clone(source, target); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("Clone refuses too: %v", err)
		}
		if _, err := os.Lstat(target); err == nil {
			t.Fatal("a refused clone touches nothing")
		}
		t.Skipf("no clone on %s here: %v", runtime.GOOS, err)
	}
	if err := Clone(source, target); err != nil {
		t.Fatal(err)
	}
	assertSameTree(t, source, target)
	if err := os.WriteFile(filepath.Join(target, "main.go"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if content, _ := os.ReadFile(filepath.Join(source, "main.go")); string(content) != "package main\n" {
		t.Fatal("writing the clone must never change the source")
	}
}

func TestDarwinTempFoldersClone(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	if err := Supported(t.TempDir(), t.TempDir()); err != nil {
		t.Fatalf("macOS temp folders are on APFS: %v", err)
	}
}

func TestAMissingFolderIsRefused(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	if err := Supported(missing, t.TempDir()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("a folder that cannot be checked is refused: %v", err)
	}
}
