package supervisor_test

import (
	"strings"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/testutil"

	"github.com/tspotts/sshp/internal/supervisor"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// --fail-fast: a Target that fails once its Attempts are over closes the
// queue, so nothing new starts. The Targets never started are Skipped.

func TestFailFastWithOneSlotStopsTheRunAndNeverSpawnsLaterTargets(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"a": {{fakessh.Stdout("fine")}},
		"b": {{fakessh.Stderr("boom"), fakessh.Exit(1)}},
		"c": {{fakessh.Stdout("never")}},
		"d": {{fakessh.Stdout("never")}},
	}, 1, "a", "b", "c", "d")
	h.opts.FailFast = true
	res, err := h.run(t)
	if err != nil {
		t.Fatal(err)
	}
	// The fake records the argv of every spawn; skipped Targets have none.
	for name, want := range map[string]int{"a": 1, "b": 1, "c": 0, "d": 0} {
		if n := h.attempts(name); n != want {
			t.Errorf("%s was spawned %d times, want %d", name, n, want)
		}
	}
	if argv, err := h.State.Argv("b", 1); err != nil || argv[len(argv)-3] != "b" {
		t.Errorf("recorded argv for b: %q, %v", argv, err)
	}
	for i, want := range []bool{true, true, false, false} {
		if res.Targets[i].Started != want {
			t.Errorf("Targets[%d].Started = %v, want %v", i, res.Targets[i].Started, want)
		}
	}
	if res.Failed != 1 || supervisor.ExitCode(res, err) != supervisor.ExitTargetFail {
		t.Errorf("failed %d, exit %d: skipped Targets are not failures, the cause is", res.Failed, supervisor.ExitCode(res, err))
	}
	if got, want := h.stderr.String(), "[sshp] skipped 2 targets: c, d\n"; !strings.HasSuffix(got, want) || !strings.Contains(got, "[b] boom\n") {
		t.Errorf("stderr %q, want the failure then %q", got, want)
	}
	if h.stdout.String() != "[a] fine\n" {
		t.Errorf("stdout %q", h.stdout.String())
	}
}

func TestConcurrencyFailFastLetsInFlightTargetsFinishAndPrintsTheirOutput(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"slow": {{fakessh.Stdout("before"), fakessh.Gate(), fakessh.Stdout("after")}},
		"bad":  {{fakessh.Exit(2)}},
		"next": {{fakessh.Stdout("never")}},
	}, 2, "slow", "bad", "next")
	h.opts.FailFast = true
	wait := h.start(t)
	h.WaitStarted("slow")
	// bad has failed and fail-fast has closed the queue: next is Skipped
	// even though slow still holds a Slot, so it was not for lack of one.
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool {
		r := h.sup.Snapshot()
		return r.Failed == 1 && r.Skipped == 1
	}, "bad to fail and next to be skipped")
	h.Release("slow")

	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.Targets[0].ExitCode != 0 || res.Targets[0].Failed() || !res.Targets[1].Failed() || res.Targets[2].Started {
		t.Errorf("results %+v", res.Targets)
	}
	if h.attempts("next") != 0 {
		t.Errorf("next was spawned")
	}
	if got := lines(h.stdout.String()); strings.Join(got, "|") != "[slow] before|[slow] after" {
		t.Errorf("stdout %q: the in-flight Target's output must all be printed", got)
	}
	if got, want := h.stderr.String(), "[sshp] skipped 1 target: next\n"; got != want {
		t.Errorf("stderr %q, want %q", got, want)
	}
}

func TestConcurrencyFailFastIsNotTriggeredByATargetThatIsStillRetrying(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{
		"flaky": {{fakessh.Exit(255)}, {fakessh.Stdout("recovered")}},
		"hold":  {{fakessh.Gate()}},
		"later": {{fakessh.Stdout("ran")}},
	}, 1, time.Second, 2, "flaky", "hold", "later")
	h.opts.FailFast = true
	wait := h.start(t)
	h.WaitStarted("hold")
	waitPending(t, clk, 1, "flaky's retry delay")
	// flaky's first Attempt has failed but it is not over; "later" is still
	// to be started when hold's Slot frees.
	h.Release("hold")
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return h.attempts("later") == 1 }, "later to start")
	clk.Advance(time.Second)

	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 0 || !res.Targets[2].Started || supervisor.ExitCode(res, err) != supervisor.ExitOK {
		t.Errorf("result %+v, exit %d: a Target that went on to succeed must not stop the Run", res, supervisor.ExitCode(res, err))
	}
	if strings.Contains(h.stderr.String(), "skipped") {
		t.Errorf("stderr %q mentions skipped Targets", h.stderr.String())
	}
}

