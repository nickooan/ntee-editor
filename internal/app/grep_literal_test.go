package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nickooan/ntee-editor/internal/view"
)

// TestGrepLiteralMatchesCaseInsensitiveRegexp pins the fast path to the
// regexp it replaces: same hits, line for line, wherever it applies.
func TestGrepLiteralMatchesCaseInsensitiveRegexp(t *testing.T) {
	contents := []string{
		"",
		"needle",
		"NEEDLE\nneedle\nNeEdLe twice NEEDLE\n",
		"no match here\nnor here\n",
		"prefix needl\needle\nneedlE at end",
		"handler_49 := line 49 // Handler_49\n",
		"tabs\tand \"quotes\" and a-b_c: 1.5\n",
		"ünïcödé before needle and after ünïcödé\n",
		"Kelvin K and long ſ here: kask SKY\n",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaab\naab\n",
	}
	queries := []string{"needle", "NEEDLE", "le", "handler_49", "a-b_c", "\"quotes\"", "1.5", "aab", "ask", "sky", "k", "ky", "before needle", "zz"}
	for contentIndex, content := range contents {
		file := newGrepFile(fmt.Sprintf("file%d.go", contentIndex), content)
		for _, query := range queries {
			literal, ok := grepLiteralFor(query)
			if !ok {
				continue // "1.5" has regexp syntax: covered by the rejection test
			}
			if !literal.appliesTo(file) {
				continue
			}
			want := appendGrepHits(nil, file, view.CreateMultilineSearchRegex(query), maxGrepResults)
			got := appendGrepLiteralHits(nil, file, literal, maxGrepResults)
			if !slices.Equal(got, want) {
				t.Errorf("query %q in %q: literal %v, regexp %v", query, content, got, want)
			}
		}
	}
}

func TestGrepLiteralApplicability(t *testing.T) {
	for _, query := range []string{"a.b", "x*", "(y)", "[z]", "a|b", "^start", "end$", "ünï", "a+"} {
		if _, ok := grepLiteralFor(query); ok {
			t.Errorf("%q has regexp syntax or non-ASCII text: it must use the regexp", query)
		}
	}
	plain := newGrepFile("plain.go", "ask the sky\n")
	folding := newGrepFile("folding.go", "aſK\n")
	withFoldLetter, _ := grepLiteralFor("ask")
	withoutFoldLetter, _ := grepLiteralFor("needle")
	if !withFoldLetter.appliesTo(plain) || !withoutFoldLetter.appliesTo(folding) {
		t.Fatal("the literal search applies unless both the query and the file involve k/s folding")
	}
	if withFoldLetter.appliesTo(folding) {
		t.Fatal(`"ask" matches "aſK" under (?i): that file must use the regexp`)
	}
	if hits := appendGrepHits(nil, folding, view.CreateMultilineSearchRegex("ask"), maxGrepResults); len(hits) != 1 {
		t.Fatalf("the regexp folds K and ſ: %v", hits)
	}
}

func TestIndexFoldASCII(t *testing.T) {
	cases := []struct {
		text, needle string
		want         int
	}{
		{"", "a", -1},
		{"abc", "", 0},
		{"abc", "abcd", -1},
		{"xxABC", "abc", 2},
		{"aBcabc", "abc", 0},
		{"a-a-", "-a", 1},
		{"Zz", "zz", 0},
		{"zZ zz", "zz", 0},
		{"12 34", "34", 3},
	}
	for _, testCase := range cases {
		if got := indexFoldASCII(testCase.text, testCase.needle); got != testCase.want {
			t.Errorf("indexFoldASCII(%q, %q) = %d, want %d", testCase.text, testCase.needle, got, testCase.want)
		}
	}
}

// TestGrepIncrementalScanMatchesFullScan: batches scanned one at a time and
// appended to the hits so far give the full scan's result, cap included.
func TestGrepIncrementalScanMatchesFullScan(t *testing.T) {
	for _, hitsPerFile := range []int{1, 7} {
		m := Model{}
		m.grep.query = "needle"
		var files []grepFile
		for index := range 60 {
			var builder strings.Builder
			for line := range 10 {
				if line < hitsPerFile && index%3 != 0 {
					builder.WriteString("a needle line\n")
				} else {
					builder.WriteString("plain line\n")
				}
			}
			files = append(files, newGrepFile(fmt.Sprintf("f%02d.go", index), builder.String()))
		}
		m.grep.files = files
		full := m.grepSearchCmd()().(grepResultsMsg)

		var results []grepHit
		covered := 0
		for end := 7; covered < len(files); end = min(end+7, len(files)) {
			m.grep.files = files[:end]
			message := m.grepSearchCmdFrom(covered, results)().(grepResultsMsg)
			results, covered = message.results, message.coveredFiles
		}
		if !slices.Equal(results, full.results) {
			t.Fatalf("%d hits per file: incremental %d hits, full %d", hitsPerFile, len(results), len(full.results))
		}
	}
}

// TestSupersededGrepScanStops: a scan whose generation is no longer the
// latest stops instead of scanning the rest of the snapshot.
func TestSupersededGrepScanStops(t *testing.T) {
	m := grepFixture(t)
	m = key(m, ctrlKey('g'))
	m = grepLoad(t, m)
	m = runes(m, "grepNeedle")
	m = grepSettle(t, m)
	if len(m.grep.results) != 2 {
		t.Fatalf("fixture search finds both files: %v", m.grep.results)
	}
	scan := m.grepSearchCmd()
	m.grep.nextSearchGen() // the next keystroke
	if stale := scan().(grepResultsMsg); len(stale.results) != 0 {
		t.Fatalf("a superseded scan stops early: %v", stale.results)
	}
}
