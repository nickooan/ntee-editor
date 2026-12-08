package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/outsidefiles"
	"github.com/nickooan/ntee-editor/internal/store"
)

type outsideEditsHarness struct {
	model    Model
	root     string
	outside  string
	receiver *ExternalReceiver
	log      *store.MemoryOutsideActionLog
	notices  chan any
}

func outsideEditsSetup(t *testing.T, policy string) *outsideEditsHarness {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	m, root, receiver, _, settings := agentEditsModel(t, store.AgentEditPolicyReview)
	current, _ := settings.LoadExternalSettings()
	current.OutsideEditPolicy = policy
	must(t, settings.SaveExternalSettings(current))
	log := store.NewMemoryOutsideActionLog()
	receiver.WithOutsideActions(log)
	notices := make(chan any, 64)
	receiver.SetSink(func(msg any) { notices <- msg })
	return &outsideEditsHarness{model: m.WithOutsideActions(log), root: root, outside: t.TempDir(), receiver: receiver, log: log, notices: notices}
}

func (harness *outsideEditsHarness) request(t *testing.T, command, path, payload string) string {
	t.Helper()
	request, err := extmsg.EditRequest(command, "s1", "agent-1", path, payload)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

// nextNotice waits for the first notice of type T the receiver raises.
func nextNotice[T any](t *testing.T, notices chan any) T {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case notice := <-notices:
			if typed, ok := notice.(T); ok {
				return typed
			}
		case <-deadline:
			var zero T
			t.Fatalf("no %T notice arrived", zero)
			return zero
		}
	}
}

