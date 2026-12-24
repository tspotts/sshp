package supervisor_test

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/clock"
	"github.com/tspotts/sshp/internal/output"
	"github.com/tspotts/sshp/internal/supervisor"
	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// constRand is a Rand that always returns the same number. 0.5 makes the
// jitter factor exactly 1, so a delay is the plain doubling.
type constRand float64

func (r constRand) Float64() float64 { return float64(r) }

// seqRand returns its values in order, then the last one forever.
type seqRand struct {
	mu   sync.Mutex
	vals []float64
}

func (r *seqRand) Float64() float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := r.vals[0]
	if len(r.vals) > 1 {
		r.vals = r.vals[1:]
	}
	return v
}

// retryHarness is a harness on a fake clock with retries enabled and no
// jitter (Rand 0.5), so delays are exactly RetryDelay * 2^(n-1).
func retryHarness(t *testing.T, sc fakessh.Scenario, retries int, delay time.Duration, maxJobs int, names ...string) (*harness, *clock.Fake) {
	t.Helper()
	h, clk := newTimedHarness(t, sc, 0, maxJobs, names...)
	h.opts.Retries = retries
	h.opts.RetryDelay = delay
	h.opts.Rand = constRand(0.5)
	return h, clk
}

// attempts is how many times the fake was run for target.
func (h *harness) attempts(target string) int { return h.State.Attempts(target) }

func TestRetryOnExit255ThenSuccessExitsZeroAndSaysSoOnStderr(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{
		"h": {
			{fakessh.Stdout("first"), fakessh.Exit(255)},
			{fakessh.Stdout("second")},
		},
	}, 2, 2*time.Second, 1, "h")
	wait := h.start(t)
	waitPending(t, clk, 1, "the retry delay")
	clk.Advance(2 * time.Second)

	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 0 || supervisor.ExitCode(res, err) != supervisor.ExitOK {
		t.Errorf("result %+v, want success", res)
	}
	if got := res.Targets[0]; got.Attempts != 2 || got.ExitCode != 0 {
		t.Errorf("target result %+v, want 2 Attempts ending in 0", got)
	}
	if got, want := h.stderr.String(), "[h] retrying (2/3): ssh exited 255\n"; got != want {
		t.Errorf("stderr %q, want %q", got, want)
	}
	if got, want := h.stdout.String(), "[h] first\n[h] second\n"; got != want {
		t.Errorf("stdout %q, want %q (line mode keeps every Attempt's output)", got, want)
	}
}

func TestRetryIsNotMadeForARemoteExitOtherThan255(t *testing.T) {
	for _, code := range []int{1, 2, 127, 254} {
		h, clk := retryHarness(t, fakessh.Scenario{"h": {{fakessh.Exit(code)}}}, 3, time.Second, 1, "h")
		res, err := h.run(t)
		if err != nil {
			t.Fatal(err)
		}
		if got := h.attempts("h"); got != 1 || res.Targets[0].Attempts != 1 || res.Targets[0].ExitCode != code || res.Failed != 1 {
			t.Errorf("exit %d: %d runs, result %+v", code, got, res.Targets[0])
		}
		if h.stderr.Len() != 0 || clk.Pending() != 0 {
			t.Errorf("exit %d: stderr %q, %d timers", code, h.stderr.String(), clk.Pending())
		}
	}
}

func TestRetryIsNotMadeAfterATimeout(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{"slow": {{fakessh.Gate()}}}, 3, time.Second, 1, "slow")
	h.opts.Timeout = 5 * time.Second
	wait := h.start(t)
	h.WaitStarted("slow")
	waitPending(t, clk, 1, "the timeout timer")
	clk.Advance(5 * time.Second)
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Targets[0]; !got.TimedOut || got.Attempts != 1 || h.attempts("slow") != 1 {
		t.Errorf("result %+v after %d runs, want one timed out Attempt", got, h.attempts("slow"))
	}
	if strings.Contains(h.stderr.String(), "retrying") {
		t.Errorf("stderr %q", h.stderr.String())
	}
}

