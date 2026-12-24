package supervisor_test

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/output"
	"github.com/tspotts/sshp/internal/supervisor"
	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// Graceful shutdown: Interrupt (first signal), Force (second signal), and
// what they do to Targets, output and the exit status. Only main turns OS
// signals into these calls; the tests here call them directly.

var errBoom = errors.New("boom")

// errEPIPE is what Run returns when stdout was a closed pipe.
var errEPIPE = fmt.Errorf("writing output: %w", &os.PathError{Op: "write", Path: "|1", Err: syscall.EPIPE})

func sortedLines(s string) []string {
	l := lines(s)
	sort.Strings(l)
	return l
}

func TestSignalFirstInterruptTerminatesRunningTargetsAndSkipsTheRest(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"a": {{fakessh.Stdout("a before"), fakessh.Gate(), fakessh.Stdout("a after")}},
		"b": {{fakessh.Stdout("b before"), fakessh.Gate()}},
		"c": {{fakessh.Stdout("never")}},
		"d": {{fakessh.Stdout("never")}},
	}, 2, "a", "b", "c", "d")
	s, wait := h.startSup(t)
	h.WaitStarted("a", "b")

	s.Interrupt(syscall.SIGINT)
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"a", "b"} {
		if got := strings.Join(h.State.Signals(name, 1), ","); got != "SIGTERM" {
			t.Errorf("%s received %q, want SIGTERM only", name, got)
		}
	}
	for _, name := range []string{"c", "d"} {
		if n := h.attempts(name); n != 0 {
			t.Errorf("%s was started %d times after the first signal", name, n)
		}
	}
	if !res.Interrupted || res.Failed != 0 || supervisor.ExitCode(res, err) != supervisor.ExitInterrupted {
		t.Errorf("result %+v exit %d: want interrupted, no failures, exit 4", res, supervisor.ExitCode(res, err))
	}
	for i, want := range []bool{true, true, false, false} {
		if got := res.Targets[i]; got.Started != want || got.Interrupted != want || got.Failed() {
			t.Errorf("Targets[%d] = %+v, want started and interrupted=%v and not failed", i, got, want)
		}
	}
	// Output written before the signal is kept, and so is what a child
	// writes after it (here nothing: the fake dies on SIGTERM at its gate).
	if got := strings.Join(sortedLines(h.stdout.String()), "|"); got != "[a] a before|[b] b before" {
		t.Errorf("stdout %q", h.stdout.String())
	}
	wantErr := "[sshp] SIGINT received, terminating 2 running (signal again to force)\n" +
		"[sshp] skipped 2 targets: c, d\n"
	if h.stderr.String() != wantErr {
		t.Errorf("stderr %q, want %q", h.stderr.String(), wantErr)
	}
}

func TestSignalMessageNamesTheSignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		h := newHarness(t, fakessh.Scenario{"a": {{fakessh.Gate()}}}, 1, "a")
		s, wait := h.startSup(t)
		h.WaitStarted("a")
		s.Interrupt(sig)
		if _, err := wait(); err != nil {
			t.Fatal(err)
		}
		name := map[syscall.Signal]string{syscall.SIGTERM: "SIGTERM", syscall.SIGHUP: "SIGHUP"}[sig]
		want := "[sshp] " + name + " received, terminating 1 running (signal again to force)\n"
		if h.stderr.String() != want {
			t.Errorf("%s: stderr %q, want %q", name, h.stderr.String(), want)
		}
	}
}

