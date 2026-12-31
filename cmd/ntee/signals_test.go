package main

import (
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/app"
)

// recordingProgram records what the forwarder asks of the program.
type recordingProgram struct {
	mutex sync.Mutex
	sent  []tea.Msg
	quits int
}

func (program *recordingProgram) Send(msg tea.Msg) {
	program.mutex.Lock()
	defer program.mutex.Unlock()
	program.sent = append(program.sent, msg)
}

func (program *recordingProgram) Quit() {
	program.mutex.Lock()
	defer program.mutex.Unlock()
	program.quits++
}

func (program *recordingProgram) snapshot() ([]tea.Msg, int) {
	program.mutex.Lock()
	defer program.mutex.Unlock()
	return append([]tea.Msg(nil), program.sent...), program.quits
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSignalForwarderQuitsThroughTheEditorThenAtOnce(t *testing.T) {
	signals := make(chan os.Signal, 2)
	program := &recordingProgram{}
	forwarder, done := &signalForwarder{}, make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		forwarder.run(signals, program, done)
		close(stopped)
	}()

	signals <- syscall.SIGTERM
	waitFor(t, func() bool { sent, _ := program.snapshot(); return len(sent) == 1 })
	sent, quits := program.snapshot()
	if message, ok := sent[0].(app.TerminationSignalMsg); !ok || message.Signal != syscall.SIGTERM || quits != 0 {
		t.Fatalf("the first signal goes to the editor to quit cleanly: %#v quits=%d", sent, quits)
	}

	signals <- syscall.SIGINT
	waitFor(t, func() bool { _, quits := program.snapshot(); return quits == 1 })
	if sent, _ := program.snapshot(); len(sent) != 1 {
		t.Fatal("a second signal quits at once instead of asking the editor again")
	}
	if forwarder.received() != syscall.SIGTERM {
		t.Fatalf("the exit code follows the first signal, got %v", forwarder.received())
	}

	close(done)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("closing done stops the forwarder")
	}
}

type blockingProgram struct {
	unblock chan struct{}
}

func (p *blockingProgram) Send(tea.Msg) { <-p.unblock }
func (p *blockingProgram) Quit()        { <-p.unblock }

func TestSignalForwarderForceExitsWhenProgramIsWedged(t *testing.T) {
	signals := make(chan os.Signal, 2)
	program := &blockingProgram{unblock: make(chan struct{})}
	defer close(program.unblock)

	exited := make(chan int, 1)
	forwarder := &signalForwarder{
		forceExit:      func(code int) { exited <- code },
		forceExitDelay: 10 * time.Millisecond,
	}
	done := make(chan struct{})
	defer close(done)
	go forwarder.run(signals, program, done)

	signals <- syscall.SIGTERM
	signals <- syscall.SIGINT
	select {
	case code := <-exited:
		if code != 128+int(syscall.SIGTERM) {
			t.Fatalf("force exit code = %d, want %d", code, 128+int(syscall.SIGTERM))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second signal did not force-exit a wedged program")
	}
}

func TestExitCodeForSignal(t *testing.T) {
	for received, want := range map[os.Signal]int{syscall.SIGINT: 130, syscall.SIGTERM: 143, syscall.SIGHUP: 129} {
		if got := exitCodeForSignal(received); got != want {
			t.Errorf("%v: exit %d, want %d", received, got, want)
		}
	}
}

func TestTerminationSignalsIncludeTheTerminalClosing(t *testing.T) {
	want := map[os.Signal]bool{syscall.SIGINT: true, syscall.SIGTERM: true, syscall.SIGHUP: true}
	for _, received := range terminationSignals {
		delete(want, received)
	}
	if len(want) != 0 {
		t.Fatalf("not handled: %v", want)
	}
}
