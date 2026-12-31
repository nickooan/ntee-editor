package syntax

import (
	"go/scanner"
	"go/token"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"

	"github.com/nickooan/ntee-editor/internal/view"
)

type fastTokenizer func(content string, emit func(chroma.TokenType, string))

// fastTokenizerFor returns a native zero-regex tokenizer for high-frequency
// languages. It maps tokens onto chroma.TokenType so every configured chroma
// theme renders identically without paying regexp2's backtracking overhead.
func fastTokenizerFor(filename string) fastTokenizer {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".go":
		return tokenizeGo
	case ".json":
		return tokenizeJSON
	case ".ts", ".mts", ".cts", ".js", ".mjs", ".cjs":
		return tokenizeTS
	case ".yaml", ".yml":
		return tokenizeYAML
	default:
		return nil
	}
}

// lineHighlightBuilder accumulates (TokenType, text) emissions into per-line
// coalesced HighlightSegment slices backed by a single flat slab.
type lineHighlightBuilder struct {
	segment        func(chroma.TokenType) view.HighlightSegment
	lines          [][]view.HighlightSegment
	slab           []view.HighlightSegment
	lineStart      int
	currentLine    int
	hasPending     bool
	pendingStyle   view.HighlightSegment
	pendingText    string
	pendingBuilder strings.Builder
}

func newLineHighlightBuilder(lineCount int, segment func(chroma.TokenType) view.HighlightSegment) *lineHighlightBuilder {
	return &lineHighlightBuilder{
		segment: segment,
		lines:   make([][]view.HighlightSegment, lineCount),
		slab:    make([]view.HighlightSegment, 0, lineCount*6),
	}
}

func (b *lineHighlightBuilder) flushPending() {
	if !b.hasPending {
		return
	}
	if b.pendingBuilder.Len() > 0 {
		b.pendingStyle.Text = b.pendingBuilder.String()
		b.pendingBuilder.Reset()
	} else {
		b.pendingStyle.Text = b.pendingText
	}
	b.slab = append(b.slab, b.pendingStyle)
	b.hasPending = false
	b.pendingText = ""
}

func (b *lineHighlightBuilder) emitPart(style view.HighlightSegment, text string) {
	if text == "" {
		return
	}
	if !b.hasPending {
		b.hasPending = true
		b.pendingStyle = style
		b.pendingText = text
		return
	}
	if sameSegmentStyle(b.pendingStyle, style) {
		if b.pendingBuilder.Len() == 0 {
			b.pendingBuilder.WriteString(b.pendingText)
		}
		b.pendingBuilder.WriteString(text)
		return
	}
	b.flushPending()
	b.hasPending = true
	b.pendingStyle = style
	b.pendingText = text
}

func (b *lineHighlightBuilder) finishLine() {
	b.flushPending()
	if b.currentLine < len(b.lines) && len(b.slab) > b.lineStart {
		b.lines[b.currentLine] = b.slab[b.lineStart:len(b.slab):len(b.slab)]
	}
	b.lineStart = len(b.slab)
	b.currentLine++
}

func (b *lineHighlightBuilder) emit(tokenType chroma.TokenType, value string) {
	if value == "" {
		return
	}
	if value == "\n" {
		b.finishLine()
		return
	}
	style := b.segment(tokenType)
	if strings.IndexByte(value, '\n') < 0 {
		b.emitPart(style, value)
		return
	}
	for {
		part, rest, hasNewline := strings.Cut(value, "\n")
		b.emitPart(style, part)
		if !hasNewline {
			break
		}
		b.finishLine()
		value = rest
	}
}

func (b *lineHighlightBuilder) finish() [][]view.HighlightSegment {
	b.finishLine()
	return b.lines
}

// --- Go (via stdlib go/scanner) ---

var goBuiltinTypes = map[string]bool{
	"any": true, "bool": true, "byte": true, "comparable": true,
	"complex64": true, "complex128": true, "error": true,
	"float32": true, "float64": true,
	"int": true, "int8": true, "int16": true, "int32": true, "int64": true,
	"rune": true, "string": true,
	"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true, "uintptr": true,
}