func TestSignalExitFourBeatsExitOneAndThreeBeatsFour(t *testing.T) {
	for _, tc := range []struct {
		name string
		res  supervisor.Result
		err  error
		want int
	}{
		{"interrupted and a Target failed", supervisor.Result{Interrupted: true, Failed: 1}, nil, 4},
		{"a Target failed", supervisor.Result{Failed: 1}, nil, 1},
		{"run-level failure while interrupted", supervisor.Result{Interrupted: true}, errBoom, 3},
		{"closed stdout is an interrupt", supervisor.Result{Failed: 1}, errEPIPE, 4},
	} {
		if got := supervisor.ExitCode(tc.res, tc.err); got != tc.want {
			t.Errorf("%s: exit %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestSignalEscalatesToSIGKILLThreeSecondsAfterSIGTERMForAFakeThatIgnoresIt(t *testing.T) {
	h, clk := newTimedHarness(t, fakessh.Scenario{
		"stubborn": {{fakessh.IgnoreSIGTERM(), fakessh.Gate()}},
	}, 0, 1, "stubborn")
	s, wait := h.startSup(t)
	h.WaitStarted("stubborn")

	s.Interrupt(syscall.SIGTERM)
	waitPending(t, clk, 1, "the escalation's grace timer")
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return len(h.State.Signals("stubborn", 1)) == 1 }, "the fake to receive SIGTERM")

	clk.Advance(supervisor.KillGrace - time.Nanosecond)
	if err := syscall.Kill(h.State.Pids()[0], 0); err != nil {
		t.Fatalf("the fake died before the grace was up: %v", err)
	}
	clk.Advance(time.Nanosecond)

	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	got := res.Targets[0]
	if !got.Interrupted || got.Failed() || got.ExitCode != 128+int(syscall.SIGKILL) {
		t.Errorf("result %+v, want interrupted, not failed, killed by SIGKILL", got)
	}
	if supervisor.ExitCode(res, err) != supervisor.ExitInterrupted {
		t.Errorf("exit %d", supervisor.ExitCode(res, err))
	}
}

func TestSignalSecondSignalKillsEveryChildWithoutWaitingOutTheGrace(t *testing.T) {
	h, clk := newTimedHarness(t, fakessh.Scenario{
		"a": {{fakessh.IgnoreSIGTERM(), fakessh.Gate()}},
		"b": {{fakessh.IgnoreSIGTERM(), fakessh.Gate()}},
		"c": {{fakessh.Stdout("never")}},
	}, 0, 2, "a", "b", "c")
	s, wait := h.startSup(t)
	h.WaitStarted("a", "b")

	s.Interrupt(syscall.SIGINT)
	waitPending(t, clk, 2, "both grace timers")
	s.Force() // the clock is never advanced: only Force can end this

	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if got := res.Targets[i]; !got.Interrupted || got.ExitCode != 128+int(syscall.SIGKILL) {
			t.Errorf("Targets[%d] = %+v, want interrupted and killed by SIGKILL", i, got)
		}
	}
	if res.Targets[2].Started || !res.Interrupted || supervisor.ExitCode(res, err) != supervisor.ExitInterrupted {
		t.Errorf("result %+v", res)
	}
	if got := h.stderr.String(); !strings.HasSuffix(got, "[sshp] skipped 1 target: c\n") {
		t.Errorf("stderr %q", got)
	}
}

func TestSignalForceAfterTheChildrenAreGoneAndRepeatedSignalsAreHarmless(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{"a": {{fakessh.Gate()}}}, 1, "a")
	s, wait := h.startSup(t)
	h.WaitStarted("a")
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(2)
		go func() { defer wg.Done(); s.Interrupt(syscall.SIGINT) }()
		go func() { defer wg.Done(); s.Force() }()
	}
	wg.Wait()
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	s.Interrupt(syscall.SIGTERM) // after the Run: nothing happens
	s.Force()
	if n := strings.Count(h.stderr.String(), "received"); n > 1 {
		t.Errorf("%d notices in %q", n, h.stderr.String())
	}
}

