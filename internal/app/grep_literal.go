package app

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// grepLiteral is a grep query with no regexp syntax, searched as an ASCII
// case-folded literal instead of through `(?im)query`: on big files regexp's
// case-insensitive matcher scans at a few tens of MB/s, the literal search at
// memory speed. The two find exactly the same matches as long as no file
// holds a non-ASCII rune that folds onto a query letter — only K (U+212A
// KELVIN SIGN) and ſ (U+017F LONG S) fold onto ASCII, so a query with k or s
// in it falls back to the regexp for files holding either rune.
type grepLiteral struct {
	needle             string // the query, ASCII-lowercased
	mentionsFoldLetter bool   // the query has k or s in it
}

// grepLiteralFor returns the literal search for query, or ok=false when the
// query has regexp syntax or non-ASCII text.
func grepLiteralFor(query string) (grepLiteral, bool) {
	if query == "" || regexp.QuoteMeta(query) != query {
		return grepLiteral{}, false
	}
	needle := make([]byte, len(query))
	for index := range len(query) {
		character := query[index]
		if character >= 0x80 {
			return grepLiteral{}, false
		}
		needle[index] = lowerASCII(character)
	}
	lowered := string(needle)
	return grepLiteral{needle: lowered, mentionsFoldLetter: strings.ContainsAny(lowered, "ks")}, true
}

// appliesTo reports whether the literal search finds exactly what the
// regexp would in file.
func (literal grepLiteral) appliesTo(file grepFile) bool {
	return !literal.mentionsFoldLetter || !file.hasNonASCIIFoldRunes
}

// containsNonASCIIFoldRunes reports whether content holds a rune that
// case-folds onto an ASCII letter.
func containsNonASCIIFoldRunes(content string) bool {
	return strings.Contains(content, "K") || strings.Contains(content, "ſ")
}

// appendGrepLiteralHits is appendGrepHits for a literal query: one hit per
// matching line, scanning resumes at the next line start.
func appendGrepLiteralHits(dst []grepHit, file grepFile, literal grepLiteral, limit int) []grepHit {
	offset := 0
	for offset < len(file.content) {
		found := indexFoldASCII(file.content[offset:], literal.needle)
		if found < 0 {
			break
		}
		matchByte := offset + found
		line := lineForOffset(file.lineStarts, matchByte)
		column := utf8.RuneCountInString(file.content[int(file.lineStarts[line]):matchByte])
		dst = append(dst, grepHit{rel: file.rel, line: line, column: column})
		if len(dst) >= limit || line+1 >= len(file.lineStarts) {
			break
		}
		offset = int(file.lineStarts[line+1])
	}
	return dst
}

// indexFoldASCII returns the first index of needle (ASCII, lowercased) in
// text under ASCII case folding, or -1. It jumps between candidate first
// bytes with strings.IndexByte, so a rare query scans at memory speed.
func indexFoldASCII(text, needle string) int {
	if len(needle) == 0 {
		return 0
	}
	lastStart := len(text) - len(needle)
	if lastStart < 0 {
		return -1
	}
	firstLower := needle[0]
	firstUpper := upperASCII(firstLower)
	nextLower, nextUpper := -1, -1 // cached candidate positions, -2 = none left
	for start := 0; start <= lastStart; {
		candidate := -1
		if nextLower != -2 && nextLower < start {
			nextLower = indexByteFrom(text[:lastStart+1], firstLower, start)
		}
		if firstUpper == firstLower {
			nextUpper = -2
		} else if nextUpper != -2 && nextUpper < start {
			nextUpper = indexByteFrom(text[:lastStart+1], firstUpper, start)
		}
		switch {
		case nextLower == -2 && nextUpper == -2:
			return -1
		case nextLower == -2:
			candidate = nextUpper
		case nextUpper == -2:
			candidate = nextLower
		default:
			candidate = min(nextLower, nextUpper)
		}
		if equalFoldASCII(text[candidate+1:candidate+len(needle)], needle[1:]) {
			return candidate
		}
		start = candidate + 1
	}
	return -1
}

// indexByteFrom is strings.IndexByte from start, -2 when absent.
func indexByteFrom(text string, character byte, start int) int {
	found := strings.IndexByte(text[start:], character)
	if found < 0 {
		return -2
	}
	return start + found
}

// equalFoldASCII compares text against an ASCII-lowercased needle of the
// same length under ASCII case folding.
func equalFoldASCII(text, loweredNeedle string) bool {
	for index := range len(loweredNeedle) {
		if lowerASCII(text[index]) != loweredNeedle[index] {
			return false
		}
	}
	return true
}

func lowerASCII(character byte) byte {
	if 'A' <= character && character <= 'Z' {
		return character + ('a' - 'A')
	}
	return character
}

func upperASCII(character byte) byte {
	if 'a' <= character && character <= 'z' {
		return character - ('a' - 'A')
	}
	return character
}
