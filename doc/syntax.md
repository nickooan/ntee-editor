# internal/syntax

**Introduction**

This package turns file content into colors. It wraps [chroma](https://github.com/alecthomas/chroma) tokenization and produces per-line `view.HighlightSegment` slices, which the app's renderers (`internal/app`, plus the OpenAPI and GraphQL preview renderers) turn into styled terminal output.

One constraint shapes everything here: tokenization is always whole-buffer. Chroma is stateful across lines — block comments, template literals, GraphQL selection sets — so lexing a single line in isolation would mis-color multi-line constructs. Callers hand in the full content and get back one segment list per line.

The package also ships two hand-written chroma lexers for ntee-r1quest's own languages, `.nts` (request scripts) and `.ntd` (data files), since no built-in lexer knows them.

**Architecture**

The pipeline is short: filename → lexer → tokens → per-line segments.

1. `LexerFor` picks a lexer by extension: custom ntee lexers first, then a pinned list of first-class languages, then chroma's filename matcher. No match means "render plain".
2. `HighlightLines` tokenizes the whole content and splits multi-line tokens across line buckets.
3. Each token type is mapped to a color/attribute combo drawn from the active chroma style (gruvbox by default, tuned), cached per token type for that one pass (`segmentLookup`).

File map:

- `syntax.go` — lexer resolution and the tokenize-and-bucket entry point.
- `fast_lexers.go` — native zero-regex tokenizers for high-frequency languages (Go via `go/scanner`, JSON, TypeScript/JavaScript, and YAML) plus the shared `lineHighlightBuilder` slab coalescer.
- `theme.go` — active chroma style, style selection, token-type → segment mapping.
- `ntee.go` — lexical fragments shared by the two ntee-r1quest languages (comments, macros, strings, primitives).
- `nts.go` — lexer for `.nts` request scripts.
- `ntd.go` — lexer for `.ntd` data files, including their GraphQL sugar.

**Functions**

### syntax.go

- `LexerFor(filename)` — resolves the lexer for a filename: custom `.nts`/`.ntd` lexers, then the `explicitLexers` extension map (Go, TypeScript, YAML, bash, GraphQL, ...), then chroma's own filename matcher. Returns nil when the file should render unstyled. Everything is wrapped in `chroma.Coalesce` so adjacent same-type tokens merge. Results are memoized in a mutex-guarded map (chroma's registry walk is expensive and this runs on every full re-highlight) — keyed by extension for the pinned tables, by basename for the registry fallback (chroma globs can match specific basenames like `CMakeLists.txt`).
- `HighlightLinesWithStyle(filename, content, styleName)` — the same output in a named style, for the inspect panel's style preview. It resolves the style itself and caches segments per call (`segmentLookup`). It never takes `styleMu` or touches `activeStyle`, so browsing styles can't recolor the editor. Both entry points share `highlightWith`, which takes the token→segment function.
- `HighlightLines(filename, content)` — the main entry point. For high-frequency languages (`fastTokenizerFor` in `fast_lexers.go`), `highlightWith` runs a native zero-regex tokenizer mapped onto `chroma.TokenType` so every chroma style renders identically at tens-to-hundreds of MB/s instead of chroma's ~1 ms/KB `regexp2` path; all other languages fall back to `LexerFor` and chroma's iterator. Both paths stream into `lineHighlightBuilder` (a flat 3-index-sliced segment slab that splits multi-line tokens and coalesces adjacent equal-style segments per line via `sameSegmentStyle`). It reads the active style once (`currentStyle`, the only `styleMu` hold) and caches segments for that pass alone, so parallel passes never contend on a lock per token. Normalizes line breaks first (`view.NormalizeLineBreaks`) so lone `\r` matches line counts. The result always has exactly as many rows as `view.NormalizeLines(content)` would produce; nil means "no lexer, render plain".

### fast_lexers.go

- `fastTokenizerFor(filename)` — selects the native tokenizer for `.go` (`tokenizeGo` via stdlib `go/scanner`), `.json` (`tokenizeJSON`), `.ts`/`.js`/`.mts`/`.cts`/`.mjs`/`.cjs` (`tokenizeTS`, tracking nested `${...}` template literal interpolation and regex literals), and `.yaml`/`.yml` (`tokenizeYAML`, tracking block scalars `|`/`>`). Returns nil for `.tsx`/`.jsx` and all other extensions so chroma handles them.
- `lineHighlightBuilder` — shared per-line segment slab builder (`emit`, `finish`) used by both native tokenizers and chroma's token iterator.

*Plus small helpers: `classifyGoToken`, `scanTemplateSegment`, `tokenizeYAMLLine`, `findYAMLMappingColon`, `tokenizeYAMLValue`, `classifyYAMLScalar`, `isYAMLNumber` — per-language token classification and scanning helpers.*

### theme.go

- `resolveStyle(name)` — maps a style name to its chroma style. Unknown names and the legacy `"terminal16"` fall back to the tuned gruvbox. Shared by `SetStyle` and the preview path.
- `SetStyle(name)` — selects the chroma style grammar colors come from (via `resolveStyle`). It drives only the token colors: the app maps the same style name to a palette for the rest of the UI (`internal/app/theme.go`). An `init` seeds gruvbox as the default; the inspect pane can switch styles at runtime. The style is mutex-guarded — highlighting also runs on `tea.Cmd` goroutines (grep, review loads, def-picker previews); a pass already running keeps the style it started with.
- `gruvboxTuned()` — derives chroma's gruvbox with red keywords/operators instead of orange, matching the classic vim/Sublime gruvbox look while keeping types gold; cached once via `sync.OnceValue`.
- `segmentFor(t)` — maps a chroma token type to a `view.HighlightSegment` (hex color, bold/italic/underline) in the active style, uncached (highlight passes use `segmentLookup` instead). `segmentLookup(style)` memoizes one style's segments in a map private to one pass, so it needs no lock. `segmentFromStyle` does the mapping for any style; `Style.Get` resolves category inheritance, so every token type lands on a concrete color.

### ntee.go

- `nteeSharedRules()` — the lexical fragments both ntee languages share: `//` comments, JSON-ish primitives, `@name(...)` macros with `or` defaults, and double-quoted strings that may span lines and interpolate macros. One subtlety documented in the source: `\n` must be its own token, because chroma anchors patterns at the current position and a greedy `\s+` would swallow the next line start and break `^`-anchored keyword rules.

*Plus a small helper: `rule` — builds a keyed `chroma.Rule`, since chroma's unkeyed literal style trips go vet outside chroma itself.*

### nts.go

- `ntsRules()` — rules for `.nts` request scripts. Statement keywords (`type`, `ref`, `url`, `header`, `auth`, `body`, ...) are reserved only at statement heads; inside `body { }` the same words are ordinary object keys, so the body state deliberately carries no keyword rules. `type` also colors the following HTTP-method token and `ref` the `.ntd` path.

### ntd.go

- `ntdRules()` — rules for `.ntd` data files: `key: value` entries plus the `query`/`mutation` GraphQL sugar. The GraphQL selection set is the only place `#` starts a comment, and `keyColon` is matched before `gqlStart` so a key literally named `query:` still lexes as a key.

*The lexer values themselves (`ntsLexer`, `ntdLexer`) are just `chroma.MustNewLexer` wiring around these rule functions.*
