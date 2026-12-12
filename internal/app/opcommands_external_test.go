package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/store"
)

type opCommandExternalHarness struct {
	model    Model
	receiver *ExternalReceiver
	store    *store.MemoryOpCommands
	settings *store.MemoryExternalSettings
	notices  chan any
}

func opCommandExternalSetup(t *testing.T, policy string) *opCommandExternalHarness {
	t.Helper()
	m, _, receiver, _, settings := agentEditsModel(t, store.AgentEditPolicyReview)
	current, _ := settings.LoadExternalSettings()
	current.OpCommandPolicy = policy
	must(t, settings.SaveExternalSettings(current))
	opStore := store.NewMemoryOpCommands()
	receiver.WithOpCommands(opStore)
	notices := make(chan any, 64)
	receiver.SetSink(func(msg any) { notices <- msg })
	return &opCommandExternalHarness{
		model:    m.WithOpCommandStore(opStore),
		receiver: receiver,
		store:    opStore,
		settings: settings,
		notices:  notices,
	}
}

func opCommandStringPtr(value string) *string { return &value }

func (h *opCommandExternalHarness) send(t *testing.T, action string, payload *extmsg.OpCommandPayload) string {
	t.Helper()
	req, err := extmsg.OpCommandRequest(action, payload)
	if err != nil {
		t.Fatal(err)
	}
	return h.receiver.Handle(req)
}

func TestExternalOpCommandsCRUDWhenAllowed(t *testing.T) {
	h := opCommandExternalSetup(t, store.OpCommandPolicyAllow)

	// List when empty returns an empty JSON array.
	listReply := h.send(t, extmsg.OpCommandActionList, nil)
	_, body, hasBody := extmsg.SplitBodyReply(listReply)
	if !hasBody || body != "[]" {
		t.Fatalf("empty list reply = %q (hasBody=%v body=%q)", listReply, hasBody, body)
	}

	// Create a typed command and a wildcard command with the same name.
	reply := h.send(t, extmsg.OpCommandActionCreate, &extmsg.OpCommandPayload{
		Name:      opCommandStringPtr("test"),
		FileTypes: opCommandStringPtr(" .Go "),
		Command:   opCommandStringPtr("go test -v {$dpath}"),
	})
	if extmsg.IsErrorReply(reply) || !strings.Contains(reply, "created op-command test (go)") {
		t.Fatalf("create reply = %q", reply)
	}
	changed := nextNotice[opCommandsChangedMsg](t, h.notices)
	if !strings.Contains(changed.notice, "agent created op-command test (go)") {
		t.Fatalf("notice = %q", changed.notice)
	}
	next, cmd := h.model.Update(changed)
	m := settleOpCommands(next.(Model), cmd)
	if len(m.opCommands) != 1 || m.opCommands[0].Name != "test" || m.opCommands[0].FileTypes != "go" {
		t.Fatalf("live model opCommands = %+v", m.opCommands)
	}

	// Overlapping file types on create is refused.
	conflict := h.send(t, extmsg.OpCommandActionCreate, &extmsg.OpCommandPayload{
		Name:      opCommandStringPtr("test"),
		FileTypes: opCommandStringPtr("go,rb"),
		Command:   opCommandStringPtr("echo clash"),
	})
	if !extmsg.IsErrorReply(conflict) || !strings.Contains(conflict, "already exists") {
		t.Fatalf("conflict reply = %q", conflict)
	}

	// Wildcard variant alongside typed variant is allowed.
	reply = h.send(t, extmsg.OpCommandActionCreate, &extmsg.OpCommandPayload{
		Name:    opCommandStringPtr("test"),
		Command: opCommandStringPtr("make test"),
	})
	if extmsg.IsErrorReply(reply) || !strings.Contains(reply, "test (*)") {
		t.Fatalf("wildcard create reply = %q", reply)
	}

	// List returns both sorted (* first, then go).
	listReply = h.send(t, extmsg.OpCommandActionList, nil)
	_, body, hasBody = extmsg.SplitBodyReply(listReply)
	if !hasBody {
		t.Fatalf("list reply missing body: %q", listReply)
	}
	var entries []extmsg.OpCommandEntry
	if err := json.Unmarshal([]byte(body), &entries); err != nil {
		t.Fatalf("decode list body: %v", err)
	}
	if len(entries) != 2 || entries[0].FileTypes != "*" || entries[1].FileTypes != "go" {
		t.Fatalf("entries = %+v", entries)
	}

	// Ambiguous update without targetFileTypes is refused.
	ambiguous := h.send(t, extmsg.OpCommandActionUpdate, &extmsg.OpCommandPayload{
		TargetName: "test",
		Command:    opCommandStringPtr("go test -race {$dpath}"),
	})
	if !extmsg.IsErrorReply(ambiguous) || !strings.Contains(ambiguous, "multiple op-commands") {
		t.Fatalf("ambiguous update reply = %q", ambiguous)
	}

	// Specific update renames and modifies the command.
	reply = h.send(t, extmsg.OpCommandActionUpdate, &extmsg.OpCommandPayload{
		TargetName:      "test",
		TargetFileTypes: "go",
		Name:            opCommandStringPtr("gotest"),
		Command:         opCommandStringPtr("go test -race {$dpath}"),
	})
	if extmsg.IsErrorReply(reply) || !strings.Contains(reply, "test (go) -> gotest (go)") {
		t.Fatalf("update reply = %q", reply)
	}

	// No-op update is refused.
	noop := h.send(t, extmsg.OpCommandActionUpdate, &extmsg.OpCommandPayload{
		TargetName: "gotest",
		Command:    opCommandStringPtr("go test -race {$dpath}"),
	})
	if !extmsg.IsErrorReply(noop) || !strings.Contains(noop, "no changes") {
		t.Fatalf("noop update reply = %q", noop)
	}

	// Unique name delete works without fileTypes.
	reply = h.send(t, extmsg.OpCommandActionDelete, &extmsg.OpCommandPayload{
		Name: opCommandStringPtr("gotest"),
	})
	if extmsg.IsErrorReply(reply) || !strings.Contains(reply, "deleted op-command gotest (go)") {
		t.Fatalf("delete reply = %q", reply)
	}
	remaining, _ := h.store.LoadOpCommands()
	if len(remaining) != 1 || remaining[0].FileTypes != "*" {
		t.Fatalf("remaining = %+v", remaining)
	}
}

