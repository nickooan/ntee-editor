package filetree

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestGitignoreMatch(t *testing.T) {
	g := CompileGitignore([]string{
		"# a comment",
		"",
		"*.log",
		"!keep.log",
		"/dist",
		"build/",
		"node_modules/**",
		"**/tmp",
		"docs/gen.md",
	})

	cases := []struct {
		path  string
		isDir bool
		want  bool
	}{
		{"a.log", false, true},               // *.log basename, any depth
		{"src/b.log", false, true},           // *.log deeper
		{"keep.log", false, false},           // re-included by !keep.log
		{"dist", true, true},                 // anchored /dist (dir)
		{"dist", false, true},                // anchored /dist (file)
		{"src/dist", true, false},            // /dist only at root
		{"build", true, true},                // build/ matches a dir
		{"build", false, false},              // build/ does not match a file
		{"node_modules/x/y.js", false, true}, // node_modules/**
		{"tmp", true, true},                  // **/tmp at root
		{"a/b/tmp", false, true},             // **/tmp deeper
		{"docs/gen.md", false, true},         // anchored path
		{"other/gen.md", false, false},       // anchored, not elsewhere
		{"main.go", false, false},            // unmatched
	}
	for _, c := range cases {
		if got := g.Match(c.path, c.isDir); got != c.want {
			t.Errorf("Match(%q, dir=%v) = %v, want %v", c.path, c.isDir, got, c.want)
		}
	}
}

func TestGitignoreMatchState(t *testing.T) {
	g := CompileGitignore([]string{"*.log", "!keep.log"})

	if matched, ignored := g.MatchState("a.log", false); !matched || !ignored {
		t.Errorf("a.log: matched=%v ignored=%v, want true/true", matched, ignored)
	}
	// keep.log is matched (by both rules) but re-included, so ignored is false.
	if matched, ignored := g.MatchState("keep.log", false); !matched || ignored {
		t.Errorf("keep.log: matched=%v ignored=%v, want true/false", matched, ignored)
	}
	// An unmatched path must report matched=false so a chained deeper file wins.
	if matched, _ := g.MatchState("main.go", false); matched {
		t.Error("main.go: matched=true, want false (no rule applied)")
	}

	var nilG *Gitignore
	if matched, _ := nilG.MatchState("x.log", false); matched {
		t.Error("nil matcher must report matched=false")
	}
}

func TestGitignoreNilMatchesNothing(t *testing.T) {
	var g *Gitignore
	if g.Match("anything.log", false) {
		t.Fatal("nil matcher should match nothing")
	}
}

func TestLoadGitignoreMissing(t *testing.T) {
	if g := LoadGitignore(t.TempDir()); g != nil {
		t.Fatal("no .gitignore should yield a nil matcher")
	}
}

func TestLoadGitignoreReads(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := LoadGitignore(root)
	if g == nil || !g.Match("x.tmp", false) {
		t.Fatal("LoadGitignore should read and match *.tmp")
	}
}

// benchmarkGitignoreLines is a typical project .gitignore: mostly plain names
// and *.ext patterns, a few anchored paths and globs.
var benchmarkGitignoreLines = []string{
	"node_modules/", "dist/", "build/", "coverage/", ".cache/", "tmp/",
	"*.log", "*.tmp", "*.swp", "*.pyc", "*.o", "*.class", ".DS_Store",
	"Thumbs.db", ".env", ".env.*", "*.local", "/vendor", "/bin/", "docs/gen/**",
	"**/generated", "*~", "npm-debug.log*", "yarn-error.log*", ".idea/", ".vscode/",
}

func BenchmarkGitignoreMatch(b *testing.B) {
	g := CompileGitignore(benchmarkGitignoreLines)
	paths := make([]string, 0, 512)
	for directory := range 32 {
		for file := range 16 {
			paths = append(paths, "src/module"+string(rune('a'+directory%26))+"/pkg/file"+string(rune('a'+file))+".go")
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		for _, path := range paths {
			g.Match(path, false)
		}
	}
}

// referenceGitRuleRegexp is the full-path regexp every rule compiled to before
// basename rules got their fast paths — the equivalence oracle below.
func referenceGitRuleRegexp(t *testing.T, line string) (*regexp.Regexp, bool, bool) {
	t.Helper()
	line = strings.TrimRight(line, " \t\r")
	negated := strings.HasPrefix(line, "!")
	line = strings.TrimPrefix(line, "!")
	dirOnly := strings.HasSuffix(line, "/")
	line = strings.TrimSuffix(line, "/")
	anchored := strings.HasPrefix(line, "/") || strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	expr := "^" + globToRegexp(line) + "$"
	if !anchored {
		expr = "(^|.*/)" + globToRegexp(line) + "$"
	}
	return regexp.MustCompile(expr), negated, dirOnly
}

func TestGitignoreBasenameFastPathsMatchFullPathRegexp(t *testing.T) {
	patterns := []string{
		"*", "?", "*.log", "!*.log", "node_modules/", "Thumbs.db", ".env", ".env.*",
		"npm-debug.log*", "*~", "a*b", "a?c", "fo[o]", `back\slash`, "x.y+z", "**",
		"**foo", "foo**", "/dist", "docs/gen.md", "**/tmp", "build/**", "*.tar.gz",
		"{a}", "a|b", "(x)", "$", "^", "/vendor", "/bin/", "docs/gen/**", "**/generated",
		"**/*.log", "**/a?c", "/a/b/c.txt", "/**", "**/", "a/**/b", "/src/*.go", "x/**/",
		"**/node_modules/",
	}
	paths := []string{
		"", "a.log", "src/a.log", "log", "src/log", "node_modules", "pkg/node_modules",
		"Thumbs.db", "x/Thumbs.db", "Thumbs.dbx", ".env", ".env.local", "deep/.env.prod",
		"npm-debug.log", "npm-debug.log.1", "a/npm-debug.logx", "file~", "dir/file~",
		"ab", "axyzb", "a/b", "abc", "abc/d", "foo", "fo[o]", "src/fo[o]", `back\slash`,
		"x.y+z", "xxy+z", "foo/bar", "barfoo", "foobar", "dist", "src/dist", "docs/gen.md",
		"tmp", "a/b/tmp", "build/x", "a.tar.gz", "src/a.tar.gz", "{a}", "a|b", "(x)", "$", "^",
		"dir/", "x\ny.log", "über.log", "src/ü/ä*.log", "vendor", "src/vendor", "vendor/x",
		"bin", "docs/gen/a", "docs/gen/a/b", "docs/gen", "docs/gen/a\nb", "docs/generated",
		"generated", "a/generated", "a\nb/generated", "a/b\nc/generated", "a/b/c.txt",
		"x/a/b/c.txt", "src/main.go", "src/a/main.go", "a/x/b", "x/y", "a\n/b.log",
		"a\nb", "a\nb/c", "src/node_modules",
	}
	for _, pattern := range patterns {
		reference, negated, dirOnly := referenceGitRuleRegexp(t, pattern)
		matcher := CompileGitignore([]string{pattern})
		for _, path := range paths {
			for _, isDir := range []bool{false, true} {
				wantMatched := (!dirOnly || isDir) && reference.MatchString(strings.TrimPrefix(path, "/"))
				matched, ignored := matcher.MatchState(path, isDir)
				if matched != wantMatched || (matched && ignored == negated) {
					t.Errorf("pattern %q path %q dir=%v: got matched=%v ignored=%v, reference matched=%v negated=%v",
						pattern, path, isDir, matched, ignored, wantMatched, negated)
				}
			}
		}
	}
}