var goBuiltinConstants = map[string]bool{
	"true": true, "false": true, "iota": true, "nil": true,
}

var goBuiltinFuncs = map[string]bool{
	"append": true, "cap": true, "clear": true, "close": true, "complex": true,
	"copy": true, "delete": true, "imag": true, "len": true, "make": true,
	"max": true, "min": true, "new": true, "panic": true, "print": true,
	"println": true, "real": true, "recover": true,
}

func tokenizeGo(content string, emit func(chroma.TokenType, string)) {
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(content))
	var s scanner.Scanner
	s.Init(file, []byte(content), nil, scanner.ScanComments)

	cursor := 0
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.SEMICOLON && lit == "\n" {
			continue // auto-inserted semicolon occupies no source bytes
		}
		offset := file.Offset(pos)
		if offset < cursor || offset >= len(content) {
			continue
		}
		if offset > cursor {
			emit(chroma.Text, content[cursor:offset])
		}
		var tokLen int
		switch {
		case tok == token.ILLEGAL:
			_, size := utf8.DecodeRuneInString(content[offset:])
			tokLen = max(1, size)
		case tok == token.COMMENT || tok.IsLiteral():
			tokLen = len(lit)
		default:
			tokLen = len(tok.String())
		}
		end := min(offset+tokLen, len(content))
		if end <= offset {
			continue
		}
		raw := content[offset:end]
		emit(classifyGoToken(tok, raw, content[end:]), raw)
		cursor = end
	}
	if cursor < len(content) {
		emit(chroma.Text, content[cursor:])
	}
}

func classifyGoToken(tok token.Token, raw, rest string) chroma.TokenType {
	switch tok {
	case token.COMMENT:
		if strings.HasPrefix(raw, "/*") {
			return chroma.CommentMultiline
		}
		return chroma.CommentSingle
	case token.STRING, token.CHAR:
		return chroma.LiteralString
	case token.INT, token.FLOAT, token.IMAG:
		return chroma.LiteralNumber
	case token.IDENT:
		if goBuiltinTypes[raw] {
			return chroma.KeywordType
		}
		if goBuiltinConstants[raw] {
			return chroma.KeywordConstant
		}
		if goBuiltinFuncs[raw] {
			return chroma.NameBuiltin
		}
		if nextNonSpaceByte(rest) == '(' {
			return chroma.NameFunction
		}
		return chroma.Name
	case token.LPAREN, token.RPAREN, token.LBRACK, token.RBRACK,
		token.LBRACE, token.RBRACE, token.COMMA, token.PERIOD,
		token.SEMICOLON, token.COLON:
		return chroma.Punctuation
	}
	if tok.IsKeyword() {
		return chroma.Keyword
	}
	if tok.IsOperator() {
		return chroma.Operator
	}
	return chroma.Text
}

func nextNonSpaceByte(s string) byte {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' && s[i] != '\t' {
			return s[i]
		}
	}
	return 0
}

// --- JSON ---

