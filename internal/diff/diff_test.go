package diff

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

// checkScript verifies ops is a valid edit script from a to b: the non-Insert
// ops walk a's indices 0..len(a)-1 in order, the non-Delete ops walk b's
// indices in order, and Equal ops join genuinely equal lines.
func checkScript(t *testing.T, a, b []string, ops []Op) {
	t.Helper()
	ai, bi := 0, 0
	for _, op := range ops {
		switch op.Kind {
		case Equal:
			if op.AIdx != ai || op.BIdx != bi {
				t.Fatalf("Equal at a=%d b=%d, want a=%d b=%d", op.AIdx, op.BIdx, ai, bi)
			}
			if a[ai] != b[bi] {
				t.Fatalf("Equal joins different lines: %q vs %q", a[ai], b[bi])
			}
			ai++
			bi++
		case Delete:
			if op.AIdx != ai {
				t.Fatalf("Delete at a=%d, want a=%d", op.AIdx, ai)
			}
			ai++
		case Insert:
			if op.BIdx != bi {
				t.Fatalf("Insert at b=%d, want b=%d", op.BIdx, bi)
			}
			bi++
		}
	}
	if ai != len(a) || bi != len(b) {
		t.Fatalf("script consumed a=%d/%d b=%d/%d", ai, len(a), bi, len(b))
	}
}

// kinds compresses ops to a compact string like "=-+=" for easy assertions.
func kinds(ops []Op) string {
	out := make([]byte, len(ops))
	for i, op := range ops {
		switch op.Kind {
		case Equal:
			out[i] = '='
		case Delete:
			out[i] = '-'
		case Insert:
			out[i] = '+'
		}
	}
	return string(out)
}