func TestExternalOpCommandsValidationRejectsBadInput(t *testing.T) {
	h := opCommandExternalSetup(t, store.OpCommandPolicyAllow)
	cases := []struct {
		name    string
		payload extmsg.OpCommandPayload
		want    string
	}{
		{"multiline command", extmsg.OpCommandPayload{Name: opCommandStringPtr("build"), Command: opCommandStringPtr("go vet ./...\ngo test ./...")}, "single line"},
		{"invalid placeholder", extmsg.OpCommandPayload{Name: opCommandStringPtr("build"), Command: opCommandStringPtr(`echo "{$1}"`)}, "quote"},
		{"name with space", extmsg.OpCommandPayload{Name: opCommandStringPtr("my build"), Command: opCommandStringPtr("go build")}, "spaces"},
		{"name with at", extmsg.OpCommandPayload{Name: opCommandStringPtr("a@b"), Command: opCommandStringPtr("go build")}, "@"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reply := h.send(t, extmsg.OpCommandActionCreate, &tc.payload)
			if !extmsg.IsErrorReply(reply) || !strings.Contains(reply, tc.want) {
				t.Fatalf("reply = %q, want error containing %q", reply, tc.want)
			}
		})
	}
}

func TestExternalOpCommandsAskFlowAllowRejectExpireAndQueue(t *testing.T) {
	t.Run("allow persists and reloads model", func(t *testing.T) {
		h := opCommandExternalSetup(t, store.OpCommandPolicyAsk)
		replyCh := make(chan string, 1)
		go func() {
			replyCh <- h.send(t, extmsg.OpCommandActionCreate, &extmsg.OpCommandPayload{
				Name:      opCommandStringPtr("lint"),
				FileTypes: opCommandStringPtr("go"),
				Command:   opCommandStringPtr("go vet {$dpath}"),
			})
		}()

		ask := nextNotice[opCommandAskMsg](t, h.notices)
		m, _ := deliver(h.model, ask)
		if m.choice.kind != choiceOpCommand {
			t.Fatalf("choice kind = %v, want choiceOpCommand", m.choice.kind)
		}
		plain := ansi.Strip(m.View().Content)
		for _, want := range []string{"create a Ctrl+R op-command", "lint (go)", "+ go vet {$dpath}", "Allow", "Reject"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("overlay missing %q:\n%s", want, plain)
			}
		}

		m = key(m, keyPress(tea.KeyEnter)) // Allow
		reply := <-replyCh
		if extmsg.IsErrorReply(reply) || !strings.Contains(reply, "created op-command lint (go)") {
			t.Fatalf("reply = %q", reply)
		}
		changed := nextNotice[opCommandsChangedMsg](t, h.notices)
		next, cmd := m.Update(changed)
		m = settleOpCommands(next.(Model), cmd)
		if len(m.opCommands) != 1 || m.opCommands[0].Name != "lint" {
			t.Fatalf("reloaded opCommands = %+v", m.opCommands)
		}
	})

	t.Run("reject leaves store untouched", func(t *testing.T) {
		h := opCommandExternalSetup(t, store.OpCommandPolicyAsk)
		replyCh := make(chan string, 1)
		go func() {
			replyCh <- h.send(t, extmsg.OpCommandActionCreate, &extmsg.OpCommandPayload{
				Name:    opCommandStringPtr("danger"),
				Command: opCommandStringPtr("rm -rf tmp"),
			})
		}()

		ask := nextNotice[opCommandAskMsg](t, h.notices)
		m, _ := deliver(h.model, ask)
		m = key(m, keyPress(tea.KeyEsc)) // Reject
		reply := <-replyCh
		if !extmsg.IsErrorReply(reply) || !strings.Contains(reply, extmsg.PhraseOpCommandRejected) {
			t.Fatalf("reject reply = %q", reply)
		}
		saved, _ := h.store.LoadOpCommands()
		if len(saved) != 0 {
			t.Fatalf("rejected create must not save: %+v", saved)
		}
	})

	t.Run("expired ask closes overlay and informs agent", func(t *testing.T) {
		h := opCommandExternalSetup(t, store.OpCommandPolicyAsk)
		h.receiver.opCommandConfirmWait = 40 * time.Millisecond
		replyCh := make(chan string, 1)
		go func() {
			replyCh <- h.send(t, extmsg.OpCommandActionCreate, &extmsg.OpCommandPayload{
				Name:    opCommandStringPtr("slow"),
				Command: opCommandStringPtr("echo hi"),
			})
		}()

		m, _ := deliver(h.model, nextNotice[opCommandAskMsg](t, h.notices))
		if m.choice.kind != choiceOpCommand {
			t.Fatal("overlay should be open")
		}
		m, _ = deliver(m, nextNotice[opCommandAskExpiredMsg](t, h.notices))
		if m.choice.open() {
			t.Fatal("expired ask must close its overlay")
		}
		reply := <-replyCh
		if !extmsg.IsErrorReply(reply) || !strings.Contains(reply, extmsg.PhraseOpCommandNoAnswer) {
			t.Fatalf("timeout reply = %q", reply)
		}
	})

	t.Run("queued second ask opens after first resolves", func(t *testing.T) {
		h := opCommandExternalSetup(t, store.OpCommandPolicyAsk)
		firstCh := make(chan string, 1)
		secondCh := make(chan string, 1)
		go func() {
			firstCh <- h.send(t, extmsg.OpCommandActionCreate, &extmsg.OpCommandPayload{
				Name:    opCommandStringPtr("first"),
				Command: opCommandStringPtr("echo 1"),
			})
		}()
		ask1 := nextNotice[opCommandAskMsg](t, h.notices)
		go func() {
			secondCh <- h.send(t, extmsg.OpCommandActionCreate, &extmsg.OpCommandPayload{
				Name:    opCommandStringPtr("second"),
				Command: opCommandStringPtr("echo 2"),
			})
		}()
		ask2 := nextNotice[opCommandAskMsg](t, h.notices)

		m, _ := deliver(h.model, ask1)
		m, _ = deliver(m, ask2)
		m = key(m, keyPress(tea.KeyEnter)) // Allow first
		<-firstCh
		if m.choice.kind != choiceOpCommand || !strings.Contains(ansi.Strip(m.View().Content), "second") {
			t.Fatalf("second ask should open right after first: choice=%v", m.choice.kind)
		}
		m = key(m, keyPress(tea.KeyEnter)) // Allow second
		<-secondCh
		saved, _ := h.store.LoadOpCommands()
		if len(saved) != 2 {
			t.Fatalf("saved = %+v, want 2", saved)
		}
	})
}

