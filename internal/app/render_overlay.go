package app

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"

	"github.com/nickooan/ntee-editor/internal/fuzzy"
	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/view"
)

var (
	modalStyle       lipgloss.Style
	modalTitleStyle  lipgloss.Style
	overlayHintStyle lipgloss.Style
	fuzzyBoldStyle   lipgloss.Style
	// whitespaceStyle fills the empty area around a Placed overlay box with the
	// theme background (v2 replaces WithWhitespaceBackground with a style).
	whitespaceStyle lipgloss.Style
)

func rebuildOverlayStyles() {
	modalStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1).
		Background(colBg).BorderBackground(colBg).BorderForeground(colComment)
	modalTitleStyle = lipgloss.NewStyle().Bold(true).Foreground(colFg).Background(colBg)
	overlayHintStyle = lipgloss.NewStyle().Foreground(colComment).Background(colBg)
	fuzzyBoldStyle = lipgloss.NewStyle().Bold(true).Foreground(colOrange).Background(colBg)
	whitespaceStyle = lipgloss.NewStyle().Background(colBg)
}

// splashSpinner holds the opening page's animation frames, indexed by
// splashFrame.
var splashSpinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// renderSplash is the cold-start opening page: name, version, and an animated
// indexing line, centered in the full frame while the file-tree index builds
// in the background. Any key skips it (see Update's splash guard).
func (m Model) renderSplash() string {
	title := modalTitleStyle.Foreground(colAqua).Render("ntee-editor")
	version := overlayHintStyle.Render(versionTag())
	spinner := splashSpinner[m.splashFrame%len(splashSpinner)]
	loading := modalTitleStyle.Render(spinner) + overlayHintStyle.Render(" building file tree…")
	root := overlayHintStyle.Render(truncateRunes(m.root, 48))

	boxWidth := input.Clamp(max(lipgloss.Width(loading), lipgloss.Width(root))+4, 24, max(24, m.width-2))
	box := modalStyle.Width(boxWidth + 2).Render(
		title + "\n" + version + "\n\n" + loading + "\n" + root,
	)
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box,
		lipgloss.WithWhitespaceStyle(whitespaceStyle))
}

// renderMessageOverlay centers a dismissible message box in the main pane.
func (m Model) renderMessageOverlay(width, height int) string {
	title := m.messageOverlay
	hint := "[enter] dismiss"
	boxWidth := input.Clamp(max(len([]rune(title)), len([]rune(hint)))+4, 20, max(20, width-2))
	box := modalStyle.Width(boxWidth + 2).Render(
		modalTitleStyle.Render(title) + "\n\n" + overlayHintStyle.Render(hint),
	)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box,
		lipgloss.WithWhitespaceStyle(whitespaceStyle))
}

// fuzzyPromptLabel is the overlay title. The uncommitted finder leads with how
// many files it lists ("32 uncommitted "), the whole list rather than the
// filtered matches, so it reads as the size of the change set.
func (m Model) fuzzyPromptLabel() string {
	if m.fuzzyPrompt == fuzzyPromptUncommitted || m.fuzzyPrompt == fuzzyPromptReview {
		return strconv.Itoa(len(m.fuzzyCorpus)) + " " + m.fuzzyPrompt
	}
	return m.fuzzyPrompt
}

const fuzzyMaxVisibleRows = 12

// fuzzyOverlayLayout holds the geometry shared by renderFuzzyOverlay and
// fuzzyOverlayRowAt so mouse hit-testing stays aligned with the rendered box.
type fuzzyOverlayLayout struct {
	boxWidth, rowWidth   int
	promptLine           string
	selected, start, end int
	boxLeft, boxTop      int
	firstRowY            int
}

