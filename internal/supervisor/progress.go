package supervisor

import (
	"sync"
	"time"

	"github.com/tspotts/sshp/internal/clock"
	"github.com/tspotts/sshp/internal/output"
)

// The status report (SIGUSR1, and SIGINFO on macOS; wired in main).
//
// Snapshot is the pure read: it copies the Run's progress under tracker.mu,
// so it is safe from any goroutine at any time. Status takes a Snapshot and
// hands it to the printer as an output.Status Event, which is what keeps the
// report from interleaving with child output: the printer goroutine is still
// the only writer of stderr.
//
// Unspecified choices made here:
//
//   - A Target counts as running from the moment a Slot takes it (it holds
//     a Slot) until its last Attempt has ended, retry delays included, so the
//     counts always add up: pending + running + ok + failed + interrupted +
//     skipped is the number of Targets. Pending ones are queued behind the -m cap. Once the queue is
//     closed (--fail-fast; shutdown later) the Targets nobody took are
//     counted as skipped instead of pending, because they never will start.
//   - "Finished ok" and "failed" use TargetResult.Failed, so a Target that
//     timed out counts as failed.
//   - A running Target's elapsed time runs from when it took its Slot, not
//     from the current Attempt, and is measured on the injected clock. This is
//     the same span as the -e line's.
//   - Running Targets are listed in the order they took their Slots.
//   - Asking for a status when no Run is in progress (before Run has started
//     the printer, or after it has stopped it) does nothing: there is no
//     stderr writer to give the report to, and writing it from here would
//     break the single-writer rule.
//   - A retrying Target shows the Attempt that last began: during a retry
//     delay that is the Attempt that just failed, and the next number appears
//     when the next Attempt begins (runTarget calls tracker.attempt).

// tracker is the Run's progress, as the status report needs it. New sets total.
type tracker struct {
	mu                sync.Mutex
	total             int
	started           int // Targets that have taken a Slot, ever
	ok, failed        int
	interrupted       int          // Targets that a shutdown terminated
	skippedAfterTaken int          // Targets taken, then not started because a shutdown began
	next              int          // id of the next Target to start
	taken             int          // Targets handed to a Slot, which is the next input index
	closed            bool         // the queue is closed: no Target will be handed out
	running           []runningRow // in start order
}

type runningRow struct {
	id      int
	label   string
	attempt int
	began   time.Time
}

// take hands out the index of the next Target in input order, or false when
// every Target has been handed out or the queue is closed. It is the Run's
// queue; it lives here so that a status snapshot sees the queue and the
// counts at the same instant.
func (tr *tracker) take() (int, bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.closed || tr.taken >= tr.total {
		return 0, false
	}
	tr.taken++
	return tr.taken - 1, true
}

// closeQueue stops take from handing out Targets. Those already taken are
// unaffected.
func (tr *tracker) closeQueue() {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.closed = true
}

// start records that a Target has taken a Slot, and returns its id.
func (tr *tracker) start(label string, now time.Time) int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	id := tr.next
	tr.next++
	tr.started++
	tr.running = append(tr.running, runningRow{id: id, label: label, attempt: 1, began: now})
	return id
}

// skipTaken records that a Target a Slot had taken was not started after all,
// because a shutdown began in between. It counts as skipped, like the ones
// nobody took.
func (tr *tracker) skipTaken() {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.skippedAfterTaken++
}

// finish records that a Target has ended, and how: failed, interrupted by a
// shutdown, or neither.
//
// closeQueue closes the queue in the same step (fail-fast): a Slot that sees
// the failure in a snapshot, or takes the next Target, must never see the
// failure with the queue still open.
func (tr *tracker) finish(id int, failed, interrupted, closeQueue bool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if closeQueue {
		tr.closed = true
	}
	for i, r := range tr.running {
		if r.id == id {
			tr.running = append(tr.running[:i], tr.running[i+1:]...)
			break
		}
	}
	switch {
	case interrupted:
		tr.interrupted++
	case failed:
		tr.failed++
	default:
		tr.ok++
	}
}

func (tr *tracker) snapshot(clk clock.Clock) output.StatusReport {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	now := clk.Now()
	r := output.StatusReport{Pending: tr.total - tr.started, OK: tr.ok, Failed: tr.failed, Interrupted: tr.interrupted}
	if tr.closed {
		// Targets nobody took will never start: they are Skipped, not pending.
		r.Skipped = tr.total - tr.taken + tr.skippedAfterTaken
		r.Pending -= r.Skipped
	}
	for _, row := range tr.running {
		r.Active = append(r.Active, output.ActiveTarget{Label: row.label, Attempt: row.attempt, Elapsed: now.Sub(row.began)})
	}
	return r
}

// Snapshot returns where the Run is now. It is safe to call from any
// goroutine, before, during and after Run.
func (s *Supervisor) Snapshot() output.StatusReport { return s.track.snapshot(s.clock) }

// Status writes the status report to stderr through the printer. It is safe
// to call from any goroutine; main calls it on SIGUSR1 and SIGINFO. It does
// nothing unless a Run is in progress.
func (s *Supervisor) Status() {
	e := output.Status(s.Snapshot())
	s.emit.Lock()
	defer s.emit.Unlock()
	if s.events != nil {
		s.put(s.events, e)
	}
}

// attempt records that the Target with this id has begun Attempt n.
func (tr *tracker) attempt(id, n int) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	for i := range tr.running {
		if tr.running[i].id == id {
			tr.running[i].attempt = n
			return
		}
	}
}
