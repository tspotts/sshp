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
