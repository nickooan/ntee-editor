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
	t.Run("should detect rex when TERM_PROGRAM, REX_BLOCK and REX_BIN_DIR are set without REX_SESSION", func(t *testing.T) {
		vars := map[string]string{
			"TERM_PROGRAM": "rex",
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
		want := Location{Server: vars["REX_SERVER"], Block: vars["REX_BLOCK"]}
		if env.Location != want {
			t.Fatalf("Location = %+v, want %+v", env.Location, want)
		}
	})

	t.Run("should find rex on PATH when REX_BIN_DIR is missing", func(t *testing.T) {
		vars := map[string]string{
			"TERM_PROGRAM": "Rex",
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

	t.Run("should not detect rex when the environment is incomplete or unsafe", func(t *testing.T) {
		cases := []struct {
			name string
			vars map[string]string
			path string
		}{
			{"other terminal", map[string]string{"TERM_PROGRAM": "iTerm.app", "REX_BLOCK": "block:b"}, "/bin/rex"},
			{"missing block", map[string]string{"TERM_PROGRAM": "rex"}, "/bin/rex"},
			{"flag-like block", map[string]string{"TERM_PROGRAM": "rex", "REX_BLOCK": "--evil"}, "/bin/rex"},
			{"whitespace in server", map[string]string{"TERM_PROGRAM": "rex", "REX_BLOCK": "block:b", "REX_SERVER": "unix:///a b"}, "/bin/rex"},
			{"missing binary", map[string]string{"TERM_PROGRAM": "rex", "REX_BLOCK": "block:b"}, ""},
		}
		for _, testCase := range cases {
			t.Run(testCase.name, func(t *testing.T) {
				env := DetectFrom(
					func(key string) string { return testCase.vars[key] },
					func(string) (string, error) {
						if testCase.path == "" {
							return "", errors.New("missing")
						}
						return testCase.path, nil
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

func TestInspectBlock(t *testing.T) {
	env := Environment{Detected: true, BinaryPath: "/opt/rex/rex", Location: Location{Block: "block:editor"}}

	t.Run("should return session, window and owner when rex reports them", func(t *testing.T) {
		runner := env.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
			return []byte(`{"session_id":"session:s1","block":{"window_id":"window:w1","owner":"client:c1"}}`), nil
		})
		info, err := runner.InspectBlock(context.Background(), Location{Block: "block:agent"})
		if err != nil {
			t.Fatalf("InspectBlock failed: %v", err)
		}
		want := BlockInfo{SessionID: "session:s1", WindowID: "window:w1", OwnerClientID: "client:c1"}
		if info != want {
			t.Fatalf("info = %+v, want %+v", info, want)
		}
	})

	t.Run("should drop flag-like ids when rex reports them", func(t *testing.T) {
		runner := env.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
			return []byte(`{"session_id":"--evil","block":{"window_id":"-w","owner":"client:c1"}}`), nil
		})
		info, err := runner.InspectBlock(context.Background(), Location{Block: "block:agent"})
		if err != nil {
			t.Fatalf("InspectBlock failed: %v", err)
		}
		if info.SessionID != "" || info.WindowID != "" || info.OwnerClientID != "client:c1" {
			t.Fatalf("unexpected info %+v", info)
		}
	})

	t.Run("should return a parse error when rex prints something other than json", func(t *testing.T) {
		runner := env.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
			return []byte("not json"), nil
		})
		if _, err := runner.InspectBlock(context.Background(), Location{Block: "block:agent"}); err == nil || !strings.Contains(err.Error(), "parse rex block inspect") {
			t.Fatalf("expected parse error, got %v", err)
		}
	})
}

func TestFocus(t *testing.T) {
	baseEnv := Environment{
		Detected:   true,
		BinaryPath: "/opt/rex/rex",
		Location: Location{
			Server: "unix:///tmp/rex.sock",
			Block:  "block:editor",
		},
	}

	t.Run("should inspect, focus the block and select its tab in the owning app when focusing", func(t *testing.T) {
		var calls [][]string
		env := baseEnv.WithRunner(func(_ context.Context, binary string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{binary}, args...))
			if args[len(args)-1] == "--json" {
				return []byte(`{"session_id":"session:agent","block":{"window_id":"window:agent-tab","owner":"client:mac-app"}}`), nil
			}
			return nil, nil
		})
		if err := env.Focus(context.Background(), Location{Block: "block:agent"}); err != nil {
			t.Fatalf("Focus failed: %v", err)
		}
		want := [][]string{
			{"/opt/rex/rex", "--server", "unix:///tmp/rex.sock", "--timeout", "4s", "block", "inspect", "block:agent", "--json"},
			{"/opt/rex/rex", "--server", "unix:///tmp/rex.sock", "--timeout", "4s", "block", "focus", "block:agent"},
			{"/opt/rex/rex", "--server", "unix:///tmp/rex.sock", "--client", "client:mac-app", "--timeout", "4s", "do", "session.select", "session_id=session:agent", "window_id=window:agent-tab"},
		}
		if !reflect.DeepEqual(calls, want) {
			t.Fatalf("calls = %#v, want %#v", calls, want)
		}
	})

	t.Run("should omit the client and window when the block has no owner or window", func(t *testing.T) {
		var calls [][]string
		env := baseEnv.WithRunner(func(_ context.Context, binary string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{binary}, args...))
			if args[len(args)-1] == "--json" {
				return []byte(`{"session_id":"session:agent","block":{"window_id":"","owner":""}}`), nil
			}
			return nil, nil
		})
		if err := env.Focus(context.Background(), Location{Block: "block:agent"}); err != nil {
			t.Fatalf("Focus failed: %v", err)
		}
		wantSelect := []string{"/opt/rex/rex", "--server", "unix:///tmp/rex.sock", "--timeout", "4s", "do", "session.select", "session_id=session:agent"}
		if len(calls) != 3 || !reflect.DeepEqual(calls[2], wantSelect) {
			t.Fatalf("calls = %#v, want select %#v", calls, wantSelect)
		}
	})

	t.Run("should return the inspect error without focusing when inspect fails", func(t *testing.T) {
		var calls int
		env := baseEnv.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
			calls++
			return []byte("block not found\nmore detail"), errors.New("exit status 1")
		})
		err := env.Focus(context.Background(), Location{Block: "block:gone"})
		if err == nil || !strings.Contains(err.Error(), "rex block inspect: block not found") {
			t.Fatalf("expected inspect detail in error, got %v", err)
		}
		if calls != 1 {
			t.Fatalf("expected only the inspect call, got %d calls", calls)
		}
	})

	t.Run("should fail without focusing when inspect reports no session", func(t *testing.T) {
		var calls int
		env := baseEnv.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
			calls++
			return []byte(`{"block":{"window_id":"window:w"}}`), nil
		})
		if err := env.Focus(context.Background(), Location{Block: "block:agent"}); err == nil || !strings.Contains(err.Error(), "no session") {
			t.Fatalf("expected no session error, got %v", err)
		}
		if calls != 1 {
			t.Fatalf("expected only the inspect call, got %d calls", calls)
		}
	})

	t.Run("should report the session.select output when the app refuses actions", func(t *testing.T) {
		env := baseEnv.WithRunner(func(_ context.Context, _ string, args ...string) ([]byte, error) {
			switch {
			case args[len(args)-1] == "--json":
				return []byte(`{"session_id":"session:agent","block":{"window_id":"window:w","owner":"client:c"}}`), nil
			case strings.Contains(strings.Join(args, " "), "session.select"):
				return []byte("Error: Rex.app is not accepting actions."), errors.New("exit status 1")
			}
			return nil, nil
		})
		err := env.Focus(context.Background(), Location{Block: "block:agent"})
		if err == nil || !strings.Contains(err.Error(), "rex do session.select: Error: Rex.app is not accepting actions.") {
			t.Fatalf("expected session.select detail, got %v", err)
		}
	})

	t.Run("should refuse a target on a different Rex server without running rex", func(t *testing.T) {
		called := false
		env := baseEnv.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
			called = true
			return nil, nil
		})
		err := env.Focus(context.Background(), Location{Server: "unix:///other/rex.sock", Block: "block:agent"})
		if err == nil || !strings.Contains(err.Error(), "different Rex server") {
			t.Fatalf("expected different Rex server error, got %v", err)
		}
		if called {
			t.Fatalf("runner must not be called on mismatched server")
		}
	})

	t.Run("should refuse to focus when rex was not detected", func(t *testing.T) {
		var env Environment
		if err := env.Focus(context.Background(), Location{Block: "block:agent"}); err == nil {
			t.Fatalf("expected error when not detected")
		}
	})

	t.Run("should refuse a flag-like block without running rex", func(t *testing.T) {
		called := false
		env := baseEnv.WithRunner(func(context.Context, string, ...string) ([]byte, error) {
			called = true
			return nil, nil
		})
		if err := env.Focus(context.Background(), Location{Block: "--server"}); err == nil {
			t.Fatalf("expected invalid block error")
		}
		if called {
			t.Fatalf("runner must not be called for an invalid block")
		}
	})
}
