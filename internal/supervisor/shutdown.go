package supervisor

import (
	"fmt"
	"os"
	"syscall"

	"github.com/tspotts/sshp/internal/output"
)

// Graceful shutdown: Interrupt (the first signal) and Force (the second).
//
// Only main turns OS signals, and a write error on stdout, into these calls;
// the supervisor never imports os/signal.
//
// Interrupt closes the queue (no Target starts), calls halt (retry delays are
// cancelled, and every running Attempt sees stop closed), and tells the
// printer. Each runAttempt, on seeing stop closed, escalates its own child:
// SIGTERM now and SIGKILL after KillGrace. That is why there is no registry of
// children: a worker that took a Target just before the signal and spawns
// just after it still ends up signalled, because its Attempt selects on stop
// from the moment the child exists. Children share sshp's process group
// (ADR 0002), so only each child's pid is signalled.
//
// Force closes the force channel that every escalation selects on, which
// turns each pending grace period into an immediate SIGKILL. It does not skip
// the reaping: sshp waits for the killed children to exit and for their output
// to drain, which after SIGKILL is immediate unless a leaked pipe holder keeps
// a pipe open, when WaitDelay (2s) bounds it as everywhere else.
//
// Unspecified choices made here:
//
//   - The notice is "<NAME> received, terminating N running (signal again to
//     force)", on stderr as an sshp line ("[sshp] ..."), in every Output mode.
//     NAME is SIGINT, SIGTERM or SIGHUP, else the os.Signal's own String. N is
//     the number of ssh children alive when the signal was handled, the ones
//     that will be sent SIGTERM; a Target that is in a retry delay has none.
//   - SIGPIPE stands for a closed stdout: Interrupt(syscall.SIGPIPE) is the
//     same shutdown, with no notice (and no Event at all, so it is safe to call
//     from the printer's own goroutine, which is where OnWriteError runs).
//   - Only a child that exits with a non-zero status after shutdown began is
//     Interrupted: a child that finishes with 0 (it handled SIGTERM, or was
//     done anyway) is an ordinary success. A timed-out Attempt stays a
//     timeout. An Interrupted Target is neither a failure nor retried, has
//     TargetResult.Interrupted set, and is counted as "interrupted" in the
//     status report. Result.Interrupted is set when a shutdown began at any
//     time before Run returned, including after every Target had finished: the
//     exit status is then 4 whatever else happened, as the decision says.
//   - A Target whose last Attempt failed and was waiting to retry when the
//     signal came has had its retries cancelled, but is not Interrupted: its
//     Attempt really failed, so it stays a failure (exit 4 still wins).
//   - An Interrupted Target sends no Done Event, so join mode lists it as
//     "interrupted while running" and drops its partial output.
//   - Interrupt after the first one, and Interrupt after Run has returned,
//     change nothing. A signal that arrives before Run has started is
//     remembered: nothing starts, and the notice (with N = 0) is written when
//     Run does start.
//   - Force on its own is a shutdown too (silent), so that it can be called
//     without Interrupt having come first.

// signalName is how a signal is named in the notice.
func signalName(sig os.Signal) string {
	switch sig {
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGPIPE:
		return "SIGPIPE"
	}
	return sig.String()
}

// Interrupt is the first signal: begin shutting the Run down, as described
// above. It is safe to call from any goroutine, any number of times; only the
// first call acts. sig names the signal in the notice; syscall.SIGPIPE means
// a closed stdout and is silent.
func (s *Supervisor) Interrupt(sig os.Signal) {
	if sig == syscall.SIGPIPE {
		s.begin(nil)
		return
	}
	s.begin(func(running int) string {
		return fmt.Sprintf("%s received, terminating %d running (signal again to force)", signalName(sig), running)
	})
}

// Force is the second signal: SIGKILL every child that is still running now,
// and every one that starts to be terminated from here on, without waiting
// out the grace period. It is safe to call from any goroutine, any number of
// times.
func (s *Supervisor) Force() {
	s.begin(func(int) string { return "" })
	s.forceOnce.Do(func() { close(s.force) })
}

// begin starts the shutdown, once. notice, if not nil, makes the Interrupted
// Event: it is given the number of children running and returns the text of
// the notice, which may be empty.
func (s *Supervisor) begin(notice func(running int) string) {
	s.shutdown.Do(func() {
		running := int(s.children.Load())
		s.interrupted.Store(true)
		s.closeQueue()
		s.halt()
		if notice != nil {
			s.send(output.Interrupted(notice(running)))
		}
	})
}

// stopping reports whether a shutdown has begun (halt has been called).
func (s *Supervisor) stopping() bool {
	select {
	case <-s.stop:
		return true
	default:
		return false
	}
}

// send hands an Event to the printer, or keeps it for when Run starts the
// printer if that has not happened yet. After Run has finished it is dropped.
func (s *Supervisor) send(e output.Event) {
	s.emit.Lock()
	defer s.emit.Unlock()
	switch {
	case s.events != nil:
		s.events <- e
	case !s.ran:
		s.early = append(s.early, e)
	}
}

// terminate stops a child that has not exited yet: SIGTERM, then SIGKILL after
// KillGrace or at once on Force (see escalate). It returns when the child has
// exited and the escalation is over.
func (s *Supervisor) terminate(p signaler, exited <-chan struct{}) {
	select {
	case <-exited: // it finished first: nothing to stop
		return
	default:
	}
	escalated := make(chan struct{})
	go func() { defer close(escalated); escalate(s.clock, p, exited, s.force) }()
	<-exited
	<-escalated
}
