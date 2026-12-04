package treeclone

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// sampleTree writes a folder with nested dirs, a .git, an executable, a
// read-only file and a symlink, and returns its path.
func sampleTree(t testing.TB) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "repo")
	files := map[string]struct {
		content string
		mode    fs.FileMode
	}{
		".git/HEAD":            {"ref: refs/heads/main\n", 0o644},
		".git/objects/ab/cdef": {"blob", 0o444},
		"main.go":              {"package main\n", 0o644},
		"scripts/build.sh":     {"#!/bin/sh\necho hi\n", 0o755},
		"node_modules/x/i.js":  {"module.exports = 1\n", 0o644},
		"empty.txt":            {"", 0o600},
	}
	for rel, file := range files {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(file.content), file.mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("main.go", filepath.Join(root, "link.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// copyFileForTests stands in for a filesystem's clone call.
func copyFileForTests(source, target string, mode fs.FileMode) error {
	content, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// assertSameTree fails unless target mirrors source: the same entries,
// contents, permissions and links.
func assertSameTree(t *testing.T, source, target string) {
	t.Helper()
	seen := 0
	err := filepath.WalkDir(source, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		seen++
		rel, _ := filepath.Rel(source, current)
		want, _ := os.Lstat(current)
		got, err := os.Lstat(filepath.Join(target, rel))
		if err != nil {
			return fmt.Errorf("%s missing from the clone: %w", rel, err)
		}
		if got.Mode().Type() != want.Mode().Type() {
			return fmt.Errorf("%s: type %v, want %v", rel, got.Mode().Type(), want.Mode().Type())
		}
		switch {
		case want.Mode()&fs.ModeSymlink != 0:
			wantLink, _ := os.Readlink(current)
			if gotLink, _ := os.Readlink(filepath.Join(target, rel)); gotLink != wantLink {
				return fmt.Errorf("%s: link to %q, want %q", rel, gotLink, wantLink)
			}
		case want.Mode().IsRegular():
			if got.Mode().Perm() != want.Mode().Perm() {
				return fmt.Errorf("%s: mode %v, want %v", rel, got.Mode().Perm(), want.Mode().Perm())
			}
			wantContent, _ := os.ReadFile(current)
			if gotContent, _ := os.ReadFile(filepath.Join(target, rel)); string(gotContent) != string(wantContent) {
				return fmt.Errorf("%s: content differs", rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 10 {
		t.Fatalf("only %d entries walked", seen)
	}
}

func TestCloneFilesRebuildsTheWholeTree(t *testing.T) {
	source := sampleTree(t)
	target := filepath.Join(t.TempDir(), "clone")
	if err := cloneFiles(source, target, copyFileForTests); err != nil {
		t.Fatal(err)
	}
	assertSameTree(t, source, target)
}

func TestCloneFilesStopsAtTheFirstErrorAndLeavesNoWorker(t *testing.T) {
	source := sampleTree(t)
	for index := range 300 {
		path := filepath.Join(source, "many", fmt.Sprintf("f%03d.txt", index))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before := runtime.NumGoroutine()
	refused := errors.New("refused")
	var calls atomic.Int64
	err := cloneFiles(source, filepath.Join(t.TempDir(), "clone"), func(source, target string, mode fs.FileMode) error {
		if calls.Add(1) == 5 {
			return refused
		}
		return copyFileForTests(source, target, mode)
	})
	if !errors.Is(err, refused) {
		t.Fatalf("the first error comes back: %v", err)
	}
	if calls.Load() >= 300 {
		t.Fatalf("the clone went on after failing: %d files", calls.Load())
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Fatalf("workers outlived the clone: %d goroutines, %d before", after, before)
	}
}

func TestCloneFilesReportsAnUnreadableTree(t *testing.T) {
	if err := cloneFiles(filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "clone"), copyFileForTests); err == nil {
		t.Fatal("a missing source fails")
	}
	source := sampleTree(t)
	target := filepath.Join(t.TempDir(), "clone")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cloneFiles(source, target, copyFileForTests); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Fatalf("an existing target fails: %v", err)
	}
}

func BenchmarkCloneFiles(b *testing.B) {
	source := filepath.Join(b.TempDir(), "repo")
	for index := range 3000 {
		path := filepath.Join(source, fmt.Sprintf("d%02d", index%40), fmt.Sprintf("f%04d.go", index))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Repeat("package x\n", 50)), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	targets := b.TempDir()
	b.ResetTimer()
	for index := range b.N {
		if err := cloneFiles(source, filepath.Join(targets, fmt.Sprint(index)), copyFileForTests); err != nil {
			b.Fatal(err)
		}
	}
}
