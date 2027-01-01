package app

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/lsp"
)

func TestStatusBarClickOpensFullNoticeOverlayAndEscCloses(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.width, m.height = 80, 26
	m = m.openFileAt("main.go")
	longNotice := "external build notification: completed compilation across workspace modules with 14 packages verified and zero regressions detected in final summary"
	m.notice = longNotice

	spans := m.statusMessageSpans()
	if len(spans) != 1 || spans[0].kind != statusSpanNotice {
		t.Fatalf("expected 1 notice span, got %+v", spans)
	}
	// Click inside the visible portion of the truncated notice on the status row.
	clickX := min(spans[0].startX+4, m.width-1)
	m = click(m, clickX, m.statusBarRowY())

	if m.topOverlay() != overlayStatusMessage {
		t.Fatalf("expected overlayStatusMessage to open, got %v", m.topOverlay())
	}
	plain := ansi.Strip(m.render())
	for _, want := range []string{"● Message", "external build notification:", "zero regressions detected", "final summary", "esc close"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("overlay missing %q:\n%s", want, plain)
		}
	}

	// Esc closes the overlay without wiping m.notice until the next normal key.
	m = key(m, keyPress(tea.KeyEsc))
	if m.topOverlay() != overlayNone {
		t.Fatalf("Esc should close overlayStatusMessage, got %v", m.topOverlay())
	}
	if m.notice != longNotice {
		t.Fatalf("Esc on status message overlay should leave m.notice visible for re-opening, got %q", m.notice)
	}
	// A subsequent normal keypress clears m.notice as usual.
	m = key(m, keyPress(tea.KeyRight))
	if m.notice != "" {
		t.Fatalf("next normal keypress should clear m.notice, got %q", m.notice)
	}
}

func TestStatusBarClickOpensErrorAndCombinedMessages(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.width, m.height = 90, 28
	m = m.openFileAt("main.go")
	m.errText = "git diff failed: fatal: ambiguous argument 'HEAD~999': unknown revision or path not in the working tree"
	m.notice = "reverted to working copy view after git failure"

	spans := m.statusMessageSpans()
	var errSpan *statusMessageSpan
	for i := range spans {
		if spans[i].kind == statusSpanError {
			errSpan = &spans[i]
			break
		}
	}
	if errSpan == nil {
		t.Fatalf("expected error span in %+v", spans)
	}
	// Even if errSpan starts after notice, clicking on notice still shows both
	// error and notice so nothing pushed off-screen is lost.
	m = click(m, spans[0].startX+2, m.statusBarRowY())
	if m.topOverlay() != overlayStatusMessage {
		t.Fatalf("expected overlayStatusMessage, got %v", m.topOverlay())
	}
	if len(m.statusMessage.entries) != 2 {
		t.Fatalf("expected both notice and error entries, got %+v", m.statusMessage.entries)
	}
	plain := ansi.Strip(m.render())
	for _, want := range []string{"✗ Error · Message", "✗ Error", "● Message", "ambiguous argument 'HEAD~999'", "reverted to working copy view"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("combined overlay missing %q:\n%s", want, plain)
		}
	}
}

func TestStatusBarClickOutsideMessageDoesNotOpenOverlay(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.width, m.height = 100, 26
	m = m.openFileAt("main.go")
	m.notice = "saved"

	// Clicking column 1 ("@edit") is outside the message span.
	m = click(m, 1, m.statusBarRowY())
	if m.topOverlay() != overlayNone {
		t.Fatalf("clicking prompt should not open overlay, got %v", m.topOverlay())
	}

	// Clicking past the end of the short notice is also outside the span.
	spans := m.statusMessageSpans()
	if len(spans) != 1 {
		t.Fatalf("expected 1 span, got %+v", spans)
	}
	m = click(m, spans[0].endX+2, m.statusBarRowY())
	if m.topOverlay() != overlayNone {
		t.Fatalf("clicking past notice span should not open overlay, got %v", m.topOverlay())
	}
}

