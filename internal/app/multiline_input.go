package app

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/nickooan/ntee-editor/internal/input"
)

// multiLineInput is a text input that holds several lines: the text and a
// rune offset cursor in it. Grep's query and the review's comment bar edit
// through it, so both take the same keys and draw the same way.
type multiLineInput struct {
	text   string
	cursor int // rune offset into text
}

// lineCol is the cursor as (line, column), both 0-based.
func (in multiLineInput) lineCol() (line, column int) {
	at := input.Clamp(in.cursor, 0, len([]rune(in.text)))
	for _, r := range []rune(in.text)[:at] {
		if r == '\n' {
			line++
			column = 0
			continue
		}
		column++
	}
	return line, column
}

// offsetAt is the rune offset of (line, column), the column clamped to the
// line like the editor's vertical move; column < 0 is the line's end.
func (in multiLineInput) offsetAt(line, column int) int {
	lines := strings.Split(in.text, "\n")
	line = input.Clamp(line, 0, len(lines)-1)
	offset := 0
	for index := range line {
		offset += len([]rune(lines[index])) + 1 // +1 for the newline
	}
	length := len([]rune(lines[line]))
	if column < 0 || column > length {
		column = length
	}
	return offset + column
}

// lineCount is how many lines the text has (an empty text has one).
func (in multiLineInput) lineCount() int { return strings.Count(in.text, "\n") + 1 }

// movedLine moves the cursor one line up or down, keeping its column; false
// when it is already on the first or last line, so a caller can hand the
// key to what lies beyond (grep's result list).
func (in multiLineInput) movedLine(dy int) (multiLineInput, bool) {
	line, column := in.lineCol()
	target := line + dy
	if target < 0 || target >= in.lineCount() {
		return in, false
	}
	in.cursor = in.offsetAt(target, column)
	return in, true
}

func (in multiLineInput) inserted(text string) multiLineInput {
	in.text, in.cursor = input.InsertAtCursor(in.text, in.cursor, text)
	return in
}

// pastedText normalises a bracketed paste: terminals send newlines as CR.
func pastedText(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

// isNewlineKey reports whether a key inserts a line break: Shift+Enter
// where the terminal reports it, Ctrl+J (a plain line feed) everywhere —
// a terminal without the enhanced keyboard protocol sends Shift+Enter as a
// bare Enter.
func isNewlineKey(key string) bool { return key == "shift+enter" || key == "ctrl+j" }

// editKey applies one editing key: ←/→, Home/End (of the cursor's line),
// Backspace, Delete, a newline key, Space, or typed text. changed says the
// text changed; handled false leaves the key to the caller (↑/↓, Enter,
// Esc, …).
func (in multiLineInput) editKey(msg tea.KeyPressMsg) (next multiLineInput, changed, handled bool) {
	key := msg.String()
	switch {
	case key == "left":
		in.cursor = input.MoveCursor(in.text, in.cursor, -1)
	case key == "right":
		in.cursor = input.MoveCursor(in.text, in.cursor, 1)
	case key == "home":
		line, _ := in.lineCol()
		in.cursor = in.offsetAt(line, 0)
	case key == "end":
		line, _ := in.lineCol()
		in.cursor = in.offsetAt(line, -1)
	case key == "backspace":
		text, at, ok := input.RemoveBeforeCursor(in.text, in.cursor)
		if !ok {
			return in, false, true
		}
		in.text, in.cursor = text, at
		return in, true, true
	case key == "delete":
		runes := []rune(in.text)
		if in.cursor >= len(runes) {
			return in, false, true
		}
		in.text = string(runes[:in.cursor]) + string(runes[in.cursor+1:])
		return in, true, true
	case isNewlineKey(key):
		return in.inserted("\n"), true, true
	case key == "space":
		return in.inserted(" "), true, true
	default:
		text := keyText(msg)
		if text == "" {
			return in, false, false
		}
		return in.inserted(text), true, true
	}
	return in, false, true
}

// multiLineInputRows draws the input one row per line, at most maxRows
// windowed around the cursor (preferring the tail): prompt on the first row
// (clippedPrompt, the same width, when lines above are cut), aligned
// padding on the rest, right-aligned text on the first row, every row padded
// to width.
func (in multiLineInput) rows(prompt, clippedPrompt, right string, maxRows, width int) []string {
	lines := strings.Split(in.text, "\n")
	cursorLine, cursorColumn := in.lineCol()
	start := max(0, len(lines)-maxRows)
	if cursorLine < start {
		start = cursorLine
	}
	end := min(len(lines), start+maxRows)
	promptWidth := lipgloss.Width(prompt)
	available := max(1, width-promptWidth)
	rows := make([]string, 0, end-start)
	for index := start; index < end; index++ {
		var body string
		if index == cursorLine {
			// Keep the cursor column visible when the line overflows,
			// reserving one cell for the cursor itself.
			runes, column := []rune(lines[index]), cursorColumn
			if len(runes) > available-1 {
				from := 0
				if column > available-1 {
					from = column - (available - 1)
				}
				to := min(len(runes), from+available-1)
				runes, column = runes[from:to], column-from
			}
			body = renderInputLine(string(runes), column)
		} else {
			body = statusTextStyle.Render(truncateRunes(lines[index], available))
		}
		var row string
		if index == start {
			shown := prompt
			if start > 0 {
				shown = clippedPrompt
			}
			row = promptStyle.Render(shown) + body
			if pad := width - lipgloss.Width(row) - lipgloss.Width(right); right != "" && pad > 0 {
				row += statusTextStyle.Render(strings.Repeat(" ", pad)) + overlayHintStyle.Render(right)
			}
		} else {
			row = statusTextStyle.Render(strings.Repeat(" ", promptWidth)) + body
		}
		if pad := width - lipgloss.Width(row); pad > 0 {
			row += statusTextStyle.Render(strings.Repeat(" ", pad))
		}
		rows = append(rows, row)
	}
	return rows
}
