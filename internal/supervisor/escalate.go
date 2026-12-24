package supervisor

import (
	"os"
	"syscall"
	"time"

	"github.com/tspotts/sshp/internal/clock"
)

// KillGrace is how long a child gets to act on SIGTERM before it is sent
// SIGKILL. It is the same for a timeout and for shutdown, and is fixed: it is
// not configurable in v1.
const KillGrace = 3 * time.Second

// signaler is what escalate needs of a child: *os.Process satisfies it.
type signaler interface {
	Signal(os.Signal) error
}

// escalate stops one child process: SIGTERM now, then SIGKILL once KillGrace
// has passed on clk, unless done is closed first (the process has exited).
// Closing force sends the SIGKILL at once instead of waiting out the grace.
// A nil force never fires.
//
// It blocks until the process is gone or SIGKILL has been sent, so callers
// run it in its own goroutine. Send errors are ignored: the only expected one
// is os.ErrProcessDone, which means the goal is already met.
//
// This is the single implementation of the escalation. A timeout (runAttempt)
// uses it with the Supervisor's force channel too; shutdown calls it for every
// in-flight child with that channel, which the second signal closes, so SIGKILL for
// all of them is one close.
func escalate(clk clock.Clock, p signaler, done <-chan struct{}, force <-chan struct{}) {
	_ = p.Signal(syscall.SIGTERM)
	grace := clk.NewTimer(KillGrace)
	defer grace.Stop()
	select {
	case <-done:
	case <-grace.C():
		_ = p.Signal(syscall.SIGKILL)
	case <-force:
		_ = p.Signal(syscall.SIGKILL)
	}
}
