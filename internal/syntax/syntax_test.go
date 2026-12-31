package syntax

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/alecthomas/chroma/v2"

	"github.com/nickooan/ntee-editor/internal/view"
)

func TestHighlightLinesAlignment(t *testing.T) {
	content := "package main\n\n// a comment\nfunc main() {\n\tprintln(\"hi\")\n}\n"
	lines := HighlightLines("main.go", content)
	if lines == nil {
		t.Fatal("go file should have a lexer")
	}
	want := len(strings.Split(content, "\n"))
	if len(lines) != want {
		t.Fatalf("row count %d != line count %d", len(lines), want)
	}
	// Reassembling each row's segment text must reproduce the source line.
	src := strings.Split(content, "\n")
	for i, row := range lines {
		var b strings.Builder
		for _, seg := range row {
			b.WriteString(seg.Text)
		}
		if b.String() != src[i] {
			t.Fatalf("line %d mismatch: %q != %q", i, b.String(), src[i])
		}
	}
}

func TestHighlightLinesMultiLineToken(t *testing.T) {
	// A block comment spans lines: the token splitter must keep row indices
	// aligned with source lines.
	content := "/* one\ntwo\nthree */\nvar x = 1\n"
	lines := HighlightLines("a.ts", content)
	if lines == nil {
		t.Fatal("ts file should have a lexer")
	}
	src := strings.Split(content, "\n")
	if len(lines) != len(src) {
		t.Fatalf("row count %d != line count %d", len(lines), len(src))
	}
	for i, row := range lines {
		var b strings.Builder
		for _, seg := range row {
			b.WriteString(seg.Text)
		}
		if b.String() != src[i] {
			t.Fatalf("line %d mismatch: %q != %q", i, b.String(), src[i])
		}
	}
}

// A lone \r counts as a line break to chroma (EnsureLF converts it to \n), so
// row indices must be computed on the same normalization — otherwise every row
// after the stray \r wears the previous row's colors.
func TestHighlightLinesLoneCarriageReturn(t *testing.T) {
	content := "// a\rvar x = 1\nvar y = 2\n"
	lines := HighlightLines("a.ts", content)
	if lines == nil {
		t.Fatal("ts file should have a lexer")
	}
	src := view.NormalizeLines(content)
	if len(lines) != len(src) {
		t.Fatalf("row count %d != normalized line count %d", len(lines), len(src))
	}
	for i, row := range lines {
		var b strings.Builder
		for _, seg := range row {
			b.WriteString(seg.Text)
		}
		if b.String() != src[i] {
			t.Fatalf("line %d mismatch: %q != %q", i, b.String(), src[i])
		}
	}
}

const ntsFixture = `// create a todo
ref ../data/user.ntd

url "@i(host)/todos"
type post
header Content-Type, application/json
auth bearer @i(token)

body {
  title: "buy
milk",
  url: false-positive,
  done: false,
  count: @i(count or 20),
}

@joint('trace')
-> @pick(id: data[0].userId)
-> @run(next)
`

const ntdFixture = `// env data
host: "https://api.example.com"
id: @env(ID or 1)
path: /todos/@env(ID)/items
todos: query getTodos($limit: Int) {
  # selection comment
  id
  title
}
`

// tokensFor tokenizes src with the lexer LexerFor resolves for filename.
func tokensFor(t *testing.T, filename, src string) []chroma.Token {
	t.Helper()
	lexer := LexerFor(filename)
	if lexer == nil {
		t.Fatalf("no lexer for %s", filename)
	}
	it, err := lexer.Tokenise(nil, src)
	if err != nil {
		t.Fatalf("tokenise %s: %v", filename, err)
	}
	return it.Tokens()
}

func hasToken(tokens []chroma.Token, typ chroma.TokenType, value string) bool {
	for _, tok := range tokens {
		if tok.Type == typ && tok.Value == value {
			return true
		}
	}
	return false
}

