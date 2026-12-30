// Package fuzzy implements a rune-based, case-insensitive subsequence matcher
// for file paths, in the spirit of Sublime's Goto Anything.
package fuzzy

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Match is one candidate that contains the query as a subsequence. Matched rune
// positions (for bold rendering) are computed separately via Positions, so
// Filter can score the whole corpus without allocating a slice per match.
type Match struct {
	Index int // index into the candidates slice
	Score int // higher is better
}

// Prepared is a candidate ready for repeated matching. It intentionally holds no
// decoded rune data: matching ranges over Text and case-folds on the fly, with
// a 64-bit ASCII presence bitmask so Filter rejects non-matching paths in one
// bitwise test without dereferencing Text.
type Prepared struct {
	Text      string // the path — matched, rendered, and selected from directly
	baseStart int    // rune index where the basename begins (after the last '/')
	mask      uint64 // case-folded ASCII character presence bitmask
	ascii     bool   // true when Text contains only ASCII bytes
}

func asciiCharBit(b byte) uint64 {
	switch {
	case 'a' <= b && b <= 'z':
		return uint64(1) << (b - 'a')
	case 'A' <= b && b <= 'Z':
		return uint64(1) << (b - 'A')
	case '0' <= b && b <= '9':
		return uint64(1) << (26 + b - '0')
	case b == '/':
		return uint64(1) << 36
	case b == '.':
		return uint64(1) << 37
	case b == '_':
		return uint64(1) << 38
	case b == '-':
		return uint64(1) << 39
	case b == ' ':
		return uint64(1) << 40
	default:
		return uint64(1) << (41 + uint64(b)%22)
	}
}

