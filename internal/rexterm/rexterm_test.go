package rexterm

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDetectFrom(t *testing.T) {
	t.Run("detects rex with REX_BIN_DIR", func(t *testing.T) {
		vars := map[string]string{
			"TERM_PROGRAM": "rex",
			"REX_SESSION":  "session:01a20743-6ebd-7069-9c4e-109f495434fc",
			"REX_BLOCK":    "block:01a2454a-f82c-7b4e-a1bf-348f4b08114e",
			"REX_SERVER":   "unix:///tmp/rex/server.sock",
			"REX_BIN_DIR":  "/opt/rex/bin",
		}
		env := DetectFrom(
			func(key string) string { return vars[key] },
			func(string) (string, error) { return "", errors.New("not in PATH") },
			func(path string) bool { return path == filepath.Join("/opt/rex/bin", "rex") },
		)
		if !env.Detected {
			t.Fatalf("expected Detected=true")
		}
		if env.BinaryPath != filepath.Join("/opt/rex/bin", "rex") {
			t.Fatalf("unexpected BinaryPath %q", env.BinaryPath)
		}
		if env.Location.Block != vars["REX_BLOCK"] || env.Location.Session != vars["REX_SESSION"] || env.Location.Server != vars["REX_SERVER"] {
			t.Fatalf("unexpected Location %+v", env.Location)
		}
	})

	t.Run("falls back to PATH when REX_BIN_DIR missing", func(t *testing.T) {
		vars := map[string]string{
			"TERM_PROGRAM": "Rex",
			"REX_SESSION":  "session:abc",
			"REX_BLOCK":    "block:def",
		}
		env := DetectFrom(
			func(key string) string { return vars[key] },
			func(name string) (string, error) { return "/usr/local/bin/" + name, nil },
			func(string) bool { return false },
		)
		if !env.Detected || env.BinaryPath != "/usr/local/bin/rex" {
			t.Fatalf("expected PATH fallback, got %+v", env)
		}
	})

	t.Run("disabled outside rex or missing vars or binary", func(t *testing.T) {
		cases := []struct {
			name string
			vars map[string]string
			path string
		}{
			{"other terminal", map[string]string{"TERM_PROGRAM": "iTerm.app", "REX_SESSION": "session:a", "REX_BLOCK": "block:b"}, "/bin/rex"},
			{"missing block", map[string]string{"TERM_PROGRAM": "rex", "REX_SESSION": "session:a"}, "/bin/rex"},
			{"missing session", map[string]string{"TERM_PROGRAM": "rex", "REX_BLOCK": "block:b"}, "/bin/rex"},
			{"flag-like block", map[string]string{"TERM_PROGRAM": "rex", "REX_SESSION": "session:a", "REX_BLOCK": "--evil"}, "/bin/rex"},
			{"whitespace in server", map[string]string{"TERM_PROGRAM": "rex", "REX_SESSION": "session:a", "REX_BLOCK": "block:b", "REX_SERVER": "unix:///a b"}, "/bin/rex"},
			{"missing binary", map[string]string{"TERM_PROGRAM": "rex", "REX_SESSION": "session:a", "REX_BLOCK": "block:b"}, ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := DetectFrom(
					func(key string) string { return tc.vars[key] },
					func(string) (string, error) {
						if tc.path == "" {
							return "", errors.New("missing")
						}
						return tc.path, nil
					},
					func(string) bool { return false },
				)
				if env.Detected {
					t.Fatalf("expected Detected=false, got %+v", env)
				}
			})
		}
	})
}

