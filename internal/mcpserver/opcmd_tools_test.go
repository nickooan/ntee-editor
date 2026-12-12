package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nickooan/ntee-editor/internal/extmsg"
)

func TestOpCommandToolsOverWire(t *testing.T) {
	h := newHarness(t)

	t.Run("list formats returned commands and empty list", func(t *testing.T) {
		h.setReply(func(request string) string {
			if strings.TrimSpace(request) != "opcmd list" {
				t.Errorf("request = %q, want opcmd list", request)
			}
			return extmsg.BodyReply("[]")
		})
		res := h.call(1, toolOpCommandList, nil)
		if res.IsError || !strings.Contains(res.Content[0].Text, "0 global Ctrl+R op-commands") {
			t.Fatalf("empty list = %+v", res)
		}

		entries, _ := json.Marshal([]extmsg.OpCommandEntry{
			{Name: "test", FileTypes: "*", Command: "make test"},
			{Name: "test", FileTypes: "go", Command: "go test -v {$dpath}"},
		})
		h.setReply(func(string) string { return extmsg.BodyReply(string(entries)) })
		res = h.call(2, toolOpCommandList, nil)
		if res.IsError || !strings.Contains(res.Content[0].Text, "2 global Ctrl+R op-commands") ||
			!strings.Contains(res.Content[0].Text, "go test -v {$dpath}") {
			t.Fatalf("populated list = %+v", res)
		}
	})

	t.Run("create sends JSON payload and returns editor reply", func(t *testing.T) {
		var captured string
		h.setReply(func(request string) string {
			captured = request
			return extmsg.OkReply("created op-command lint (go): go vet {$dpath}")
		})
		res := h.call(3, toolOpCommandCreate, map[string]any{
			"name":       "lint",
			"file_types": "go",
			"command":    "go vet {$dpath}",
		})
		if res.IsError || !strings.Contains(res.Content[0].Text, "created op-command lint (go)") {
			t.Fatalf("create = %+v", res)
		}
		parsed, err := extmsg.Parse(captured)
		if err != nil || parsed.Command != extmsg.CommandOpCommand || parsed.Args[0] != extmsg.OpCommandActionCreate {
			t.Fatalf("captured = %q (%v)", captured, err)
		}
	})

	t.Run("update and delete forward payloads cleanly", func(t *testing.T) {
		var captured string
		h.setReply(func(request string) string {
			captured = request
			return extmsg.OkReply("updated op-command lint (go): go vet ./...")
		})
		res := h.call(4, toolOpCommandUpdate, map[string]any{
			"target_name":       "lint",
			"target_file_types": "go",
			"command":           "go vet ./...",
		})
		if res.IsError || !strings.Contains(res.Content[0].Text, "updated op-command lint (go)") {
			t.Fatalf("update = %+v", res)
		}
		parsed, err := extmsg.Parse(captured)
		if err != nil || parsed.Args[0] != extmsg.OpCommandActionUpdate {
			t.Fatalf("captured update = %q (%v)", captured, err)
		}

		h.setReply(func(request string) string {
			captured = request
			return extmsg.OkReply("deleted op-command lint (go)")
		})
		res = h.call(5, toolOpCommandDelete, map[string]any{
			"name":       "lint",
			"file_types": "go",
		})
		if res.IsError || !strings.Contains(res.Content[0].Text, "deleted op-command lint (go)") {
			t.Fatalf("delete = %+v", res)
		}
		parsed, err = extmsg.Parse(captured)
		if err != nil || parsed.Args[0] != extmsg.OpCommandActionDelete {
			t.Fatalf("captured delete = %q (%v)", captured, err)
		}
	})

	t.Run("local validation rejects invalid templates and newlines before dialing", func(t *testing.T) {
		called := false
		h.setReply(func(string) string {
			called = true
			return extmsg.OkReply("unexpected")
		})
		res := h.call(6, toolOpCommandCreate, map[string]any{
			"name":    "bad",
			"command": "echo hi\necho bye",
		})
		if !res.IsError || !strings.Contains(res.Content[0].Text, "single line") || called {
			t.Fatalf("multiline create = %+v called=%v", res, called)
		}
		res = h.call(7, toolOpCommandCreate, map[string]any{
			"name":    "bad",
			"command": `echo "{$1}"`,
		})
		if !res.IsError || !strings.Contains(res.Content[0].Text, "quote") || called {
			t.Fatalf("quoted placeholder create = %+v called=%v", res, called)
		}
		res = h.call(8, toolOpCommandUpdate, map[string]any{
			"target_name": "lint",
		})
		if !res.IsError || !strings.Contains(res.Content[0].Text, "at least one") || called {
			t.Fatalf("empty update = %+v called=%v", res, called)
		}
	})

	t.Run("no running editor returns clear error", func(t *testing.T) {
		h.mu.Lock()
		h.noEditor = true
		h.mu.Unlock()
		defer func() {
			h.mu.Lock()
			h.noEditor = false
			h.mu.Unlock()
		}()
		res := h.call(9, toolOpCommandList, nil)
		if !res.IsError || !strings.Contains(res.Content[0].Text, "no ntee editor is open") {
			t.Fatalf("no editor = %+v", res)
		}
	})
}
