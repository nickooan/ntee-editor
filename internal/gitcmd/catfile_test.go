package gitcmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// commitFiles writes files into root and commits them.
func commitFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-qm", "files"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func TestCatFileBatchReadsObjectsInOrder(t *testing.T) {
	root := initRepo(t)
	commitFiles(t, root, map[string]string{
		"a.txt":            "alpha\r\n",
		"dir/b c ü.txt":    "beta\n",
		"binary.bin":       "x\x00y",
		"empty.txt":        "",
		"dir/nested/c.txt": "gamma",
	})
	names := []string{"HEAD:a.txt", "HEAD:dir/b c ü.txt", "HEAD:missing.txt", "HEAD:binary.bin", "HEAD:empty.txt", "HEAD:dir", "HEAD^{commit}", "HEAD:dir/nested/c.txt"}
	objects, err := CatFileBatch(root, names, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(objects) != len(names) {
		t.Fatalf("%d answers for %d names", len(objects), len(names))
	}
	for index, object := range objects {
		if object.Name != names[index] {
			t.Fatalf("answer %d is for %q, want %q", index, object.Name, names[index])
		}
	}
	for index, name := range names {
		show, showErr := Out(root, "show", name)
		object := objects[index]
		switch {
		case name == "HEAD:missing.txt":
			if !object.Missing || showErr == nil {
				t.Fatalf("missing path: object %+v, show err %v", object, showErr)
			}
		case object.Type == "blob":
			if showErr != nil || !bytes.Equal(object.Content, show) {
				t.Fatalf("%s: cat-file %q, show %q (%v)", name, object.Content, show, showErr)
			}
			if object.ContainsNul != bytes.Contains(show, []byte{0}) {
				t.Fatalf("%s: ContainsNul = %v", name, object.ContainsNul)
			}
		}
	}
	if objects[5].Type != "tree" || objects[6].Type != "commit" {
		t.Fatalf("types: %q %q", objects[5].Type, objects[6].Type)
	}
}

func TestCatFileBatchSkipsOversizedContent(t *testing.T) {
	root := initRepo(t)
	commitFiles(t, root, map[string]string{
		"big.txt":   strings.Repeat("text ", 100),
		"big.bin":   strings.Repeat("a", 300) + "\x00" + strings.Repeat("b", 300),
		"small.txt": "small",
	})
	objects, err := CatFileBatch(root, []string{"HEAD:big.txt", "HEAD:big.bin", "HEAD:small.txt"}, 64)
	if err != nil {
		t.Fatal(err)
	}
	big, binary, small := objects[0], objects[1], objects[2]
	if !big.Oversized || big.Content != nil || big.Size != 500 || big.ContainsNul {
		t.Fatalf("oversized text: %+v", big)
	}
	if !binary.Oversized || !binary.ContainsNul {
		t.Fatalf("a NUL past the limit is still seen: %+v", binary)
	}
	if small.Oversized || string(small.Content) != "small" {
		t.Fatalf("the stream stays in step after skipped objects: %+v", small)
	}
}

func TestCatFileBatchUnbornHeadIsMissing(t *testing.T) {
	root := initRepo(t)
	objects, err := CatFileBatch(root, []string{"HEAD^{commit}", "HEAD:a.txt"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !objects[0].Missing || !objects[1].Missing {
		t.Fatalf("an unborn HEAD resolves nothing: %+v", objects)
	}
}

func TestCatFileBatchRejectsLineBreaksInNames(t *testing.T) {
	root := initRepo(t)
	if _, err := CatFileBatch(root, []string{"HEAD:a\nb"}, 0); err == nil {
		t.Fatal("a name with a line break would desync the answers")
	}
}

func TestCatFileBatchOutsideARepoFails(t *testing.T) {
	_, err := CatFileBatch(t.TempDir(), []string{"HEAD^{commit}"}, 0)
	if err == nil {
		t.Fatal("cat-file outside a repo must fail")
	}
	if !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("expected git stderr reason in error, got: %v", err)
	}
}
