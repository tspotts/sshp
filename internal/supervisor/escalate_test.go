package supervisor

import (
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/clock"
	"github.com/tspotts/sshp/internal/testutil"
)

// recorder is a signaler that remembers what it was sent.
type recorder struct {
	mu   sync.Mutex
	sigs []os.Signal
}

func (r *recorder) Signal(s os.Signal) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sigs = append(r.sigs, s)
	return nil
}

func (r *recorder) sent() []os.Signal {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]os.Signal(nil), r.sigs...)
}

// escalation runs escalate in the background against a recorder and a fake
// clock, and waits until it is parked on its grace timer.
type escalation struct {
	t     *testing.T
	clk   *clock.Fake
	proc  *recorder
	done  chan struct{} // the process has exited
	force chan struct{}
	over  chan struct{} // escalate returned
}

func startEscalation(t *testing.T) *escalation {
	t.Helper()
	e := &escalation{
		t:     t,
		clk:   clock.NewFake(time.Unix(1_700_000_000, 0)),
		proc:  &recorder{},
		done:  make(chan struct{}),
		force: make(chan struct{}),
		over:  make(chan struct{}),
	}
	go func() {
		defer close(e.over)
		escalate(e.clk, e.proc, e.done, e.force)
	}()
	return e
}

func (e *escalation) waitParked() {
	e.t.Helper()
	testutil.WaitFor(e.t, testutil.DefaultDeadline, func() bool { return e.clk.Pending() == 1 }, "escalate to start its grace timer")
}

func (e *escalation) waitOver() {
	e.t.Helper()
	select {
	case <-e.over:
	case <-time.After(testutil.DefaultDeadline):
		e.t.Fatal("escalate did not return")
	}
}

func (e *escalation) expect(want ...os.Signal) {
	e.t.Helper()
	got := e.proc.sent()
	if len(got) != len(want) {
		e.t.Fatalf("signals sent %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			e.t.Fatalf("signals sent %v, want %v", got, want)
		}
	}
}

func TestEscalateSendsSIGTERMFirstAndSIGKILLOnlyAfterTheGrace(t *testing.T) {
	e := startEscalation(t)
	e.waitParked()
	e.expect(syscall.SIGTERM)

	e.clk.Advance(KillGrace - time.Nanosecond)
	close(e.done) // the process exits just before the grace is up
	e.waitOver()
	e.expect(syscall.SIGTERM)
}

func TestEscalateKillsWhenTheGraceExpires(t *testing.T) {
	e := startEscalation(t)
	e.waitParked()
	e.clk.Advance(KillGrace)
	e.waitOver()
	e.expect(syscall.SIGTERM, syscall.SIGKILL)
}

func TestEscalateStopsItsTimerWhenTheProcessExits(t *testing.T) {
	e := startEscalation(t)
	e.waitParked()
	close(e.done)
	e.waitOver()
	if got := e.clk.Pending(); got != 0 {
		t.Errorf("%d timers left pending", got)
	}
	e.expect(syscall.SIGTERM)
}

func TestEscalateKillsAtOnceWhenForced(t *testing.T) {
	e := startEscalation(t)
	e.waitParked()
	close(e.force)
	e.waitOver()
	e.expect(syscall.SIGTERM, syscall.SIGKILL)
	if got := e.clk.Pending(); got != 0 {
		t.Errorf("%d timers left pending", got)
	}
}

func TestEscalationGraceIsThreeSeconds(t *testing.T) {
	if KillGrace != 3*time.Second {
		t.Errorf("KillGrace=%v", KillGrace)
	}
}
