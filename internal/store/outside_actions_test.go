package store

import (
	"strings"
	"testing"
	"time"
)

func TestOutsideActionLog(t *testing.T) {
	t.Run("should keep actions on disk when the log is ntee-db", func(t *testing.T) {
		exerciseOutsideActionLog(t, func() OutsideActionStore { return &OutsideActionLog{dir: t.TempDir()} })
	})
	t.Run("should keep actions in memory when the log is the memory twin", func(t *testing.T) {
		exerciseOutsideActionLog(t, func() OutsideActionStore { return NewMemoryOutsideActionLog() })
	})
}

func exerciseOutsideActionLog(t *testing.T, newLog func() OutsideActionStore) {
	t.Helper()
	start := time.Unix(1_700_000_000, 0)

	t.Run("should list a session's actions oldest first when loaded by session", func(t *testing.T) {
		log := newLog()
		for index, entry := range []struct{ session, path string }{{"s1", "/a"}, {"s2", "/b"}, {"s1", "/c"}} {
			action := OutsideAction{Session: entry.session, Path: entry.path, Action: OutsideActionModified, Decision: OutsideDecisionAllowedByUser, At: start.Add(time.Duration(index) * time.Second)}
			if err := log.AppendOutsideAction(action); err != nil {
				t.Fatal(err)
			}
		}
		actions, err := log.LoadOutsideActionsForSession("s1")
		if err != nil {
			t.Fatal(err)
		}
		if len(actions) != 2 || actions[0].Path != "/a" || actions[1].Path != "/c" {
			t.Fatalf("s1's two actions, oldest first: %+v", actions)
		}
		recent, err := log.LoadRecentOutsideActions(2)
		if err != nil || len(recent) != 2 || recent[0].Path != "/b" || recent[1].Path != "/c" {
			t.Fatalf("the two newest actions, oldest first: %+v %v", recent, err)
		}
	})

	t.Run("should cap stored content and flag it truncated when a side exceeds 256 KiB", func(t *testing.T) {
		log := newLog()
		big := strings.Repeat("é", MaxOutsideActionContentBytes)
		if err := log.AppendOutsideAction(OutsideAction{Session: "s1", Before: "small", After: big, At: start}); err != nil {
			t.Fatal(err)
		}
		actions, _ := log.LoadOutsideActionsForSession("s1")
		if len(actions) != 1 || actions[0].BeforeTruncated || !actions[0].AfterTruncated || len(actions[0].After) > MaxOutsideActionContentBytes || !strings.HasSuffix(actions[0].After, "é") {
			t.Fatalf("the big side is cut on a rune boundary and flagged: before cut %v, after cut %v, %d bytes", actions[0].BeforeTruncated, actions[0].AfterTruncated, len(actions[0].After))
		}
	})

	t.Run("should drop the oldest actions when the global cap is passed", func(t *testing.T) {
		log := newLog()
		for index := range MaxOutsideActions + 3 {
			if err := log.AppendOutsideAction(OutsideAction{Session: "s1", At: start.Add(time.Duration(index) * time.Millisecond)}); err != nil {
				t.Fatal(err)
			}
		}
		actions, _ := log.LoadOutsideActionsForSession("s1")
		if len(actions) != MaxOutsideActions || !actions[0].At.Equal(start.Add(3*time.Millisecond)) {
			t.Fatalf("the log keeps the newest %d: %d kept, first at %v", MaxOutsideActions, len(actions), actions[0].At)
		}
	})

	t.Run("should delete a session's actions when its session is trimmed", func(t *testing.T) {
		log := newLog()
		for index, session := range []string{"s1", "s2", "s3"} {
			if err := log.AppendOutsideAction(OutsideAction{Session: session, At: start.Add(time.Duration(index) * time.Second)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := log.DeleteOutsideActionsForSessions([]string{"s1", "s3"}); err != nil {
			t.Fatal(err)
		}
		for session, want := range map[string]int{"s1": 0, "s2": 1, "s3": 0} {
			if actions, _ := log.LoadOutsideActionsForSession(session); len(actions) != want {
				t.Fatalf("%s keeps %d actions, got %d", session, want, len(actions))
			}
		}
	})
}

func TestAgentEditLogReportsTrimmedSessions(t *testing.T) {
	t.Run("should hand the evicted session ids to the handler when the keep limit trims them", func(t *testing.T) {
		log := &AgentEditLog{dir: t.TempDir(), apart: map[string]bool{}}
		var trimmed []string
		log.OnSessionsTrimmed(func(sessions []string) { trimmed = append(trimmed, sessions...) })
		start := time.Unix(1_700_000_000, 0)
		for index, id := range []string{"mcp-1-2-1", "mcp-1-2-2", "mcp-1-2-3"} {
			session := AgentEditSession{Session: id, StartedAt: start, EndedAt: start.Add(time.Duration(index) * time.Second)}
			if err := log.FinishAgentEdit(session, 2); err != nil {
				t.Fatal(err)
			}
		}
		if len(trimmed) != 1 || trimmed[0] != "mcp-1-2-1" {
			t.Fatalf("the oldest session is reported trimmed: %v", trimmed)
		}
		if err := log.TrimAgentEdits(1); err != nil {
			t.Fatal(err)
		}
		if len(trimmed) != 2 || trimmed[1] != "mcp-1-2-2" {
			t.Fatalf("lowering the keep limit reports the next one: %v", trimmed)
		}
	})
}

func TestOutsideEditPolicyDefaults(t *testing.T) {
	t.Run("should default the outside edit policy to ask when the stored value is unknown", func(t *testing.T) {
		if got := (ExternalSettings{OutsideEditPolicy: "whatever"}).withDefaults().OutsideEditPolicy; got != OutsideEditPolicyAsk {
			t.Fatalf("got %q", got)
		}
		if got := (ExternalSettings{OutsideEditPolicy: OutsideEditPolicyAllow}).withDefaults().OutsideEditPolicy; got != OutsideEditPolicyAllow {
			t.Fatalf("allow is kept: %q", got)
		}
	})
}
