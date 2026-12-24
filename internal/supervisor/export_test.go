package supervisor

import (
	"os"
	"time"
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
	lw := &lineWriter{}
	lw.blocked.Store(int64(prior))
	start := time.Now()
	s.drain(make(chan struct{}), []*lineWriter{lw}, []*os.File{r})
	return time.Since(start)
}