func (m Model) fuzzyOverlayLayout(placeWidth, placeHeight int) fuzzyOverlayLayout {
	boxWidth := input.Clamp(placeWidth*8/10, 24, max(24, placeWidth-2))
	rowWidth := max(1, boxWidth-2)
	promptLabel := m.fuzzyPromptLabel()
	promptLine := promptStyle.Render(promptLabel) + renderInputLine(m.fuzzyQuery, utf8.RuneCountInString(m.fuzzyQuery))
	promptHeight := 1
	if utf8.RuneCountInString(promptLabel)+utf8.RuneCountInString(m.fuzzyQuery)+1 > rowWidth {
		rendered := modalStyle.Width(boxWidth + 2).Render(promptLine)
		promptHeight = max(1, strings.Count(rendered, "\n")-1)
	}
	selected, start, end := listWindow(len(m.fuzzyMatches), m.fuzzyIndex, fuzzyMaxVisibleRows)
	contentHeight := promptHeight + 1
	if end > start {
		contentHeight = promptHeight + 1 + (end - start)
	}
	boxHeight := contentHeight + 2
	boxLeft := m.sidebarWidth() + 1 + max(0, placeWidth-(boxWidth+2))/2
	boxTop := 2 + max(0, placeHeight-boxHeight)/2
	return fuzzyOverlayLayout{
		boxWidth:   boxWidth,
		rowWidth:   rowWidth,
		promptLine: promptLine,
		selected:   selected,
		start:      start,
		end:        end,
		boxLeft:    boxLeft,
		boxTop:     boxTop,
		firstRowY:  boxTop + 1 + promptHeight + 1,
	}
}

// fuzzyOverlayRowAt maps a terminal cell (x, y) to the fuzzyMatches index drawn
// there, or ok=false when the cell is outside the visible match rows.
func (m Model) fuzzyOverlayRowAt(x, y int) (int, bool) {
	if len(m.fuzzyMatches) == 0 {
		return 0, false
	}
	layout := m.fuzzyOverlayLayout(m.mainPaneWidth()-4, m.bodyHeight()-2)
	if x < layout.boxLeft+1 || x >= layout.boxLeft+1+layout.boxWidth {
		return 0, false
	}
	row := y - layout.firstRowY
	if row < 0 || layout.start+row >= layout.end {
		return 0, false
	}
	return layout.start + row, true
}

// renderFuzzyOverlay draws the fuzzy file finder (Ctrl+P goto / Ctrl+U
// uncommitted — fuzzyPrompt labels the source): query input on top, matches
// beneath with the matched runes bold.
func (m Model) renderFuzzyOverlay(width, height int) string {
	layout := m.fuzzyOverlayLayout(width, height)

	var b strings.Builder
	b.WriteString(layout.promptLine + "\n")

	if len(m.fuzzyMatches) == 0 {
		if m.corpusRebuilding && m.corpusBuiltAt.IsZero() {
			b.WriteString(overlayHintStyle.Render("(indexing repository…)"))
		} else {
			b.WriteString(overlayHintStyle.Render("(no matches)"))
		}
	}

	searchText := m.fuzzySearchText()
	for i := layout.start; i < layout.end; i++ {
		match := m.fuzzyMatches[i]
		cand := m.fuzzyCorpus[match.Index]
		// Matched positions are computed here, only for the visible rows, rather
		// than for every match during Filter.
		positions := fuzzy.Positions(searchText, cand)
		row := renderFuzzyRow(cand.Text, positions, layout.rowWidth, i == layout.selected)
		b.WriteString("\n" + row)
	}

	box := modalStyle.Width(layout.boxWidth + 2).Render(b.String())
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box,
		lipgloss.WithWhitespaceStyle(whitespaceStyle))
}

