package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"gopkg.in/yaml.v3"

	"github.com/nickooan/ntee-editor/internal/config"
	"github.com/nickooan/ntee-editor/internal/lsp"
	"github.com/nickooan/ntee-editor/internal/store"
	"github.com/nickooan/ntee-editor/internal/syntax"
	"github.com/nickooan/ntee-editor/internal/view"
)

// fakeMaintBackend wraps Memory with scriptable maintenance methods.
type fakeMaintBackend struct {
	*store.Memory
	info      store.DBInfo
	compacted int
	relieved  int
	fail      error
}

func (f *fakeMaintBackend) Maintenance() (store.DBInfo, error) { return f.info, f.fail }
func (f *fakeMaintBackend) Compact() error                     { f.compacted++; return f.fail }
func (f *fakeMaintBackend) RelieveBlobs() error                { f.relieved++; return f.fail }

// fakeRegistry records Enable/Disable/Stop calls (in calls, in order) and
// serves scripted statuses.
type fakeRegistry struct {
	statuses   []lsp.LangStatus
	enabled    []string
	disabled   []string
	stopped    []string
	calls      []string // "enable go", "stop go", …
	failEnable string   // language whose Enable fails
}

func (f *fakeRegistry) ClientFor(string) (lsp.Client, bool) { return nil, false }
func (f *fakeRegistry) UnavailableReason(string) string     { return "" }
func (f *fakeRegistry) Statuses() []lsp.LangStatus          { return f.statuses }
func (f *fakeRegistry) Enable(lang string) (bool, string) {
	if lang == f.failEnable {
		return false, lang + "-lsp not found — try: ntee --prepare-lsp"
	}
	f.enabled = append(f.enabled, lang)
	f.calls = append(f.calls, "enable "+lang)
	return true, ""
}
func (f *fakeRegistry) Disable(lang string) {
	f.disabled = append(f.disabled, lang)
	f.calls = append(f.calls, "disable "+lang)
}
func (f *fakeRegistry) Stop(lang string) {
	f.stopped = append(f.stopped, lang)
	f.calls = append(f.calls, "stop "+lang)
}
func (f *fakeRegistry) ShutdownAll() {}

// drain feeds a returned tea.Cmd's message back through Update, like the
// Bubble Tea runtime would.
func drain(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a command")
	}
	next, _ := m.Update(cmd())
	return next.(Model)
}

func TestInspectEnterExitRoundTrip(t *testing.T) {
	m, _ := newTestModel(t, nil)
	next, cmd := m.Update(ctrlKey('t'))
	m = next.(Model)
	if m.mode != modeInspect || m.inspectPrevMode != modeQuery {
		t.Fatalf("Ctrl+T from query: mode=%v prev=%v", m.mode, m.inspectPrevMode)
	}
	if cmd == nil {
		t.Fatal("entering inspect should fetch stats")
	}
	m = key(m, keyPress(tea.KeyEsc))
	if m.mode != modeQuery {
		t.Fatalf("Esc should restore query mode, got %v", m.mode)
	}

	// From edit mode, and the editor is left untouched.
	m = m.openFileAt("main.go")
	m = key(m, ctrlKey('t'))
	if m.mode != modeInspect || m.inspectPrevMode != modeEdit {
		t.Fatalf("Ctrl+T from edit: mode=%v prev=%v", m.mode, m.inspectPrevMode)
	}
	m = key(m, keyPress(tea.KeyEsc))
	if m.mode != modeEdit {
		t.Fatalf("Esc should restore edit mode, got %v", m.mode)
	}
}

func TestInspectBlocksGlobalChords(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = key(m, ctrlKey('t'))
	m = key(m, ctrlKey('p'))
	if m.fuzzyOpen {
		t.Fatal("Ctrl+P must not open the finder in inspection mode")
	}
	m = key(m, ctrlKey('g'))
	if m.grep.open {
		t.Fatal("Ctrl+G must not open grep in inspection mode")
	}
}