func TestSignalInterruptBeforeRunStartsNothingAndStillSaysSo(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{"a": {{fakessh.Stdout("never")}}}, 1, "a")
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	s.Interrupt(syscall.SIGINT)
	res, err := s.Run()
	if err != nil {
		t.Fatal(err)
	}
	want := "[sshp] SIGINT received, terminating 0 running (signal again to force)\n[sshp] skipped 1 target: a\n"
	if h.stderr.String() != want || h.attempts("a") != 0 || !res.Interrupted {
		t.Errorf("stderr %q, runs %d, result %+v", h.stderr.String(), h.attempts("a"), res)
	}
}

func TestSignalInterruptedAttemptIsNotRetried(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{
		"h": {{fakessh.Exit(255)}, {fakessh.Gate()}, {fakessh.Stdout("never")}},
	}, 5, time.Hour, 1, "h")
	s, wait := h.startSup(t)
	waitPending(t, clk, 1, "the retry delay")
	clk.Advance(time.Hour)
	h.WaitStarted("h") // the second Attempt is running
	s.Interrupt(syscall.SIGINT)
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if got := h.attempts("h"); got != 2 {
		t.Errorf("h was started %d times, want 2: an interrupted Attempt is not retried", got)
	}
	if got := res.Targets[0]; !got.Interrupted || got.Failed() || got.Attempts != 2 || got.ExitCode != 143 {
		t.Errorf("result %+v, want the second Attempt, interrupted, not failed", got)
	}
	if strings.Contains(h.stderr.String(), "retrying (3/") {
		t.Errorf("stderr %q announces a retry after the signal", h.stderr.String())
	}
}

func TestSignalDuringARetryDelayCancelsItAndStartsNothing(t *testing.T) {
	h, clk := retryHarness(t, fakessh.Scenario{
		"a": {{fakessh.Exit(255)}, {fakessh.Stdout("never")}},
	}, 5, time.Hour, 1, "a")
	s, wait := h.startSup(t)
	waitPending(t, clk, 1, "the retry delay")
	s.Interrupt(syscall.SIGINT)
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if h.attempts("a") != 1 || clk.Pending() != 0 {
		t.Errorf("%d runs, %d timers pending", h.attempts("a"), clk.Pending())
	}
	// The first Attempt really failed with 255; its retries are what was
	// cancelled, so it is still a failure, and the Run is exit 4 regardless.
	if !res.Targets[0].Failed() || supervisor.ExitCode(res, err) != supervisor.ExitInterrupted {
		t.Errorf("result %+v exit %d", res, supervisor.ExitCode(res, err))
	}
	if strings.Contains(h.stderr.String(), "terminating 1 running") {
		t.Errorf("stderr %q counts a Target in a retry delay as a running child", h.stderr.String())
	}
}

func TestSignalJoinOutputOnInterruptHasFinishedTargetsAndListsTheRest(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"done1": {{fakessh.Stdout("same")}},
		"done2": {{fakessh.Stdout("same")}},
		"busy":  {{fakessh.Stdout("partial"), fakessh.Gate()}},
		"later": {{fakessh.Stdout("never")}},
	}, 1, "done1", "done2", "busy", "later")
	h.opts.Output.Join = &output.JoinOptions{Labels: []string{"done1", "done2", "busy", "later"}, MaxOutput: 1 << 20}
	s, wait := h.startSup(t)
	// With -m 1 the Targets run in input order, so when busy is parked
	// done1 and done2 have finished and later is held back by the Slot.
	h.WaitStarted("busy")
	s.Interrupt(syscall.SIGINT)
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	want := "interrupted: 2 of 4 finished\n\n" +
		"hosts (2/4): done1 done2\nsame\n\n" +
		"interrupted while running (1): busy\n" +
		"skipped (1): later\n"
	if h.stdout.String() != want {
		t.Errorf("stdout %q, want %q", h.stdout.String(), want)
	}
	if !strings.HasSuffix(h.stderr.String(), "[sshp] skipped 1 target: later\n") {
		t.Errorf("stderr %q", h.stderr.String())
	}
	if supervisor.ExitCode(res, err) != supervisor.ExitInterrupted {
		t.Errorf("exit %d", supervisor.ExitCode(res, err))
	}
}