func foldASCII(b byte) byte {
	if 'A' <= b && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// Prepare wraps candidates for matching, preserving their order so a Match.Index
// still indexes into the original slice. Call it once when the finder opens.
func Prepare(candidates []string) []Prepared {
	out := make([]Prepared, len(candidates))
	for i, c := range candidates {
		// Directory candidates carry a trailing "/"; anchor their basename on
		// the last real segment so the basename bonuses can still apply.
		trimmed := strings.TrimSuffix(c, "/")
		ascii := true
		var mask uint64
		for j := 0; j < len(c); j++ {
			b := c[j]
			if b >= utf8.RuneSelf {
				ascii = false
				break
			}
			mask |= asciiCharBit(b)
		}
		base := 0
		if ascii {
			if slash := strings.LastIndexByte(trimmed, '/'); slash >= 0 {
				base = slash + 1
			}
		} else {
			ci := 0
			for _, r := range trimmed {
				if r == '/' {
					base = ci + 1
				}
				ci++
			}
		}
		out[i] = Prepared{Text: c, baseStart: base, mask: mask, ascii: ascii}
	}
	return out
}

func prepareASCIIQuery(query string) (lowered []byte, mask uint64, ok bool) {
	if len(query) == 0 {
		return nil, 0, true
	}
	buf := make([]byte, len(query))
	for i := 0; i < len(query); i++ {
		b := query[i]
		if b >= utf8.RuneSelf {
			return nil, 0, false
		}
		lb := foldASCII(b)
		buf[i] = lb
		mask |= asciiCharBit(lb)
	}
	return buf, mask, true
}

// Filter returns the candidates matching query as a case-insensitive rune
// subsequence, best score first. An empty query matches everything with score 0
// in the original order.
func Filter(query string, candidates []Prepared) []Match {
	if query == "" {
		out := make([]Match, len(candidates))
		for i := range candidates {
			out[i] = Match{Index: i}
		}
		return out
	}
	qBytes, qMask, qASCII := prepareASCIIQuery(query)
	var qRunes []rune
	if !qASCII {
		qRunes = []rune(strings.ToLower(query))
	}
	// Start small: a corpus-sized capacity here is ~800KB of garbage per
	// keystroke at the 50k-file cap, while a typed query usually keeps only a
	// fraction of the corpus — let append grow for the broad ones.
	out := make([]Match, 0, min(len(candidates), 1024))
	for i := range candidates {
		c := &candidates[i]
		if score, ok := scoreCandidate(c, qBytes, qMask, qASCII, &qRunes, query); ok {
			out = append(out, Match{Index: i, Score: score})
		}
	}
	slices.SortStableFunc(out, func(a, b Match) int {
		if a.Score != b.Score {
			return cmp.Compare(b.Score, a.Score) // higher score first
		}
		return cmp.Compare(len(candidates[a.Index].Text), len(candidates[b.Index].Text))
	})
	orderDirPrefix(query, candidates, out)
	return out
}

// FilterSubset filters only the candidate indices present in subset (preserving
// their candidate indices into candidates), for incremental narrowing when the
// user extends an existing query.
func FilterSubset(query string, candidates []Prepared, subset []Match) []Match {
	if query == "" {
		return Filter("", candidates)
	}
	qBytes, qMask, qASCII := prepareASCIIQuery(query)
	var qRunes []rune
	if !qASCII {
		qRunes = []rune(strings.ToLower(query))
	}
	out := make([]Match, 0, min(len(subset), 1024))
	for _, prev := range subset {
		c := &candidates[prev.Index]
		if score, ok := scoreCandidate(c, qBytes, qMask, qASCII, &qRunes, query); ok {
			out = append(out, Match{Index: prev.Index, Score: score})
		}
	}
	slices.SortStableFunc(out, func(a, b Match) int {
		if a.Score != b.Score {
			return cmp.Compare(b.Score, a.Score)
		}
		if c := cmp.Compare(len(candidates[a.Index].Text), len(candidates[b.Index].Text)); c != 0 {
			return c
		}
		return cmp.Compare(a.Index, b.Index)
	})
	orderDirPrefix(query, candidates, out)
	return out
}

// FilterTop returns at most limit top-ranked matches for query, matching the
// exact ordering of Filter(query, candidates)[:limit] without sorting every
// match on broad queries.
func FilterTop(query string, candidates []Prepared, limit int) []Match {
	if limit <= 0 || strings.IndexByte(query, '/') >= 0 {
		matches := Filter(query, candidates)
		if limit > 0 && len(matches) > limit {
			return matches[:limit]
		}
		return matches
	}
	if query == "" {
		count := min(limit, len(candidates))
		out := make([]Match, count)
		for i := range count {
			out[i] = Match{Index: i}
		}
		return out
	}
	qBytes, qMask, qASCII := prepareASCIIQuery(query)
	var qRunes []rune
	if !qASCII {
		qRunes = []rune(strings.ToLower(query))
	}
	// Maintain a max-heap ordered by "worst match at root" so any candidate
	// better than heap[0] replaces it in O(log limit).
	heap := make([]Match, 0, min(limit, len(candidates)))
	for i := range candidates {
		c := &candidates[i]
		score, ok := scoreCandidate(c, qBytes, qMask, qASCII, &qRunes, query)
		if !ok {
			continue
		}
		m := Match{Index: i, Score: score}
		if len(heap) < limit {
			heap = append(heap, m)
			siftUpWorst(heap, len(heap)-1, candidates)
		} else if matchBetter(m, heap[0], candidates) {
			heap[0] = m
			siftDownWorst(heap, 0, candidates)
		}
	}
	slices.SortFunc(heap, func(a, b Match) int {
		if a.Score != b.Score {
			return cmp.Compare(b.Score, a.Score)
		}
		if c := cmp.Compare(len(candidates[a.Index].Text), len(candidates[b.Index].Text)); c != 0 {
			return c
		}
		return cmp.Compare(a.Index, b.Index)
	})
	return heap
}

func matchBetter(a, b Match, candidates []Prepared) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	la, lb := len(candidates[a.Index].Text), len(candidates[b.Index].Text)
	if la != lb {
		return la < lb
	}
	return a.Index < b.Index
}

func siftUpWorst(heap []Match, i int, candidates []Prepared) {
	for i > 0 {
		parent := (i - 1) / 2
		if !matchBetter(heap[parent], heap[i], candidates) {
			break
		}
		heap[parent], heap[i] = heap[i], heap[parent]
		i = parent
	}
}

func siftDownWorst(heap []Match, i int, candidates []Prepared) {
	n := len(heap)
	for {
		left := 2*i + 1
		if left >= n {
			break
		}
		worst := left
		if right := left + 1; right < n && matchBetter(heap[worst], heap[right], candidates) {
			worst = right
		}
		if !matchBetter(heap[i], heap[worst], candidates) {
			break
		}
		heap[i], heap[worst] = heap[worst], heap[i]
		i = worst
	}
}

