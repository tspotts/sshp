package supervisor

import (
	"os"
	"time"

	"github.com/tspotts/sshp/internal/output"
	"github.com/tspotts/sshp/internal/testutil"
)

// Test access to retry internals that have no public surface yet.

// Backoff is backoff.
func Backoff(base time.Duration, n int, r Rand) time.Duration { return backoff(base, n, r) }

// Retryable is retryable for an Attempt that ended with the given facts.
func Retryable(exitCode, pid int, spawnErr error, timedOut bool) bool {
	return retryable(attemptResult{exitCode: exitCode, pid: pid, err: spawnErr, timedOut: timedOut})
}

// Halt is halt: what shutdown calls to cancel retry delays.
func (s *Supervisor) Halt() { s.halt() }

// SetPipe replaces os.Pipe, which makes the child's output pipes, so a test
// can make creating them fail.
func (s *Supervisor) SetPipe(f func() (r, w *os.File, err error)) { s.pipe = f }

// DrainAfterBlocked runs drain over a pipe nobody will ever finish writing,
// for a writer that had already spent prior delivering Events before the
// drain began, and returns how long drain took.
func (s *Supervisor) DrainAfterBlocked(prior time.Duration) time.Duration {
	r, w, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	defer w.Close() // the "pipe holder": the write end stays open throughout
	m := &stallMeter{total: prior}
	start := time.Now()
	s.drain(make(chan struct{}), 1, m, []*os.File{r})
	return time.Since(start)
}

// DrainGaveUp runs drain over a pipe a holder never lets go of, after Force
// first when forced, and reports whether drain gave up because WaitDelay ran
// out (the case the "abandoned the pipe" warning describes).
func (s *Supervisor) DrainGaveUp(forced bool) bool {
	r, w, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	defer w.Close()
	if forced {
		s.Force()
	}
	return s.drain(make(chan struct{}), 1, &stallMeter{}, []*os.File{r})
}

// SetAfterDeadline sets a func that every Attempt's monitor calls after it has
// seen its deadline and before it chooses between a timeout and a shutdown.
func (s *Supervisor) SetAfterDeadline(f func()) { s.afterDeadline = f }

// Children is the number of ssh children started and not yet reaped.
func (s *Supervisor) Children() int64 { return s.children.Load() }

// NoticesClosed reports whether Run has finished waiting for shutdown
// notices, which it does once every Slot has finished.
func (s *Supervisor) NoticesClosed() bool {
	s.noticeMu.Lock()
	defer s.noticeMu.Unlock()
	return s.noticesClosed
}

// PipesFailedRecordsFirst runs pipesFailed against an Event channel nobody
// reads, so that publishing its diagnostic blocks, and reports whether the
// Run's failure had been recorded (which also closes the queue) by then.
func (s *Supervisor) PipesFailedRecordsFirst(err error) bool {
	events := make(chan output.Event) // unbuffered and unread: the send blocks until Force
	done := make(chan struct{})
	go func() { defer close(done); s.pipesFailed(Attempt{}, events, err) }()
	recorded := testutil.PollUntil(2*time.Second, func() bool { return s.fatalErr() != nil })
	s.Force() // unblocks the send
	<-done
	return recorded
}