func TestInspectMenuSelection(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = key(m, ctrlKey('t'))
	if m.inspectMenu != inspectMenuDB {
		t.Fatalf("menu should start at ntee-db, got %d", m.inspectMenu)
	}
	m = key(m, shiftKey(tea.KeyDown))
	if m.inspectMenu != inspectMenuLSP {
		t.Fatalf("Shift+Down should select lsp, got %d", m.inspectMenu)
	}
	m = key(m, shiftKey(tea.KeyDown))
	if m.inspectMenu != inspectMenuSystem {
		t.Fatalf("Shift+Down should select system, got %d", m.inspectMenu)
	}
	m = key(m, shiftKey(tea.KeyDown))
	if m.inspectMenu != inspectMenuOpCommands {
		t.Fatalf("Shift+Down should select op-commands, got %d", m.inspectMenu)
	}
	m = key(m, shiftKey(tea.KeyDown))
	if m.inspectMenu != inspectMenuKeybinds {
		t.Fatalf("Shift+Down should select keybinds, got %d", m.inspectMenu)
	}
	m = key(m, shiftKey(tea.KeyDown))
	if m.inspectMenu != inspectMenuCodeStyle {
		t.Fatalf("Shift+Down should select code style, got %d", m.inspectMenu)
	}
	m = key(m, shiftKey(tea.KeyDown))
	if m.inspectMenu != inspectMenuExternal {
		t.Fatalf("Shift+Down should select external, got %d", m.inspectMenu)
	}
	m = key(m, shiftKey(tea.KeyDown))
	if m.inspectMenu != inspectMenuAgentEdits {
		t.Fatalf("Shift+Down should select agent edits, got %d", m.inspectMenu)
	}
	m = key(m, shiftKey(tea.KeyDown))
	if m.inspectMenu != inspectMenuComments {
		t.Fatalf("Shift+Down should select comments, got %d", m.inspectMenu)
	}
	m = key(m, shiftKey(tea.KeyDown)) // clamped
	if m.inspectMenu != inspectMenuComments {
		t.Fatalf("selection should clamp at the last item, got %d", m.inspectMenu)
	}
	m = key(m, shiftKey(tea.KeyUp))
	m = key(m, shiftKey(tea.KeyUp))
	m = key(m, shiftKey(tea.KeyUp))
	m = key(m, shiftKey(tea.KeyUp))
	m = key(m, shiftKey(tea.KeyUp))
	m = key(m, shiftKey(tea.KeyUp))
	m = key(m, shiftKey(tea.KeyUp))
	m = key(m, shiftKey(tea.KeyUp))
	m = key(m, shiftKey(tea.KeyUp)) // clamped
	if m.inspectMenu != inspectMenuDB {
		t.Fatalf("selection should clamp at the first item, got %d", m.inspectMenu)
	}
}

func TestInspectUnknownCommand(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = key(m, ctrlKey('t'))
	m = runes(m, "bogus x")
	m = key(m, keyPress(tea.KeyEnter))
	if m.errText != "unknown command: bogus" || m.mode != modeInspect {
		t.Fatalf("errText=%q mode=%v", m.errText, m.mode)
	}
}

func TestInspectDBMemoryFallback(t *testing.T) {
	m, _ := newTestModel(t, nil) // Memory backend
	m = key(m, ctrlKey('t'))
	m = drain(t, m, m.fetchDBInfoCmd())
	if !errors.Is(m.inspectInfoErr, store.ErrNoStats) {
		t.Fatalf("inspectInfoErr = %v", m.inspectInfoErr)
	}
	if out := m.render(); !strings.Contains(out, "no statistics") {
		t.Fatal("db pane should show the in-memory fallback")
	}
	m = runes(m, "db compact")
	next, cmd := m.runInspectCommand("db compact")
	m = next.(Model)
	if cmd != nil || !strings.Contains(m.errText, "in-memory store") {
		t.Fatalf("compact on memory store: cmd=%v errText=%q", cmd, m.errText)
	}
}