func TestLexerForPinnedAndCustom(t *testing.T) {
	cases := []struct{ file, name string }{
		{"req.nts", "NTS"},
		{"data.ntd", "NTD"},
		{"conf.json", "JSON"},
		{"conf.yaml", "YAML"},
		{"conf.yml", "YAML"},
		{"run.sh", "Bash"},
		{"run.bash", "Bash"},
		{"run.zsh", "Bash"},
	}
	for _, c := range cases {
		lexer := LexerFor(c.file)
		if lexer == nil {
			t.Fatalf("%s must resolve", c.file)
		}
		if got := lexer.Config().Name; got != c.name {
			t.Fatalf("%s resolved to %q, want %q", c.file, got, c.name)
		}
	}
}

func TestHighlightNteeAlignment(t *testing.T) {
	for _, c := range []struct{ file, content string }{
		{"req.nts", ntsFixture},
		{"data.ntd", ntdFixture},
	} {
		lines := HighlightLines(c.file, c.content)
		if lines == nil {
			t.Fatalf("%s should highlight (nil means lexer compile failed)", c.file)
		}
		src := strings.Split(c.content, "\n")
		if len(lines) != len(src) {
			t.Fatalf("%s row count %d != line count %d", c.file, len(lines), len(src))
		}
		for i, row := range lines {
			var b strings.Builder
			for _, seg := range row {
				b.WriteString(seg.Text)
			}
			if b.String() != src[i] {
				t.Fatalf("%s line %d mismatch: %q != %q", c.file, i, b.String(), src[i])
			}
		}
	}
}

func TestNtsTokenTypes(t *testing.T) {
	tokens := tokensFor(t, "req.nts", ntsFixture)

	for _, kw := range []string{"ref", "url", "type", "header", "auth", "body"} {
		if !hasToken(tokens, chroma.Keyword, kw) {
			t.Errorf("statement keyword %q not lexed as Keyword", kw)
		}
	}
	// Inside body { } the same word is an object key, never a keyword.
	if !hasToken(tokens, chroma.NameAttribute, "url") {
		t.Error("body key `url` should be NameAttribute")
	}
	if !hasToken(tokens, chroma.NameConstant, "post") {
		t.Error("HTTP method after `type` should be NameConstant")
	}
	for _, macro := range []string{"@i", "@joint", "@pick", "@run"} {
		if !hasToken(tokens, chroma.NameFunction, macro) {
			t.Errorf("macro %q not lexed as NameFunction", macro)
		}
	}
	if !hasToken(tokens, chroma.OperatorWord, "or") {
		t.Error("`or` default should be OperatorWord")
	}
	if !hasToken(tokens, chroma.LiteralNumber, "20") {
		t.Error("macro default 20 should be LiteralNumber")
	}
	if !hasToken(tokens, chroma.KeywordConstant, "false") {
		t.Error("terminated `false` should be KeywordConstant")
	}
	for _, tok := range tokens {
		if tok.Type == chroma.KeywordConstant && strings.Contains(tok.Value, "-") {
			t.Errorf("bare string %q wrongly lexed as constant", tok.Value)
		}
	}
	if !hasToken(tokens, chroma.Operator, "->") {
		t.Error("joint arrow should be Operator")
	}
	if !hasToken(tokens, chroma.LiteralStringSingle, "'trace'") {
		t.Error("@joint trace id should be LiteralStringSingle")
	}
}

func TestNtdTokenTypes(t *testing.T) {
	tokens := tokensFor(t, "data.ntd", ntdFixture)

	if !hasToken(tokens, chroma.NameAttribute, "host") {
		t.Error("top-level key should be NameAttribute")
	}
	if !hasToken(tokens, chroma.Keyword, "query") {
		t.Error("`query` should be Keyword")
	}
	if !hasToken(tokens, chroma.CommentSingle, "# selection comment") {
		t.Error("# comment inside selection set should be CommentSingle")
	}
	if !hasToken(tokens, chroma.NameFunction, "@env") {
		t.Error("@env embedded in bare value should be NameFunction")
	}
	if !hasToken(tokens, chroma.NameVariable, "$limit") {
		t.Error("GraphQL variable should be NameVariable")
	}
}