func TestRetryClassification(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name     string
		exit     int
		pid      int
		err      error
		timedOut bool
		want     bool
	}{
		{"ssh failure", 255, 42, nil, false, true},
		{"spawn failure", -1, 0, boom, false, true},
		{"success", 0, 42, nil, false, false},
		{"remote failure", 1, 42, nil, false, false},
		{"killed by SIGKILL", 137, 42, nil, false, false},
		{"timed out with 255", 255, 42, nil, true, false},
		{"timed out spawn failure", -1, 0, boom, true, false},
		{"wait failed after a start", -1, 42, boom, false, false},
	} {
		if got := supervisor.Retryable(tc.exit, tc.pid, tc.err, tc.timedOut); got != tc.want {
			t.Errorf("%s: retryable=%v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRetrySpawnFailureIsRetriedAndRecovers(t *testing.T) {
	prog := filepath.Join(t.TempDir(), "ssh")
	data, err := os.ReadFile(fakesshBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prog, data, 0o755); err != nil {
		t.Fatal(err)
	}
	h, clk := retryHarness(t, fakessh.Scenario{"h": {{fakessh.Stdout("up")}}}, 1, time.Second, 1, "h")
	h.opts.Program = prog
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	// Found by New, but not runnable until the test says so.
	if err := os.Chmod(prog, 0o644); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		res supervisor.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() { res, err := s.Run(); done <- outcome{res, err} }()
	waitPending(t, clk, 1, "the retry delay after the failed start")
	if err := os.Chmod(prog, 0o755); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	o := <-done
	if o.err != nil || o.res.Failed != 0 || o.res.Targets[0].Attempts != 2 {
		t.Fatalf("res %+v err %v", o.res, o.err)
	}
	if !strings.HasPrefix(h.stderr.String(), "[h] failed to start ") ||
		!strings.HasSuffix(h.stderr.String(), "[h] retrying (2/2): failed to start ssh\n") {
		t.Errorf("stderr %q", h.stderr.String())
	}
	if h.stdout.String() != "[h] up\n" {
		t.Errorf("stdout %q", h.stdout.String())
	}
}

func TestRetriesExhaustedFailTheTargetWithTheLastStatus(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{"h": {{fakessh.Exit(255)}}}, 2, time.Second, 1, "h")
	wait := h.start(t)
	waitPending(t, clk, 1, "first delay")
	clk.Advance(time.Second)
	waitPending(t, clk, 1, "second delay")
	clk.Advance(2 * time.Second)
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Targets[0]; got.Attempts != 3 || got.ExitCode != 255 || !got.Failed() || supervisor.ExitCode(res, err) != 1 {
		t.Errorf("result %+v", got)
	}
	if got, want := h.stderr.String(), "[h] retrying (2/3): ssh exited 255\n[h] retrying (3/3): ssh exited 255\n"; got != want {
		t.Errorf("stderr %q, want %q (no notice after the last Attempt)", got, want)
	}
	if h.attempts("h") != 3 {
		t.Errorf("%d runs", h.attempts("h"))
	}
}

func TestRetryDelayDoublesAndIsJitteredByTheInjectedRand(t *testing.T) {
	// Rand 0 scales the first delay to 0.5 of 10s and 0.99 the second to 1.49
	// of 20s; both are asserted at the nanosecond with the fake clock.
	h, clk := retryHarness(t, fakessh.Scenario{"h": {{fakessh.Exit(255)}, {fakessh.Exit(255)}, {}}}, 2, 10*time.Second, 1, "h")
	h.opts.Rand = &seqRand{vals: []float64{0, 0.99}}
	wait := h.start(t)

	waitPending(t, clk, 1, "first delay")
	first := 5 * time.Second
	clk.Advance(first - time.Nanosecond)
	if clk.Pending() != 1 || h.attempts("h") != 1 {
		t.Fatalf("first delay fired early: %d timers, %d runs", clk.Pending(), h.attempts("h"))
	}
	clk.Advance(time.Nanosecond)

	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return h.attempts("h") == 2 && clk.Pending() == 1 }, "the second delay")
	second := time.Duration(float64(20*time.Second) * 1.49)
	clk.Advance(second - time.Nanosecond)
	if clk.Pending() != 1 || h.attempts("h") != 2 {
		t.Fatalf("second delay fired early: %d timers, %d runs", clk.Pending(), h.attempts("h"))
	}
	clk.Advance(time.Nanosecond)

	res, err := wait()
	if err != nil || res.Failed != 0 || res.Targets[0].Attempts != 3 {
		t.Fatalf("res %+v err %v", res, err)
	}
}

