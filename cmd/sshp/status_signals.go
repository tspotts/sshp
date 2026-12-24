package main

import (
	"os"
	"os/signal"
	"syscall"
)

// statusSignals are the signals that ask for a status report: SIGUSR1
// everywhere, plus whatever the platform adds (SIGINFO on macOS, the signal
// Ctrl-T sends; see status_signals_darwin.go).
func statusSignals() []os.Signal {
	return append([]os.Signal{syscall.SIGUSR1}, platformStatusSignals()...)
}

// handleStatusSignals calls status once for each status signal received, from
// its own goroutine, until the returned stop is called. Translating OS signals
// into supervisor calls is main's job alone; the supervisor never imports
// os/signal. A Go program that does not Notify for SIGUSR1 dies from it, so
// this is installed before the Run starts.
func handleStatusSignals(status func()) (stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, statusSignals()...)
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-ch:
				status()
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(ch)
		close(done)
		<-finished
	}
}
