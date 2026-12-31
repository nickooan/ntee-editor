package main

import (
	"os"
	"sync"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/app"
)

// terminationSignals end the editor: Ctrl+C when the input is not a terminal
// (in raw mode it is a key press), kill's default, and the terminal closing.
// Bubble Tea's own handler would end the program before Update ever saw
// them, and SIGHUP's default kills the process outright, so unsaved edits
// would be lost; the editor quits through its normal path instead.
var terminationSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP}

// programControl is the part of *tea.Program the forwarder drives.
type programControl interface {
	Send(msg tea.Msg)
	Quit()
}

// signalForwarder hands the first termination signal to the editor as
// app.TerminationSignalMsg, so it quits saving drafts and the session. A
// second signal quits at once: the user asked twice, or the save is stuck.
type signalForwarder struct {
	mutex          sync.Mutex
	first          os.Signal
	forceExit      func(code int)
	forceExitDelay time.Duration
}

const defaultForceExitDelay = 250 * time.Millisecond

// run forwards signals until done is closed.
func (forwarder *signalForwarder) run(signals <-chan os.Signal, program programControl, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case received := <-signals:
			forwarder.mutex.Lock()
			isFirst := forwarder.first == nil
			if isFirst {
				forwarder.first = received
			}
			first := forwarder.first
			forceExit := forwarder.forceExit
			delay := forwarder.forceExitDelay
			forwarder.mutex.Unlock()
			if isFirst {
				// Non-blocking dispatch so a wedged Update never prevents the
				// second signal from arriving here.
				go program.Send(app.TerminationSignalMsg{Signal: received})
			} else {
				go program.Quit()
				if forceExit != nil {
					if delay <= 0 {
						delay = defaultForceExitDelay
					}
					select {
					case <-done:
						return
					case <-time.After(delay):
						forceExit(exitCodeForSignal(first))
						return
					}
				}
			}
		}
	}
}

// received is the first signal forwarded, nil when none came.
func (forwarder *signalForwarder) received() os.Signal {
	forwarder.mutex.Lock()
	defer forwarder.mutex.Unlock()
	return forwarder.first
}

// exitCodeForSignal is the shell convention for a process ended by a
// signal: 128 plus its number (130 for SIGINT, 143 for SIGTERM).
func exitCodeForSignal(received os.Signal) int {
	if number, ok := received.(syscall.Signal); ok {
		return 128 + int(number)
	}
	return 1
}