func TestNteeNoErrorTokens(t *testing.T) {
	for _, c := range []struct{ file, content string }{
		{"req.nts", ntsFixture},
		{"data.ntd", ntdFixture},
	} {
		for _, tok := range tokensFor(t, c.file, c.content) {
			if tok.Type == chroma.Error {
				t.Errorf("%s produced Error token %q", c.file, tok.Value)
			}
		}
	}
}

func TestLexerForUnknownExtension(t *testing.T) {
	if lex := LexerFor("picture.xyzunknown"); lex != nil {
		t.Fatalf("unknown extension should render plain, got %v", lex.Config().Name)
	}
	if lex := LexerFor("main.go"); lex == nil {
		t.Fatal("go must resolve")
	}
	if lex := LexerFor("app.TS"); lex == nil {
		t.Fatal("extension match must be case-insensitive")
	}
}

func TestMonokaiStyleMapping(t *testing.T) {
	SetStyle("monokai")
	if got := segmentFor(chroma.Keyword).Color; got != "#66d9ef" {
		t.Fatalf("keyword: %q", got)
	}
	if got := segmentFor(chroma.LiteralString).Color; got != "#e6db74" {
		t.Fatalf("string: %q", got)
	}
	if got := segmentFor(chroma.Comment).Color; got != "#75715e" {
		t.Fatalf("comment: %q", got)
	}
	if got := segmentFor(chroma.NameFunction).Color; got != "#a6e22e" {
		t.Fatalf("function: %q", got)
	}
}

func TestGruvboxDefaultMapping(t *testing.T) {
	SetStyle("gruvbox")
	if got := segmentFor(chroma.Keyword).Color; got != "#fb4934" {
		t.Fatalf("keyword should be gruvbox red: %q", got)
	}
	if got := segmentFor(chroma.KeywordType).Color; got != "#fabd2f" {
		t.Fatalf("type should stay gold: %q", got)
	}
	if got := segmentFor(chroma.NameFunction).Color; got != "#fabd2f" {
		t.Fatalf("function: %q", got)
	}
	if got := segmentFor(chroma.LiteralString).Color; got != "#b8bb26" {
		t.Fatalf("string: %q", got)
	}
	seg := segmentFor(chroma.Comment)
	if seg.Color != "#928374" || !seg.Italic {
		t.Fatalf("comment: %+v", seg)
	}
	if got := segmentFor(chroma.Operator).Color; got != "#fb4934" {
		t.Fatalf("operator should be red: %q", got)
	}
}

func TestUnknownStyleFallsBackToGruvbox(t *testing.T) {
	SetStyle("no-such-style-xyz")
	if got := segmentFor(chroma.Keyword).Color; got != "#fb4934" {
		t.Fatalf("fallback keyword: %q", got)
	}
	SetStyle("terminal16") // legacy config value
	if got := segmentFor(chroma.Keyword).Color; got != "#fb4934" {
		t.Fatalf("legacy fallback keyword: %q", got)
	}
	SetStyle("gruvbox")
}

// keywordColor finds the color HighlightLines-style output gives "func".
func keywordColor(t *testing.T, lines [][]view.HighlightSegment) string {
	t.Helper()
	for _, line := range lines {
		for _, seg := range line {
			if seg.Text == "func" {
				return seg.Color
			}
		}
	}
	t.Fatal("no func keyword segment")
	return ""
}

func TestHighlightLinesWithStyleLeavesActiveStyle(t *testing.T) {
	SetStyle("gruvbox")
	t.Cleanup(func() { SetStyle("gruvbox") })
	source := "package main\n\nfunc main() {}\n"

	if got := keywordColor(t, HighlightLinesWithStyle("x.go", source, "monokai")); got != "#66d9ef" {
		t.Fatalf("monokai preview keyword = %q", got)
	}
	if got := keywordColor(t, HighlightLines("x.go", source)); got != "#fb4934" {
		t.Fatalf("a preview must not change the active style: keyword = %q", got)
	}
	if got := keywordColor(t, HighlightLinesWithStyle("x.go", source, "no-such-style")); got != "#fb4934" {
		t.Fatalf("unknown style should fall back to gruvbox: %q", got)
	}
}

