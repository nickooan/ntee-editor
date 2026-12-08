package store

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	nteedb "github.com/nickooan/ntee-db/nteedb-core"
)

// OutsideAction is one agent edit to a file outside the project: written
// straight to disk (never staged), or refused by the user. It is linked to
// the agent's edit session by Session, so the session's history shows it.
type OutsideAction struct {
	Key             string    `json:"key"`
	Session         string    `json:"session"`
	Agent           string    `json:"agent"`
	Action          string    `json:"action"`
	Path            string    `json:"path"`
	BeforeExists    bool      `json:"beforeExists"`
	Before          string    `json:"before"`
	After           string    `json:"after"`
	BeforeTruncated bool      `json:"beforeTruncated"`
	AfterTruncated  bool      `json:"afterTruncated"`
	Added           int       `json:"added"`
	Removed         int       `json:"removed"`
	Decision        string    `json:"decision"`
	At              time.Time `json:"at"`
}

const (
	OutsideActionCreated  = "created"
	OutsideActionModified = "modified"
	OutsideActionDeleted  = "deleted"

	OutsideDecisionAllowedBySetting = "allowed-by-setting"
	OutsideDecisionAllowedByUser    = "allowed-by-user"
	OutsideDecisionRejected         = "rejected"
	OutsideDecisionNoAnswer         = "no-answer"

	// MaxOutsideActions caps the log across every session.
	MaxOutsideActions = 500
	// MaxOutsideActionContentBytes caps each side of a logged change.
	MaxOutsideActionContentBytes = 256 << 10
)

// Applied reports whether the action reached the disk.
func (action OutsideAction) Applied() bool {
	return action.Decision == OutsideDecisionAllowedBySetting || action.Decision == OutsideDecisionAllowedByUser
}

// OutsideActionStore keeps the outside-file action log.
type OutsideActionStore interface {
	AppendOutsideAction(action OutsideAction) error
	// LoadOutsideActionsForSession lists a session's actions, oldest first.
	LoadOutsideActionsForSession(session string) ([]OutsideAction, error)
	// LoadRecentOutsideActions lists the newest actions, oldest first.
	LoadRecentOutsideActions(limit int) ([]OutsideAction, error)
	DeleteOutsideActionsForSessions(sessions []string) error
}

const (
	outsideActionPrefix       = "act:"
	outsideActionSessionIndex = "session"
	outsideActionAllIndex     = "all"
	outsideActionAllValue     = "act"
)

var outsideActionSequence atomic.Uint64

// NewOutsideActionKey is a time-ordered key, unique within the process.
func NewOutsideActionKey(at time.Time) string {
	return fmt.Sprintf("%s%020d:%06d", outsideActionPrefix, at.UnixNano(), outsideActionSequence.Add(1)%1_000_000)
}

// WithCappedContent cuts each side to MaxOutsideActionContentBytes, at a
// rune boundary, and flags what it cut.
func (action OutsideAction) WithCappedContent() OutsideAction {
	action.Before, action.BeforeTruncated = capOutsideContent(action.Before, action.BeforeTruncated)
	action.After, action.AfterTruncated = capOutsideContent(action.After, action.AfterTruncated)
	return action
}

func capOutsideContent(content string, alreadyTruncated bool) (string, bool) {
	if len(content) <= MaxOutsideActionContentBytes {
		return content, alreadyTruncated
	}
	cut := MaxOutsideActionContentBytes
	for cut > 0 && !utf8.RuneStart(content[cut]) {
		cut--
	}
	return content[:cut], true
}

// OutsideActionLog is the ntee-db outside action log. It has a directory of
// its own: its indexes differ from the agent edit log's, and a connection's
// indexes must be the same on every call.
type OutsideActionLog struct {
	dir string
}

// NewOutsideActionLog is the outside action log of the project at
// projectRoot.
func NewOutsideActionLog(projectRoot string) (*OutsideActionLog, error) {
	dir, err := ExternalDir(projectRoot)
	if err != nil {
		return nil, err
	}
	return &OutsideActionLog{dir: filepath.Join(dir, "outside")}, nil
}

// Connections reports the log's connection.
func (log *OutsideActionLog) Connections() []ConnectionStatus {
	return []ConnectionStatus{connectionStatusAt(log.dir, "outside file edits", ConnectionSessionLease)}
}