func TestStatusBarClickWorksAcrossModes(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.width, m.height = 100, 26

	modes := []struct {
		name  string
		setup func(Model) Model
	}{
		{
			name: "query",
			setup: func(m Model) Model {
				m.mode = modeQuery
				m.errText = "external open: path escapes workspace root and was refused"
				return m
			},
		},
		{
			name: "exec",
			setup: func(m Model) Model {
				m = m.openFileAt("main.go")
				m.mode = modeExec
				m.errText = "unknown command 'frobnicate': try copy, jump, tab, git"
				return m
			},
		},
		{
			name: "inspect",
			setup: func(m Model) Model {
				m = m.openFileAt("main.go")
				m.mode = modeInspect
				m.notice = "ntee-db compacted successfully across 42 buckets"
				return m
			},
		},
		{
			name: "diff",
			setup: func(m Model) Model {
				m = m.openFileAt("main.go")
				m.mode = modeDiff
				m.errText = "cannot jump from a removed line in this hunk"
				return m
			},
		},
		{
			name: "blame",
			setup: func(m Model) Model {
				m = m.openFileAt("main.go")
				m.mode = modeBlame
				m.errText = "git blame timed out after 10 seconds on repository"
				return m
			},
		},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			cur := tc.setup(m)
			spans := cur.statusMessageSpans()
			if len(spans) == 0 {
				t.Fatalf("%s: expected clickable status message span", tc.name)
			}
			cur = click(cur, min(spans[0].startX+1, cur.width-1), cur.statusBarRowY())
			if cur.topOverlay() != overlayStatusMessage {
				t.Fatalf("%s: click at (%d, %d) did not open overlay", tc.name, spans[0].startX+1, cur.statusBarRowY())
			}
			cur = key(cur, keyPress(tea.KeyEsc))
			if cur.topOverlay() != overlayNone {
				t.Fatalf("%s: Esc did not close overlay", tc.name)
			}
		})
	}
}

func TestStatusBarClickOpensFullLineDiagnostic(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.width, m.height = 120, 26
	m = m.openFileAt("main.go")
	m.edit.cy = 2
	longDiag := "cannot use variable of type map[string]interface{} as argument of type config.ResolvedSettings in call to ApplyWorkspaceSettings"
	items := []lsp.Diagnostic{
		{Line: 2, Severity: 1, Message: longDiag},
		{Line: 2, Severity: 2, Message: "redundant type conversion on the same line"},
	}
	m.diags[m.openRel] = items
	m.diagIndex[m.openRel] = indexDiagnostics(items)

	spans := m.statusMessageSpans()
	var diagSpan *statusMessageSpan
	for i := range spans {
		if spans[i].kind == statusSpanDiagnostic {
			diagSpan = &spans[i]
			break
		}
	}
	if diagSpan == nil {
		t.Fatalf("expected diagnostic span in %+v", spans)
	}
	m = click(m, diagSpan.startX+2, m.statusBarRowY())
	if m.topOverlay() != overlayStatusMessage {
		t.Fatalf("expected overlayStatusMessage on diagnostic click, got %v", m.topOverlay())
	}
	if len(m.statusMessage.entries) != 2 {
		t.Fatalf("expected both diagnostics on line 2, got %d", len(m.statusMessage.entries))
	}
	plain := ansi.Strip(m.render())
	for _, want := range []string{"ApplyWorkspaceSettings", "redundant type conversion", "Ln 3"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("diagnostic overlay missing %q:\n%s", want, plain)
		}
	}
}

