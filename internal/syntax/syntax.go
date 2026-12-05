// Package syntax adapts chroma tokenization to the editor's per-line
// HighlightSegment rendering pipeline. Tokenization is always whole-buffer:
// chroma is stateful across lines (block comments, template literals), so
// per-line lexing would mis-color multi-line constructs.
package syntax

import (
	"path/filepath"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"

	"github.com/nickooan/ntee-editor/internal/view"
)

// explicitLexers pins the first-class languages; everything else falls back to
// chroma's filename matcher.
var explicitLexers = map[string]string{
	".go":       "go",
	".ts":       "typescript",
	".tsx":      "tsx",
	".json":     "json",
	".yaml":     "yaml",
	".yml":      "yaml",
	".sh":       "bash",
	".bash":     "bash",
	".zsh":      "bash",
	".graphql":  "graphql",
	".graphqls": "graphql",
	".gql":      "graphql", // no built-in chroma filename glob for .gql
}

// customLexers are app-defined chroma lexers (ntee-r1quest's request and data
// languages), resolved before the built-in registry.
var customLexers = map[string]chroma.Lexer{
	".nts": ntsLexer,
	".ntd": ntdLexer,
}

// lexerCache memoizes resolved (coalesced) lexers: lexers.Get/Match walk
// chroma's whole registry, and HighlightLines re-resolves on every full
// re-highlight. Keyed by extension for the pinned tables and by basename for
// the registry fallback (chroma globs can match specific basenames, e.g.
// CMakeLists.txt). Locked — highlighting runs on tea.Cmd goroutines too. A nil
// entry ("render plain") is cached like any other result.
var (
	lexerCacheMu sync.Mutex
	lexerCache   = map[string]chroma.Lexer{}
)

// LexerFor resolves the lexer for a filename, nil when the file should render
// plain.
func LexerFor(filename string) chroma.Lexer {
	ext := strings.ToLower(filepath.Ext(filename))
	key := ext
	_, isCustom := customLexers[ext]
	_, isExplicit := explicitLexers[ext]
	if !isCustom && !isExplicit {
		key = "base:" + strings.ToLower(filepath.Base(filename))
	}

	lexerCacheMu.Lock()
	lexer, cached := lexerCache[key]
	lexerCacheMu.Unlock()
	if cached {
		return lexer
	}

	switch {
	case isCustom:
		lexer = chroma.Coalesce(customLexers[ext])
	case isExplicit:
		lexer = lexers.Get(explicitLexers[ext])
	default:
		lexer = lexers.Match(filepath.Base(filename))
	}
	if lexer != nil && !isCustom {
		lexer = chroma.Coalesce(lexer)
	}

	lexerCacheMu.Lock()
	lexerCache[key] = lexer
	lexerCacheMu.Unlock()
	return lexer
}

// HighlightLines tokenizes the whole content and buckets styled segments per
// line. The result always has exactly len(NormalizeLines(content)) rows; nil
// when the file has no lexer (render plain).
func HighlightLines(filename, content string) [][]view.HighlightSegment {
	return highlightWith(filename, content, segmentLookup(currentStyle()))
}

// HighlightLinesWithStyle is HighlightLines in the named style, for previews.
// It never touches the active style, so a preview can't recolor the editor.
func HighlightLinesWithStyle(filename, content, styleName string) [][]view.HighlightSegment {
	return highlightWith(filename, content, segmentLookup(resolveStyle(styleName)))
}

func highlightWith(filename, content string, segment func(chroma.TokenType) view.HighlightSegment) [][]view.HighlightSegment {
	lexer := LexerFor(filename)
	if lexer == nil {
		return nil
	}
	// Count lines on the same normalization chroma tokenizes with (EnsureLF
	// turns lone \r into \n) — counting the raw content would shift every row
	// after a stray \r onto the previous row's colors.
	content = view.NormalizeLineBreaks(content)
	it, err := lexer.Tokenise(nil, content)
	if err != nil {
		return nil
	}

	lineCount := strings.Count(content, "\n") + 1
	lines := make([][]view.HighlightSegment, lineCount)
	slab := make([]view.HighlightSegment, 0, lineCount*6)
	lineStart := 0
	currentLine := 0

	var (
		hasPending     bool
		pendingStyle   view.HighlightSegment
		pendingText    string
		pendingBuilder strings.Builder
	)

	flushPending := func() {
		if !hasPending {
			return
		}
		if pendingBuilder.Len() > 0 {
			pendingStyle.Text = pendingBuilder.String()
			pendingBuilder.Reset()
		} else {
			pendingStyle.Text = pendingText
		}
		slab = append(slab, pendingStyle)
		hasPending = false
		pendingText = ""
	}

	emitPart := func(style view.HighlightSegment, text string) {
		if text == "" {
			return
		}
		if !hasPending {
			hasPending = true
			pendingStyle = style
			pendingText = text
			return
		}
		if sameSegmentStyle(pendingStyle, style) {
			if pendingBuilder.Len() == 0 {
				pendingBuilder.WriteString(pendingText)
			}
			pendingBuilder.WriteString(text)
			return
		}
		flushPending()
		hasPending = true
		pendingStyle = style
		pendingText = text
	}

	finishLine := func() {
		flushPending()
		if currentLine < lineCount && len(slab) > lineStart {
			lines[currentLine] = slab[lineStart:len(slab):len(slab)]
		}
		lineStart = len(slab)
		currentLine++
	}

	for token := it(); token != chroma.EOF; token = it() {
		value := token.Value
		if value == "" {
			continue
		}
		if value == "\n" {
			finishLine()
			continue
		}
		style := segment(token.Type)
		if strings.IndexByte(value, '\n') < 0 {
			emitPart(style, value)
			continue
		}
		for {
			part, rest, hasNewline := strings.Cut(value, "\n")
			emitPart(style, part)
			if !hasNewline {
				break
			}
			finishLine()
			value = rest
		}
	}
	finishLine()
	return lines
}

func sameSegmentStyle(left, right view.HighlightSegment) bool {
	return left.Color == right.Color &&
		left.Bold == right.Bold &&
		left.DimColor == right.DimColor &&
		left.Underline == right.Underline &&
		left.Italic == right.Italic &&
		left.Strike == right.Strike
}