func tokenizeJSON(content string, emit func(chroma.TokenType, string)) {
	n := len(content)
	for i := 0; i < n; {
		b := content[i]
		switch {
		case b == ' ' || b == '\t' || b == '\n':
			start := i
			for i < n && (content[i] == ' ' || content[i] == '\t' || content[i] == '\n') {
				i++
			}
			emit(chroma.Text, content[start:i])
		case b == '"':
			start := i
			i++
			for i < n && content[i] != '"' && content[i] != '\n' {
				if content[i] == '\\' && i+1 < n && content[i+1] != '\n' {
					i += 2
					continue
				}
				i++
			}
			if i < n && content[i] == '"' {
				i++
			}
			tokenType := chroma.LiteralStringDouble
			if nextNonSpaceOrNewlineByte(content[i:]) == ':' {
				tokenType = chroma.NameTag
			}
			emit(tokenType, content[start:i])
		case b == '/' && i+1 < n && content[i+1] == '/':
			start := i
			i += 2
			for i < n && content[i] != '\n' {
				i++
			}
			emit(chroma.CommentSingle, content[start:i])
		case b == '/' && i+1 < n && content[i+1] == '*':
			start := i
			i += 2
			for i+1 < n && !(content[i] == '*' && content[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			emit(chroma.CommentMultiline, content[start:i])
		case b == '-' || ('0' <= b && b <= '9'):
			start := i
			if b == '-' {
				i++
			}
			for i < n && '0' <= content[i] && content[i] <= '9' {
				i++
			}
			if i < n && content[i] == '.' {
				i++
				for i < n && '0' <= content[i] && content[i] <= '9' {
					i++
				}
			}
			if i < n && (content[i] == 'e' || content[i] == 'E') {
				i++
				if i < n && (content[i] == '+' || content[i] == '-') {
					i++
				}
				for i < n && '0' <= content[i] && content[i] <= '9' {
					i++
				}
			}
			if i == start+1 && b == '-' {
				emit(chroma.Punctuation, content[start:i])
			} else {
				emit(chroma.LiteralNumber, content[start:i])
			}
		case b == '{' || b == '}' || b == '[' || b == ']' || b == ':' || b == ',':
			emit(chroma.Punctuation, content[i:i+1])
			i++
		case isASCIIAlpha(b):
			start := i
			for i < n && isASCIIAlpha(content[i]) {
				i++
			}
			word := content[start:i]
			if word == "true" || word == "false" || word == "null" {
				emit(chroma.KeywordConstant, word)
			} else {
				emit(chroma.Text, word)
			}
		default:
			_, size := utf8.DecodeRuneInString(content[i:])
			emit(chroma.Text, content[i:i+size])
			i += size
		}
	}
}

func nextNonSpaceOrNewlineByte(s string) byte {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != ' ' && c != '\t' && c != '\n' {
			return c
		}
	}
	return 0
}

// --- TypeScript / JavaScript / TSX / JSX ---

var tsKeywords = map[string]bool{
	"abstract": true, "as": true, "asserts": true, "async": true, "await": true,
	"break": true, "case": true, "catch": true, "class": true, "const": true,
	"continue": true, "debugger": true, "declare": true, "default": true,
	"delete": true, "do": true, "else": true, "enum": true, "export": true,
	"extends": true, "finally": true, "for": true, "from": true, "function": true,
	"get": true, "if": true, "implements": true, "import": true, "in": true,
	"infer": true, "instanceof": true, "interface": true, "is": true, "keyof": true,
	"let": true, "module": true, "namespace": true, "new": true, "of": true,
	"override": true, "private": true, "protected": true, "public": true,
	"readonly": true, "return": true, "satisfies": true, "set": true, "static": true,
	"super": true, "switch": true, "this": true, "throw": true, "try": true,
	"type": true, "typeof": true, "var": true, "void": true, "while": true,
	"with": true, "yield": true,
}

var tsConstants = map[string]bool{
	"true": true, "false": true, "null": true, "undefined": true, "NaN": true, "Infinity": true,
}

var tsBuiltinTypes = map[string]bool{
	"any": true, "bigint": true, "boolean": true, "never": true,
	"number": true, "object": true, "string": true, "symbol": true, "unknown": true,
}

var tsRegexPrefixKeywords = map[string]bool{
	"await": true, "case": true, "delete": true, "do": true, "else": true,
	"in": true, "instanceof": true, "new": true, "of": true, "return": true,
	"throw": true, "typeof": true, "void": true, "yield": true,
}

func tokenizeTS(content string, emit func(chroma.TokenType, string)) {
	n := len(content)
	// templateBraces tracks open `${...}` brace depths for nested template literals.
	var templateBraces []int
	canStartRegex := true
	for i := 0; i < n; {
		b := content[i]
		switch {
		case b == ' ' || b == '\t' || b == '\n':
			start := i
			for i < n && (content[i] == ' ' || content[i] == '\t' || content[i] == '\n') {
				i++
			}
			emit(chroma.Text, content[start:i])
		case b == '/' && i+1 < n && content[i+1] == '/':
			start := i
			i += 2
			for i < n && content[i] != '\n' {
				i++
			}
			emit(chroma.CommentSingle, content[start:i])
		case b == '/' && i+1 < n && content[i+1] == '*':
			start := i
			i += 2
			for i+1 < n && !(content[i] == '*' && content[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			emit(chroma.CommentMultiline, content[start:i])
		case b == '/' && canStartRegex:
			if end, ok := scanTSRegexLiteral(content, i); ok {
				emit(chroma.LiteralStringRegex, content[i:end])
				i = end
				canStartRegex = false
				continue
			}
			emit(chroma.Operator, "/")
			i++
			canStartRegex = true
		case b == '\'' || b == '"':
			quote := b
			start := i
			i++
			for i < n && content[i] != quote && content[i] != '\n' {
				if content[i] == '\\' && i+1 < n && content[i+1] != '\n' {
					i += 2
					continue
				}
				i++
			}
			if i < n && content[i] == quote {
				i++
			}
			emit(chroma.LiteralString, content[start:i])
			canStartRegex = false
		case b == '`':
			prevDepth := len(templateBraces)
			i = scanTemplateSegment(content, i, true, &templateBraces, emit)
			canStartRegex = len(templateBraces) > prevDepth
		case b == '}' && len(templateBraces) > 0 && templateBraces[len(templateBraces)-1] == 0:
			emit(chroma.LiteralStringInterpol, "}")
			templateBraces = templateBraces[:len(templateBraces)-1]
			prevDepth := len(templateBraces)
			i = scanTemplateSegment(content, i+1, false, &templateBraces, emit)
			canStartRegex = len(templateBraces) > prevDepth
		case b == '{':
			if len(templateBraces) > 0 {
				templateBraces[len(templateBraces)-1]++
			}
			emit(chroma.Punctuation, "{")
			i++
			canStartRegex = true
		case b == '}':
			if len(templateBraces) > 0 {
				templateBraces[len(templateBraces)-1]--
			}
			emit(chroma.Punctuation, "}")
			i++
			canStartRegex = true
		case '0' <= b && b <= '9':
			start := i
			if b == '0' && i+1 < n && (content[i+1] == 'x' || content[i+1] == 'X' || content[i+1] == 'b' || content[i+1] == 'B' || content[i+1] == 'o' || content[i+1] == 'O') {
				i += 2
				for i < n && (isASCIIHex(content[i]) || content[i] == '_') {
					i++
				}
			} else {
				for i < n && (('0' <= content[i] && content[i] <= '9') || content[i] == '_') {
					i++
				}
				if i < n && content[i] == '.' && i+1 < n && '0' <= content[i+1] && content[i+1] <= '9' {
					i++
					for i < n && (('0' <= content[i] && content[i] <= '9') || content[i] == '_') {
						i++
					}
				}
				if i < n && (content[i] == 'e' || content[i] == 'E') {
					i++
					if i < n && (content[i] == '+' || content[i] == '-') {
						i++
					}
					for i < n && (('0' <= content[i] && content[i] <= '9') || content[i] == '_') {
						i++
					}
				}
			}
			if i < n && content[i] == 'n' {
				i++
			}
			emit(chroma.LiteralNumber, content[start:i])
			canStartRegex = false
		case b == '@' && i+1 < n && isTSIdentStart(content[i+1]):
			start := i
			i++
			for i < n && isTSIdentPart(content[i]) {
				i++
			}
			emit(chroma.NameDecorator, content[start:i])
			canStartRegex = false
		case isTSIdentStart(b):
			start := i
			i++
			for i < n && isTSIdentPart(content[i]) {
				i++
			}
			word := content[start:i]
			switch {
			case tsKeywords[word]:
				emit(chroma.Keyword, word)
				canStartRegex = tsRegexPrefixKeywords[word]
			case tsConstants[word]:
				emit(chroma.KeywordConstant, word)
				canStartRegex = false
			case tsBuiltinTypes[word]:
				emit(chroma.KeywordType, word)
				canStartRegex = false
			case nextNonSpaceByte(content[i:]) == '(':
				emit(chroma.NameFunction, word)
				canStartRegex = false
			default:
				emit(chroma.Name, word)
				canStartRegex = false
			}
		case b == '(' || b == ')' || b == '[' || b == ']' || b == ',' || b == ';' || b == '.':
			if b == '.' && i+2 < n && content[i+1] == '.' && content[i+2] == '.' {
				emit(chroma.Operator, "...")
				i += 3
				canStartRegex = true
				continue
			}
			emit(chroma.Punctuation, content[i:i+1])
			i++
			canStartRegex = b == '(' || b == '[' || b == ',' || b == ';'
		case isOperatorByte(b):
			start := i
			i++
			for i < n && isOperatorByte(content[i]) && !(content[i] == '/' && i+1 < n && (content[i+1] == '/' || content[i+1] == '*')) {
				i++
			}
			emit(chroma.Operator, content[start:i])
			canStartRegex = true
		default:
			_, size := utf8.DecodeRuneInString(content[i:])
			emit(chroma.Text, content[i:i+size])
			i += size
		}
	}
}

func scanTSRegexLiteral(content string, start int) (int, bool) {
	n := len(content)
	inClass := false
	for i := start + 1; i < n; {
		c := content[i]
		if c == '\n' {
			return 0, false
		}
		if c == '\\' {
			if i+1 >= n || content[i+1] == '\n' {
				return 0, false
			}
			i += 2
			continue
		}
		if c == '[' {
			inClass = true
			i++
			continue
		}
		if c == ']' && inClass {
			inClass = false
			i++
			continue
		}
		if c == '/' && !inClass {
			i++
			for i < n && isASCIIAlpha(content[i]) {
				i++
			}
			return i, true
		}
		i++
	}
	return 0, false
}

func scanTemplateSegment(content string, start int, includeOpening bool, templateBraces *[]int, emit func(chroma.TokenType, string)) int {
	n := len(content)
	i := start
	if includeOpening {
		i++
	}
	for i < n {
		if content[i] == '\\' && i+1 < n {
			i += 2
			continue
		}
		if content[i] == '`' {
			i++
			emit(chroma.LiteralStringBacktick, content[start:i])
			return i
		}
		if content[i] == '$' && i+1 < n && content[i+1] == '{' {
			if i > start {
				emit(chroma.LiteralStringBacktick, content[start:i])
			}
			emit(chroma.LiteralStringInterpol, "${")
			*templateBraces = append(*templateBraces, 0)
			return i + 2
		}
		i++
	}
	if i > start {
		emit(chroma.LiteralStringBacktick, content[start:i])
	}
	return i
}

func isASCIIAlpha(b byte) bool {
	return ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}

func isASCIIHex(b byte) bool {
	return ('0' <= b && b <= '9') || ('a' <= b && b <= 'f') || ('A' <= b && b <= 'F')
}

func isTSIdentStart(b byte) bool {
	return isASCIIAlpha(b) || b == '_' || b == '$'
}

func isTSIdentPart(b byte) bool {
	return isTSIdentStart(b) || ('0' <= b && b <= '9')
}

func isOperatorByte(b byte) bool {
	switch b {
	case '+', '-', '*', '/', '%', '=', '!', '<', '>', '&', '|', '^', '~', '?', ':':
		return true
	}
	return false
}

// --- YAML ---

func tokenizeYAML(content string, emit func(chroma.TokenType, string)) {
	n := len(content)
	inBlockScalar := false
	blockIndent := 0
	lineStart := 0
	for lineStart <= n {
		lineEnd := strings.IndexByte(content[lineStart:], '\n')
		hasNewline := lineEnd >= 0
		if hasNewline {
			lineEnd += lineStart
		} else {
			lineEnd = n
		}
		line := content[lineStart:lineEnd]

		indent := 0
		for indent < len(line) && line[indent] == ' ' {
			indent++
		}

		if inBlockScalar {
			if indent == len(line) || indent > blockIndent {
				emit(chroma.LiteralString, line)
				if hasNewline {
					emit(chroma.Text, "\n")
					lineStart = lineEnd + 1
					continue
				}
				break
			}
			inBlockScalar = false
		}

		if startsBlock, nextBlockIndent := tokenizeYAMLLine(line, indent, emit); startsBlock {
			inBlockScalar = true
			blockIndent = nextBlockIndent
		}

		if !hasNewline {
			break
		}
		emit(chroma.Text, "\n")
		lineStart = lineEnd + 1
	}
}

func tokenizeYAMLLine(line string, indent int, emit func(chroma.TokenType, string)) (startsBlockScalar bool, blockIndent int) {
	blockIndent = indent
	if indent > 0 {
		emit(chroma.Text, line[:indent])
	}
	rest := line[indent:]
	if rest == "" {
		return false, blockIndent
	}
	if indent == 0 && (rest == "---" || rest == "..." || strings.HasPrefix(rest, "--- ") || strings.HasPrefix(rest, "... ")) {
		emit(chroma.NameNamespace, rest[:3])
		if len(rest) > 3 {
			tokenizeYAMLValue(rest[3:], emit)
		}
		return false, blockIndent
	}
	if rest[0] == '#' {
		emit(chroma.CommentSingle, rest)
		return false, blockIndent
	}
	// Strip leading list marker "- " so "- key: val" highlights key and val too.
	if rest[0] == '-' && (len(rest) == 1 || rest[1] == ' ' || rest[1] == '\t') {
		emit(chroma.Punctuation, "-")
		rest = rest[1:]
		spaceEnd := 0
		for spaceEnd < len(rest) && (rest[spaceEnd] == ' ' || rest[spaceEnd] == '\t') {
			spaceEnd++
		}
		if spaceEnd > 0 {
			emit(chroma.Text, rest[:spaceEnd])
			rest = rest[spaceEnd:]
		}
		if rest == "" {
			return false, blockIndent
		}
		if rest[0] == '#' {
			emit(chroma.CommentSingle, rest)
			return false, blockIndent
		}
		if colon := findYAMLMappingColon(rest); colon >= 0 {
			blockIndent = indent + 1 + spaceEnd
		}
	}

	// Check for mapping key (`key: ...`), respecting quoted keys and flow collections.
	if colon := findYAMLMappingColon(rest); colon >= 0 {
		keyPart := rest[:colon]
		emit(chroma.NameTag, keyPart)
		emit(chroma.Punctuation, ":")
		after := rest[colon+1:]
		return tokenizeYAMLValue(after, emit), blockIndent
	}
	return tokenizeYAMLValue(rest, emit), blockIndent
}

func findYAMLMappingColon(s string) int {
	if len(s) == 0 || s[0] == '[' || s[0] == '{' || s[0] == '#' {
		return -1
	}
	if s[0] == '"' || s[0] == '\'' {
		quote := s[0]
		i := 1
		for i < len(s) {
			if quote == '"' && s[i] == '\\' && i+1 < len(s) {
				i += 2
				continue
			}
			if quote == '\'' && s[i] == '\'' && i+1 < len(s) && s[i+1] == '\'' {
				i += 2
				continue
			}
			if s[i] == quote {
				break
			}
			i++
		}
		if i < len(s) && s[i] == quote {
			i++
			if i < len(s) && s[i] == ':' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
				return i
			}
		}
		return -1
	}
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '#':
			if i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
				return -1
			}
		case ':':
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
				return i
			}
		}
	}
	return -1
}