func TestHighlightLinesConcurrentMatchesSerial(t *testing.T) {
	SetStyle("gruvbox")
	t.Cleanup(func() { SetStyle("gruvbox") })
	source := "package main\n\n// greet says hi\nfunc main() {\n\tprintln(\"hi\", 42)\n}\n"
	want := HighlightLines("x.go", source)

	var wg sync.WaitGroup
	results := make([][][]view.HighlightSegment, 16)
	for index := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[index] = HighlightLines("x.go", source)
		}()
	}
	wg.Wait()
	for index, got := range results {
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("pass %d differs from the serial highlight", index)
		}
	}
}

func TestSetStyleAppliesToNextHighlight(t *testing.T) {
	SetStyle("gruvbox")
	t.Cleanup(func() { SetStyle("gruvbox") })
	source := "package main\n\nfunc main() {}\n"
	if got := keywordColor(t, HighlightLines("x.go", source)); got != "#fb4934" {
		t.Fatalf("gruvbox keyword = %q", got)
	}
	SetStyle("monokai")
	if got := keywordColor(t, HighlightLines("x.go", source)); got != "#66d9ef" {
		t.Fatalf("after SetStyle(monokai) keyword = %q", got)
	}
}

func TestHighlightLinesCoalescesEqualAdjacentStyles(t *testing.T) {
	SetStyle("gruvbox")
	t.Cleanup(func() { SetStyle("gruvbox") })
	source := "func handler(w http.ResponseWriter, r *http.Request) {\n\tvalue := compute(1, \"text\") // comment\n}\n"
	lines := HighlightLines("main.go", source)
	src := strings.Split(source, "\n")
	if len(lines) != len(src) {
		t.Fatalf("row count %d != %d", len(lines), len(src))
	}
	for rowIndex, row := range lines {
		var rebuilt strings.Builder
		for segmentIndex, seg := range row {
			if seg.Text == "" {
				t.Fatalf("line %d segment %d is empty", rowIndex, segmentIndex)
			}
			rebuilt.WriteString(seg.Text)
			if segmentIndex > 0 && sameSegmentStyle(row[segmentIndex-1], seg) {
				t.Fatalf("line %d adjacent segments %d and %d share style %+v: %q + %q",
					rowIndex, segmentIndex-1, segmentIndex, seg, row[segmentIndex-1].Text, seg.Text)
			}
		}
		if rebuilt.String() != src[rowIndex] {
			t.Fatalf("line %d mismatch: %q != %q", rowIndex, rebuilt.String(), src[rowIndex])
		}
	}
}

