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
// children: a Slot that took a Target just before the signal and spawns
// just after it still ends up signalled, because its Attempt selects on stop
// from the moment the child exists. Children share sshp's process group
// (ADR 0002), so only each child's pid is signalled.
//
// Force closes the force channel that every escalation selects on, which
// turns each pending grace period into an immediate SIGKILL. The second signal
// means "exit at once, no further drain", so after Force nothing waits for the
// printer or for a pipe holder any longer than ForceDrain (250ms): output
// Events that do not fit the printer's buffer are dropped instead of
// waited for (put), a killed child whose output is still held open by a
// grandchild is abandoned after ForceDrain (terminate) and Run stops waiting
// for a printer that is stuck in a write after the same time (awaitPrinter).
//
// Neither signal ever waits for the printer. A stalled stdout fills the
// 256-Event buffer and blocks everything that sends into it, so Interrupt
// never blocks on it: it tries a non-blocking send first (the notice is then
// queued in order, ahead of anything Run sends afterwards, and cannot be lost
// to a Run that ends at once) and only when that cannot be done right now,
// because the buffer is full, hands the notice to a goroutine. Otherwise
// main's signal goroutine would block in the first signal and never read the
// second.
//
// Unspecified choices made here:
//
//   - The notice is "<NAME> received, terminating N running (signal again to
//     force)", on stderr as an sshp line ("[sshp] ..."), in every Output mode.
//     NAME is SIGINT, SIGTERM or SIGHUP, else the os.Signal's own String. N is
//     the number of ssh children still running when the signal was handled,
//     the ones that will be sent SIGTERM; a Target that is in a retry delay has
//     none, and neither has one whose ssh has exited and only drains its pipes.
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
//   - Known race (ADR 0002): a terminal Ctrl-C reaches every ssh and sshp
//     at the same moment. ssh answers it by exiting 255, and if that child is
//     reaped before sshp's own signal handling has called Interrupt, shutdown
//     has not begun yet, so that Attempt is a plain failure, not Interrupted.
//     What still holds: no retry is started after Interrupt (the retry loop and
//     waitRetry both look at stop, so a delay in progress is cancelled and a
//     started Attempt is terminated at once), and the Run exits 4 whatever
//     the Target counts as. What can differ is that the Target is shown as
//     failed rather than interrupted, and that a "retrying" notice may print
//     just before the shutdown notice. Closing that window would need a
//     guess about why ssh exited, so it is left alone.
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

// Forced reports whether Force has been called. After it the printer may be
// parked in a write that never returns, so a caller must not write to the same
// streams itself.
func (s *Supervisor) Forced() bool {
	select {
	case <-s.force:
		return true
	default:
		return false
	}
}

// begin starts the shutdown, once. notice, if not nil, makes the Interrupted
// Event: it is given the number of children running and returns the text of
// the notice, which may be empty (then nothing is sent).
//
// begin never waits for the printer. The notice is sent without blocking when
// that is possible (sendNow); when the printer is stalled the Event buffer is
// full and a send would block, so then its own goroutine makes it. begin runs
// on main's signal goroutine (which must go on to read a second signal) and,
// for SIGPIPE, on the printer's own. It also does not hold shutdown while
// sending, so a second caller (the printer's write error) is never made to
// wait for a blocked first one.
func (s *Supervisor) begin(notice func(running int) string) {
	s.shutdown.Do(func() {
		running := int(s.children.Load())
		// Run waits for a notice that is still being delivered before it
		// closes the Event channel, or the notice (and, in join mode, the
		// Interrupted marker the printer needs for its summary) could be lost
		// to a Run that finished first. The wait is registered before halt so
		// that no Slot can finish, and Run proceed, without it.
		pending := s.noticePending()
		// Once Run has stopped waiting for notices every Slot has finished,
		// so there is nothing left to cut short: a signal now still stops
		// the printer's wait (halt), but the Run is not Interrupted. The
		// printer is not told either (the channel is closing), so marking it
		// would give exit 4 beside a summary that says everything finished.
		if pending {
			s.interrupted.Store(true)
		}
		s.closeQueue()
		s.halt()
		delivered := func() {
			if pending {
				s.notices.Done()
			}
		}
		if notice != nil {
			if text := notice(running); text != "" {
				e := output.Interrupted(text)
				if !s.sendNow(e) {
					go func() { defer delivered(); s.send(e) }()
					return
				}
			}
		}
		delivered()
	})
}