func tokenizeYAMLValue(s string, emit func(chroma.TokenType, string)) (startsBlockScalar bool) {
	n := len(s)
	i := 0
	for i < n && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i > 0 {
		emit(chroma.Text, s[:i])
	}
	if i >= n {
		return false
	}
	// Block scalar header: `|`, `>`, `|-`, `>+`, `|2`, etc.
	if s[i] == '|' || s[i] == '>' {
		j := i + 1
		for j < n && (s[j] == '-' || s[j] == '+' || ('0' <= s[j] && s[j] <= '9')) {
			j++
		}
		rest := strings.TrimLeft(s[j:], " \t")
		if rest == "" || rest[0] == '#' {
			emit(chroma.Punctuation, s[i:j])
			if j < n {
				wsEnd := j
				for wsEnd < n && (s[wsEnd] == ' ' || s[wsEnd] == '\t') {
					wsEnd++
				}
				if wsEnd > j {
					emit(chroma.Text, s[j:wsEnd])
				}
				if wsEnd < n {
					emit(chroma.CommentSingle, s[wsEnd:])
				}
			}
			return true
		}
	}

	for i < n {
		b := s[i]
		switch {
		case b == ' ' || b == '\t':
			start := i
			for i < n && (s[i] == ' ' || s[i] == '\t') {
				i++
			}
			emit(chroma.Text, s[start:i])
		case b == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t'):
			emit(chroma.CommentSingle, s[i:])
			return false
		case b == '"' || b == '\'':
			quote := b
			start := i
			i++
			for i < n && s[i] != quote {
				if quote == '"' && s[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				i++
			}
			if i < n && s[i] == quote {
				i++
			}
			emit(chroma.LiteralString, s[start:i])
		case b == '[' || b == ']' || b == '{' || b == '}' || b == ',':
			emit(chroma.Punctuation, s[i:i+1])
			i++
		case (b == '&' || b == '*' || b == '!') && i+1 < n && s[i+1] != ' ' && s[i+1] != '\t':
			start := i
			i++
			for i < n && s[i] != ' ' && s[i] != '\t' && s[i] != ',' && s[i] != ']' && s[i] != '}' {
				i++
			}
			if b == '!' {
				emit(chroma.KeywordType, s[start:i])
			} else {
				emit(chroma.NameLabel, s[start:i])
			}
		default:
			start := i
			for i < n {
				c := s[i]
				if c == ',' || c == ']' || c == '}' || c == '[' || c == '{' {
					break
				}
				if c == '#' && i > start && (s[i-1] == ' ' || s[i-1] == '\t') {
					break
				}
				i++
			}
			tokenEnd := i
			for tokenEnd > start && (s[tokenEnd-1] == ' ' || s[tokenEnd-1] == '\t') {
				tokenEnd--
			}
			scalar := s[start:tokenEnd]
			if scalar != "" {
				emit(classifyYAMLScalar(scalar), scalar)
			}
			if tokenEnd < i {
				emit(chroma.Text, s[tokenEnd:i])
			}
		}
	}
	return false
}

func classifyYAMLScalar(s string) chroma.TokenType {
	switch s {
	case "true", "false", "null", "~", "True", "False", "Null", "TRUE", "FALSE", "NULL":
		return chroma.KeywordConstant
	}
	if isYAMLNumber(s) {
		return chroma.LiteralNumber
	}
	return chroma.LiteralString
}

func isYAMLNumber(s string) bool {
	if len(s) == 0 {
		return false
	}
	i := 0
	if s[i] == '-' || s[i] == '+' {
		i++
		if i >= len(s) {
			return false
		}
	}
	if s[i] == '0' && i+1 < len(s) && (s[i+1] == 'x' || s[i+1] == 'X') {
		i += 2
		if i >= len(s) {
			return false
		}
		for ; i < len(s); i++ {
			if !isASCIIHex(s[i]) {
				return false
			}
		}
		return true
	}
	digits := 0
	for i < len(s) && '0' <= s[i] && s[i] <= '9' {
		i++
		digits++
	}
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && '0' <= s[i] && s[i] <= '9' {
			i++
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		expDigits := 0
		for i < len(s) && '0' <= s[i] && s[i] <= '9' {
			i++
			expDigits++
		}
		if expDigits == 0 {
			return false
		}
	}
	return i == len(s)
}
