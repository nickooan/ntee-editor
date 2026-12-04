package filetree

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func mkfile(t *testing.T, root, rel string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// node_modules and .git are always skipped, regardless of config/gitignore.
func TestBuildAllEntriesSkipsAlwaysIgnore(t *testing.T) {
	root := t.TempDir()
	mkfile(t, root, "main.go")
	mkfile(t, root, "node_modules/pkg/index.js")
	mkfile(t, root, ".git/config")

	files, _, _ := BuildAllEntries(root, nil, nil, 0)
	set := map[string]bool{}
	for _, f := range files {
		set[f] = true
	}
	if !set["main.go"] {
		t.Fatalf("main.go missing: %v", files)
	}
	for f := range set {
		if strings.HasPrefix(f, "node_modules/") || strings.HasPrefix(f, ".git/") {
			t.Fatalf("alwaysIgnore leaked into corpus: %q", f)
		}
	}
}

func TestBuildAllEntriesHonorsMaxFiles(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 20; i++ {
		mkfile(t, root, fmt.Sprintf("f%02d.txt", i))
	}
	files, _, truncated := BuildAllEntries(root, nil, nil, 5)
	if !truncated {
		t.Fatal("expected truncated=true when the cap is hit")
	}
	if len(files) != 5 {
		t.Fatalf("expected exactly the cap (5), got %d", len(files))
	}

	// maxFiles<=0 means unlimited.
	all, _, trunc := BuildAllEntries(root, nil, nil, 0)
	if trunc || len(all) != 20 {
		t.Fatalf("unlimited walk wrong: truncated=%v n=%d", trunc, len(all))
	}
}

func TestFindNestedGitRepos(t *testing.T) {
	ClearDirCache()
	root := t.TempDir()
	mkfile(t, root, "notes.txt")
	mkfile(t, root, "apps/web/.git/config")
	mkfile(t, root, "apps/web/main.go")
	mkfile(t, root, "libs/core/.git/config")
	mkfile(t, root, "libs/core/lib.go")
	mkfile(t, root, "libs/core/nested/.git/HEAD")
	mkfile(t, root, "skip/node_modules/pkg/.git/config")

	got := FindNestedGitRepos(root, nil)
	want := []string{"apps/web", "libs/core", "libs/core/nested"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FindNestedGitRepos = %v, want %v", got, want)
	}
}

func TestFindRepoRoot(t *testing.T) {
	root := t.TempDir()
	mkfile(t, root, "repoA/.git/config")
	mkfile(t, root, "repoA/src/x.go")
	mkfile(t, root, "plain/y.go")

	repoA := filepath.Join(root, "repoA")
	// A file inside a repo resolves to that repo.
	if got := FindRepoRoot(root, filepath.Join(root, "repoA/src/x.go")); got != repoA {
		t.Fatalf("file in repoA: got %q want %q", got, repoA)
	}
	// A file with no .git up to the editor root resolves to the editor root.
	if got := FindRepoRoot(root, filepath.Join(root, "plain/y.go")); got != root {
		t.Fatalf("file in plain: got %q want %q", got, root)
	}
	// When the editor root itself is the repo, every file resolves to it.
	mkfile(t, root, ".git/config")
	if got := FindRepoRoot(root, filepath.Join(root, "plain/y.go")); got != root {
		t.Fatalf("root-is-repo: got %q want %q", got, root)
	}
	// A path outside the editor root falls back to the editor root.
	if got := FindRepoRoot(repoA, filepath.Join(root, "plain/y.go")); got != repoA {
		t.Fatalf("outside editor root: got %q want %q", got, repoA)
	}
}

// In a monorepo, LSP rooting must land on the file's sub-project, not the outer
// .git — otherwise the language server loads the whole repo.
func TestFindProjectRoot(t *testing.T) {
	root := t.TempDir()
	mkfile(t, root, ".git/config")                             // monorepo root
	mkfile(t, root, "frontends/app/package.json")              // sub-project
	mkfile(t, root, "frontends/app/tsconfig.json")             // sub-project
	mkfile(t, root, "frontends/app/src/pages/x/component.vue") // deep file
	mkfile(t, root, "loose/notes.txt")                         // no marker above it

	sub := filepath.Join(root, "frontends", "app")
	if got := FindProjectRoot(root, filepath.Join(root, "frontends/app/src/pages/x/component.vue")); got != sub {
		t.Fatalf("deep file should resolve to the sub-project: got %q want %q", got, sub)
	}
	// A file whose only marker up the tree is the repo .git resolves to the root.
	if got := FindProjectRoot(root, filepath.Join(root, "loose/notes.txt")); got != root {
		t.Fatalf("file with no nearer marker should resolve to the repo root: got %q want %q", got, root)
	}
}

func TestBuildAllEntriesReturnsDirSignature(t *testing.T) {
	root := t.TempDir()
	mkfile(t, root, "sub/a.go")

	_, dirMtimes, _ := BuildAllEntries(root, nil, nil, 0)
	if _, ok := dirMtimes[""]; !ok {
		t.Fatalf("root dir ('') missing from signature: %v", dirMtimes)
	}
	if _, ok := dirMtimes["sub"]; !ok {
		t.Fatalf("sub dir missing from signature: %v", dirMtimes)
	}
}

// bumpMtime moves a path's mtime well clear of the walk's stamp, so the test
// does not depend on the filesystem's timestamp resolution.
func bumpMtime(t *testing.T, path string) {
	t.Helper()
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
}

func TestWalkCorpusSignatureTracksDirectoriesAndGitignores(t *testing.T) {
	root := t.TempDir()
	mkfile(t, root, "main.go")
	mkfile(t, root, "pkg/lib.go")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", ".gitignore"), []byte("*.tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	walk := WalkCorpus(root, nil, 0)
	if len(walk.GitignoreMtimes) != 2 {
		t.Fatalf("both .gitignore files are stamped: %v", walk.GitignoreMtimes)
	}
	if !walk.SignatureUnchanged(root) {
		t.Fatal("a fresh walk's signature holds")
	}

	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !walk.SignatureUnchanged(root) {
		t.Fatal("editing a file's content does not change the corpus")
	}

	for _, changed := range []string{".gitignore", "pkg/.gitignore", "pkg"} {
		walk := WalkCorpus(root, nil, 0)
		bumpMtime(t, filepath.Join(root, changed))
		if walk.SignatureUnchanged(root) {
			t.Fatalf("a changed %s must force a walk", changed)
		}
	}

	walk = WalkCorpus(root, nil, 0)
	if err := os.Remove(filepath.Join(root, "pkg", ".gitignore")); err != nil {
		t.Fatal(err)
	}
	if walk.SignatureUnchanged(root) {
		t.Fatal("a removed .gitignore must force a walk")
	}

	if (CorpusWalk{Truncated: true, DirMtimes: map[string]int64{"": 1}}).SignatureUnchanged(root) {
		t.Fatal("a truncated walk never reports unchanged")
	}
}

func TestWalkCorpusMatchesBuildAllEntries(t *testing.T) {
	root := t.TempDir()
	mkfile(t, root, "a.go")
	mkfile(t, root, "b.log")
	mkfile(t, root, "dir/c.go")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, dirMtimes, truncated := BuildAllEntries(root, nil, LoadGitignore(root), 0)
	walk := WalkCorpus(root, nil, 0)
	if !reflect.DeepEqual(walk.Files, files) || !reflect.DeepEqual(walk.DirMtimes, dirMtimes) || walk.Truncated != truncated {
		t.Fatalf("WalkCorpus = %v %v, BuildAllEntries = %v %v", walk.Files, walk.DirMtimes, files, dirMtimes)
	}
}

// benchmarkCorpusTree builds 1000 directories of 20 files each, with a root
// .gitignore like a real project's.
func benchmarkCorpusTree(b *testing.B) string {
	b.Helper()
	root := b.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(strings.Join(benchmarkGitignoreLines, "\n")), 0o644); err != nil {
		b.Fatal(err)
	}
	for directory := range 1000 {
		path := filepath.Join(root, fmt.Sprintf("module%02d", directory/50), fmt.Sprintf("pkg%03d", directory))
		if err := os.MkdirAll(path, 0o755); err != nil {
			b.Fatal(err)
		}
		for file := range 20 {
			if err := os.WriteFile(filepath.Join(path, fmt.Sprintf("file%02d.go", file)), nil, 0o644); err != nil {
				b.Fatal(err)
			}
		}
	}
	return root
}

func BenchmarkCorpusWalk(b *testing.B) {
	root := benchmarkCorpusTree(b)
	WalkCorpus(root, nil, 0) // warm the directory cache, as a rebuild finds it
	b.ReportAllocs()
	for b.Loop() {
		WalkCorpus(root, nil, 0)
	}
}

func BenchmarkCorpusSignatureCheck(b *testing.B) {
	root := benchmarkCorpusTree(b)
	walk := WalkCorpus(root, nil, 0)
	b.ReportAllocs()
	for b.Loop() {
		if !walk.SignatureUnchanged(root) {
			b.Fatal("unchanged tree")
		}
	}
}