func scoreCandidate(c *Prepared, qBytes []byte, qMask uint64, qASCII bool, qRunes *[]rune, query string) (int, bool) {
	if qASCII && c.ascii {
		if (c.mask & qMask) != qMask {
			return 0, false
		}
		if len(qBytes) > 1 && !isSubsequenceASCII(qBytes, c.Text) {
			return 0, false
		}
		return alignASCII(qBytes, c.Text, c.baseStart)
	}
	if *qRunes == nil {
		*qRunes = []rune(strings.ToLower(query))
	}
	if !isSubsequence(*qRunes, c.Text) {
		return 0, false
	}
	score, _, ok := align(*qRunes, c.Text, c.baseStart, false)
	return score, ok
}

func isSubsequenceASCII(q []byte, text string) bool {
	qi := 0
	target := q[0]
	for i := 0; i < len(text); i++ {
		if foldASCII(text[i]) == target {
			qi++
			if qi == len(q) {
				return true
			}
			target = q[qi]
		}
	}
	return false
}

func alignASCII(q []byte, text string, baseStart int) (int, bool) {
	best := minScore
	ok := false
	starts := 0
	first := q[0]
	n := len(text)
	for i := 0; i < n; i++ {
		if starts >= maxStarts {
			break
		}
		if foldASCII(text[i]) == first {
			starts++
			var prev byte
			if i > 0 {
				prev = text[i-1]
			}
			s, matched := scoreFromASCII(q, text, i, prev)
			if !matched {
				break
			}
			if i >= baseStart {
				s += 4
			}
			if s > best {
				best = s
			}
			ok = true
		}
	}
	if !ok {
		return 0, false
	}
	return best - n/8, true
}

func scoreFromASCII(q []byte, text string, start int, prev byte) (int, bool) {
	qi := 0
	qLen := len(q)
	target := q[0]
	lastHit := -2
	score := 0
	for i := start; i < len(text); i++ {
		cur := text[i]
		if foldASCII(cur) == target {
			hit := 2
			if isBoundaryASCII(i, prev, cur) {
				hit += 3
			}
			if i == lastHit+1 {
				hit += 2
			}
			if lastHit >= 0 {
				gap := i - lastHit - 1
				if gap > 3 {
					gap = 3
				}
				hit -= gap
			}
			score += hit
			lastHit = i
			qi++
			if qi == qLen {
				return score, true
			}
			target = q[qi]
		}
		prev = cur
	}
	return 0, false
}

func isBoundaryASCII(i int, prev, cur byte) bool {
	if i == 0 {
		return true
	}
	switch prev {
	case '/', '_', '-', '.', ' ':
		return true
	}
	return 'A' <= cur && cur <= 'Z' && 'a' <= prev && prev <= 'z'
}

// orderDirPrefix applies directory-browse ordering when the query names a
// literal directory prefix ("internal/app/", "internal/app/ren"): candidates
// under that directory list first — they are what the user is browsing, not
// scattered subsequence matches from elsewhere — and, when the query is the
// bare directory (empty tail), alphabetically. Every child of a directory
// earns an identical fuzzy score, so without this the score tiebreaks degrade
// the listing to path-length order. With a typed tail the in-class order stays
// score-ranked (the stable partition preserves it) — relevance still matters
// for the typed part.
func orderDirPrefix(query string, candidates []Prepared, matches []Match) {
	slash := strings.LastIndexByte(query, '/')
	if slash < 0 || len(matches) < 2 {
		return
	}
	prefix := query[:slash+1]
	browse := slash == len(query)-1 // no tail typed: pure directory browse
	inClass := func(m Match) bool {
		t := candidates[m.Index].Text
		return len(t) >= len(prefix) && strings.EqualFold(t[:len(prefix)], prefix)
	}

	// Stable partition, in-class first, each class keeping its (score) order:
	// one inClass evaluation per match. The previous full stable sort re-folded
	// the prefix twice per comparison — O(n log n) case-folds on a broad query.
	var outOfClass []Match
	classEnd := 0
	for _, match := range matches {
		if inClass(match) {
			matches[classEnd] = match // classEnd trails the read index, safe in place
			classEnd++
		} else {
			outOfClass = append(outOfClass, match)
		}
	}
	copy(matches[classEnd:], outOfClass)

	if browse {
		// File-explorer listing: directories (trailing "/") before files, each
		// group alphabetical.
		slices.SortStableFunc(matches[:classEnd], func(a, b Match) int {
			ta, tb := candidates[a.Index].Text, candidates[b.Index].Text
			da, db := strings.HasSuffix(ta, "/"), strings.HasSuffix(tb, "/")
			if da != db {
				if da {
					return -1
				}
				return 1
			}
			return strings.Compare(ta, tb)
		})
	}
}