func TestFastLexersPreserveTextAndHighlightConstructs(t *testing.T) {
	SetStyle("gruvbox")
	t.Cleanup(func() { SetStyle("gruvbox") })

	cases := []struct {
		name    string
		content string
		checks  []struct {
			text  string
			color string
		}
	}{
		{
			name:    "sample.go",
			content: "package main\n\n/* block\ncomment */\nfunc greet(name string) bool {\n\traw := `line1\nline2`\n\treturn len(name) > 0 && true\n}\n// unterminated \"quote\n",
			checks: []struct{ text, color string }{
				{"func", "#fb4934"},
				{"string", "#fabd2f"},
				{"true", segmentFor(chroma.KeywordConstant).Color},
			},
		},
		{
			name:    "config.json",
			content: "{\n  \"name\": \"ntee\",\n  \"count\": -42.5e2,\n  \"enabled\": true,\n  \"empty\": null,\n  \"nested\": [1, 2, \"a\\\"b\"]\n}\n",
			checks: []struct{ text, color string }{
				{"\"name\"", segmentFor(chroma.NameTag).Color},
				{"\"ntee\"", segmentFor(chroma.LiteralStringDouble).Color},
				{"true", segmentFor(chroma.KeywordConstant).Color},
			},
		},
		{
			name:    "app.tsx",
			content: "import { ref } from 'vue';\n/* multi\nline */\nexport async function load(id: number): Promise<string> {\n  const msg = `hello ${id + 1} world\nnext`;\n  return msg ?? 'fallback';\n}\n",
			checks: []struct{ text, color string }{
				{"export", "#fb4934"},
				{"number", "#fabd2f"},
				{"'vue'", segmentFor(chroma.LiteralString).Color},
			},
		},
		{
			name:    "deploy.yaml",
			content: "---\n# top comment\nservice:\n  image: \"repo/app:1.0\"\n  replicas: 3\n  enabled: true\n  script: |\n    echo \"hello\"\n    exit 0\n  items:\n    - name: first # inline\n      tags: [a, b]\n",
			checks: []struct{ text, color string }{
				{"service", segmentFor(chroma.NameTag).Color},
				{"true", segmentFor(chroma.KeywordConstant).Color},
				{"# top comment", segmentFor(chroma.CommentSingle).Color},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines := HighlightLines(tc.name, tc.content)
			src := view.NormalizeLines(tc.content)
			if len(lines) != len(src) {
				t.Fatalf("row count %d != %d", len(lines), len(src))
			}
			for rowIndex, row := range lines {
				var rebuilt strings.Builder
				for segIndex, seg := range row {
					if seg.Text == "" {
						t.Fatalf("line %d seg %d empty", rowIndex, segIndex)
					}
					rebuilt.WriteString(seg.Text)
					if segIndex > 0 && sameSegmentStyle(row[segIndex-1], seg) {
						t.Fatalf("line %d adjacent segments share style: %q + %q", rowIndex, row[segIndex-1].Text, seg.Text)
					}
				}
				if rebuilt.String() != src[rowIndex] {
					t.Fatalf("line %d text mismatch: got %q want %q", rowIndex, rebuilt.String(), src[rowIndex])
				}
			}
			for _, check := range tc.checks {
				found := false
				for _, row := range lines {
					for _, seg := range row {
						if strings.Contains(seg.Text, check.text) && seg.Color == check.color {
							found = true
							break
						}
					}
				}
				if !found {
					t.Errorf("expected segment containing %q with color %q", check.text, check.color)
				}
			}
		})
	}
}

func TestFastLexersHandleIncompleteInputSafely(t *testing.T) {
	// Typing mid-token must never panic, loop infinitely, or drop characters.
	inputs := []struct{ file, content string }{
		{"a.go", "package main\nfunc f() { s := \"unterminated\nr := `raw\n/* block"},
		{"a.json", "{\"key\": \"unterminated\n\"k2\": -"},
		{"a.ts", "const s = `hello ${foo + `nested ${bar\n/* comment\n'str"},
		{"a.yaml", "key: |\n  line1\n  \"unterminated\n- : \n"},
	}
	for _, tc := range inputs {
		lines := HighlightLines(tc.file, tc.content)
		src := view.NormalizeLines(tc.content)
		if len(lines) != len(src) {
			t.Fatalf("%s: row count %d != %d", tc.file, len(lines), len(src))
		}
		for i, row := range lines {
			var b strings.Builder
			for _, seg := range row {
				b.WriteString(seg.Text)
			}
			if b.String() != src[i] {
				t.Fatalf("%s line %d: got %q want %q", tc.file, i, b.String(), src[i])
			}
		}
	}
}

