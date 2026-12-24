// Package testutil holds the shared test harness: a polling WaitFor, a
// per-test fakessh environment (state directory, scenario, leak check) and
// helpers that build the sshp and fakessh binaries once per test binary.
//
// # Conventions for tests built on it
//
//   - Synchronise with gates (fakessh "gate" steps) and WaitFor, never with
//     fixed sleeps.
//   - Time is injected: give the supervisor a clock.Fake, WaitFor its Pending
//     timers to reach the count the test expects, then Advance. Advancing
//     before the timer exists would miss it, so never skip the wait.
//   - Every test that starts children builds an Env with NewEnv. Its cleanup
//     fails the test, and kills the child, if any recorded pid outlives it.
//   - Binaries are built once in TestMain via BuildFakeSSH / BuildSSHP.
package testutil

import (
	"testing"
	"time"
)

// DefaultDeadline is how long WaitFor and the Env helpers poll before failing.
// It is generous because it is only ever spent when a test is failing.
const DefaultDeadline = 20 * time.Second

// WaitFor polls cond every few milliseconds until it returns true, and fails
// the test with msg if deadline passes first.
func WaitFor(t testing.TB, deadline time.Duration, cond func() bool, msg string) {
	t.Helper()
	if !PollUntil(deadline, cond) {
		t.Fatalf("timed out after %v waiting for %s", deadline, msg)
	}
}

// PollUntil reports whether cond became true before deadline.
func PollUntil(deadline time.Duration, cond func() bool) bool {
	end := time.Now().Add(deadline)
	for {
		if cond() {
			return true
		}
		if time.Now().After(end) {
			return false
		}
		time.Sleep(2 * time.Millisecond)
	}
}
