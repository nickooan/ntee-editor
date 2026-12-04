package filetree

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Gitignore matches directory-relative slash paths against the rules of one
// .gitignore file. It is a pragmatic subset of the gitignore spec: comments,
// blank lines, negation (!), directory-only (trailing /), anchoring (leading or
// internal /), and *, ?, ** globs. Rules apply in order, last match wins.
//
// Nested per-directory .gitignore files ARE honored: the tree/corpus walks
// chain a matcher per directory that has one and test each path relative to the
// file's own directory, with deeper files overriding shallower ones (see
// chainIgnored in filetree.go). Still unsupported: .git/info/exclude, and a `!`
// re-include under an already-ignored/dimmed directory (dimmed dirs are not
// descended for matching). It drives a visual cue (graying ignored files) plus a
// search filter, not any hard exclusion from the tree.
type Gitignore struct {
	rules []gitRule
}

type gitRule struct {
	kind gitRuleKind
	text string         // the literal, suffix or prefix for the string kinds
	re   *regexp.Regexp // the full-path or basename regexp for the regexp kinds
	// anyDepth is the basename rule a "**/G" rule applies once the path's
	// directory part passed its check.
	anyDepth *gitRule
	negated  bool
	dirOnly  bool
}

// gitRuleKind is how a rule is tested. An unanchored pattern without `**`
// can only ever match the basename (its glob never spans a "/"), so
// `(^|.*/)G$` on the path is exactly G on the basename: those rules skip the
// full-path regexp, and plain names and `*.ext` / `prefix*` skip regexp
// altogether.
type gitRuleKind uint8

const (
	ruleFullPathRegexp gitRuleKind = iota
	ruleBasenameRegexp
	ruleBasenameLiteral
	ruleBasenameSuffix
	ruleBasenamePrefix
	ruleFullPathLiteral   // an anchored plain path: "/vendor", "docs/gen.md"
	ruleFullPathDirectory // an anchored plain directory's contents: "docs/gen/**"
	ruleAnyDepthBasename  // "**/G": G on the basename, at any depth
)

// LoadGitignore reads <root>/.gitignore and compiles it. It returns nil when the
// file is absent or unreadable — a nil *Gitignore matches nothing.
func LoadGitignore(root string) *Gitignore {
	data, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		return nil
	}
	return CompileGitignore(strings.Split(string(data), "\n"))
}

// CompileGitignore builds a matcher from raw .gitignore lines.
func CompileGitignore(lines []string) *Gitignore {
	g := &Gitignore{}
	for _, line := range lines {
		if r, ok := compileGitRule(line); ok {
			g.rules = append(g.rules, r)
		}
	}
	return g
}

// Match reports whether a directory-relative, slash-separated path is ignored.
// isDir lets directory-only patterns (trailing /) apply only to directories.
func (g *Gitignore) Match(path string, isDir bool) bool {
	_, ignored := g.MatchState(path, isDir)
	return ignored
}

// MatchState reports this file's opinion on a directory-relative path: matched
// is false when no rule applied at all, so a caller chaining several .gitignore
// files can let a deeper file's opinion win only when it actually has one. When
// matched is true, ignored is the resulting state (false = negated re-include).
func (g *Gitignore) MatchState(path string, isDir bool) (matched, ignored bool) {
	if g == nil {
		return false, false
	}
	path = strings.TrimPrefix(path, "/")
	basename := path[strings.LastIndexByte(path, '/')+1:]
	// The last matching rule wins, so search from the end and stop at it.
	for index := len(g.rules) - 1; index >= 0; index-- {
		rule := &g.rules[index]
		if rule.dirOnly && !isDir {
			continue
		}
		if rule.matches(path, basename) {
			return true, !rule.negated
		}
	}
	return false, false
}

