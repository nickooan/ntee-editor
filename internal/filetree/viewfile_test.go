package filetree

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListDirFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"b.txt", "a.txt", filepath.Join("sub", "c.txt")} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	names, ok := ListDirFiles(root, "")
	if !ok {
		t.Fatal("root listing must succeed")
	}
	if len(names) != 2 || names[0] != "a.txt" || names[1] != "b.txt" {
		t.Fatalf("names = %v (directories must be excluded, order sorted)", names)
	}

	names, ok = ListDirFiles(root, "sub")
	if !ok || len(names) != 1 || names[0] != "c.txt" {
		t.Fatalf("sub names = %v ok=%v", names, ok)
	}

	if _, ok := ListDirFiles(root, ".."); ok {
		t.Fatal("paths escaping the root must be rejected")
	}
	if _, ok := ListDirFiles(root, "missing"); ok {
		t.Fatal("an unreadable directory must report !ok")
	}
}

func TestReadViewFileRefusesSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadViewFile(root, "link/secret.txt"); ok {
		t.Error("reading through an escaping symlink should be refused")
	}
	if _, ok := ListDirFiles(root, "link"); ok {
		t.Error("listing through an escaping symlink should be refused")
	}
}

func TestWriteViewFileJailAndAtomicity(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "a.txt")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := WriteViewFile(root, "a.txt", "new"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "new" {
		t.Fatalf("content = %q, %v", data, err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600 preserved", info.Mode().Perm())
	}
	// No temp-file droppings left behind.
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".ntee-") {
			t.Errorf("leftover temp file %q", e.Name())
		}
	}

	// Escapes are refused.
	if err := WriteViewFile(root, "../evil.txt", "x"); err == nil {
		t.Error("write outside the root should be refused")
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "victim.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := WriteViewFile(root, "link/victim.txt", "pwn"); err == nil {
		t.Error("write through an escaping symlink should be refused")
	}
	if data, _ := os.ReadFile(filepath.Join(outside, "victim.txt")); string(data) != "keep" {
		t.Errorf("outside file was modified: %q", data)
	}
	// The root itself is not writable.
	if err := WriteViewFile(root, ".", "x"); err == nil {
		t.Error("writing the root itself should be refused")
	}
	if err := os.Symlink(".", filepath.Join(root, "self")); err != nil {
		t.Fatal(err)
	}
	if err := WriteViewFile(root, "self", "x"); err == nil {
		t.Error("writing through a symlink to root should be refused")
	}
}

func TestWriteViewFileFollowsInRootSymlink(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real.txt")
	if err := os.WriteFile(real, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := WriteViewFile(root, "link.txt", "new"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(real); string(data) != "new" {
		t.Errorf("resolved file content = %q, want new", data)
	}
	if info, err := os.Lstat(filepath.Join(root, "link.txt")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Error("the link itself should survive a save")
	}
}

func TestReadContainedFileKeepsErrorsAndJail(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin"), []byte{0, 1, 2}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}

	if data, binary, err := ReadContainedFile(root, "a.txt"); err != nil || binary || string(data) != "hi" {
		t.Fatalf("read = %q %v %v", data, binary, err)
	}
	if _, binary, err := ReadContainedFile(root, "bin"); err != nil || !binary {
		t.Fatalf("binary sniff: %v %v", binary, err)
	}
	if _, _, err := ReadContainedFile(root, "gone.txt"); !os.IsNotExist(err) {
		t.Fatalf("a missing file reports not-exist: %v", err)
	}
	if _, _, err := ReadContainedFile(root, "../x"); err == nil || os.IsNotExist(err) {
		t.Fatalf("an escape is refused, not reported missing: %v", err)
	}

	if !IsContained(root, "gone/deeper.txt") || !IsContained(root, "a.txt") {
		t.Fatal("paths inside the root are contained, existing or not")
	}
	if IsContained(root, "../x") || IsContained(root, "escape/file") {
		t.Fatal("lexical and symlink escapes are not contained")
	}
}

func TestJailedReaderReadTextMax(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "small.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte{0, 1, 2}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	reader, ok := NewJailedReader(root)
	if !ok {
		t.Fatal("NewJailedReader should succeed for existing root")
	}
	if got, ok := reader.ReadTextMax("small.txt", 10); !ok || got != "hello" {
		t.Fatalf("small.txt: got %q, %v", got, ok)
	}
	if _, ok := reader.ReadTextMax("large.txt", 10); ok {
		t.Fatal("large.txt exceeds maxBytes and must be rejected")
	}
	if got, ok := reader.ReadTextMax("large.txt", 0); !ok || got != "0123456789abcdef" {
		t.Fatalf("maxBytes=0 should allow large.txt: got %q, %v", got, ok)
	}
	if _, ok := reader.ReadTextMax("bin.dat", 100); ok {
		t.Fatal("binary file must be rejected")
	}
	if _, ok := reader.ReadTextMax("link/secret.txt", 100); ok {
		t.Fatal("symlink escape must be rejected")
	}
	if _, ok := reader.ReadTextMax("../secret.txt", 100); ok {
		t.Fatal("lexical escape must be rejected")
	}
}

func TestReadContainedFileMaxRejectsOversizedBeforeReading(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "big.txt"), []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadContainedFileMax(root, "big.txt", 8); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge, got %v", err)
	}
	if data, binary, err := ReadContainedFileMax(root, "big.txt", 32); err != nil || binary || string(data) != "0123456789abcdef" {
		t.Fatalf("within cap failed: %q %v %v", data, binary, err)
	}
}