func TestInspectDBCompactFlow(t *testing.T) {
	m, _ := newTestModel(t, nil)
	fake := &fakeMaintBackend{Memory: store.NewMemory(), info: store.DBInfo{Records: 7, MainBytes: 100, LiveBytes: 60}}
	m.db = fake
	m = key(m, ctrlKey('t'))
	m = drain(t, m, m.fetchDBInfoCmd())
	if m.inspectInfo.Records != 7 || m.inspectLoading {
		t.Fatalf("stats not stored: %+v loading=%v", m.inspectInfo, m.inspectLoading)
	}
	if !frameHasRow(ansi.Strip(m.render()), "│ records", "│ 7") {
		t.Fatal("db pane should render the record count in the table's records row")
	}

	m = runes(m, "db compact")
	next, cmd := m.Update(keyPress(tea.KeyEnter))
	m = next.(Model)
	if m.inspectBusy != "compact" || m.notice != "db compact started" {
		t.Fatalf("busy=%q notice=%q", m.inspectBusy, m.notice)
	}

	// Duplicate run blocked while busy.
	next2, cmd2 := m.runInspectCommand("db relieve")
	if m2 := next2.(Model); cmd2 != nil || !strings.Contains(m2.errText, "already running") {
		t.Fatalf("duplicate maintenance not blocked: %q", m2.errText)
	}

	m = drain(t, m, cmd) // run the compact, feed the msg back
	if fake.compacted != 1 {
		t.Fatalf("compacted %d times", fake.compacted)
	}
	if m.inspectBusy != "" || m.notice != "db compact done" || !m.inspectLoading {
		t.Fatalf("after compact: busy=%q notice=%q loading=%v", m.inspectBusy, m.notice, m.inspectLoading)
	}
}

func TestInspectDBCompactError(t *testing.T) {
	m, _ := newTestModel(t, nil)
	fake := &fakeMaintBackend{Memory: store.NewMemory(), fail: errors.New("disk full")}
	m.db = fake
	m.mode = modeInspect
	next, cmd := m.runInspectCommand("db compact")
	m = drain(t, next.(Model), cmd)
	if !strings.Contains(m.errText, "disk full") || m.inspectBusy != "" {
		t.Fatalf("errText=%q busy=%q", m.errText, m.inspectBusy)
	}
}

func TestInspectLSPEnablePersistsAndStarts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m, _ := newTestModel(t, nil)
	reg := &fakeRegistry{}
	m.lsp = reg
	m = key(m, ctrlKey('t'))

	m = runes(m, "lsp enable typescript")
	m = key(m, keyPress(tea.KeyEnter))
	if !strings.Contains(m.notice, "lsp enabled: typescript") {
		t.Fatalf("notice = %q errText = %q", m.notice, m.errText)
	}
	if len(reg.enabled) != 1 || reg.enabled[0] != "typescript" {
		t.Fatalf("Enable calls = %v", reg.enabled)
	}
	if m.inspectMenu != inspectMenuLSP {
		t.Fatal("enable should switch to the lsp pane")
	}

	path, err := config.ConfigPath()
	must(t, err)
	data, err := os.ReadFile(path)
	must(t, err)
	var file config.Config
	must(t, yaml.Unmarshal(data, &file))
	lc := file.Languages["typescript"]
	if lc.Enabled == nil || !*lc.Enabled {
		t.Fatalf("config not persisted: %+v", lc)
	}
}

func TestInspectLSPDisableAll(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m, _ := newTestModel(t, nil)
	reg := &fakeRegistry{}
	m.lsp = reg
	m.mode = modeInspect

	next, _ := m.runInspectCommand("lsp disable all")
	m = next.(Model)
	if !strings.Contains(m.notice, "lsp disabled:") {
		t.Fatalf("notice = %q errText = %q", m.notice, m.errText)
	}
	want := m.knownLanguages()
	if len(reg.disabled) != len(want) {
		t.Fatalf("Disable calls = %v, want all of %v", reg.disabled, want)
	}

	path, err := config.ConfigPath()
	must(t, err)
	data, err := os.ReadFile(path)
	must(t, err)
	var file config.Config
	must(t, yaml.Unmarshal(data, &file))
	for _, lang := range want {
		lc := file.Languages[lang]
		if lc.Enabled == nil || *lc.Enabled {
			t.Fatalf("%s not persisted as disabled: %+v", lang, lc)
		}
	}
	if !file.LSP.Enabled {
		t.Fatal("disable all must not flip the global lsp.enabled flag")
	}
}