func readFileText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestOutsideEdits(t *testing.T) {
	t.Run("should write and log the file when the policy allows", func(t *testing.T) {
		harness := outsideEditsSetup(t, store.OutsideEditPolicyAllow)
		path := filepath.Join(harness.outside, "settings.json")
		reply := harness.receiver.Handle(harness.request(t, extmsg.CommandWrite, path, "{}\n"))
		if !strings.HasPrefix(reply, "ok created") || !strings.Contains(reply, extmsg.PhraseOutsideApplied) || extmsg.VersionIn(reply) == "" {
			t.Fatalf("the agent hears the file was written at once: %q", reply)
		}
		if got := readFileText(t, path); got != "{}\n" {
			t.Fatalf("the file holds the content: %q", got)
		}
		actions, _ := harness.log.LoadOutsideActionsForSession("s1")
		if len(actions) != 1 || actions[0].Decision != store.OutsideDecisionAllowedBySetting || actions[0].Action != store.OutsideActionCreated || actions[0].Agent != "agent-1" {
			t.Fatalf("the action is logged under its session: %+v", actions)
		}
		logged := nextNotice[outsideActionLoggedMsg](t, harness.notices)
		if logged.action.Path != path {
			t.Fatalf("the UI hears of it: %+v", logged)
		}
	})

	t.Run("should refuse a symlink inside the project when it points outside", func(t *testing.T) {
		harness := outsideEditsSetup(t, store.OutsideEditPolicyAllow)
		must(t, os.Symlink(harness.outside, filepath.Join(harness.root, "escape")))
		reply := harness.receiver.Handle(harness.request(t, extmsg.CommandWrite, filepath.Join(harness.root, "escape", "x.txt"), "x"))
		if !strings.HasPrefix(reply, "error path outside the project") {
			t.Fatalf("the jail still refuses an in-project link out: %q", reply)
		}
		if _, err := os.Stat(filepath.Join(harness.outside, "x.txt")); !os.IsNotExist(err) {
			t.Fatal("nothing was written through the link")
		}
	})

	t.Run("should refuse ntee's own state when an agent edits it", func(t *testing.T) {
		harness := outsideEditsSetup(t, store.OutsideEditPolicyAllow)
		home, _ := os.UserHomeDir()
		reply := harness.receiver.Handle(harness.request(t, extmsg.CommandWrite, filepath.Join(home, ".ntee-editor", "global", "x"), "x"))
		if !strings.HasPrefix(reply, "error "+outsidefiles.ErrProtected.Error()) {
			t.Fatalf("ntee's own state is refused: %q", reply)
		}
	})

	t.Run("should open an allow/reject box when the policy is ask", func(t *testing.T) {
		harness := outsideEditsSetup(t, store.OutsideEditPolicyAsk)
		path := filepath.Join(harness.outside, "notes.md")
		must(t, os.WriteFile(path, []byte("one\ntwo\n"), 0o644))
		replies := make(chan string, 1)
		go func() {
			replies <- harness.receiver.Handle(harness.request(t, extmsg.CommandWrite, path, "one\nTWO\n"))
		}()
		ask := nextNotice[outsideEditAskMsg](t, harness.notices)
		m, _ := deliver(harness.model, ask)
		if m.choice.kind != choiceOutsideEdit {
			t.Fatalf("the box opens: %v", m.choice.kind)
		}
		plain := ansi.Strip(m.View().Content)
		for _, want := range []string{"Agent wants to ✎ modify a file outside the project", "notes.md", "- two", "+ TWO", "Allow", "Reject"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("the box shows %q:\n%s", want, plain)
			}
		}
		m = runes(m, "y")
		reply := <-replies
		if !strings.HasPrefix(reply, "ok modified") || readFileText(t, path) != "one\nTWO\n" {
			t.Fatalf("allowing writes the file: %q", reply)
		}
		if actions, _ := harness.log.LoadOutsideActionsForSession("s1"); len(actions) != 1 || actions[0].Decision != store.OutsideDecisionAllowedByUser {
			t.Fatalf("logged as allowed by the user: %+v", actions)
		}
		if m.choice.open() || !strings.Contains(m.notice, "allowed modifying") {
			t.Fatalf("the box closes with a notice: %v %q", m.choice.kind, m.notice)
		}
	})

	t.Run("should leave the file untouched and reply rejected when the user rejects it", func(t *testing.T) {
		harness := outsideEditsSetup(t, store.OutsideEditPolicyAsk)
		path := filepath.Join(harness.outside, "old.txt")
		must(t, os.WriteFile(path, []byte("keep\n"), 0o644))
		replies := make(chan string, 1)
		go func() { replies <- harness.receiver.Handle(harness.request(t, extmsg.CommandDelete, path, "")) }()
		m, _ := deliver(harness.model, nextNotice[outsideEditAskMsg](t, harness.notices))
		m = runes(m, "n")
		reply := <-replies
		if !strings.HasPrefix(reply, "error "+extmsg.PhraseOutsideRejected) || !strings.Contains(reply, "Do not retry") {
			t.Fatalf("the agent hears the rejection: %q", reply)
		}
		if readFileText(t, path) != "keep\n" {
			t.Fatal("the file is untouched")
		}
		if actions, _ := harness.log.LoadOutsideActionsForSession("s1"); len(actions) != 1 || actions[0].Decision != store.OutsideDecisionRejected || actions[0].Applied() {
			t.Fatalf("the rejection is logged: %+v", actions)
		}
		if !strings.Contains(m.notice, "rejected deleting") {
			t.Fatalf("notice = %q", m.notice)
		}
	})

	t.Run("should reply no-answer and close the box when the ask expires", func(t *testing.T) {
		harness := outsideEditsSetup(t, store.OutsideEditPolicyAsk)
		harness.receiver.outsideConfirmWait = 30 * time.Millisecond
		path := filepath.Join(harness.outside, "late.txt")
		replies := make(chan string, 1)
		go func() { replies <- harness.receiver.Handle(harness.request(t, extmsg.CommandWrite, path, "x")) }()
		m, _ := deliver(harness.model, nextNotice[outsideEditAskMsg](t, harness.notices))
		reply := <-replies
		if !strings.HasPrefix(reply, "error "+extmsg.PhraseOutsideNoAnswer) {
			t.Fatalf("the agent hears there was no answer: %q", reply)
		}
		m, _ = deliver(m, nextNotice[outsideAskExpiredMsg](t, harness.notices))
		if m.choice.open() || len(m.outsideEdits.asks) != 0 {
			t.Fatalf("the box closes: %v, %d asks", m.choice.kind, len(m.outsideEdits.asks))
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("nothing was written")
		}
	})

	t.Run("should queue a second ask when a box is already open", func(t *testing.T) {
		harness := outsideEditsSetup(t, store.OutsideEditPolicyAsk)
		first, second := filepath.Join(harness.outside, "a.txt"), filepath.Join(harness.outside, "b.txt")
		replies := make(chan string, 2)
		go func() { replies <- harness.receiver.Handle(harness.request(t, extmsg.CommandWrite, first, "a")) }()
		m, _ := deliver(harness.model, nextNotice[outsideEditAskMsg](t, harness.notices))
		go func() { replies <- harness.receiver.Handle(harness.request(t, extmsg.CommandWrite, second, "b")) }()
		m, _ = deliver(m, nextNotice[outsideEditAskMsg](t, harness.notices))
		if len(m.outsideEdits.asks) != 2 || !strings.Contains(ansi.Strip(m.View().Content), "a.txt") {
			t.Fatal("the first ask stays in the box while the second waits")
		}
		m = runes(m, "y")
		<-replies
		if m.choice.kind != choiceOutsideEdit || !strings.Contains(ansi.Strip(m.View().Content), "b.txt") {
			t.Fatal("the second ask opens once the first is answered")
		}
		m = runes(m, "y")
		<-replies
		if readFileText(t, first) != "a" || readFileText(t, second) != "b" {
			t.Fatal("both files are written")
		}
	})

	t.Run("should answer read from disk when the path is outside", func(t *testing.T) {
		harness := outsideEditsSetup(t, store.OutsideEditPolicyAsk)
		path := filepath.Join(harness.outside, "read.txt")
		must(t, os.WriteFile(path, []byte("hello\n"), 0o644))
		request, _ := extmsg.EditRequest(extmsg.CommandRead, "", "", path, "")
		line, body, ok := extmsg.SplitBodyReply(harness.receiver.Handle(request))
		if !ok || body != "hello\n" || !strings.Contains(line, "outside the project") {
			t.Fatalf("a read needs no ask: %q %q %v", line, body, ok)
		}
	})

	t.Run("should refuse delete when the path is in the project", func(t *testing.T) {
		harness := outsideEditsSetup(t, store.OutsideEditPolicyAllow)
		reply := harness.receiver.Handle(harness.request(t, extmsg.CommandDelete, filepath.Join(harness.root, "main.go"), ""))
		if !strings.HasPrefix(reply, "error delete only deletes files outside the project") {
			t.Fatalf("a project file is not deleted: %q", reply)
		}
		if _, err := os.Stat(filepath.Join(harness.root, "main.go")); err != nil {
			t.Fatal("main.go is still there")
		}
	})

	t.Run("should delete the file when the policy allows", func(t *testing.T) {
		harness := outsideEditsSetup(t, store.OutsideEditPolicyAllow)
		path := filepath.Join(harness.outside, "gone.txt")
		must(t, os.WriteFile(path, []byte("bye\n"), 0o644))
		if reply := harness.receiver.Handle(harness.request(t, extmsg.CommandDelete, path, "")); !strings.HasPrefix(reply, "ok deleted") {
			t.Fatalf("reply = %q", reply)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("the file is gone")
		}
	})

	t.Run("should report the stale read when the file changed since the expected version", func(t *testing.T) {
		harness := outsideEditsSetup(t, store.OutsideEditPolicyAllow)
		path := filepath.Join(harness.outside, "stale.txt")
		must(t, os.WriteFile(path, []byte("now\n"), 0o644))
		request := extmsg.WithExpect(harness.request(t, extmsg.CommandWrite, path, "next\n"), "0123456789ab")
		if reply := harness.receiver.Handle(request); !strings.Contains(reply, "changed since you read it") {
			t.Fatalf("reply = %q", reply)
		}
	})
}