func TestRetryDelayOfZeroRetriesAtOnceWithoutATimer(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{"h": {{fakessh.Exit(255)}, {fakessh.Stdout("ok")}}}, 1, 0, 1, "h")
	res, err := h.run(t) // no Advance: it would hang if a timer were used
	if err != nil || res.Failed != 0 || res.Targets[0].Attempts != 2 || clk.Pending() != 0 {
		t.Errorf("res %+v err %v pending %d", res, err, clk.Pending())
	}
}

func TestBackoffFormula(t *testing.T) {
	const base = 2 * time.Second
	for _, tc := range []struct {
		n    int
		r    float64
		want time.Duration
	}{
		{1, 0.5, 2 * time.Second},
		{2, 0.5, 4 * time.Second},
		{3, 0.5, 8 * time.Second},
		{1, 0, time.Second},                // factor 0.5
		{3, 0, 4 * time.Second},            // 8s * 0.5
		{2, 0.75, 5 * time.Second},         // 4s * 1.25
		{4, 0.25, 12 * time.Second},        // 16s * 0.75
		{1, 0.25, 1500 * time.Millisecond}, // 2s * 0.75
	} {
		if got := supervisor.Backoff(base, tc.n, constRand(tc.r)); got != tc.want {
			t.Errorf("backoff(%v, n=%d, r=%v) = %v, want %v", base, tc.n, tc.r, got, tc.want)
		}
	}
	if got := supervisor.Backoff(0, 3, constRand(0.9)); got != 0 {
		t.Errorf("zero base gave %v", got)
	}
	if got := supervisor.Backoff(time.Hour, 200, constRand(0.9)); got != time.Duration(math.MaxInt64) {
		t.Errorf("huge exponent gave %v, want saturation", got)
	}
	if got := supervisor.Backoff(base, 1, constRand(0.5)); got != base {
		t.Errorf("got %v", got)
	}
}

func TestRetryDelayIsOutsideTheTimeoutAndEachAttemptGetsAFreshOne(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{
		"h": {{fakessh.Exit(255)}, {fakessh.Gate(), fakessh.Stdout("done")}},
	}, 1, time.Minute, 1, "h") // the delay is far longer than the timeout
	h.opts.Timeout = 5 * time.Second
	_, stderr := h.liveOutput()
	wait := h.start(t)
	// The notice is sent after the first Attempt's timeout timer was stopped,
	// so the one timer pending after it is the retry delay.
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return strings.Contains(stderr.String(), "retrying") }, "the retry notice")
	waitPending(t, clk, 1, "the retry delay")
	clk.Advance(time.Minute)
	h.WaitStarted("h")
	waitPending(t, clk, 1, "the second Attempt's own timeout timer")
	clk.Advance(5*time.Second - time.Nanosecond) // inside this Attempt's budget
	if got := h.State.Signals("h", 2); len(got) != 0 {
		t.Fatalf("the second Attempt was signalled early: %v", got)
	}
	h.Release("h")
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Targets[0]; got.TimedOut || got.Failed() || got.Attempts != 2 {
		t.Errorf("result %+v", got)
	}
}

func TestConcurrencyRetryKeepsItsSlot(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{
		"a": {{fakessh.Exit(255)}, {fakessh.Gate()}},
		"b": {{fakessh.Gate()}},
		"c": {{fakessh.Gate()}},
	}, 1, time.Second, 2, "a", "b", "c")
	wait := h.start(t)
	h.WaitStarted("b")
	// a is between Attempts and still holds its Slot, so c, queued behind the
	// cap of 2, must not start at any point of the delay. A Slot given up
	// during the delay would show as c's start here, as a third running
	// Target when a's retry begins, and in PeakRunning at the end.
	waitPending(t, clk, 1, "a's retry delay")
	if got := h.attempts("c"); got != 0 {
		t.Fatalf("c started (%d runs) at the start of a's retry delay", got)
	}
	clk.Advance(time.Second - time.Nanosecond)
	waitPending(t, clk, 1, "a's retry delay to be still running just before its end")
	if got := h.attempts("c"); got != 0 {
		t.Fatalf("c started (%d runs) during a's retry delay", got)
	}
	clk.Advance(time.Nanosecond)
	h.WaitStarted("a")
	if got := h.attempts("c"); got != 0 {
		t.Fatalf("c started (%d runs) while a's retry was running", got)
	}
	// Only when b ends is there a Slot for c.
	h.Release("b")
	h.WaitStarted("c")
	if got := h.attempts("a"); got != 2 {
		t.Errorf("a ran %d times, want 2", got)
	}
	h.Release("a", "c")
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.PeakRunning != 2 || res.Failed != 0 {
		t.Errorf("peak %d, failed %d, want 2 and 0", res.PeakRunning, res.Failed)
	}
}

