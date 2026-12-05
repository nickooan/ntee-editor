package app

import (
	"image/color"
	"reflect"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
)

// styleRunKey fingerprints a plain text style — colours and text attributes,
// no box (width, padding, border, …): for such a style, all lipgloss writes
// around a single line of text is a fixed opening and closing sequence.
type styleRunKey struct {
	foreground, background color.Color
	bold, italic, faint    bool
	reverse, blink         bool
}

// styleRunEnds caches runEnds per styleRunKey. Rows render on the UI
// goroutine, but previews and review documents render on tea.Cmd goroutines
// too, so reads take an RLock instead of sync.Map (which would box the
// 48-byte styleRunKey struct onto the heap on every lookup).
var (
	styleRunMu   sync.RWMutex
	styleRunEnds = map[styleRunKey]runEnds{}
)

func clearStyleRunEnds() {
	styleRunMu.Lock()
	clear(styleRunEnds)
	styleRunMu.Unlock()
}

// styledRunEnds resolves and caches a plain text style's opening/closing ANSI
// escape sequences.
func styledRunEnds(style lipgloss.Style) runEnds {
	key, plain := styleRunKeyOf(style)
	if !plain {
		return runEnds{}
	}
	styleRunMu.RLock()
	ends, known := styleRunEnds[key]
	styleRunMu.RUnlock()
	if known {
		return ends
	}
	ends = runEndsOfStyle(style)
	styleRunMu.Lock()
	styleRunEnds[key] = ends
	styleRunMu.Unlock()
	return ends
}

// renderStyledRun is style.Render(text) for a single-line text, through the
// style's cached escape ends when it is a plain text style: the gutters and
// end-of-line fills of every visible row would otherwise each go through
// lipgloss's full measure / wrap / align / border pipeline every frame.
func renderStyledRun(style lipgloss.Style, text string) string {
	if strings.ContainsAny(text, "\t\n\r") {
		return style.Render(text)
	}
	ends := styledRunEnds(style)
	if !ends.ok {
		return style.Render(text)
	}
	return ends.open + text + ends.close
}

// writeStyledRun appends renderStyledRun(style, text) directly into builder.
func writeStyledRun(builder *strings.Builder, style lipgloss.Style, text string) {
	if strings.ContainsAny(text, "\t\n\r") {
		builder.WriteString(style.Render(text))
		return
	}
	ends := styledRunEnds(style)
	if !ends.ok {
		builder.WriteString(style.Render(text))
		return
	}
	builder.WriteString(ends.open)
	builder.WriteString(text)
	builder.WriteString(ends.close)
}

// writeStyledSpaces appends count styled spaces directly into builder without
// allocating an intermediate strings.Repeat string.
func writeStyledSpaces(builder *strings.Builder, style lipgloss.Style, count int) {
	if count <= 0 {
		return
	}
	ends := styledRunEnds(style)
	if !ends.ok {
		builder.WriteString(style.Render(strings.Repeat(" ", count)))
		return
	}
	builder.WriteString(ends.open)
	writeSpaces(builder, count)
	builder.WriteString(ends.close)
}

// writeTabExpanded writes text into builder, expanding each '\t' to tabWidth
// spaces without allocating a replacement string.
func writeTabExpanded(builder *strings.Builder, text string, tabWidth int) {
	if strings.IndexByte(text, '\t') < 0 {
		builder.WriteString(text)
		return
	}
	rest := text
	for {
		before, after, found := strings.Cut(rest, "\t")
		builder.WriteString(before)
		if !found {
			break
		}
		writeSpaces(builder, tabWidth)
		rest = after
	}
}

func styleRunKeyOf(style lipgloss.Style) (styleRunKey, bool) {
	if style.GetUnderline() || style.GetStrikethrough() || style.GetUnderlineSpaces() || style.GetStrikethroughSpaces() ||
		style.GetWidth() > 0 || style.GetHeight() > 0 || style.GetMaxWidth() > 0 || style.GetMaxHeight() > 0 ||
		style.GetHorizontalFrameSize() > 0 || style.GetVerticalFrameSize() > 0 || style.GetTransform() != nil {
		return styleRunKey{}, false
	}
	if link, _ := style.GetHyperlink(); link != "" {
		return styleRunKey{}, false
	}
	foreground, background := style.GetForeground(), style.GetBackground()
	if !comparableColor(foreground) || !comparableColor(background) {
		return styleRunKey{}, false
	}
	return styleRunKey{
		foreground: foreground, background: background,
		bold: style.GetBold(), italic: style.GetItalic(), faint: style.GetFaint(),
		reverse: style.GetReverse(), blink: style.GetBlink(),
	}, true
}

// comparableColor guards the map key: a colour type that is not comparable
// would panic as part of one. The type switch avoids reflect.TypeOf for all
// standard color.Color implementations lipgloss produces.
func comparableColor(value color.Color) bool {
	switch value.(type) {
	case nil, color.RGBA, color.NRGBA, color.RGBA64, color.NRGBA64,
		color.Gray, color.Gray16, color.Alpha, color.Alpha16,
		lipgloss.NoColor:
		return true
	default:
		return reflect.TypeOf(value).Comparable()
	}
}

func runEndsOfStyle(style lipgloss.Style) runEnds {
	const sentinel = "X"
	rendered := style.Render(sentinel)
	if strings.Count(rendered, sentinel) != 1 {
		return runEnds{}
	}
	open, close, _ := strings.Cut(rendered, sentinel)
	return runEnds{open: open, close: close, ok: true}
}
