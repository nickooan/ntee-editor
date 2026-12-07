package store

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// ReviewThread is a conversation the user starts on lines of a reviewed
// file and the session's agent answers. It is stored inside its session's
// record — a review session's ExternalRecord, an edit session's
// AgentEditSession — never under keys of its own, so the caps that evict
// those records release their threads with them.
type ReviewThread struct {
	ID  string `json:"id"`  // "c<n>", unique among the editor's live sessions
	Rel string `json:"rel"` // workspace-relative path
	// Line and LineTo are the 1-based new-side lines (LineTo = Line for one
	// line); ColumnFrom/ColumnTo a 1-based inclusive span on one line, 0
	// for whole lines.
	Line       int               `json:"line"`
	LineTo     int               `json:"lineTo"`
	ColumnFrom int               `json:"columnFrom"`
	ColumnTo   int               `json:"columnTo"`
	Code       []string          `json:"code"`     // the commented rows as the review showed them; a removed row starts with "-"
	Selected   string            `json:"selected"` // a column span's text, "" for whole lines
	State      ReviewThreadState `json:"state"`
	// DeliveredAt is when the agent last heard the thread (zero = never):
	// the editor shows the agent at work on it for a while after.
	DeliveredAt time.Time `json:"deliveredAt"`
	// Outdated: the agent changed the commented lines since; the thread
	// collapses but keeps its conversation.
	Outdated bool                  `json:"outdated"`
	Messages []ReviewThreadMessage `json:"messages"`
}

// ReviewThreadState is where a thread's conversation stands.
type ReviewThreadState string

const (
	ThreadQueued    ReviewThreadState = "queued"    // the user's last message waits for the agent's next wait
	ThreadDelivered ReviewThreadState = "delivered" // the agent heard it, no answer yet
	ThreadReplied   ReviewThreadState = "replied"   // the agent answered last
)

// ReviewThreadAuthor is who wrote a message.
type ReviewThreadAuthor string

const (
	ThreadAuthorUser  ReviewThreadAuthor = "user"
	ThreadAuthorAgent ReviewThreadAuthor = "agent"
)

// ReviewThreadMessage is one message of a thread.
type ReviewThreadMessage struct {
	Author      ReviewThreadAuthor `json:"author"`
	Agent       string             `json:"agent"` // the answering agent's id; "" for the user or an unnamed agent
	Text        string             `json:"text"`
	At          time.Time          `json:"at"`
	BackToAgent bool               `json:"backToAgent,omitempty"`
}

// The caps that keep one session's threads — and so its one record —
// bounded.
const (
	MaxReviewThreads        = 100
	MaxReviewThreadMessages = 40
	MaxReviewThreadsBytes   = 512 << 10
)

// ErrReviewThreadsFull is a cap refusing a new thread or message.
var ErrReviewThreadsFull = errors.New("comment limit reached")

// ReviewThreadsSize is what a session's threads weigh against
// MaxReviewThreadsBytes: their code and messages.
func ReviewThreadsSize(threads []ReviewThread) int {
	size := 0
	for _, thread := range threads {
		size += len(thread.Selected)
		for _, line := range thread.Code {
			size += len(line)
		}
		for _, message := range thread.Messages {
			size += len(message.Text)
		}
	}
	return size
}

// CheckReviewThreadRoom refuses a message of added bytes on a session's
// threads once a cap is reached: a new thread (thread == "") past
// MaxReviewThreads, a message past MaxReviewThreadMessages on its thread,
// or either past MaxReviewThreadsBytes.
func CheckReviewThreadRoom(threads []ReviewThread, thread string, added int) error {
	if thread == "" && len(threads) >= MaxReviewThreads {
		return fmt.Errorf("%w: a session holds at most %d comment threads", ErrReviewThreadsFull, MaxReviewThreads)
	}
	for _, existing := range threads {
		if existing.ID == thread && len(existing.Messages) >= MaxReviewThreadMessages {
			return fmt.Errorf("%w: thread %s holds at most %d messages — continue in the agent's terminal", ErrReviewThreadsFull, thread, MaxReviewThreadMessages)
		}
	}
	if ReviewThreadsSize(threads)+added > MaxReviewThreadsBytes {
		return fmt.Errorf("%w: a session's comments hold at most %d KiB", ErrReviewThreadsFull, MaxReviewThreadsBytes>>10)
	}
	return nil
}

// LastMessage is the thread's newest message; false for none.
func (thread ReviewThread) LastMessage() (ReviewThreadMessage, bool) {
	if len(thread.Messages) == 0 {
		return ReviewThreadMessage{}, false
	}
	return thread.Messages[len(thread.Messages)-1], true
}

// QueuedReviewThreads counts the threads whose last user message the agent
// has not heard yet.
func QueuedReviewThreads(threads []ReviewThread) int {
	count := 0
	for _, thread := range threads {
		if thread.State == ThreadQueued {
			count++
		}
	}
	return count
}

// withThreadDefaults stores threads explicitly: [] for none, and each
// thread's lists as [] too. It works on a copy: callers share the slice.
func withThreadDefaults(threads []ReviewThread) []ReviewThread {
	if threads == nil {
		return []ReviewThread{}
	}
	threads = slices.Clone(threads)
	for index := range threads {
		if threads[index].Code == nil {
			threads[index].Code = []string{}
		}
		if threads[index].Messages == nil {
			threads[index].Messages = []ReviewThreadMessage{}
		}
		if threads[index].LineTo < threads[index].Line {
			threads[index].LineTo = threads[index].Line
		}
	}
	return threads
}