// renderDefPickOverlay lists multiple definition hits: `name.ext:LINE` with
// the containing directory, pick with ↑/↓ + Enter.
func (m Model) renderDefPickOverlay(width, height int) string {
	const maxRows = 10
	boxWidth := input.Clamp(width*7/10, 30, max(30, width-2))
	rowWidth := max(1, boxWidth-2)

	var b strings.Builder
	b.WriteString(modalTitleStyle.Render(padTo(truncateRunes(m.defPickTitle, rowWidth), rowWidth)) + "\n")
	b.WriteString(overlayHintStyle.Render(padTo("↑/↓ choose · enter jump · esc cancel", rowWidth)) + "\n")

	// A small code preview of the selected candidate, like the grep overlay's
	// top pane but compact.
	const previewH = 5
	if len(m.defPickPrevLines) > 0 {
		sel := m.defPickItems[input.Clamp(m.defPickIndex, 0, max(0, len(m.defPickItems)-1))]
		b.WriteString("\n")
		for _, row := range renderPreviewRows(m.defPickPrevLines, m.defPickPrevHl, m.defPickRe, sel.line, previewH, rowWidth, m.tabWidthFor(sel.rel)) {
			b.WriteString(row + "\n")
		}
		b.WriteString(overlayHintStyle.Render(strings.Repeat("─", rowWidth)))
	}

	selected, start, end := listWindow(len(m.defPickItems), m.defPickIndex, maxRows)
	for i := start; i < end; i++ {
		c := m.defPickItems[i]
		dir := path.Dir(c.rel)
		if dir == "." {
			dir = ""
		}
		name := fmt.Sprintf("%s:%d", path.Base(c.rel), c.line+1)
		b.WriteString("\n")
		if i == selected {
			row := padTo(truncateRunes(" "+name+"  "+dir, rowWidth), rowWidth)
			b.WriteString(selectedEntryStyle.Render(row))
			continue
		}
		row := suggestionFileStyle.Render(" " + name)
		rest := rowWidth - lipgloss.Width(row)
		if rest > 0 {
			b.WriteString(row + overlayHintStyle.Render(padTo(truncateRunes("  "+dir, rest), rest)))
		} else {
			b.WriteString(row)
		}
	}

	box := modalStyle.Width(boxWidth + 2).Render(b.String())
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box,
		lipgloss.WithWhitespaceStyle(whitespaceStyle))
}

// renderPreviewRows renders a syntax-colored window of lines with the target
// line ~40% down; matches of re render via the search pipeline, the first
// match on the target line in the focused (orange) style. Shared by the grep
// overlay and the definition/references picker.
func renderPreviewRows(lines []string, hl [][]view.HighlightSegment, re *regexp.Regexp,
	targetLine, height, innerW, tabWidth int) []string {
	blank := baseStyle.Render(strings.Repeat(" ", innerW))
	rows := make([]string, 0, height)
	start := input.Clamp(targetLine-height*4/10, 0, max(0, len(lines)-height))
	gutterW := len(strconv.Itoa(len(lines)))
	contentW := max(1, innerW-gutterW-3)
	for i := start; i < start+height; i++ {
		if i >= len(lines) {
			rows = append(rows, blank)
			continue
		}
		var segs []view.HighlightSegment
		if hl != nil && i < len(hl) {
			segs = hl[i]
		}
		var matches []view.LineMatch
		if re != nil {
			for _, loc := range re.FindAllStringIndex(lines[i], -1) {
				if loc[0] == loc[1] {
					continue
				}
				idx := -1 // gold
				if i == targetLine && len(matches) == 0 {
					idx = 0 // the target renders focused (orange)
				}
				matches = append(matches, view.LineMatch{
					SearchMatch: view.SearchMatch{LineIndex: i, Start: loc[0], End: loc[1]},
					MatchIndex:  idx,
				})
			}
		}
		num := renderStyledRun(gutterStyle, pad(strconv.Itoa(i+1), gutterW)+" │ ")
		rows = append(rows, num+renderSearchLine(lines[i], segs, matches, nil, 0, 0, contentW, tabWidth))
	}
	return rows
}

// grepMaxInputRows caps how many rows of a multi-line query the grep overlay
// displays; the window follows the cursor line, preferring the tail.
const grepMaxInputRows = 3

// renderGrepInputRows renders the grep query one row per line (the shared
// multiLineInput rows): prompt and right-aligned count on the first row, a
// "grep…" prompt when lines above are clipped.
func renderGrepInputRows(query string, cursor int, count string, innerW int) []string {
	return multiLineInput{text: query, cursor: cursor}.rows("grep ", "grep…", count, grepMaxInputRows, innerW)
}