func outsideAction(session, path, before, after string, at time.Time) store.OutsideAction {
	return store.OutsideAction{
		Key: store.NewOutsideActionKey(at), Session: session, Agent: "agent-1", Action: store.OutsideActionModified,
		Path: path, BeforeExists: true, Before: before, After: after, Added: 1, Removed: 1,
		Decision: store.OutsideDecisionAllowedByUser, At: at,
	}
}

func TestOutsideLogPanel(t *testing.T) {
	walkthroughModel := func(t *testing.T) Model {
		m, _ := newTestModel(t, nil)
		m.mode, m.review.session, m.width, m.height = modeReview, "walk-1", 160, 50
		return m
	}

	t.Run("should show the ext file edits link when actions were logged", func(t *testing.T) {
		m := walkthroughModel(t)
		if _, ok := m.outsideLogLinkRow(); ok {
			t.Fatal("no link without actions")
		}
		m, _ = deliver(m, outsideActionLoggedMsg{action: outsideAction("s1", "/x/a.txt", "a\n", "b\n", time.Now())})
		row, ok := m.outsideLogLinkRow()
		if !ok || !row.link || !strings.Contains(row.segments[0].text, "ext file edits · 1") {
			t.Fatalf("the link names the count: %+v", row)
		}
		if panel, ok := m.reviewFloatPanel(); !ok || !panel.rows[len(panel.rows)-1].link {
			t.Fatal("the link is the auto-drive panel's last row")
		}
	})

	t.Run("should open the log pane when the link's key is pressed", func(t *testing.T) {
		m := walkthroughModel(t)
		m, _ = deliver(m, outsideActionLoggedMsg{action: outsideAction("s1", "/x/a.txt", "a\n", "b\n", time.Now())})
		m = runes(m, outsideLogKey)
		if !m.outsideEdits.panel.open || m.threadsPanelWidth() == 0 {
			t.Fatal("the pane opens on the right")
		}
		if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "ext file edits · 1") || !strings.Contains(plain, "+ b") {
			t.Fatalf("the pane shows the entry:\n%s", plain)
		}
		m = key(m, keyPress(tea.KeyEscape))
		if m.outsideEdits.panel.open {
			t.Fatal("Esc closes the pane")
		}
	})

	t.Run("should append a new entry at the bottom when an action is logged", func(t *testing.T) {
		m := walkthroughModel(t)
		start := time.Now()
		m, _ = deliver(m, outsideActionLoggedMsg{action: outsideAction("s1", "/x/first.txt", "a\n", "b\n", start)})
		m = runes(m, outsideLogKey)
		m, _ = deliver(m, outsideActionLoggedMsg{action: outsideAction("s1", "/x/second.txt", "a\n", "b\n", start.Add(time.Second))})
		plain := ansi.Strip(m.renderOutsideLogPanel(60, 40))
		if first, second := strings.Index(plain, "first.txt"), strings.Index(plain, "second.txt"); first < 0 || second < first {
			t.Fatalf("the newer entry is below the older one:\n%s", plain)
		}
	})

	t.Run("should cut a long diff with an ellipsis when it passes 12 rows", func(t *testing.T) {
		after := strings.Repeat("added line\n", 20) + strings.Repeat("x", 300) + "\n"
		action := outsideAction("s1", "/x/big.txt", "", after, time.Now())
		lines := ansi.Strip(strings.Join(outsideActionLines(action, 1, 40), "\n"))
		if strings.Count(lines, "+ added line") != maxOutsideLogDiffRows || !strings.Contains(lines, "… 9 more changed lines") {
			t.Fatalf("at most 12 rows, then a count:\n%s", lines)
		}
		for _, line := range strings.Split(lines, "\n") {
			if ansi.StringWidth(line) > 40 {
				t.Fatalf("every line fits the pane: %q", line)
			}
		}
	})

	t.Run("should keep the scroll position when the user scrolled up and a new entry arrives", func(t *testing.T) {
		m := walkthroughModel(t)
		start := time.Now()
		for index := range 5 {
			m, _ = deliver(m, outsideActionLoggedMsg{action: outsideAction("s1", "/x/f.txt", "a\n", "b\n", start.Add(time.Duration(index)*time.Second))})
		}
		m = runes(m, outsideLogKey)
		m = key(m, keyPress(tea.KeyPgUp))
		if m.outsideEdits.panel.scroll == 0 {
			t.Fatal("PgUp scrolls the pane up")
		}
		m.outsideEdits.panel.scroll = 4
		m, _ = deliver(m, outsideActionLoggedMsg{action: outsideAction("s1", "/x/f.txt", "a\n", "b\n", start.Add(time.Minute))})
		if m.outsideEdits.panel.scroll != 4 {
			t.Fatalf("scroll = %d", m.outsideEdits.panel.scroll)
		}
		if plain := ansi.Strip(m.renderOutsideLogPanel(60, 20)); !strings.Contains(plain, "↓ newer below") {
			t.Fatalf("the pane says newer entries wait below:\n%s", plain)
		}
	})

	t.Run("should show only the reviewed session's actions when an edit session is reviewed", func(t *testing.T) {
		m := walkthroughModel(t)
		m.review.session, m.review.agentEdits = "", "s2"
		m, _ = deliver(m, outsideActionLoggedMsg{action: outsideAction("s1", "/x/other.txt", "a\n", "b\n", time.Now())})
		m, _ = deliver(m, outsideActionLoggedMsg{action: outsideAction("s2", "/x/mine.txt", "a\n", "b\n", time.Now())})
		entries := m.outsideLogEntries()
		if len(entries) != 1 || entries[0].Session != "s2" || m.outsideLogCount() != 1 {
			t.Fatalf("entries = %+v", entries)
		}
	})
}