func TestRetryDelayCanBeCancelled(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{"h": {{fakessh.Stdout("x"), fakessh.Exit(255)}}}, 5, time.Hour, 1, "h")
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		res supervisor.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() { res, err := s.Run(); done <- outcome{res, err} }()
	waitPending(t, clk, 1, "the retry delay")
	s.Halt()
	o := <-done
	if o.err != nil {
		t.Fatal(o.err)
	}
	if got := o.res.Targets[0]; got.Attempts != 1 || got.ExitCode != 255 || !got.Failed() {
		t.Errorf("result %+v, want the failed first Attempt as the final one", got)
	}
	if clk.Pending() != 0 || h.attempts("h") != 1 {
		t.Errorf("%d timers left, %d runs", clk.Pending(), h.attempts("h"))
	}
}

func TestRetryExitLineShowsTheAttemptCountAndElapsedIncludesDelays(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{
		"h": {{fakessh.Exit(255)}, {fakessh.Exit(255)}, {fakessh.Stdout("ok")}},
	}, 2, 2*time.Second, 1, "h")
	h.opts.Output.ExitCodes = true
	wait := h.start(t)
	waitPending(t, clk, 1, "first delay")
	clk.Advance(2 * time.Second)
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return h.attempts("h") == 2 && clk.Pending() == 1 }, "second delay")
	clk.Advance(4 * time.Second)
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	if got, want := h.stdout.String(), "[h] ok\n[h] exited: 0 (6000 ms, 3 attempts)\n"; got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
}

func TestRetryStatusShowsTheCurrentAttemptNumber(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{
		"h": {{fakessh.Exit(255)}, {fakessh.Gate()}},
	}, 1, 3*time.Second, 1, "h")
	s, wait := h.startSup(t)
	waitPending(t, clk, 1, "the retry delay")
	if got := strings.Join(active(s.Snapshot()), " "); got != "h/1/0s" {
		t.Errorf("during the delay: %s", got)
	}
	clk.Advance(3 * time.Second)
	h.WaitStarted("h")
	if got := strings.Join(active(s.Snapshot()), " "); got != "h/2/3s" {
		t.Errorf("during Attempt 2: %s, want the Attempt number and an elapsed time that includes the delay", got)
	}
	h.Release("h")
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
}

func TestRetryJoinModeKeepsOnlyTheFinalAttemptsOutput(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{
		"a": {
			{fakessh.Stdout("stale"), fakessh.Stderr("stale err"), fakessh.Exit(255)},
			{fakessh.Stdout("fresh")},
		},
		"b": {{fakessh.Stdout("fresh")}},
	}, 1, time.Second, 1, "a", "b")
	h.opts.Output.Join = &output.JoinOptions{Labels: []string{"a", "b"}, MaxOutput: 1 << 20}
	wait := h.start(t)
	waitPending(t, clk, 1, "the retry delay")
	clk.Advance(time.Second)
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	// a's earlier Attempt is forgotten, so a and b agree and are one group.
	if got, want := h.stdout.String(), "finished with 1 unique result\n\nhosts (2/2): a b\nfresh\n\n"; got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
	if got, want := h.stderr.String(), "[a] retrying (2/2): ssh exited 255\n"; got != want {
		t.Errorf("stderr %q, want %q", got, want)
	}
}

func TestRetryNoticeDoesNotDisturbGroupMode(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{
		"h": {{fakessh.Stdout("one"), fakessh.Exit(255)}, {fakessh.Stdout("two")}},
	}, 1, time.Second, 1, "h")
	h.opts.Output.Group = true
	wait := h.start(t)
	waitPending(t, clk, 1, "the retry delay")
	clk.Advance(time.Second)
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	if got, want := h.stdout.String(), "[h]\none\ntwo\n"; got != want {
		t.Errorf("stdout %q, want %q (one header: the notice is not a group boundary)", got, want)
	}
	if got, want := h.stderr.String(), "[h] retrying (2/2): ssh exited 255\n"; got != want {
		t.Errorf("stderr %q, want %q", got, want)
	}
}