func TestInspectLSPEnableAllSetsGlobalFlag(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m, _ := newTestModel(t, nil)
	m.lsp = &fakeRegistry{}
	m.mode = modeInspect

	next, _ := m.runInspectCommand("lsp enable all")
	m = next.(Model)
	if m.errText != "" {
		t.Fatalf("errText = %q", m.errText)
	}
	path, err := config.ConfigPath()
	must(t, err)
	data, err := os.ReadFile(path)
	must(t, err)
	var file config.Config
	must(t, yaml.Unmarshal(data, &file))
	if !file.LSP.Enabled {
		t.Fatal("enable all should set global lsp.enabled true")
	}
}

func TestInspectLSPEnableFailureStays(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m, _ := newTestModel(t, nil)
	m.lsp = &fakeRegistry{failEnable: "go"}
	m.mode = modeInspect

	next, _ := m.runInspectCommand("lsp enable go")
	m = next.(Model)
	if !strings.Contains(m.errText, "not found") || m.mode != modeInspect {
		t.Fatalf("errText=%q mode=%v", m.errText, m.mode)
	}
}

func TestInspectLSPUnknownLanguage(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.mode = modeInspect
	next, _ := m.runInspectCommand("lsp enable cobol")
	m = next.(Model)
	if !strings.Contains(m.errText, "unknown language: cobol") || !strings.Contains(m.errText, "go") {
		t.Fatalf("errText = %q", m.errText)
	}
}

func TestInspectLSPPaneRendersStatuses(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.lsp = &fakeRegistry{statuses: []lsp.LangStatus{
		{Lang: "go", State: lsp.LangRunning},
		{Lang: "ruby", State: lsp.LangStopped},
		{Lang: "typescript", State: lsp.LangDisabled, Reason: "disabled in config"},
	}}
	m.mode = modeInspect
	m.inspectMenu = inspectMenuLSP
	// lipgloss v2 always emits ANSI (no TTY detection): strip before matching
	// substrings that span style boundaries (name + state are styled apart).
	out := ansi.Strip(m.render())
	for _, want := range []string{"go", "running", "ruby", "stopped", "typescript", "disabled in config", "@inspection >"} {
		if !strings.Contains(out, want) {
			t.Fatalf("View missing %q", want)
		}
	}
	// Each language is one table row: name in the key column, a status
	// symbol and state in the value column.
	for _, want := range [][2]string{
		{"│ go ", "│ ● running"},
		{"│ ruby ", "│ ○ stopped"},
		{"│ typescript ", "│ ⊘ disabled — disabled in config"},
	} {
		if !frameHasRow(out, want[0], want[1]) {
			t.Fatalf("View missing row %q … %q:\n%s", want[0], want[1], out)
		}
	}
}

func TestInspectConfigBackupWritten(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	// Seed an existing config so the write produces a .bak.
	dir := filepath.Join(xdg, "ntee-editor")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("version: 1\n"), 0o644))

	m, _ := newTestModel(t, nil)
	m.lsp = &fakeRegistry{}
	m.mode = modeInspect
	next, _ := m.runInspectCommand("lsp disable go")
	if m = next.(Model); m.errText != "" {
		t.Fatalf("errText = %q", m.errText)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.yaml.bak")); err != nil {
		t.Fatalf("backup not written: %v", err)
	}
}

// hlColors flattens the colors of one highlight row for style comparison.
func hlColors(segs []view.HighlightSegment) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(s.Color)
		b.WriteByte('|')
	}
	return b.String()
}

func TestInspectSystemPane(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m = key(m, ctrlKey('t'))
	m = key(m, shiftKey(tea.KeyDown))
	m = key(m, shiftKey(tea.KeyDown))
	if m.inspectMenu != inspectMenuSystem {
		t.Fatalf("expected system pane, got %d", m.inspectMenu)
	}
	out := ansi.Strip(m.renderInspectMain(80, 20))
	for _, want := range []string{"version", "dev", "color style", m.cfg.Theme.Syntax, "dracula"} {
		if !strings.Contains(out, want) {
			t.Fatalf("system pane missing %q:\n%s", want, out)
		}
	}
}