func TestConcurrencyFailFastTriggersWhenTheLastRetryFails(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{
		"flaky": {{fakessh.Exit(255)}, {fakessh.Exit(255)}},
		"hold":  {{fakessh.Gate()}},
		"later": {{fakessh.Stdout("never")}},
	}, 1, time.Second, 2, "flaky", "hold", "later")
	h.opts.FailFast = true
	wait := h.start(t)
	h.WaitStarted("hold")
	waitPending(t, clk, 1, "flaky's retry delay")
	clk.Advance(time.Second) // the second and last Attempt fails
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return h.sup.Snapshot().Failed == 1 }, "flaky to fail for good")
	h.Release("hold")

	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.Targets[0].Attempts != 2 || res.Targets[2].Started || h.attempts("later") != 0 {
		t.Errorf("results %+v, later spawned %d times", res.Targets, h.attempts("later"))
	}
	if supervisor.ExitCode(res, err) != supervisor.ExitTargetFail {
		t.Errorf("exit %d", supervisor.ExitCode(res, err))
	}
	if want := "[sshp] skipped 1 target: later\n"; !strings.HasSuffix(h.stderr.String(), want) {
		t.Errorf("stderr %q, want suffix %q", h.stderr.String(), want)
	}
}

func TestFailFastTriggersOnATimeout(t *testing.T) {
	h, clk := newTimedHarness(t, fakessh.Scenario{
		"slow": {{fakessh.Gate()}},
		"next": {{fakessh.Stdout("never")}},
	}, 30*time.Second, 1, "slow", "next")
	h.opts.FailFast = true
	wait := h.start(t)
	h.WaitStarted("slow")
	waitPending(t, clk, 1, "the timeout timer")
	clk.Advance(30 * time.Second)

	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if !res.Targets[0].TimedOut || res.Targets[1].Started || h.attempts("next") != 0 {
		t.Errorf("results %+v", res.Targets)
	}
	if want := "[slow] timed out after 30s\n[sshp] skipped 1 target: next\n"; h.stderr.String() != want {
		t.Errorf("stderr %q, want %q", h.stderr.String(), want)
	}
}

func TestFailFastOffRunsEveryTargetAndListsNothing(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"a": {{fakessh.Exit(1)}},
		"b": {{fakessh.Stdout("ran")}},
		"c": {{fakessh.Stdout("ran")}},
	}, 1, "a", "b", "c")
	res, err := h.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 1 || !res.Targets[1].Started || !res.Targets[2].Started || h.stderr.Len() != 0 {
		t.Errorf("result %+v, stderr %q", res, h.stderr.String())
	}
	if supervisor.ExitCode(res, err) != supervisor.ExitTargetFail {
		t.Errorf("exit %d", supervisor.ExitCode(res, err))
	}
}

func TestConcurrencyFailFastWithNothingLeftToSkipListsNothing(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"a": {{fakessh.Gate(), fakessh.Exit(1)}},
		"b": {{fakessh.Gate(), fakessh.Exit(1)}},
	}, 2, "a", "b")
	h.opts.FailFast = true
	wait := h.start(t)
	h.WaitStarted("a", "b") // both hold a Slot, so neither can be skipped
	h.Release("a", "b")
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 2 || h.stderr.Len() != 0 {
		t.Errorf("result %+v, stderr %q", res, h.stderr.String())
	}
}

func TestStatusCountsSkippedTargetsOnceTheQueueIsClosed(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"a": {{fakessh.Stdout("fine")}},
		"b": {{fakessh.Exit(1)}},
		"c": {{fakessh.Stdout("never")}},
		"d": {{fakessh.Stdout("never")}},
	}, 1, "a", "b", "c", "d")
	h.opts.FailFast = true
	if _, err := h.start(t)(); err != nil {
		t.Fatal(err)
	}
	got := h.sup.Snapshot()
	if got.Pending != 0 || got.Skipped != 2 || got.OK != 1 || got.Failed != 1 {
		t.Errorf("snapshot %+v, want 0 pending, 2 skipped, 1 ok, 1 failed", got)
	}
}