// grepOverlayLayout holds the geometry shared by renderGrepOverlay and
// grepOverlayRowAt so mouse hit-testing stays aligned with the rendered box.
type grepOverlayLayout struct {
	boxWidth             int
	innerW, innerH       int
	previewH             int
	inputRows            []string
	selected, start, end int
	boxLeft, boxTop      int
	firstRowY            int
}

func (m Model) grepCountLabel() string {
	switch {
	case m.grep.loading:
		return fmt.Sprintf("indexing %d/%d files…", len(m.grep.files), len(m.corpus))
	case m.grep.resultsGen != m.grep.searchGen:
		return "searching…"
	default:
		return fmt.Sprintf("%d results", len(m.grep.results))
	}
}

func (m Model) grepOverlayLayout(placeWidth, placeHeight int) grepOverlayLayout {
	boxWidth := input.Clamp(placeWidth*9/10, 40, max(40, placeWidth-2))
	boxHeight := max(12, placeHeight-2)
	innerW := max(1, boxWidth-2)
	innerH := max(8, boxHeight-2)
	previewH := innerH * 6 / 10
	listH := innerH - previewH - 1 // one divider row
	inputRows := renderGrepInputRows(m.grep.query, m.grep.cursor, m.grepCountLabel(), innerW)
	selected, start, end := listWindow(len(m.grep.results), m.grep.index, listH-len(inputRows))
	renderedBoxHeight := innerH + 2
	boxLeft := m.sidebarWidth() + 1 + max(0, placeWidth-(boxWidth+2))/2
	boxTop := 2 + max(0, placeHeight-renderedBoxHeight)/2
	return grepOverlayLayout{
		boxWidth:  boxWidth,
		innerW:    innerW,
		innerH:    innerH,
		previewH:  previewH,
		inputRows: inputRows,
		selected:  selected,
		start:     start,
		end:       end,
		boxLeft:   boxLeft,
		boxTop:    boxTop,
		firstRowY: boxTop + 1 + previewH + 1 + len(inputRows),
	}
}

// grepOverlayRowAt maps a terminal cell (x, y) to the m.grep.results index
// drawn there, or ok=false when the cell is outside the visible result rows.
func (m Model) grepOverlayRowAt(x, y int) (int, bool) {
	if len(m.grep.results) == 0 {
		return 0, false
	}
	layout := m.grepOverlayLayout(m.mainPaneWidth()-4, m.bodyHeight()-2)
	if x < layout.boxLeft+1 || x >= layout.boxLeft+1+layout.boxWidth {
		return 0, false
	}
	row := y - layout.firstRowY
	if row < 0 || layout.start+row >= layout.end {
		return 0, false
	}
	return layout.start + row, true
}

// renderGrepOverlay draws the repo-wide content search: top ~60% is a
// syntax-colored preview of the selected hit (match highlighted), bottom ~40%
// is the query input plus the result list.
func (m Model) renderGrepOverlay(width, height int) string {
	layout := m.grepOverlayLayout(width, height)
	innerW, innerH, previewH := layout.innerW, layout.innerH, layout.previewH

	blank := baseStyle.Render(strings.Repeat(" ", innerW))
	rows := make([]string, 0, innerH)

	// --- top: preview of the selected hit ---
	// The preview highlights per line, so a pattern containing a literal
	// newline can never match there; highlight the first query line instead
	// so the hit's start line still lights up.
	previewQuery := m.grep.query
	if i := strings.IndexByte(previewQuery, '\n'); i >= 0 {
		previewQuery = previewQuery[:i]
	}
	re := m.grepPreviewRC.multiline(previewQuery)
	file, hit, ok := m.grepSelectedFile()
	if ok && m.grep.prevLines != nil {
		rows = append(rows, renderPreviewRows(m.grep.prevLines, m.grep.hl, re, hit.line, previewH, innerW, m.tabWidthFor(file.rel))...)
	} else {
		msg := "Type at least 2 characters to search the repo."
		switch {
		case m.grep.loading:
			msg = "Indexing repository…"
		case m.grep.resultsGen != m.grep.searchGen:
			msg = "Searching…"
		case len([]rune(m.grep.query)) >= 2:
			msg = "No matches."
		}
		rows = append(rows, overlayHintStyle.Render(padTo(" "+msg, innerW)))
		for len(rows) < previewH {
			rows = append(rows, blank)
		}
	}

	rows = append(rows, overlayHintStyle.Render(strings.Repeat("─", innerW)))

	// --- bottom: query input + result rows ---
	rows = append(rows, layout.inputRows...)

	for i := layout.start; i < layout.end; i++ {
		h := m.grep.results[i]
		dir := path.Dir(h.rel)
		if dir == "." {
			dir = ""
		}
		name := fmt.Sprintf("%s:%d", path.Base(h.rel), h.line+1)
		if i == layout.selected {
			rows = append(rows, selectedEntryStyle.Render(padTo(truncateRunes(" "+name+"  "+dir, innerW), innerW)))
			continue
		}
		row := suggestionFileStyle.Render(" " + name)
		if rest := innerW - lipgloss.Width(row); rest > 0 {
			row += overlayHintStyle.Render(padTo(truncateRunes("  "+dir, rest), rest))
		}
		rows = append(rows, row)
	}
	for len(rows) < innerH {
		rows = append(rows, blank)
	}

	box := modalStyle.Width(layout.boxWidth + 2).Render(strings.Join(rows[:innerH], "\n"))
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box,
		lipgloss.WithWhitespaceStyle(whitespaceStyle))
}