func TestInspectSyscolorPersistsAndApplies(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Cleanup(func() { syntax.SetStyle("gruvbox") }) // SetStyle is package-global

	m, _ := newTestModel(t, nil)
	m = m.openFileAt("main.go")
	if len(m.hlLines) == 0 {
		t.Fatal("main.go should have highlight rows")
	}
	before := hlColors(m.hlLines[0]) // "package main" keyword colors
	m.grep.hlRel, m.grep.hl = "main.go", m.hlLines

	m = key(m, ctrlKey('t'))
	m = runes(m, "syscolor dracula")
	m = key(m, keyPress(tea.KeyEnter))

	if m.errText != "" {
		t.Fatalf("errText = %q", m.errText)
	}
	if m.cfg.Theme.Syntax != "dracula" || m.inspectMenu != inspectMenuSystem || m.inspectInput != "" {
		t.Fatalf("style=%q menu=%d input=%q", m.cfg.Theme.Syntax, m.inspectMenu, m.inspectInput)
	}
	if !strings.Contains(m.notice, "dracula") {
		t.Fatalf("notice = %q", m.notice)
	}
	if m.grep.hlRel != "" || m.grep.hl != nil {
		t.Fatal("grep preview highlight cache should be dropped")
	}
	if after := hlColors(m.hlLines[0]); after == before {
		t.Fatalf("open buffer colors did not change: %q", after)
	}

	data, err := os.ReadFile(filepath.Join(xdg, "ntee-editor", "config.yaml"))
	must(t, err)
	var out config.Config
	must(t, yaml.Unmarshal(data, &out))
	if out.Theme.Syntax != "dracula" {
		t.Fatalf("persisted theme.syntax = %q", out.Theme.Syntax)
	}
}

func TestInspectSyscolorRejectsUnknown(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	m, _ := newTestModel(t, nil)
	m = key(m, ctrlKey('t'))
	for _, cmd := range []string{"syscolor", "syscolor nope"} {
		next, _ := m.runInspectCommand(cmd)
		m = next.(Model)
		if !strings.HasPrefix(m.errText, "usage: syscolor <") || !strings.Contains(m.errText, "monokai") {
			t.Fatalf("%q: errText = %q", cmd, m.errText)
		}
	}
	if _, err := os.Stat(filepath.Join(xdg, "ntee-editor", "config.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected command must not write config: %v", err)
	}
}

func TestInspectSyscolorKeepsDirtyBuffer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Cleanup(func() { syntax.SetStyle("gruvbox") })

	m, _ := newTestModel(t, nil)
	m = m.openFileAt("main.go")
	m = runes(m, "// dirty ")
	m = key(m, ctrlKey('t'))
	m = runes(m, "syscolor monokai")
	m = key(m, keyPress(tea.KeyEnter))

	// The rebuilt line cache must reflect the live (dirty) edit buffer, not
	// the on-disk snapshot the inspect mode sits over.
	if len(m.fileLines) == 0 || !strings.Contains(m.fileLines[0], "// dirty") {
		t.Fatalf("fileLines rebuilt from disk instead of the edit buffer: %q", m.fileLines[0])
	}
}

// systemPanel opens the inspect dashboard on the system section.
func systemPanel(t *testing.T) Model {
	t.Helper()
	m, _ := newTestModel(t, nil)
	m = key(m, ctrlKey('t'))
	for m.inspectMenu != inspectMenuSystem {
		m = key(m, shiftKey(tea.KeyDown))
	}
	return m
}

func TestStylePickerFocus(t *testing.T) {
	m := systemPanel(t)
	if frame := ansi.Strip(m.render()); !strings.Contains(frame, "press → to choose a style") {
		t.Fatalf("unfocused system panel should invite →:\n%s", frame)
	}
	m = key(m, keyPress(tea.KeyRight))
	current := slices.Index(syntaxStyles, m.cfg.Theme.Syntax)
	if !m.stylePicker.focused || m.stylePicker.index != current || len(m.stylePicker.preview) == 0 {
		t.Fatalf("→ should focus the picker on the current style: %+v", m.stylePicker)
	}
	frame := ansi.Strip(m.render())
	if !strings.Contains(frame, "▸ "+m.cfg.Theme.Syntax) || !frameHasRow(frame, "│ preview", "// greet") {
		t.Fatalf("focused picker should mark the row and show the preview:\n%s", frame)
	}
	m = key(m, keyPress(tea.KeyEsc))
	if m.stylePicker.focused || m.mode != modeInspect {
		t.Fatal("Esc should leave the picker but stay in inspect")
	}
	m = key(m, keyPress(tea.KeyRight))
	m = key(m, keyPress(tea.KeyLeft))
	if m.stylePicker.focused {
		t.Fatal("← should leave the picker")
	}

	m = runes(m, "ab")
	m = key(m, keyPress(tea.KeyLeft))
	m = key(m, keyPress(tea.KeyRight))
	if m.stylePicker.focused || m.inspectCursor != 2 {
		t.Fatal("→ mid-input should move the bar cursor, not focus the picker")
	}

	other, _ := newTestModel(t, nil)
	other = key(other, ctrlKey('t'))
	other = key(other, keyPress(tea.KeyRight))
	if other.stylePicker.focused {
		t.Fatal("→ on ntee-db must not focus the style picker")
	}
}