func TestExternalPanelTogglesOpCommandPolicy(t *testing.T) {
	m, _, _, _, settings := agentEditsModel(t, store.AgentEditPolicyReview)
	next, cmd := m.Update(ctrlKey('t'))
	m = settleAgentEdits(next.(Model), cmd)
	for m.inspectMenu != inspectMenuExternal {
		m = key(m, shiftKey(tea.KeyDown))
	}
	if plain := ansi.Strip(m.View().Content); !strings.Contains(plain, "op-commands") || !strings.Contains(plain, "● ask first") {
		t.Fatalf("panel should show op-commands asking by default:\n%s", plain)
	}
	m = key(m, keyPress(tea.KeyRight))
	m = key(m, keyPress(tea.KeyDown)) // ext file edits
	m = key(m, keyPress(tea.KeyDown)) // op-commands
	next, cmd = m.Update(keyPress(tea.KeyEnter))
	m = settleAgentEdits(next.(Model), cmd)
	if saved, _ := settings.LoadExternalSettings(); saved.OpCommandPolicy != store.OpCommandPolicyAllow || m.external.settings.OpCommandPolicy != store.OpCommandPolicyAllow {
		t.Fatalf("Enter on op-commands switches to allow: %+v", saved)
	}

	next, cmd = m.inspectExternalCommand("opcmd ask")
	m = settleAgentEdits(next.(Model), cmd)
	if saved, _ := settings.LoadExternalSettings(); saved.OpCommandPolicy != store.OpCommandPolicyAsk {
		t.Fatalf("ext opcmd ask switches back: %+v", saved)
	}
	next, _ = m.inspectExternalCommand("opcmd maybe")
	if !strings.Contains(next.(Model).errText, "ext opcmd ask|allow") {
		t.Fatalf("bad value shows usage: %q", next.(Model).errText)
	}
}

func settleOpCommands(m Model, cmd tea.Cmd) Model {
	for step := 0; step < 16 && cmd != nil; step++ {
		msg := cmd()
		if msg == nil {
			break
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			var pending []tea.Cmd
			for _, sub := range batch {
				if sub == nil {
					continue
				}
				subMsg := sub()
				if subMsg == nil {
					continue
				}
				var next tea.Model
				var nextCmd tea.Cmd
				next, nextCmd = m.Update(subMsg)
				m = next.(Model)
				if nextCmd != nil {
					pending = append(pending, nextCmd)
				}
			}
			cmd = tea.Batch(pending...)
			continue
		}
		next, nextCmd := m.Update(msg)
		m, cmd = next.(Model), nextCmd
	}
	return m
}