func TestFastLexersAndNtdEdgeCases(t *testing.T) {
	SetStyle("gruvbox")
	t.Cleanup(func() { SetStyle("gruvbox") })

	// Go invalid UTF-8 byte must not swallow the following newline or tokens.
	goSrc := "\xff\nfunc main() {}\n"
	goLines := HighlightLines("bad.go", goSrc)
	if len(goLines) != 3 {
		t.Fatalf("go lines = %d, want 3", len(goLines))
	}
	if got := keywordColor(t, goLines[1:2]); got != "#fb4934" {
		t.Fatalf("func after invalid UTF-8 not highlighted as keyword: %q", got)
	}

	// TS regex literal containing quotes, comments, or '}' inside template interpolation.
	tsSrc := "const re = /https?:\\/\\//;\nconst s = `${x.replace(/}/g, '')}`;\nconst ok = 1;\n"
	tsLines := HighlightLines("re.ts", tsSrc)
	if len(tsLines) != 4 {
		t.Fatalf("ts lines = %d, want 4", len(tsLines))
	}
	foundConst := false
	for _, seg := range tsLines[2] {
		if seg.Text == "const" && seg.Color == "#fb4934" {
			foundConst = true
		}
	}
	if !foundConst {
		t.Fatalf("line after TS regex/template was corrupted: %+v", tsLines[2])
	}

	// YAML block scalar in list mapping and doubled single-quote key escape.
	yamlSrc := "steps:\n  - run: |\n      echo hi\n    name: Build\n'it''s': value\n"
	yamlLines := HighlightLines("ci.yaml", yamlSrc)
	if len(yamlLines) != 6 {
		t.Fatalf("yaml lines = %d, want 6", len(yamlLines))
	}
	nameKeyColored := false
	for _, seg := range yamlLines[3] {
		if seg.Text == "name" && seg.Color == segmentFor(chroma.NameTag).Color {
			nameKeyColored = true
		}
	}
	if !nameKeyColored {
		t.Fatalf("sibling YAML key after '- run: |' mis-highlighted: %+v", yamlLines[3])
	}
	quotedKeyColored := false
	for _, seg := range yamlLines[4] {
		if seg.Text == "'it''s'" && seg.Color == segmentFor(chroma.NameTag).Color {
			quotedKeyColored = true
		}
	}
	if !quotedKeyColored {
		t.Fatalf("single-quoted YAML key with '' escape not highlighted: %+v", yamlLines[4])
	}

	// JSON trailing backslash at EOL must not bleed string highlighting to next line.
	jsonLines := HighlightLines("bad.json", "{\"a\": \"unterminated\\\n\"b\": true}\n")
	if len(jsonLines) != 3 {
		t.Fatalf("json lines = %d, want 3", len(jsonLines))
	}
	foundBool := false
	for _, seg := range jsonLines[1] {
		if seg.Text == "true" && seg.Color == segmentFor(chroma.KeywordConstant).Color {
			foundBool = true
		}
	}
	if !foundBool {
		t.Fatalf("JSON line after trailing backslash bled string state: %+v", jsonLines[1])
	}

	// .ntd key named query: must lex as key (NameAttribute), not enter gqlHead.
	ntdLines := HighlightLines("req.ntd", "query: \"select 1\"\ncount: 42\n")
	if len(ntdLines) != 3 {
		t.Fatalf("ntd lines = %d, want 3", len(ntdLines))
	}
	foundNum := false
	for _, seg := range ntdLines[1] {
		if seg.Text == "42" && seg.Color == segmentFor(chroma.LiteralNumber).Color {
			foundNum = true
		}
	}
	if !foundNum {
		t.Fatalf(".ntd line after query: key was corrupted: %+v", ntdLines[1])
	}
}

// BenchmarkHighlightLines measures a whole-file tokenize at the sizes that
// decide whether the editor highlights synchronously or off the UI goroutine.
func BenchmarkHighlightLines(b *testing.B) {
	sources := map[string]string{
		"big.go":   "func handler%d(w http.ResponseWriter, r *http.Request) {\n\tvalue := compute(%d, \"text\") // comment\n\tif value > 3 { return }\n}\n",
		"big.ts":   "export function handler%d(request: Request): number {\n  const value = compute(%d, 'text'); // comment\n  return value > 3 ? 1 : 0;\n}\n",
		"big.yaml": "service%d:\n  image: \"repo/name:%d\"\n  ports: [80, 443]\n  enabled: true\n",
	}
	for _, kilobytes := range []int{16, 32, 64, 128, 512} {
		for name, template := range sources {
			var builder strings.Builder
			for index := 0; builder.Len() < kilobytes<<10; index++ {
				fmt.Fprintf(&builder, template, index, index)
			}
			content := builder.String()
			b.Run(fmt.Sprintf("%s/%dKB", name, kilobytes), func(b *testing.B) {
				for b.Loop() {
					HighlightLines(name, content)
				}
			})
		}
	}
}