func TestStylePickerBrowsingDoesNotApply(t *testing.T) {
	t.Cleanup(func() { syntax.SetStyle("gruvbox") })
	m := systemPanel(t)
	m = m.openFileAt("main.go")
	m = key(m, ctrlKey('t'))
	for m.inspectMenu != inspectMenuSystem {
		m = key(m, shiftKey(tea.KeyDown))
	}
	before := hlColors(syntax.HighlightLines("main.go", "func main() {}")[0])
	m = key(m, keyPress(tea.KeyRight))
	preview := hlColors(m.stylePicker.preview[1])
	m = key(m, keyPress(tea.KeyDown))
	if m.stylePicker.index != 1 || hlColors(m.stylePicker.preview[1]) == preview {
		t.Fatalf("↓ should move to the next style and recolor the preview: index=%d", m.stylePicker.index)
	}
	if m.cfg.Theme.Syntax != "gruvbox" || hlColors(syntax.HighlightLines("main.go", "func main() {}")[0]) != before {
		t.Fatal("browsing must not change the active style")
	}
	m = key(m, keyPress(tea.KeyUp))
	m = key(m, keyPress(tea.KeyUp)) // clamped
	if m.stylePicker.index != 0 {
		t.Fatalf("index = %d", m.stylePicker.index)
	}
}

func TestStylePickerEnterAppliesAndPersists(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Cleanup(func() { syntax.SetStyle("gruvbox") })
	m := systemPanel(t)
	m = key(m, keyPress(tea.KeyRight))
	for syntaxStyles[m.stylePicker.index] != "dracula" {
		m = key(m, keyPress(tea.KeyDown))
	}
	m = key(m, keyPress(tea.KeyEnter))
	if m.cfg.Theme.Syntax != "dracula" || !strings.Contains(m.notice, "dracula") || !m.stylePicker.focused {
		t.Fatalf("Enter should apply and keep the picker open: syntax=%q notice=%q focused=%v", m.cfg.Theme.Syntax, m.notice, m.stylePicker.focused)
	}
	data, err := os.ReadFile(filepath.Join(xdg, "ntee-editor", "config.yaml"))
	if err != nil || !strings.Contains(string(data), "dracula") {
		t.Fatalf("style should persist to the user config: %v %q", err, data)
	}
	if frame := ansi.Strip(m.render()); !strings.Contains(frame, "dracula  current") {
		t.Fatalf("the applied style should become current:\n%s", frame)
	}
}

func TestStylePickerReleasedBySidebarClick(t *testing.T) {
	m := systemPanel(t)
	m = key(m, keyPress(tea.KeyRight))
	m, _ = m.activateSidebarRow(inspectMenuDB)
	if m.stylePicker.focused {
		t.Fatal("switching section by click should release the picker")
	}
}

// lspPickerFixture opens the dashboard on the lsp section over a fake registry
// with go running and typescript stopped, and focuses the language list.
func lspPickerFixture(t *testing.T) (Model, *fakeRegistry) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m, _ := newTestModel(t, nil)
	reg := &fakeRegistry{statuses: []lsp.LangStatus{
		{Lang: "go", State: lsp.LangRunning},
		{Lang: "typescript", State: lsp.LangStopped},
	}}
	m.lsp = reg
	m = key(m, ctrlKey('t'))
	m = key(m, shiftKey(tea.KeyDown))
	m = key(m, keyPress(tea.KeyRight))
	if !m.lspPicker.focused {
		t.Fatal("→ on the lsp section should focus the language list")
	}
	return m, reg
}