// noticePending registers an Interrupted notice that Run must wait for, and
// reports whether it was registered: it is not once Run has stopped waiting.
func (s *Supervisor) noticePending() bool {
	s.noticeMu.Lock()
	defer s.noticeMu.Unlock()
	if s.noticesClosed {
		return false
	}
	s.notices.Add(1)
	return true
}

// awaitNotices makes Run wait for the notices being delivered. A delivery
// blocked on a stalled printer ends at Force, like every put.
func (s *Supervisor) awaitNotices() {
	s.noticeMu.Lock()
	s.noticesClosed = true
	s.noticeMu.Unlock()
	s.notices.Wait()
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

// sendNow is send without ever waiting: it reports false, and does nothing,
// when the Event cannot be handed over right now (another sender holds the
// lock, which may be one blocked on a full buffer, or the buffer is full).
// Before Run starts it keeps the Event for the printer, and after Run it
// drops it, like send, and reports true.
func (s *Supervisor) sendNow(e output.Event) bool {
	if !s.emit.TryLock() {
		return false
	}
	defer s.emit.Unlock()
	switch {
	case s.events != nil:
		select {
		case s.events <- e:
			return true
		default:
			return false
		}
	case !s.ran:
		s.early = append(s.early, e)
	}
	return true
}

// send hands an Event to the printer, or keeps it for when Run starts the
// printer if that has not happened yet. After Run has finished it is dropped.
// Like put, it gives up on a full buffer once Force has been called.
func (s *Supervisor) send(e output.Event) {
	s.emit.Lock()
	defer s.emit.Unlock()
	switch {
	case s.events != nil:
		s.put(s.events, e)
	case !s.ran:
		s.early = append(s.early, e)
	}
}

// put hands an Event to the printer's channel. A full buffer blocks the
// caller, which is the back-pressure that keeps a slow stdout from making the
// Run buffer without limit, until Force is called: then nobody may wait for
// the printer any more, and an Event that does not fit is dropped.
func (s *Supervisor) put(events chan<- output.Event, e output.Event) {
	select {
	case events <- e:
		return
	default:
	}
	select {
	case events <- e:
	case <-s.force:
	}
}

// awaitPrinter waits for the printer goroutine to finish and returns its
// error. After Force it waits ForceDrain at most: a printer parked in a write
// to a stalled stdout cannot be interrupted, so it is abandoned, which is
// fine because the process is about to exit.
func (s *Supervisor) awaitPrinter(printed <-chan error) error {
	select {
	case err := <-printed:
		return err
	case <-s.force:
	}
	t := s.clock.NewTimer(ForceDrain)
	defer t.Stop()
	select {
	case err := <-printed:
		return err
	case <-t.C():
		// Abandoned. Whatever it had not yet written is lost, so the Run was
		// cut short even if no signal began before the last Slot finished
		// (see begin).
		s.interrupted.Store(true)
		// A write error the printer had already met still counts: it
		// happened, and it is what the exit status (3, not 4) is for.
		s.printMu.Lock()
		defer s.printMu.Unlock()
		return s.printErr
	}
}

// terminate stops a child that has not exited yet: SIGTERM, then SIGKILL after
// KillGrace or at once on Force (see escalate). It returns when the child has
// exited and the escalation is over, with one exception: once Force has been
// called it waits ForceDrain at most for the child to exit and its output to
// drain, and reports abandoned if that was not enough (a leaked pipe holder).
// The caller then must not look at what cmd.Wait is still working on.
func (s *Supervisor) terminate(p signaler, exited <-chan struct{}) (abandoned bool) {
	select {
	case <-exited: // it finished first: nothing to stop
		return false
	default:
	}
	escalated := make(chan struct{})
	go func() { defer close(escalated); escalate(s.clock, p, exited, s.force) }()
	select {
	case <-exited:
	case <-s.force:
		t := s.clock.NewTimer(ForceDrain)
		defer t.Stop()
		select {
		case <-exited:
		case <-t.C():
			abandoned = true
		}
	}
	<-escalated
	return abandoned
}