// renderFuzzyRow renders one candidate path, bolding the matched rune
// positions; the selected row is reversed whole. Directory candidates (trailing
// "/") render in the tree's directory color.
func renderFuzzyRow(path string, positions []int, width int, selected bool) string {
	if width < 1 {
		width = 1
	}
	if selected {
		chunk, _, taken := sliceRuneWindow(path, 0, width-1)
		var builder strings.Builder
		builder.Grow(len(chunk) + width + 32)
		if cachedRunEnds.selectedEntry.ok && !strings.ContainsAny(chunk, "\t\n\r") {
			builder.WriteString(cachedRunEnds.selectedEntry.open)
			builder.WriteByte(' ')
			builder.WriteString(chunk)
			writeSpaces(&builder, max(0, width-1-taken))
			builder.WriteString(cachedRunEnds.selectedEntry.close)
			return builder.String()
		}
		return selectedEntryStyle.Render(padTo(truncateRunes(" "+path, width), width))
	}
	textStyle, textEnds := baseStyle, cachedRunEnds.base
	if strings.HasSuffix(path, "/") {
		textStyle, textEnds = dirStyle, cachedRunEnds.dir
	}
	chunk, _, taken := sliceRuneWindow(path, 0, width-1)

	var builder strings.Builder
	builder.Grow(len(chunk) + width + len(positions)*24 + 32)
	writeRunEndsSpaces(&builder, cachedRunEnds.base, baseStyle, 1)

	// positions is strictly ascending: walk chunk once with a cursor over
	// positions instead of allocating a map[int]bool and []rune(path).
	posIndex := 0
	runeIndex := 0
	byteOffset := 0
	for byteOffset < len(chunk) {
		for posIndex < len(positions) && positions[posIndex] < runeIndex {
			posIndex++
		}
		isMatch := posIndex < len(positions) && positions[posIndex] == runeIndex
		runStartByte := byteOffset
		for byteOffset < len(chunk) {
			for posIndex < len(positions) && positions[posIndex] < runeIndex {
				posIndex++
			}
			curMatch := posIndex < len(positions) && positions[posIndex] == runeIndex
			if curMatch != isMatch {
				break
			}
			_, size := utf8.DecodeRuneInString(chunk[byteOffset:])
			byteOffset += size
			runeIndex++
		}
		if isMatch {
			writeRunEnds(&builder, cachedRunEnds.fuzzyBold, fuzzyBoldStyle, chunk[runStartByte:byteOffset])
		} else {
			writeRunEnds(&builder, textEnds, textStyle, chunk[runStartByte:byteOffset])
		}
	}
	if pad := width - 1 - taken; pad > 0 {
		writeRunEndsSpaces(&builder, cachedRunEnds.base, baseStyle, pad)
	}
	return builder.String()
}
