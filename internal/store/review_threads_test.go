package store

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	nteedb "github.com/nickooan/ntee-db/nteedb-core"
)

func reviewThread(id string, text string) ReviewThread {
	return ReviewThread{
		ID: id, Rel: "a.go", Line: 3, LineTo: 5, Code: []string{"  x := 1"}, State: ThreadReplied,
		Messages: []ReviewThreadMessage{
			{Author: ThreadAuthorUser, Text: text, At: time.Unix(1000, 0)},
			{Author: ThreadAuthorAgent, Agent: "a1", Text: "done", At: time.Unix(1001, 0)},
		},
	}
}

// allKeys lists every key in a db, so a test can see nothing is left over.
func allKeys(t *testing.T, db *nteedb.DB) []string {
	t.Helper()
	keys, err := db.PrefixScan("")
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestReviewSessionThreadsAreEvictedWithTheirRecord(t *testing.T) {
	history := &ExternalHistory{dir: t.TempDir()}
	const limit = 2
	var keys []string
	for index := range 3 {
		at := time.Unix(int64(2000+index), 0)
		record := ExternalRecord{Key: NewExternalRecordKey(at), Command: "review", Paths: []string{"a.go"}, ReceivedAt: at, Status: ExternalRunning}
		must(t, history.SaveExternalRecord(record, limit))
		// The session's threads change while it runs: the same key is
		// written again, and an overwrite never evicts.
		record.Threads = []ReviewThread{reviewThread("c1", strings.Repeat("why ", 100))}
		must(t, history.SaveExternalRecord(record, limit))
		record.Status = ExternalReviewed
		must(t, history.SaveExternalRecord(record, limit))
		keys = append(keys, record.Key)
	}
	records, err := history.LoadExternal()
	must(t, err)
	if len(records) != limit || records[0].Key != keys[2] || records[1].Key != keys[1] {
		t.Fatalf("the cap keeps the newest sessions: %+v", records)
	}
	if len(records[0].Threads) != 1 || records[0].Threads[0].Messages[1].Text != "done" || records[0].Status != ExternalReviewed {
		t.Fatalf("a record keeps its threads: %+v", records[0])
	}
	must(t, history.withDB(limit, func(db *nteedb.DB) error {
		if left := allKeys(t, db); len(left) != limit || slices.Contains(left, keys[0]) {
			t.Fatalf("the evicted session left nothing behind: %v", left)
		}
		return nil
	}))

	// A session whose record the cap dropped (the limit lowered mid-session)
	// is not written back: it is older than every record kept.
	must(t, history.TrimExternal(1))
	stale := records[1]
	stale.Threads = []ReviewThread{reviewThread("c2", "late")}
	must(t, history.SaveExternalRecord(stale, 1))
	must(t, history.withDB(1, func(db *nteedb.DB) error {
		if left := allKeys(t, db); len(left) != 1 || left[0] != keys[2] {
			t.Fatalf("the cap still holds, nothing stray: %v", left)
		}
		return nil
	}))
	// A newer one is an append under the cap.
	at := time.Unix(3000, 0)
	must(t, history.SaveExternalRecord(ExternalRecord{Key: NewExternalRecordKey(at), Command: "review", ReceivedAt: at}, 1))
	if records, _ := history.LoadExternal(); len(records) != 1 || records[0].Key != NewExternalRecordKey(at) {
		t.Fatalf("a newer session takes the one place: %+v", records)
	}
}

func TestMemoryHistorySavesRecordsLikeTheDB(t *testing.T) {
	history := NewMemoryExternalHistory()
	appendRecords(t, history, 2, 2)
	must(t, history.SaveExternalRecord(ExternalRecord{Key: NewExternalRecordKey(time.Unix(10, 0))}, 2))
	if records, _ := history.LoadExternal(); len(records) != 2 {
		t.Fatalf("an older record past the cap is not written: %+v", records)
	}
}

func TestAgentEditThreadsGoWithTheirRecord(t *testing.T) {
	log := &AgentEditLog{dir: t.TempDir()}
	base := time.Unix(1_800_000_000, 0)
	for index, id := range []string{"s1", "s2"} {
		session := agentEditSession(id, base.Add(time.Duration(index)*time.Minute))
		session.Threads = []ReviewThread{reviewThread("c1", "rename this")}
		session.ChangeRequests = []AgentEditChangeRequest{{At: base, ThreadIDs: []string{"c1"}}}
		must(t, log.SavePendingAgentEdit(session))
		pending, err := log.LoadPendingAgentEdits()
		must(t, err)
		if found := pending[len(pending)-1]; len(found.Threads) != 1 || found.ChangeRequests[0].ThreadIDs[0] != "c1" {
			t.Fatalf("a pending session keeps its threads: %+v", found)
		}
		session.Status, session.EndedAt = AgentEditApplied, session.StartedAt.Add(time.Hour)
		must(t, log.FinishAgentEdit(session, 1))
	}
	summaries, err := log.LoadFinishedAgentEditSummaries()
	must(t, err)
	if len(summaries) != 1 || len(summaries[0].Threads) != 1 || len(summaries[0].Threads[0].Messages) != 0 {
		t.Fatalf("the summary counts threads without their messages: %+v", summaries)
	}
	whole, found, err := log.LoadFinishedAgentEdit("s2")
	must(t, err)
	if !found || len(whole.Threads) != 1 || len(whole.Threads[0].Messages) != 2 {
		t.Fatalf("the trace keeps the conversation: %+v", whole.Threads)
	}
	must(t, log.withDB(func(db *nteedb.DB) error {
		if left := allKeys(t, db); len(left) != 2 {
			t.Fatalf("keep 1 leaves one record and its summary, nothing else: %v", left)
		}
		return nil
	}))
}

func TestReviewThreadsAreStoredExplicitly(t *testing.T) {
	data, err := json.Marshal(ExternalRecord{Key: "k"}.withDefaults())
	must(t, err)
	if !strings.Contains(string(data), `"threads":[]`) {
		t.Fatalf("no threads are written as []: %s", data)
	}
	var legacy ExternalRecord
	must(t, json.Unmarshal([]byte(`{"key":"k","command":"review","paths":["a.go"]}`), &legacy))
	if legacy.withDefaults().Threads == nil {
		t.Fatal("a legacy record loads with an empty thread list")
	}
	session := AgentEditSession{ChangeRequests: []AgentEditChangeRequest{{}}}.WithStoredDefaults()
	if session.Threads == nil || session.ChangeRequests[0].ThreadIDs == nil {
		t.Fatalf("a legacy edit session gets its defaults: %+v", session)
	}
}

func TestReviewThreadCapsRefuse(t *testing.T) {
	var threads []ReviewThread
	for index := range MaxReviewThreads {
		threads = append(threads, ReviewThread{ID: "c" + string(rune('a'+index%26))})
	}
	if err := CheckReviewThreadRoom(threads, "", 1); !errors.Is(err, ErrReviewThreadsFull) {
		t.Fatalf("a new thread past the cap is refused: %v", err)
	}
	full := ReviewThread{ID: "c1", Messages: make([]ReviewThreadMessage, MaxReviewThreadMessages)}
	if err := CheckReviewThreadRoom([]ReviewThread{full}, "c1", 1); !errors.Is(err, ErrReviewThreadsFull) {
		t.Fatalf("a message past a thread's cap is refused: %v", err)
	}
	if err := CheckReviewThreadRoom([]ReviewThread{full}, "", 1); err != nil {
		t.Fatalf("another thread still fits: %v", err)
	}
	big := ReviewThread{ID: "c1", Messages: []ReviewThreadMessage{{Text: strings.Repeat("x", MaxReviewThreadsBytes)}}}
	if err := CheckReviewThreadRoom([]ReviewThread{big}, "", 1); !errors.Is(err, ErrReviewThreadsFull) {
		t.Fatalf("a session's bytes are capped: %v", err)
	}
}
