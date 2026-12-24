// Package clock is the injected source of time for sshp: Now and timers.
//
// The supervisor never calls time.Now or time.NewTimer directly. It asks a
// Clock, so tests can run deadlines (--timeout), the SIGTERM-to-SIGKILL
// escalation, retry delays (#18) and elapsed times in status reports (#21)
// deterministically with Fake instead of with sleeps.
//
// The interface is deliberately the smallest that those uses need. There is
// no Sleep, After or Since: a wait that may be cancelled is a Timer that is
// selected on and Stopped, and an elapsed time is Now().Sub(start).
//
// Fake is in the production package, not in a _test file, so tests of any
// package can use it. It is not used by sshp itself.
package clock

import "time"

// Clock tells the time and makes timers.
type Clock interface {
	Now() time.Time
	// NewTimer returns a Timer that fires once, d from now.
	NewTimer(d time.Duration) Timer
}

// Timer is a one-shot timer, like time.Timer without Reset.
type Timer interface {
	// C delivers the time at which the timer fired. The channel is buffered,
	// so a timer that fires while nobody is receiving is not lost.
	C() <-chan time.Time
	// Stop prevents the timer from firing. It reports whether it did: false
	// means the timer had already fired (its value may be unread in C).
	Stop() bool
}

// Real is the Clock of the wall clock. The zero value is ready to use.
type Real struct{}

// Now returns time.Now().
func (Real) Now() time.Time { return time.Now() }

// NewTimer wraps time.NewTimer.
func (Real) NewTimer(d time.Duration) Timer { return realTimer{time.NewTimer(d)} }

type realTimer struct{ t *time.Timer }

func (r realTimer) C() <-chan time.Time { return r.t.C }
func (r realTimer) Stop() bool          { return r.t.Stop() }
