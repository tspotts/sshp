package supervisor_test

import (
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/clock"
	"github.com/tspotts/sshp/internal/supervisor"
	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

var epoch = time.Date(2030, 6, 1, 12, 0, 0, 0, time.UTC)

// timed is a harness whose supervisor runs on a fake clock with a timeout.
func newTimedHarness(t *testing.T, sc fakessh.Scenario, timeout time.Duration, slots int, names ...string) (*harness, *clock.Fake) {
	t.Helper()
	h := newHarness(t, sc, slots, names...)
	clk := clock.NewFake(epoch)
	h.opts.Clock = clk
	h.opts.Timeout = timeout
	return h, clk
}

// waitPending blocks until the supervisor has n timers outstanding, which is
// what makes the following Advance deterministic.
func waitPending(t *testing.T, clk *clock.Fake, n int, what string) {
	t.Helper()
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return clk.Pending() == n }, what)
}

func TestTimeoutTerminatesTheTargetAndFailsTheRun(t *testing.T) {
	h, clk := newTimedHarness(t, fakessh.Scenario{
		"slow": {{fakessh.Stdout("working"), fakessh.Gate(), fakessh.Stdout("never")}},
	}, 30*time.Second, 1, "slow")
	wait := h.start(t)
	h.WaitStarted("slow")
	waitPending(t, clk, 1, "the timeout timer")

	clk.Advance(30*time.Second - time.Nanosecond)
	// Not due yet: the child is still parked at its gate and gets no signal.
	if got := h.State.Signals("slow", 1); len(got) != 0 {
		t.Fatalf("signalled before the deadline: %v", got)
	}
	clk.Advance(time.Nanosecond)

	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 1 || !res.Targets[0].TimedOut || supervisor.ExitCode(res, err) != supervisor.ExitTargetFail {
		t.Errorf("result %+v exit %d", res, supervisor.ExitCode(res, err))
	}
	if got := strings.Join(h.State.Signals("slow", 1), ","); got != "SIGTERM" {
		t.Errorf("signals %q, want SIGTERM only", got)
	}
	if h.stdout.String() != "[slow] working\n" {
		t.Errorf("stdout %q: output before the timeout must be kept, output after must not exist", h.stdout.String())
	}
	if h.stderr.String() != "[slow] timed out after 30s\n" {
		t.Errorf("stderr %q", h.stderr.String())
	}
}

func TestTimeoutKillsAFakeThatIgnoresSIGTERMThreeSecondsLater(t *testing.T) {
	h, clk := newTimedHarness(t, fakessh.Scenario{
		"stubborn": {{fakessh.IgnoreSIGTERM(), fakessh.Gate()}},
	}, time.Minute, 1, "stubborn")
	wait := h.start(t)
	h.WaitStarted("stubborn")
	waitPending(t, clk, 1, "the timeout timer")

	clk.Advance(time.Minute)
	// The timeout timer fired; the supervisor sent SIGTERM and is now parked
	// on the 3s grace timer. The fake received the signal and kept running.
	waitPending(t, clk, 1, "the escalation's grace timer")
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return len(h.State.Signals("stubborn", 1)) == 1 }, "the fake to receive SIGTERM")

	clk.Advance(supervisor.KillGrace - time.Nanosecond)
	// Almost, but not yet: the grace timer has not fired, and the fake (still
	// parked at its gate) has not been killed.
	if got := clk.Pending(); got != 1 {
		t.Fatalf("%d timers pending, want the grace timer still waiting", got)
	}
	if err := syscall.Kill(h.State.Pids()[0], 0); err != nil {
		t.Fatalf("the fake died before the grace was up: %v", err)
	}

	clk.Advance(time.Nanosecond)
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	got := res.Targets[0]
	if !got.TimedOut || got.ExitCode != 128+int(syscall.SIGKILL) || res.Failed != 1 {
		t.Errorf("result %+v, want timed out and killed by SIGKILL (exit code 137)", got)
	}
	// The fake saw SIGTERM and nothing else; the end came from SIGKILL, which
	// it cannot record. Without it, the gate would have held for 30s.
	if got := strings.Join(h.State.Signals("stubborn", 1), ","); got != "SIGTERM" {
		t.Errorf("signals %q", got)
	}
}