func TestStatusMessageOverlayScrollCopyAndClickOutside(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.width, m.height = 90, 20
	m = m.openFileAt("main.go")
	var copied string
	m.copyClipboard = func(text string) error { copied = text; return nil }

	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("detail line %02d: diagnostic context payload", i))
	}
	fullError := strings.Join(lines, "\n")
	m.errText = fullError

	// Multi-line errText must not add extra status rows.
	if rows := strings.Count(m.renderStatusLine(), "\n") + 1; rows != m.statusRowCount() {
		t.Fatalf("multi-line errText broke statusRowCount: got %d rows, want %d", rows, m.statusRowCount())
	}

	spans := m.statusMessageSpans()
	m = click(m, spans[0].startX+2, m.statusBarRowY())
	if m.topOverlay() != overlayStatusMessage {
		t.Fatalf("expected overlay open")
	}

	plain := ansi.Strip(m.render())
	if !strings.Contains(plain, "detail line 01") || !strings.Contains(plain, "more") {
		t.Fatalf("expected first line and scroll indicator:\n%s", plain)
	}

	// Scroll down with key and mouse wheel.
	m = key(m, keyPress(tea.KeyDown))
	if m.statusMessage.scroll != 1 {
		t.Fatalf("down should scroll to 1, got %d", m.statusMessage.scroll)
	}
	m = wheel(m, tea.MouseWheelDown)
	if m.statusMessage.scroll != 1+wheelScrollLines {
		t.Fatalf("wheel down should scroll by %d, got %d", wheelScrollLines, m.statusMessage.scroll)
	}
	m = key(m, keyPress(tea.KeyEnd))
	plainEnd := ansi.Strip(m.render())
	if !strings.Contains(plainEnd, "detail line 30") {
		t.Fatalf("End should reach the last line:\n%s", plainEnd)
	}
	m = key(m, keyPress(tea.KeyHome))
	if m.statusMessage.scroll != 0 {
		t.Fatalf("Home should return to 0, got %d", m.statusMessage.scroll)
	}

	// Press c to copy the full untruncated message.
	m = key(m, typeRune('c'))
	if copied != fullError {
		t.Fatalf("copied mismatch: got %d bytes, want %d bytes", len(copied), len(fullError))
	}
	if !strings.Contains(ansi.Strip(m.render()), "✓ copied") {
		t.Fatalf("expected copied indicator in overlay header")
	}

	// Paste while open must not leak into the edit buffer.
	beforeBuf := m.edit.contentJoined()
	next, _ := m.Update(tea.PasteMsg{Content: "leaked"})
	m = next.(Model)
	if m.edit.contentJoined() != beforeBuf {
		t.Fatal("paste leaked into edit buffer under status message overlay")
	}

	// Click inside the box keeps it open; click outside closes it.
	layout := m.statusMessageLayout(m.mainPaneWidth()-4, m.bodyHeight()-2)
	m = click(m, layout.boxLeft+2, layout.boxTop+1)
	if m.topOverlay() != overlayStatusMessage {
		t.Fatal("clicking inside modal box should keep it open")
	}
	m = click(m, 0, 1) // sidebar, outside modal box
	if m.topOverlay() != overlayNone {
		t.Fatal("clicking outside modal box should close it")
	}
}

func TestStatusMessageOverlayNarrowAndWideRunesFitWidth(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.width, m.height = 46, 14
	m = m.openFileAt("main.go")
	m.errText = "错误消息：" + strings.Repeat("非常长的错误信息路径/internal/app/", 6) + "结束"
	m.statusMessage = statusMessageOverlay{
		open: true,
		entries: []statusMessageEntry{{
			severity: statusMessageError,
			label:    "Error",
			body:     m.errText,
		}},
	}
	placeWidth, placeHeight := m.mainPaneWidth()-4, m.bodyHeight()-2
	rendered := m.renderStatusMessageOverlay(placeWidth, placeHeight)
	for i, line := range strings.Split(rendered, "\n") {
		if w := lipgloss.Width(line); w > placeWidth {
			t.Fatalf("row %d exceeds placeWidth (%d > %d): %q", i, w, placeWidth, ansi.Strip(line))
		}
	}
}