func TestLines(t *testing.T) {
	cases := []struct {
		name string
		a, b []string
		want string
	}{
		{"both empty", nil, nil, ""},
		{"identical", []string{"a", "b", "c"}, []string{"a", "b", "c"}, "==="},
		{"new file", nil, []string{"x", "y"}, "++"},
		{"emptied file", []string{"x", "y"}, nil, "--"},
		{"pure insert middle", []string{"a", "z"}, []string{"a", "m", "n", "z"}, "=++="},
		{"pure delete middle", []string{"a", "m", "n", "z"}, []string{"a", "z"}, "=--="},
		{"single replace is del then add", []string{"a", "old", "z"}, []string{"a", "new", "z"}, "=-+="},
		{"interleaved changes grouped per run",
			[]string{"a", "1", "b", "2", "c"},
			[]string{"a", "one", "b", "two", "c"},
			"=-+=-+="},
		{"multi-line replace groups dels before adds",
			[]string{"a", "1", "2", "z"},
			[]string{"a", "x", "y", "w", "z"},
			"=--+++="},
		{"prefix only changed", []string{"old", "b", "c"}, []string{"new", "b", "c"}, "-+=="},
		{"suffix only changed", []string{"a", "b", "old"}, []string{"a", "b", "new"}, "==-+"},
		{"trailing insert", []string{"a", "b"}, []string{"a", "b", "c"}, "==+"},
		{"repeated lines", []string{"x", "x", "x"}, []string{"x", "x"}, "==-"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ops := Lines(tc.a, tc.b)
			checkScript(t, tc.a, tc.b, ops)
			if got := kinds(ops); got != tc.want {
				t.Fatalf("kinds = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestLinesBoundFallback drives D past maxD with two fully disjoint inputs and
// expects the degraded "all deletes then all inserts" script — still valid.
func TestLinesBoundFallback(t *testing.T) {
	n := maxD // disjoint a and b of this size need D = 2*maxD > maxD
	a := make([]string, n)
	b := make([]string, n)
	for i := range a {
		a[i] = fmt.Sprintf("a%d", i)
		b[i] = fmt.Sprintf("b%d", i)
	}
	ops := Lines(a, b)
	checkScript(t, a, b, ops)
	for i, op := range ops {
		want := Delete
		if i >= n {
			want = Insert
		}
		if op.Kind != want {
			t.Fatalf("op %d kind = %d, want %d", i, op.Kind, want)
		}
	}
}

// TestLinesLargeUnchanged guards the trim fast path: a big identical input
// must not allocate a Myers trace at all (it would be visible as time here).
func TestLinesLargeUnchanged(t *testing.T) {
	a := make([]string, 200_000)
	for i := range a {
		a[i] = fmt.Sprintf("line %d", i)
	}
	b := append([]string(nil), a...)
	b[100_000] = "changed"
	ops := Lines(a, b)
	checkScript(t, a, b, ops)
	changed := 0
	for _, op := range ops {
		if op.Kind != Equal {
			changed++
		}
	}
	if changed != 2 {
		t.Fatalf("changed ops = %d, want 2", changed)
	}
}

// A rewrite past maxD edits still keeps the lines it did not touch: the
// middle is split at lines unique to both sides instead of turning into a
// whole-file delete and insert.
func TestLinesBigRewriteKeepsItsUnchangedLines(t *testing.T) {
	const n = 4 * maxD
	a := make([]string, n)
	b := make([]string, n)
	for i := range a {
		a[i] = fmt.Sprintf("line %d", i)
		b[i] = a[i]
		if i%2 == 1 {
			b[i] = fmt.Sprintf("changed %d", i) // 2 edits each: D = 2n/2 = 4096 > maxD
		}
	}
	ops := Lines(a, b)
	checkScript(t, a, b, ops)
	equal := 0
	for _, op := range ops {
		if op.Kind == Equal {
			equal++
		}
	}
	if equal != n/2 {
		t.Fatalf("every untouched line stays equal: %d of %d", equal, n/2)
	}
}

func TestLongestRisingInBPicksTheLongestOrderedRun(t *testing.T) {
	pairs := []linePair{{0, 3}, {1, 0}, {2, 1}, {3, 5}, {4, 2}, {5, 6}}
	got := longestRisingInB(pairs)
	want := []linePair{{1, 0}, {2, 1}, {4, 2}, {5, 6}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("longest run rising in b = %v, want %v", got, want)
	}
}

// myersWithFullTrace is myers as it was before the trace kept only the live
// diagonals: the oracle that pins the trimmed trace to the same scripts.
func myersWithFullTrace(a, b []int, aOff, bOff int) []Op {
	n, m := len(a), len(b)
	// Fast paths: one side empty would still cost O(len²) in the D-loop.
	if n == 0 {
		out := make([]Op, 0, m)
		for j := 0; j < m; j++ {
			out = append(out, Op{Kind: Insert, BIdx: bOff + j})
		}
		return out
	}
	if m == 0 {
		out := make([]Op, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, Op{Kind: Delete, AIdx: aOff + i})
		}
		return out
	}

	if abs(n-m) > maxD {
		return anchoredDiff(a, b, aOff, bOff) // more than maxD edits for certain
	}
	bound := min(n+m, maxD)
	size := 2*bound + 1
	v := make([]int, size) // furthest x per diagonal k, index k+bound
	var trace [][]int
	found, dFound := false, 0
	for d := 0; d <= bound && !found; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[k-1+bound] < v[k+1+bound]) {
				x = v[k+1+bound] // down: take an Insert
			} else {
				x = v[k-1+bound] + 1 // right: take a Delete
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[k+bound] = x
			if x >= n && y >= m {
				found, dFound = true, d
			}
		}
		trace = append(trace, append([]int(nil), v...))
	}
	if !found {
		return anchoredDiff(a, b, aOff, bOff) // bound exceeded: a big rewrite
	}

	// Backtrack from (n, m) through the per-D frontiers, emitting in reverse.
	rev := make([]Op, 0, n+m)
	x, y := n, m
	for d := dFound; d > 0; d-- {
		prev := trace[d-1]
		k := x - y
		var prevK int
		if k == -d || (k != d && prev[k-1+bound] < prev[k+1+bound]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := prev[prevK+bound]
		prevY := prevX - prevK
		for x > prevX && y > prevY { // the snake into this frontier
			rev = append(rev, Op{Kind: Equal, AIdx: aOff + x - 1, BIdx: bOff + y - 1})
			x--
			y--
		}
		if x == prevX {
			rev = append(rev, Op{Kind: Insert, BIdx: bOff + y - 1})
			y--
		} else {
			rev = append(rev, Op{Kind: Delete, AIdx: aOff + x - 1})
			x--
		}
	}
	for x > 0 && y > 0 { // the d=0 leading snake
		rev = append(rev, Op{Kind: Equal, AIdx: aOff + x - 1, BIdx: bOff + y - 1})
		x--
		y--
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func TestMyersTrimmedTraceMatchesFullTrace(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	sequence := func(length, alphabet int) []int {
		out := make([]int, length)
		for index := range out {
			out[index] = random.IntN(alphabet)
		}
		return out
	}
	for trial := range 3000 {
		alphabet := 2 + trial%9
		a := sequence(random.IntN(60), alphabet)
		b := sequence(random.IntN(60), alphabet)
		if trial%3 == 0 { // mostly-equal sides, the common review shape
			b = append(append(slices.Clone(a[:len(a)/2]), sequence(random.IntN(8), alphabet)...), a[len(a)/2:]...)
		}
		if got, want := myers(a, b, 3, 5), myersWithFullTrace(a, b, 3, 5); !slices.Equal(got, want) {
			t.Fatalf("trial %d: a=%v b=%v\ntrimmed %v\nfull    %v", trial, a, b, got, want)
		}
	}
}

// BenchmarkMyersRewrite diffs a 3000-line file against a version with every
// fifth line rewritten: a big but bounded Myers search.
func BenchmarkMyersRewrite(b *testing.B) {
	before := make([]string, 3000)
	after := make([]string, 3000)
	for index := range before {
		before[index] = fmt.Sprintf("line %d", index)
		after[index] = before[index]
		if index%5 == 0 {
			after[index] = fmt.Sprintf("rewritten %d", index)
		}
	}
	ids := map[string]int{}
	beforeIDs, afterIDs := internAll(ids, before), internAll(ids, after)
	b.Run("trimmed trace", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			myers(beforeIDs, afterIDs, 0, 0)
		}
	})
	b.Run("full trace", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			myersWithFullTrace(beforeIDs, afterIDs, 0, 0)
		}
	})
}