func persistedLanguageEnabled(t *testing.T, lang string) *bool {
	t.Helper()
	path, err := config.ConfigPath()
	must(t, err)
	data, err := os.ReadFile(path)
	must(t, err)
	var file config.Config
	must(t, yaml.Unmarshal(data, &file))
	return file.Languages[lang].Enabled
}

func TestInspectLSPPickerStopsServer(t *testing.T) {
	m, reg := lspPickerFixture(t)
	if frame := ansi.Strip(m.render()); !strings.Contains(frame, "▸ ● running") {
		t.Fatalf("the picked language should be marked:\n%s", frame)
	}
	m = key(m, keyPress(tea.KeyEnter))
	if !m.lspPicker.menuOpen || m.lspPicker.action != 0 {
		t.Fatalf("Enter should open the menu on its first action: %+v", m.lspPicker)
	}
	frame := ansi.Strip(m.render())
	if !strings.Contains(frame, "▸ ■ stop") || !strings.Contains(frame, "↻ restart") || !strings.Contains(frame, "⊘ disable") ||
		strings.Contains(frame, "▶ start") {
		t.Fatalf("a running server should offer stop (picked), restart and disable:\n%s", frame)
	}
	m = key(m, keyPress(tea.KeyEnter))
	if strings.Join(reg.calls, ",") != "stop go" || !strings.Contains(m.notice, "lsp stopped: go") {
		t.Fatalf("stop should only stop go: calls=%v notice=%q err=%q", reg.calls, m.notice, m.errText)
	}
	if _, err := os.Stat(mustConfigPath(t)); !os.IsNotExist(err) {
		t.Fatalf("stop must not write the config (stat err = %v)", err)
	}
	if m.lspPicker.menuOpen || !m.lspPicker.focused {
		t.Fatalf("applying should close the menu and keep the row focused: %+v", m.lspPicker)
	}
}

func TestInspectLSPPickerRunsServer(t *testing.T) {
	m, reg := lspPickerFixture(t)
	m = key(m, keyPress(tea.KeyDown))
	m = key(m, keyPress(tea.KeyEnter))
	if frame := ansi.Strip(m.render()); !strings.Contains(frame, "▸ ▶ start") || !strings.Contains(frame, "⊘ disable") ||
		strings.Contains(frame, "■ stop") {
		t.Fatalf("a stopped server should offer start (picked) and disable:\n%s", frame)
	}
	m = key(m, keyPress(tea.KeyDown))
	m = key(m, keyPress(tea.KeyUp))
	m = key(m, keyPress(tea.KeyEnter))
	if strings.Join(reg.calls, ",") != "enable typescript" || !strings.Contains(m.notice, "lsp started: typescript (this session)") {
		t.Fatalf("start should only start typescript: calls=%v notice=%q", reg.calls, m.notice)
	}
	if _, err := os.Stat(mustConfigPath(t)); !os.IsNotExist(err) {
		t.Fatalf("start must not write the config (stat err = %v)", err)
	}
}

func mustConfigPath(t *testing.T) string {
	t.Helper()
	path, err := config.ConfigPath()
	must(t, err)
	return path
}

func TestInspectLSPPickerDisablePersists(t *testing.T) {
	m, reg := lspPickerFixture(t)
	m = key(m, keyPress(tea.KeyEnter))
	m = key(m, keyPress(tea.KeyDown))
	m = key(m, keyPress(tea.KeyDown))
	m = key(m, keyPress(tea.KeyEnter))
	if strings.Join(reg.calls, ",") != "disable go" || !strings.Contains(m.notice, "lsp disabled: go") {
		t.Fatalf("disable should disable go: calls=%v notice=%q err=%q", reg.calls, m.notice, m.errText)
	}
	if enabled := persistedLanguageEnabled(t, "go"); enabled == nil || *enabled {
		t.Fatalf("disable should save enable: false, got %v", enabled)
	}
}