func TestSignalStatusCountsInterruptedTargetsApartFromFailures(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"ok":   {{fakessh.Stdout("x")}},
		"busy": {{fakessh.Gate()}},
		"next": {{fakessh.Stdout("never")}},
	}, 1, "ok", "busy", "next")
	s, wait := h.startSup(t)
	h.WaitStarted("busy")
	s.Interrupt(syscall.SIGINT)
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	got := s.Snapshot()
	if got.OK != 1 || got.Failed != 0 || got.Interrupted != 1 || got.Skipped != 1 || got.Pending != 0 || len(got.Active) != 0 {
		t.Errorf("snapshot %+v", got)
	}
}

// brokenPipe is a stdout whose reader has gone away after the first line.
type brokenPipe struct {
	mu    sync.Mutex
	wrote bool
}

func (b *brokenPipe) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.wrote {
		return 0, &os.PathError{Op: "write", Path: "|1", Err: syscall.EPIPE}
	}
	b.wrote = true
	return len(p), nil
}

func TestSignalEPIPEOnStdoutTerminatesChildrenSilentlyAndExitsFour(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"a": {{fakessh.Gate(), fakessh.Stdout("one", "two"), fakessh.Sleep(time.Minute)}},
		"b": {{fakessh.Gate()}},
		"c": {{fakessh.Stdout("never")}},
	}, 2, "a", "b", "c")
	h.opts.Stdout = &brokenPipe{}
	var s atomic.Pointer[supervisor.Supervisor]
	h.opts.OnWriteError = func(err error) {
		if errors.Is(err, syscall.EPIPE) {
			s.Load().Interrupt(syscall.SIGPIPE)
		}
	}
	sup, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	s.Store(sup)
	type outcome struct {
		res supervisor.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() { res, err := sup.Run(); done <- outcome{res, err} }()
	h.WaitStarted("a", "b")
	h.Release("a") // a's second line hits the closed pipe; nothing else ends the Run
	o := <-done
	res, err := o.res, o.err
	if !errors.Is(err, syscall.EPIPE) {
		t.Fatalf("Run returned %v, want the EPIPE", err)
	}
	if code := supervisor.ExitCode(res, err); code != supervisor.ExitInterrupted {
		t.Errorf("exit %d, want 4", code)
	}
	if h.stderr.Len() != 0 {
		t.Errorf("stderr %q: EPIPE must be silent", h.stderr.String())
	}
	if h.attempts("c") != 0 || res.Failed != 0 {
		t.Errorf("c ran %d times, %d failed", h.attempts("c"), res.Failed)
	}
	for _, name := range []string{"a", "b"} {
		if got := strings.Join(h.State.Signals(name, 1), ","); got != "SIGTERM" {
			t.Errorf("%s received %q, want SIGTERM", name, got)
		}
	}
}

// Upstream's issue 23: a child that closed its output but kept running, or
// whose grandchild still holds the pipe, must not block shutdown.
func TestSignalChildThatClosedItsOutputDoesNotBlockShutdown(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps []fakessh.Step
	}{
		{"closed output", []fakessh.Step{fakessh.Stdout("closing"), fakessh.CloseOutput(), fakessh.Gate()}},
		{"pipe held by a grandchild", []fakessh.Step{fakessh.Stdout("closing"), fakessh.HoldPipe(), fakessh.Gate()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, fakessh.Scenario{"quiet": {tc.steps}, "next": {{fakessh.Stdout("never")}}}, 1, "quiet", "next")
			h.opts.WaitDelay = 50 * time.Millisecond
			h.liveOutput()
			s, wait := h.startSup(t)
			h.WaitStarted("quiet")

			s.Interrupt(syscall.SIGTERM)
			res, err := wait()
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(h.State.Signals("quiet", 1), ","); got != "SIGTERM" {
				t.Errorf("quiet received %q, want SIGTERM", got)
			}
			if h.attempts("next") != 0 {
				t.Error("next was started after the signal")
			}
			if !res.Interrupted || supervisor.ExitCode(res, err) != supervisor.ExitInterrupted {
				t.Errorf("result %+v exit %d, want interrupted and exit 4", res, supervisor.ExitCode(res, err))
			}
		})
	}
}

