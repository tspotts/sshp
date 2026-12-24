package main

import (
	"os"
	"os/signal"
	"syscall"
)

// shutdownSignals are the signals that ask for a shutdown: SIGINT (Ctrl-C),
// SIGTERM (kill) and SIGHUP (the terminal went away). The first one received
// is Supervisor.Interrupt; each one after it is Supervisor.Force.
//
// A signal that was ignored when sshp started (nohup ignores SIGHUP; a shell
// starts a background job with SIGINT ignored) stays ignored: handling it
// would undo that, and Notify would also stop the ssh children from inheriting
// the ignored disposition.
func shutdownSignals() []os.Signal {
	var sigs []os.Signal
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		if !signal.Ignored(sig) {
			sigs = append(sigs, sig)
		}
	}
	return sigs
}

// handleShutdownSignals calls interrupt with the first shutdown signal
// received and force for every one after it, from its own goroutine, until
// the returned stop is called. Neither call may block on the printer (the
// supervisor guarantees it): this goroutine is the only reader of the second
// signal. As with the status signals, translating OS
// signals into supervisor calls is main's job alone. Notify replaces Go's
// default of dying on these signals, so this is installed before the Run
// starts.
func handleShutdownSignals(interrupt func(os.Signal), force func()) (stop func()) {
	ch := make(chan os.Signal, 2)
	// signal.Notify with no signals subscribes to every one of them.
	if sigs := shutdownSignals(); len(sigs) > 0 {
		signal.Notify(ch, sigs...)
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		first := true
		for {
			select {
			case sig := <-ch:
				if first {
					first = false
					interrupt(sig)
				} else {
					force()
				}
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

// disableSIGPIPEDeath stops a write to a closed stdout or stderr from killing
// sshp: Go's runtime exits with SIGPIPE on such a write unless the program has
// asked to be notified of the signal, and then the write fails with EPIPE
// instead, which the output printer reports and the supervisor turns into an
// interrupt (exit 4). It uses Notify, not Ignore, because an ignored signal
// stays ignored in the ssh children it spawns; a handled one is reset by exec.
func disableSIGPIPEDeath() {
	// Never read: Notify drops a signal for a channel that is full.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
}