func (log *OutsideActionLog) withDB(run func(db *nteedb.DB) error) error {
	return leaseDBAt(nteedb.Options{
		Dir: log.dir,
		Indexes: []nteedb.IndexDef{
			{Name: outsideActionSessionIndex, Kind: nteedb.KindString},
			// Every record shares one value here, so MaxPerValue caps the log.
			{Name: outsideActionAllIndex, Kind: nteedb.KindString, MaxPerValue: MaxOutsideActions},
		},
	}, connectionUse{}, run)
}

func (log *OutsideActionLog) AppendOutsideAction(action OutsideAction) error {
	if action.Key == "" {
		action.Key = NewOutsideActionKey(action.At)
	}
	data, err := json.Marshal(action.WithCappedContent())
	if err != nil {
		return err
	}
	return log.withDB(func(db *nteedb.DB) error {
		return db.PutIndexed(action.Key, data, nteedb.IndexValues{
			outsideActionSessionIndex: action.Session,
			outsideActionAllIndex:     outsideActionAllValue,
		})
	})
}

func (log *OutsideActionLog) LoadOutsideActionsForSession(session string) ([]OutsideAction, error) {
	var actions []OutsideAction
	err := log.withDB(func(db *nteedb.DB) error {
		keys, err := db.ByIndex(outsideActionSessionIndex, session)
		if err != nil {
			return err
		}
		actions, err = decodeOutsideActions(db, keys)
		return err
	})
	return actions, err
}

func (log *OutsideActionLog) LoadRecentOutsideActions(limit int) ([]OutsideAction, error) {
	var actions []OutsideAction
	err := log.withDB(func(db *nteedb.DB) error {
		keys, err := db.ByIndex(outsideActionAllIndex, outsideActionAllValue, -max(1, limit))
		if err != nil {
			return err
		}
		actions, err = decodeOutsideActions(db, keys)
		return err
	})
	return actions, err
}

func (log *OutsideActionLog) DeleteOutsideActionsForSessions(sessions []string) error {
	if len(sessions) == 0 {
		return nil
	}
	return log.withDB(func(db *nteedb.DB) error {
		for _, session := range sessions {
			keys, err := db.ByIndex(outsideActionSessionIndex, session)
			if err != nil {
				return err
			}
			for _, key := range keys {
				if err := db.Delete(key); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func decodeOutsideActions(db *nteedb.DB, keys []string) ([]OutsideAction, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	sort.Strings(keys)
	values, found, err := db.GetMany(keys)
	if err != nil {
		return nil, err
	}
	actions := make([]OutsideAction, 0, len(keys))
	for index := range keys {
		var action OutsideAction
		if found[index] && json.Unmarshal(values[index], &action) == nil {
			actions = append(actions, action)
		}
	}
	return actions, nil
}

// MemoryOutsideActionLog is the in-process OutsideActionStore (tests, and
// the fallback when the log directory can't be resolved).
type MemoryOutsideActionLog struct {
	mu      sync.Mutex
	actions []OutsideAction
}

func NewMemoryOutsideActionLog() *MemoryOutsideActionLog {
	return &MemoryOutsideActionLog{}
}

func (m *MemoryOutsideActionLog) AppendOutsideAction(action OutsideAction) error {
	if action.Key == "" {
		action.Key = NewOutsideActionKey(action.At)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.actions = append(m.actions, action.WithCappedContent())
	sort.Slice(m.actions, func(left, right int) bool { return m.actions[left].Key < m.actions[right].Key })
	if overflow := len(m.actions) - MaxOutsideActions; overflow > 0 {
		m.actions = append([]OutsideAction(nil), m.actions[overflow:]...)
	}
	return nil
}

func (m *MemoryOutsideActionLog) LoadOutsideActionsForSession(session string) ([]OutsideAction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var actions []OutsideAction
	for _, action := range m.actions {
		if action.Session == session {
			actions = append(actions, action)
		}
	}
	return actions, nil
}

func (m *MemoryOutsideActionLog) LoadRecentOutsideActions(limit int) ([]OutsideAction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	start := max(0, len(m.actions)-max(1, limit))
	return append([]OutsideAction(nil), m.actions[start:]...), nil
}

func (m *MemoryOutsideActionLog) DeleteOutsideActionsForSessions(sessions []string) error {
	removed := make(map[string]bool, len(sessions))
	for _, session := range sessions {
		removed[session] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.actions[:0]
	for _, action := range m.actions {
		if !removed[action.Session] {
			kept = append(kept, action)
		}
	}
	m.actions = kept
	return nil
}