// stalledWriter is a stdout nobody reads: Write blocks until release, and then
// fails with err (nil: succeeds).
type stalledWriter struct {
	entered chan struct{}
	gate    chan struct{}
	once    sync.Once
	err     error
}

func newStalledWriter(err error) *stalledWriter {
	return &stalledWriter{entered: make(chan struct{}), gate: make(chan struct{}), err: err}
}

func (w *stalledWriter) Write(p []byte) (int, error) {
	select {
	case <-w.entered:
	default:
		w.once.Do(func() { close(w.entered) })
	}
	<-w.gate
	if w.err != nil {
		return 0, w.err
	}
	return len(p), nil
}

func (w *stalledWriter) release() {
	select {
	case <-w.gate:
	default:
		close(w.gate)
	}
}

// fillMargin is the one fixed pause in these tests: nothing observable says
// the child has filled the Event buffer behind a stalled printer.
func fillMargin() { time.Sleep(300 * time.Millisecond) }

// stallPrinter starts the Run of a child that writes 200000 lines to a stdout
// that is stalled, and returns once the printer is parked in its first write.
// The pause that follows lets the child fill the 256-Event buffer and block
// behind it; nothing observable says when that has happened.
func stallPrinter(t *testing.T, w *stalledWriter, steps ...fakessh.Step) (*harness, *supervisor.Supervisor, func() (supervisor.Result, error)) {
	t.Helper()
	h := newHarness(t, fakessh.Scenario{"a": {append([]fakessh.Step{fakessh.Generate("stdout", 200000, 0)}, steps...)}}, 1, "a")
	h.opts.Stdout = w
	t.Cleanup(w.release)
	s, wait := h.startSup(t)
	select {
	case <-w.entered:
	case <-time.After(testutil.DefaultDeadline):
		t.Fatal("the printer never wrote")
	}
	fillMargin()
	return h, s, wait
}

// within fails the test unless f returns within d.
func within(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s did not return within %v", what, d)
	}
}

func TestSignalInterruptDoesNotWaitForAStalledPrinterAndForceStillEndsTheRun(t *testing.T) {
	w := newStalledWriter(nil)
	_, s, wait := stallPrinter(t, w)

	within(t, 2*time.Second, "Interrupt", func() { s.Interrupt(syscall.SIGINT) })
	within(t, 2*time.Second, "Force", s.Force)

	var res supervisor.Result
	var err error
	within(t, 2*time.Second, "Run after Force", func() { res, err = wait() })
	if err != nil {
		t.Fatal(err)
	}
	if code := supervisor.ExitCode(res, err); code != supervisor.ExitInterrupted {
		t.Errorf("exit %d, want 4", code)
	}
}

func TestSignalWriteErrorWhileAnInterruptIsQueuedBehindAStalledPrinterDoesNotDeadlock(t *testing.T) {
	// The interleaving: a signal's Interrupt has its notice waiting for room
	// in the full Event buffer; the printer's first write then fails with
	// EPIPE, and OnWriteError calls Interrupt(SIGPIPE) from the printer
	// goroutine. That call must not wait for the first one, or nothing would
	// ever drain the buffer.
	w := newStalledWriter(&os.PathError{Op: "write", Path: "|1", Err: syscall.EPIPE})
	h := newHarness(t, fakessh.Scenario{"a": {{fakessh.Generate("stdout", 200000, 0), fakessh.Gate()}}}, 1, "a")
	h.opts.Stdout = w
	t.Cleanup(w.release)
	var sup atomic.Pointer[supervisor.Supervisor]
	h.opts.OnWriteError = func(err error) {
		if errors.Is(err, syscall.EPIPE) {
			sup.Load().Interrupt(syscall.SIGPIPE)
		}
	}
	s, wait := h.startSup(t)
	sup.Store(s)
	<-w.entered
	fillMargin()

	within(t, 2*time.Second, "Interrupt", func() { s.Interrupt(syscall.SIGINT) })
	w.release() // the write fails with EPIPE

	var res supervisor.Result
	var err error
	within(t, testutil.DefaultDeadline, "Run", func() { res, err = wait() })
	if !errors.Is(err, syscall.EPIPE) {
		t.Fatalf("Run returned %v, want the EPIPE", err)
	}
	if code := supervisor.ExitCode(res, err); code != supervisor.ExitInterrupted {
		t.Errorf("exit %d, want 4", code)
	}
}