func TestAgentEditDetailOutsideActions(t *testing.T) {
	t.Run("should list linked outside actions when the session has them", func(t *testing.T) {
		m, _ := newTestModel(t, nil)
		m.width, m.height = 160, 50
		detail := agentEditDetailState{session: "s1", record: store.AgentEditSession{Session: "s1"}}
		m.agentEditsPicker.detail = &detail
		m = m.handleAgentEditOutsideActionsLoaded(agentEditOutsideActionsLoadedMsg{session: "s1", actions: []store.OutsideAction{
			outsideAction("s1", "/x/a.txt", "a\n", "b\n", time.Now()),
		}})
		plain := ansi.Strip(m.renderAgentEditDetail(*m.agentEditsPicker.detail, 150, 40))
		if !strings.Contains(plain, "ext file edits") || !strings.Contains(plain, "1 modified") {
			t.Fatalf("the page lists them:\n%s", plain)
		}
		opened := *m.agentEditsPicker.detail
		opened.outsideLogOpen = true
		if plain := ansi.Strip(m.renderAgentEditDetail(opened, 150, 40)); !strings.Contains(plain, "a.txt") || !strings.Contains(plain, "+ b") {
			t.Fatalf("L opens the full log:\n%s", plain)
		}
	})

	t.Run("should ignore the actions when they belong to another session", func(t *testing.T) {
		m, _ := newTestModel(t, nil)
		detail := agentEditDetailState{session: "s1"}
		m.agentEditsPicker.detail = &detail
		m = m.handleAgentEditOutsideActionsLoaded(agentEditOutsideActionsLoadedMsg{session: "s2", actions: []store.OutsideAction{outsideAction("s2", "/x", "", "", time.Now())}})
		if len(m.agentEditsPicker.detail.outside) != 0 {
			t.Fatal("another session's actions are dropped")
		}
	})
}