func (rule *gitRule) matches(path, basename string) bool {
	switch rule.kind {
	case ruleBasenameLiteral:
		return basename == rule.text
	case ruleBasenameSuffix:
		return strings.HasSuffix(basename, rule.text)
	case ruleBasenamePrefix:
		return strings.HasPrefix(basename, rule.text)
	case ruleBasenameRegexp:
		return rule.re.MatchString(basename)
	case ruleFullPathLiteral:
		return path == rule.text
	case ruleFullPathDirectory:
		// The regexp's trailing `.*` stops at a newline.
		return strings.HasPrefix(path, rule.text) && strings.IndexByte(path[len(rule.text):], '\n') < 0
	case ruleAnyDepthBasename:
		// The regexp's leading `(.*/)?` stops at a newline.
		if strings.IndexByte(path[:len(path)-len(basename)], '\n') >= 0 {
			return false
		}
		return rule.anyDepth.matches(basename, basename)
	default:
		return rule.re.MatchString(path)
	}
}

// compileGitRule turns one .gitignore line into a rule. ok is false for blank
// lines and comments.
func compileGitRule(line string) (gitRule, bool) {
	line = strings.TrimRight(line, " \t\r")
	if line == "" || strings.HasPrefix(line, "#") {
		return gitRule{}, false
	}

	var r gitRule
	if strings.HasPrefix(line, "!") {
		r.negated = true
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") {
		r.dirOnly = true
		line = strings.TrimSuffix(line, "/")
	}
	if line == "" {
		return gitRule{}, false
	}

	// A leading or internal slash anchors the pattern to the root; otherwise it
	// matches the basename at any depth.
	anchored := strings.HasPrefix(line, "/") || strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")

	if !anchored && !strings.Contains(line, "**") {
		return compileBasenameRule(r, line)
	}
	if rest, ok := strings.CutPrefix(line, "**/"); ok && !strings.Contains(rest, "/") && !strings.Contains(rest, "**") && rest != "" {
		basenameRule, ok := compileBasenameRule(gitRule{}, rest)
		if !ok {
			return gitRule{}, false
		}
		r.kind, r.anyDepth = ruleAnyDepthBasename, &basenameRule
		return r, true
	}
	if !hasGlobWildcard(line) {
		r.kind, r.text = ruleFullPathLiteral, line
		return r, true
	}
	if directory, ok := strings.CutSuffix(line, "/**"); ok && directory != "" && !hasGlobWildcard(directory) {
		r.kind, r.text = ruleFullPathDirectory, directory+"/"
		return r, true
	}
	expr := "^" + globToRegexp(line) + "$"
	if !anchored {
		expr = "(^|.*/)" + globToRegexp(line) + "$"
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return gitRule{}, false
	}
	r.kind, r.re = ruleFullPathRegexp, re
	return r, true
}

// compileBasenameRule picks the cheapest exact test for an unanchored,
// `**`-free pattern, which is always matched against the basename alone.
func compileBasenameRule(r gitRule, pattern string) (gitRule, bool) {
	wildcards := strings.Count(pattern, "*") + strings.Count(pattern, "?")
	switch {
	case wildcards == 0:
		r.kind, r.text = ruleBasenameLiteral, pattern
		return r, true
	case wildcards == 1 && strings.HasPrefix(pattern, "*"):
		r.kind, r.text = ruleBasenameSuffix, pattern[1:]
		return r, true
	case wildcards == 1 && strings.HasSuffix(pattern, "*"):
		r.kind, r.text = ruleBasenamePrefix, pattern[:len(pattern)-1]
		return r, true
	}
	re, err := regexp.Compile("^" + globToRegexp(pattern) + "$")
	if err != nil {
		return gitRule{}, false
	}
	r.kind, r.re = ruleBasenameRegexp, re
	return r, true
}

func hasGlobWildcard(pattern string) bool {
	return strings.ContainsAny(pattern, "*?")
}

// globToRegexp translates gitignore glob syntax into a regexp body: `**` spans
// path segments, `*` stays within one segment, `?` is a single non-slash rune,
// and every other regexp metacharacter is escaped.
func globToRegexp(pat string) string {
	var b strings.Builder
	runes := []rune(pat)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch c {
		case '*':
			if i+1 < len(runes) && runes[i+1] == '*' {
				// `**` — consume the pair and an optional trailing slash so
				// `**/` and `a/**/b` collapse the separator too.
				i++
				if i+1 < len(runes) && runes[i+1] == '/' {
					i++
					b.WriteString("(.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '^', '$', '{', '}', '[', ']', '\\':
			b.WriteByte('\\')
			b.WriteRune(c)
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}