func TestTimeoutIsPerAttemptFromSpawnNotFromQueueing(t *testing.T) {
	h, clk := newTimedHarness(t, fakessh.Scenario{
		"first":  {{fakessh.Gate()}},
		"second": {{fakessh.Gate()}},
	}, 10*time.Second, 1, "first", "second")
	wait := h.start(t)

	h.WaitStarted("first")
	waitPending(t, clk, 1, "first's timer")
	clk.Advance(9 * time.Second) // second has queued for 9s
	h.Release("first")
	h.WaitStarted("second")
	waitPending(t, clk, 1, "second's timer") // first's was stopped, second's is new

	// 18s after the Run began, more than one timeout, but second has only run
	// for 9s of its own.
	clk.Advance(9 * time.Second)
	h.Release("second")
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 0 {
		t.Errorf("a Target timed out: %+v", res.Targets)
	}
	if h.stderr.Len() != 0 {
		t.Errorf("stderr %q", h.stderr.String())
	}
}

func TestTimeoutOnlyAffectsTheTargetThatExceededIt(t *testing.T) {
	h, clk := newTimedHarness(t, fakessh.Scenario{
		"quick": {{fakessh.Gate(), fakessh.Stdout("done")}},
		"slow":  {{fakessh.Gate()}},
	}, 5*time.Second, 2, "quick", "slow")
	wait := h.start(t)
	h.WaitStarted("quick", "slow")
	waitPending(t, clk, 2, "both timers")
	h.Release("quick")
	waitPending(t, clk, 1, "quick's timer to be stopped, leaving slow's")
	clk.Advance(5 * time.Second)

	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 1 || res.Targets[0].Failed() || res.Targets[0].TimedOut || !res.Targets[1].TimedOut {
		t.Errorf("results %+v", res.Targets)
	}
}

func TestTimeoutOfZeroSetsNoDeadline(t *testing.T) {
	h, clk := newTimedHarness(t, fakessh.Scenario{"h": {{fakessh.Gate(), fakessh.Stdout("late")}}}, 0, 1, "h")
	wait := h.start(t)
	h.WaitStarted("h")
	clk.Advance(1000 * time.Hour)
	if got := clk.Pending(); got != 0 {
		t.Errorf("%d timers pending with no timeout", got)
	}
	h.Release("h")
	res, err := wait()
	if err != nil || res.Failed != 0 || h.stdout.String() != "[h] late\n" {
		t.Errorf("res %+v err %v stdout %q", res, err, h.stdout.String())
	}
}

func TestTimeoutDoesNotFireWhileSSHHasExitedAndOnlyThePipeIsHeld(t *testing.T) {
	// ssh exits 0 at once but a grandchild holds its output open, so the Slot
	// is draining for the 2s WaitDelay. The deadline passes in that window:
	// ssh was done in time, so the Target must not be marked timed out.
	h, clk := newTimedHarness(t, fakessh.Scenario{
		"leaky": {{fakessh.Gate(), fakessh.Stdout("hello"), fakessh.HoldPipe(), fakessh.Exit(0)}},
	}, time.Second, 1, "leaky")
	wait := h.start(t)
	h.WaitStarted("leaky")
	// The gate keeps ssh alive until the timer is seen armed; without it ssh
	// can exit and disarm before the test looks.
	waitPending(t, clk, 1, "the timeout timer")
	h.Release("leaky")
	// ssh's exit disarms the deadline timer, which is what can be observed.
	waitPending(t, clk, 0, "ssh's exit to disarm the deadline")
	clk.Advance(time.Second)

	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Targets[0]; r.TimedOut || r.Failed() || r.ExitCode != 0 {
		t.Errorf("Target %+v, want success: ssh exited before the deadline", r)
	}
}

func TestSignalDuringDrainDoesNotTurnAFinishedFailureIntoAnInterruption(t *testing.T) {
	// ssh exits 3 on its own, a pipe holder keeps the Slot draining, and a
	// shutdown signal arrives then. The failure was complete before it.
	h, clk := newTimedHarness(t, fakessh.Scenario{
		"leaky": {{fakessh.Gate(), fakessh.Stdout("oops"), fakessh.HoldPipe(), fakessh.Exit(3)}},
	}, time.Hour, 1, "leaky")
	wait := h.start(t)
	h.WaitStarted("leaky")
	waitPending(t, clk, 1, "the timeout timer")
	h.Release("leaky")
	waitPending(t, clk, 0, "ssh's exit to disarm the deadline")
	h.sup.Interrupt(syscall.SIGTERM)

	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if r := res.Targets[0]; r.Interrupted || !r.Failed() || r.ExitCode != 3 {
		t.Errorf("Target %+v, want a failure with exit 3, not interrupted", r)
	}
	if res.Failed != 1 {
		t.Errorf("Failed = %d, want 1", res.Failed)
	}
}