func TestInspectLSPPickerRestart(t *testing.T) {
	m, reg := lspPickerFixture(t)
	m = key(m, keyPress(tea.KeyEnter))
	m = key(m, keyPress(tea.KeyDown))
	m = key(m, keyPress(tea.KeyEnter))
	if strings.Join(reg.calls, ",") != "stop go,enable go" || m.notice != "lsp restarted: go" {
		t.Fatalf("restart should stop then start: calls=%v notice=%q", reg.calls, m.notice)
	}
	if _, err := os.Stat(mustConfigPath(t)); !os.IsNotExist(err) {
		t.Fatalf("restart must not write the config (stat err = %v)", err)
	}
}

func TestInspectLSPPickerDisabledLanguage(t *testing.T) {
	m, reg := lspPickerFixture(t)
	reg.statuses[1] = lsp.LangStatus{Lang: "typescript", State: lsp.LangDisabled, Reason: "disabled in config"}
	m = key(m, keyPress(tea.KeyDown))
	m = key(m, keyPress(tea.KeyEnter))
	if frame := ansi.Strip(m.render()); !strings.Contains(frame, "▸ ▶ start") || !strings.Contains(frame, "✓ enable") {
		t.Fatalf("a disabled server should offer start (picked) and enable:\n%s", frame)
	}
	m = key(m, keyPress(tea.KeyEnter))
	if strings.Join(reg.calls, ",") != "enable typescript" {
		t.Fatalf("start should call Enable once: %v", reg.calls)
	}
	if _, err := os.Stat(mustConfigPath(t)); !os.IsNotExist(err) {
		t.Fatal("start on a disabled language must not write the config")
	}
	m = key(m, keyPress(tea.KeyEnter))
	m = key(m, keyPress(tea.KeyDown))
	m = key(m, keyPress(tea.KeyEnter))
	if enabled := persistedLanguageEnabled(t, "typescript"); enabled == nil || !*enabled {
		t.Fatalf("enable should save enable: true, got %v", enabled)
	}
}

func TestInspectLSPSessionBarCommands(t *testing.T) {
	m, reg := lspPickerFixture(t)
	m = key(m, keyPress(tea.KeyEsc))
	for _, command := range []string{"lsp stop go", "lsp start go", "lsp restart typescript"} {
		next, _ := m.runInspectCommand(command)
		m = next.(Model)
		if m.errText != "" {
			t.Fatalf("%q: %s", command, m.errText)
		}
	}
	if got := strings.Join(reg.calls, ","); got != "stop go,enable go,stop typescript,enable typescript" {
		t.Fatalf("calls = %s", got)
	}
	if _, err := os.Stat(mustConfigPath(t)); !os.IsNotExist(err) {
		t.Fatal("session commands must not write the config")
	}
	next, _ := m.runInspectCommand("lsp bogus go")
	if m = next.(Model); m.errText != "usage: lsp start|stop|restart|enable|disable <lang|all>" {
		t.Fatalf("usage = %q", m.errText)
	}
}

func TestInspectLSPPickerEscLayers(t *testing.T) {
	m, reg := lspPickerFixture(t)
	m = key(m, keyPress(tea.KeyEnter))
	m = key(m, keyPress(tea.KeyEsc))
	if m.lspPicker.menuOpen || !m.lspPicker.focused {
		t.Fatalf("first Esc should close only the menu: %+v", m.lspPicker)
	}
	m = key(m, keyPress(tea.KeyEsc))
	if m.lspPicker.focused || m.mode != modeInspect {
		t.Fatalf("second Esc should return to the bar: %+v mode=%v", m.lspPicker, m.mode)
	}
	m = key(m, keyPress(tea.KeyEsc))
	if m.mode == modeInspect {
		t.Fatal("third Esc should leave the dashboard")
	}
	if len(reg.enabled)+len(reg.disabled) != 0 {
		t.Fatal("Esc must not change any server")
	}
}

func TestInspectLSPPickerNeedsStatuses(t *testing.T) {
	m, _ := newTestModel(t, nil)
	m.lsp = &fakeRegistry{}
	m = key(m, ctrlKey('t'))
	m = key(m, shiftKey(tea.KeyDown))
	m = key(m, keyPress(tea.KeyRight))
	if m.lspPicker.focused {
		t.Fatal("with LSP off there is no list to focus")
	}
}