func TestDrainDoesNotCountTimeSpentWaitingForTheOutputReader(t *testing.T) {
	// ssh writes about 65 KB and exits with nothing holding its pipe, but the
	// reader of sshp's stdout is paused, so the copy sits in a send with bytes
	// still in the pipe. The pause outlasts WaitDelay; none of it may be lost.
	const lines = 6000
	w := newStalledWriter(nil)
	h := newHarness(t, fakessh.Scenario{"a": {{fakessh.Generate("stdout", lines, 0)}}}, 1, "a")
	var sink lockedBuffer
	h.opts.Stdout = &gatedWriter{stall: w, sink: &sink}
	h.opts.WaitDelay = 50 * time.Millisecond
	t.Cleanup(w.release)
	_, wait := h.startSup(t)
	select {
	case <-w.entered:
	case <-time.After(testutil.DefaultDeadline):
		t.Fatal("the printer never wrote")
	}
	fillMargin() // several WaitDelays pass while the printer is parked
	w.release()
	res, err := wait()
	if err != nil || res.Failed != 0 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if got := strings.Count(sink.String(), "\n"); got != lines {
		t.Errorf("%d lines reached stdout, want %d", got, lines)
	}
	if strings.Contains(h.stderr.String(), "abandoned") {
		t.Errorf("stderr %q: the pipe was abandoned", h.stderr.String())
	}
}

// gatedWriter blocks its first write on stall, then writes to sink.
type gatedWriter struct {
	stall *stalledWriter
	sink  *lockedBuffer
}

func (g *gatedWriter) Write(p []byte) (int, error) {
	if _, err := g.stall.Write(nil); err != nil {
		return 0, err
	}
	return g.sink.Write(p)
}

func TestDrainCutsOffAPipeHolderAfterWaitDelayEvenIfThePrinterStalledEarlier(t *testing.T) {
	// The printer stalled for minutes while ssh ran; that time is past. A pipe
	// holder after ssh exits still gets only WaitDelay.
	h := newHarness(t, fakessh.Scenario{"a": {{fakessh.Stdout("x")}}}, 1, "a")
	h.opts.WaitDelay = 50 * time.Millisecond
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	if took := s.DrainAfterBlocked(5 * time.Minute); took > 2*time.Second {
		t.Errorf("drain took %v, want about the 50ms WaitDelay", took)
	}
}

func TestDrainEndedByForceIsNotReportedAsAGiveUpOnAPipeHolder(t *testing.T) {
	// Force ends the wait because the user said stop, not because something
	// held the pipe past WaitDelay: the "abandoned the pipe after 2s"
	// warning would be false (the child was killed; nothing holds the pipe).
	for _, forced := range []bool{false, true} {
		h := newHarness(t, fakessh.Scenario{"a": {{fakessh.Stdout("x")}}}, 1, "a")
		h.opts.WaitDelay = 50 * time.Millisecond
		s, err := supervisor.New(h.opts)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.DrainGaveUp(forced); got == forced {
			t.Errorf("forced=%v: drain reported gave-up=%v, want %v", forced, got, !forced)
		}
	}
}