// Positions returns the matched rune indices of the best alignment of query in
// cand, for bold rendering. It recomputes the alignment Filter scored, so it is
// meant to be called only for the handful of visible rows — not the whole
// result set. Returns nil when there is no match or the query is empty.
func Positions(query string, cand Prepared) []int {
	q := []rune(strings.ToLower(query))
	if len(q) == 0 {
		return nil
	}
	_, pos, ok := align(q, cand.Text, cand.baseStart, true)
	if !ok {
		return nil
	}
	return pos
}

// foldRune lower-cases r, with a fast path for ASCII (the overwhelming majority
// of path bytes) so per-rune folding stays cheap in the hot loop.
func foldRune(r rune) rune {
	if r < utf8.RuneSelf {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}
	return unicode.ToLower(r)
}

// isSubsequence reports whether q appears in text in order (case-folded). This
// is the fast pre-filter: one linear pass, no allocation, no scoring.
func isSubsequence(q []rune, text string) bool {
	qi := 0
	for _, r := range text {
		if foldRune(r) == q[qi] {
			qi++
			if qi == len(q) {
				return true
			}
		}
	}
	return false
}

// maxStarts caps how many alternative alignments align tries per candidate.
const maxStarts = 16

// minScore seeds the best-score search below any achievable alignment score.
const minScore = -1 << 30

// align finds the highest-scoring alignment of q in text. Pure greedy forward
// matching picks bad alignments ("tree" scattering across "in_t_e_rnal" instead
// of hitting "keys_tree"), so it greedily matches from each occurrence of the
// first query rune (capped) and keeps the best-scoring one. When wantPos is true
// it also returns that alignment's matched rune indices; when false it allocates
// nothing (the per-keystroke Filter path).
func align(q []rune, text string, baseStart int, wantPos bool) (score int, positions []int, ok bool) {
	best := minScore
	var scratch []int
	if wantPos {
		scratch = make([]int, 0, len(q))
	}
	starts := 0
	ci := 0
	prev := rune(-1) // rune before the current position; -1 at the string start
	for bi, r := range text {
		if starts >= maxStarts {
			break
		}
		if foldRune(r) == q[0] {
			starts++
			var out *[]int
			if wantPos {
				scratch = scratch[:0]
				out = &scratch
			}
			s, matched := scoreFrom(q, text, bi, ci, prev, out)
			if !matched {
				break // no full match from here means none from any later start
			}
			if ci >= baseStart {
				s += 4 // prefer matches concentrated in the basename
			}
			if s > best {
				best = s
				if wantPos {
					positions = append(positions[:0], scratch...)
				}
			}
			ok = true
		}
		prev = r
		ci++
	}
	if !ok {
		return 0, nil, false
	}
	// Shorter candidates rank higher on ties via the sort; also nudge directly.
	return best - len(text)/8, positions, true
}

// scoreFrom greedily matches q against text starting at the rune whose byte
// offset is startByte and rune index is startRune (prevRune is the rune just
// before it, for a boundary test on the first hit). It scores boundary hits and
// consecutive runs and penalizes gaps, appending matched rune indices to *out
// when non-nil. Returns ok=false if q is not fully consumed.
func scoreFrom(q []rune, text string, startByte, startRune int, prevRune rune, out *[]int) (score int, ok bool) {
	qi := 0
	lastHit := -2
	ci := startRune
	prev := prevRune
	for _, r := range text[startByte:] {
		if qi >= len(q) {
			break
		}
		if foldRune(r) == q[qi] {
			hit := 2
			if isBoundary(ci, prev, r) {
				hit += 3
			}
			if ci == lastHit+1 {
				hit += 2
			}
			// Gap penalty: distance from the previous hit, capped so one long gap
			// does not drown out boundary/run bonuses.
			if lastHit >= 0 {
				gap := ci - lastHit - 1
				if gap > 3 {
					gap = 3
				}
				hit -= gap
			}
			score += hit
			if out != nil {
				*out = append(*out, ci)
			}
			lastHit = ci
			qi++
		}
		prev = r
		ci++
	}
	if qi < len(q) {
		return 0, false
	}
	return score, true
}

// isBoundary reports whether the rune cur at index i starts a "word": the string
// start, after a separator, or an upper-case rune following a lower-case one
// (prev is the preceding rune, in original case).
func isBoundary(i int, prev, cur rune) bool {
	if i == 0 {
		return true
	}
	switch prev {
	case '/', '_', '-', '.', ' ':
		return true
	}
	return unicode.IsUpper(cur) && unicode.IsLower(prev)
}