func TestFocus(t *testing.T) {
	baseEnv := Environment{
		Detected:   true,
		BinaryPath: "/opt/rex/rex",
		Location: Location{
			Server:  "unix:///tmp/rex.sock",
			Session: "session:editor",
			Block:   "block:editor",
		},
	}

	t.Run("same session focuses block, inspects window, and selects tab in app", func(t *testing.T) {
		var calls [][]string
		env := baseEnv.WithRunner(func(_ context.Context, binary string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{binary}, args...))
			if len(args) > 0 && args[len(args)-1] == "--json" {
				return []byte(`{"block":{"window_id":"window:agent-tab","owner":"client:mac-app"}}`), nil
			}
			return nil, nil
		})
		if err := env.Focus(context.Background(), Location{Block: "block:agent"}); err != nil {
			t.Fatalf("Focus failed: %v", err)
		}
		want := [][]string{
			{"/opt/rex/rex", "--server", "unix:///tmp/rex.sock", "--timeout", "4s", "block", "focus", "--session", "session:editor", "block:agent"},
			{"/opt/rex/rex", "--server", "unix:///tmp/rex.sock", "--timeout", "4s", "block", "inspect", "--session", "session:editor", "block:agent", "--json"},
			{"/opt/rex/rex", "--server", "unix:///tmp/rex.sock", "--client", "client:mac-app", "--timeout", "4s", "do", "session.select", "session_id=session:editor", "window_id=window:agent-tab"},
		}
		if !reflect.DeepEqual(calls, want) {
			t.Fatalf("calls = %#v, want %#v", calls, want)
		}
	})

	t.Run("different session omits client when unowned and selects session + window", func(t *testing.T) {
		var calls [][]string
		env := baseEnv.WithRunner(func(_ context.Context, binary string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{binary}, args...))
			if len(args) > 0 && args[len(args)-1] == "--json" {
				return []byte(`{"block":{"window_id":"window:other-tab","owner":""}}`), nil
			}
			return nil, nil
		})
		target := Location{Server: "unix:///tmp/rex.sock", Session: "session:agent", Block: "block:agent"}
		if err := env.Focus(context.Background(), target); err != nil {
			t.Fatalf("Focus failed: %v", err)
		}
		want := [][]string{
			{"/opt/rex/rex", "--server", "unix:///tmp/rex.sock", "--timeout", "4s", "block", "focus", "--session", "session:agent", "block:agent"},
			{"/opt/rex/rex", "--server", "unix:///tmp/rex.sock", "--timeout", "4s", "block", "inspect", "--session", "session:agent", "block:agent", "--json"},
			{"/opt/rex/rex", "--server", "unix:///tmp/rex.sock", "--timeout", "4s", "do", "session.select", "session_id=session:agent", "window_id=window:other-tab"},
		}
		if !reflect.DeepEqual(calls, want) {
			t.Fatalf("calls = %#v, want %#v", calls, want)
		}
	})

	t.Run("refuses different Rex server", func(t *testing.T) {
		called := false
		env := baseEnv.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
			called = true
			return nil, nil
		})
		err := env.Focus(context.Background(), Location{Server: "unix:///other/rex.sock", Session: "session:editor", Block: "block:agent"})
		if err == nil || !strings.Contains(err.Error(), "different Rex server") {
			t.Fatalf("expected different Rex server error, got %v", err)
		}
		if called {
			t.Fatalf("runner must not be called on mismatched server")
		}
	})

	t.Run("refuses when not detected", func(t *testing.T) {
		var env Environment
		if err := env.Focus(context.Background(), Location{Block: "block:agent"}); err == nil {
			t.Fatalf("expected error when not detected")
		}
	})

	t.Run("surfaces CLI output on failure", func(t *testing.T) {
		env := baseEnv.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
			return []byte("block not found\nmore detail"), errors.New("exit status 1")
		})
		err := env.Focus(context.Background(), Location{Block: "block:gone"})
		if err == nil || !strings.Contains(err.Error(), "block not found") {
			t.Fatalf("expected stderr detail in error, got %v", err)
		}
	})
}

func TestFocusCommand(t *testing.T) {
	editorWithWindow := Location{Session: "session:ed", Window: "window:ed", Block: "block:ed"}
	if got := FocusCommand(editorWithWindow, "session:ed"); got != "rex block focus -s session:ed block:ed && rex do session.select session_id=session:ed window_id=window:ed" {
		t.Fatalf("same-session FocusCommand with window = %q", got)
	}
	editor := Location{Session: "session:ed", Block: "block:ed"}
	if got := FocusCommand(editor, "session:ed"); got != "rex block focus -s session:ed block:ed" {
		t.Fatalf("same-session FocusCommand = %q", got)
	}
	if got := FocusCommand(editor, "session:other"); got != "rex block focus -s session:ed block:ed && rex do session.select session_id=session:ed" {
		t.Fatalf("cross-session FocusCommand = %q", got)
	}
}
