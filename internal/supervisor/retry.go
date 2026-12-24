package supervisor

import (
	"fmt"
	"math"
	"time"
)

// Retries (--retries, --retry-delay).
//
// Unspecified choices made here (the decision issues leave them open):
//
//   - What is retried: an Attempt whose ssh exited 255 (ssh's own status for
//     a connection or protocol failure) or that could not be started. Nothing
//     else: not a remote command's own non-zero exit, not a death by signal,
//     and never a timed-out Attempt, whatever status it ended with, because
//     the remote command may have run. A remote command can itself exit 255;
//     ssh passes that status through, so the two cannot be told apart and such
//     a command is retried too. -h says so.
//   - Options.Retries is the number of retries after the first Attempt, so a
//     Target has at most Retries+1 Attempts. A retry keeps the Target's Slot
//     for the whole time, delays included.
//   - The notice "[label] retrying (N/M): <why>" is an output.Message, so it
//     goes to stderr in every Output mode and never affects group headers or
//     join output. N is the number of the Attempt about to start and M is
//     Retries+1, the most Attempts there can be: --retries 2 prints (2/3) and
//     then (3/3). <why> is "ssh exited 255" or "failed to start ssh". The
//     notice is sent when the delay begins, not when it ends. A spawn failure
//     also prints its usual "failed to start <prog>: <err>" before it.
//   - The delay before retry n (the (n+1)th Attempt, n from 1) is
//     RetryDelay * 2^(n-1) * (0.5 + Rand.Float64()), that is the doubling
//     delay scaled by a factor in [0.5, 1.5) with mean 1 so that Targets which
//     failed together do not retry together. There is no upper cap other
//     than the largest time.Duration. A RetryDelay of 0 retries at once, with
//     no timer and no use of Rand.
//   - Delays run on the injected clock and are outside --timeout: the
//     timeout timer lives in runAttempt and is created afresh for each
//     Attempt. They are inside the Target's elapsed time (-e, status).
//   - A delay can be cancelled: waitRetry selects on the clock's timer and on
//     the Supervisor's stop channel, which halt closes. Shutdown (shutdown.go)
//     calls halt; the Target then ends with the result of the Attempt that failed
//     and no further Attempt starts.

// maxRetryDelay stands in for "no cap" without overflowing time.Duration.
const maxRetryDelay = time.Duration(math.MaxInt64)

// backoff is the delay before retry n (n >= 1) when the base delay is base:
// base * 2^(n-1) scaled by 0.5 + r.Float64(). It saturates at maxRetryDelay.
func backoff(base time.Duration, n int, r Rand) time.Duration {
	if base <= 0 || n < 1 {
		return 0
	}
	d := float64(base) * math.Ldexp(1, n-1) * (0.5 + r.Float64())
	if d >= float64(maxRetryDelay) {
		return maxRetryDelay
	}
	return time.Duration(d)
}

// retryable reports whether an Attempt that ended as r may be retried.
func retryable(r attemptResult) bool {
	switch {
	case r.timedOut, r.interrupted, r.fatal != nil:
		return false
	case r.pid == 0 && r.err != nil:
		return true // it could not be started
	default:
		return r.err == nil && r.exitCode == sshFailureExit
	}
}

// sshFailureExit is the status ssh exits with when ssh itself fails.
const sshFailureExit = 255

// retryReason is why the Attempt r is being retried, for the notice.
func retryReason(r attemptResult) string {
	if r.pid == 0 && r.err != nil {
		return "failed to start ssh"
	}
	return fmt.Sprintf("ssh exited %d", r.exitCode)
}

// retryNotice is the text of the stderr notice after Attempt n, which ended as
// r, in a Run that allows retries retries.
func retryNotice(n, retries int, r attemptResult) string {
	return fmt.Sprintf("retrying (%d/%d): %s", n+1, uint64(retries)+1, retryReason(r))
}

// halt cancels every pending and future retry delay. It is safe to call more
// than once and from any goroutine.
func (s *Supervisor) halt() { s.stopOnce.Do(func() { close(s.stop) }) }

// waitRetry waits d on the injected clock and reports whether the wait ran to
// its end; false means halt cancelled it.
func (s *Supervisor) waitRetry(d time.Duration) bool {
	select {
	case <-s.stop:
		return false
	default:
	}
	if d <= 0 {
		return true
	}
	t := s.clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C():
		return true
	case <-s.stop:
		return false
	}
}
