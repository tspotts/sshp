package supervisor_test

import (
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/clock"
	"github.com/tspotts/sshp/internal/supervisor"
	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// errDiskFull is a write error that is not EPIPE.
var errDiskFull = errors.New("disk full")

type erroringWriter struct{}

func (erroringWriter) Write([]byte) (int, error) { return 0, errDiskFull }

func TestPrinterWriteErrorBeforeForceSurvivesToExitThreeEvenIfThePrinterIsAbandoned(t *testing.T) {
	// The printer's first write fails (not EPIPE), and its OnWriteError
	// callback does not return, so printer.Run has not returned when Force
	// comes and Run gives up on it after ForceDrain. The error happened
	// before Force and must still decide the exit status: 3, not 4.
	h := newHarness(t, fakessh.Scenario{"a": {{fakessh.Stdout("x"), fakessh.Gate()}}}, 1, "a")
	h.opts.Stdout = erroringWriter{}
	clk := clock.NewFake(epoch)
	h.opts.Clock = clk
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	h.opts.OnWriteError = func(error) {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-release
	}
	s, wait := h.startSup(t)
	select {
	case <-entered:
	case <-time.After(testutil.DefaultDeadline):
		t.Fatal("the write never failed")
	}
	s.Force()

	type outcome struct {
		res supervisor.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() { res, err := wait(); done <- outcome{res, err} }()
	var o outcome
	deadline := time.After(testutil.DefaultDeadline)
wait:
	for {
		select {
		case o = <-done:
			break wait
		case <-deadline:
			t.Fatal("Run did not return")
		case <-time.After(5 * time.Millisecond):
			clk.Advance(supervisor.ForceDrain) // the printer's grace period, whenever its timer exists
		}
	}
	if !errors.Is(o.err, errDiskFull) {
		t.Errorf("Run error %v, want the write error", o.err)
	}
	if code := supervisor.ExitCode(o.res, o.err); code != supervisor.ExitInternal {
		t.Errorf("exit %d, want 3", code)
	}
}

func TestShutdownNoticeDoesNotCountAChildThatHasExitedAndIsOnlyDraining(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"leaky":   {{fakessh.Stdout("hello"), fakessh.HoldPipe(), fakessh.Exit(0)}},
		"running": {{fakessh.Stdout("up"), fakessh.Gate()}},
	}, 2, "leaky", "running")
	h.opts.Output.Debug = true
	h.opts.WaitDelay = time.Minute // the drain of leaky outlasts the test body
	_, stderr := h.liveOutput()
	s, wait := h.startSup(t)
	h.WaitStarted("running")

	var pid int
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool {
		m := regexp.MustCompile(`(\d+) leaky spawned`).FindStringSubmatch(stderr.String())
		if m == nil {
			return false
		}
		pid, _ = strconv.Atoi(m[1])
		return true
	}, "leaky's pid")
	// Reaped: kill(pid, 0) finds no such process; leaky is only draining.
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	}, "leaky to be reaped")
	// kill(pid, 0) turns ESRCH once wait4 reaps the child, a moment before the
	// Wait goroutine decrements the count; wait for that too, so the Interrupt
	// below cannot land in the gap.
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool {
		return s.Children() == 1
	}, "leaky to leave the running count")

	s.Interrupt(syscall.SIGINT)
	if err := h.State.ReleaseAllHolders(); err != nil {
		t.Fatal(err)
	}
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	want := "SIGINT received, terminating 1 running (signal again to force)"
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr %q, want it to contain %q", stderr.String(), want)
	}
}

func TestJoinModePipeCreationFailureIsNotShownAsNoOutput(t *testing.T) {
	h := joinHarness(t, fakessh.Scenario{"a": {{fakessh.Stdout("x")}}, "b": {{fakessh.Stdout("x")}}}, 1, "a", "b")
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	s.SetPipe(func() (*os.File, *os.File, error) { return nil, nil, errors.New("too many open files") })
	res, err := s.Run()
	if err == nil || supervisor.ExitCode(res, err) != supervisor.ExitInternal {
		t.Fatalf("Run error %v exit %d, want the pipe error and exit 3", err, supervisor.ExitCode(res, err))
	}
	if strings.Contains(h.stdout.String(), "- no output -") {
		t.Errorf("stdout %q: a Target that never started has no output to report, not empty output", h.stdout.String())
	}
	if want := "[a] failed to start " + fakesshBin + ": creating pipes: too many open files\n"; !strings.Contains(h.stderr.String(), want) {
		t.Errorf("stderr %q, want it to say %q", h.stderr.String(), want)
	}
}

func TestTimeoutAndShutdownReadyTogetherIsAShutdownNotATimeout(t *testing.T) {
	// The monitor must see the deadline and the stop together: the hook is
	// called after it has taken the deadline, and Interrupt there closes stop,
	// so both are ready when it chooses. Shutdown is the cause and wins.
	h, clk := newTimedHarness(t, fakessh.Scenario{
		"slow": {{fakessh.Stdout("working"), fakessh.Gate()}},
	}, 30*time.Second, 1, "slow")
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	var hooked atomic.Int32
	s.SetAfterDeadline(func() { hooked.Add(1); s.Interrupt(syscall.SIGINT) })
	done := make(chan struct{})
	var res supervisor.Result
	go func() { defer close(done); res, err = s.Run() }()
	h.WaitStarted("slow")
	waitPending(t, clk, 1, "the timeout timer")
	clk.Advance(30 * time.Second)
	select {
	case <-done:
	case <-time.After(testutil.DefaultDeadline):
		t.Fatal("Run did not return")
	}
	if err != nil {
		t.Fatal(err)
	}
	if hooked.Load() != 1 {
		t.Fatalf("hook called %d times, want 1", hooked.Load())
	}
	if got := res.Targets[0]; got.TimedOut || !got.Interrupted || got.Failed() {
		t.Errorf("Targets[0] = %+v, want interrupted and not timed out", got)
	}
	if strings.Contains(h.stderr.String(), "timed out") {
		t.Errorf("stderr %q mentions a timeout", h.stderr.String())
	}
}

func TestPipeFailureIsRecordedBeforeItsDiagnosticIsPublished(t *testing.T) {
	// A printer that is slow to take the diagnostic must not leave the queue
	// open: another Slot would start Targets after the Run had already failed.
	h := newHarness(t, fakessh.Scenario{}, 2, "a", "b")
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	if !s.PipesFailedRecordsFirst(errors.New("too many open files")) {
		t.Error("the failure was not recorded while the diagnostic was still being published")
	}
}

func TestShutdownAfterEverySlotFinishedIsNotAnInterruption(t *testing.T) {
	// The last output line is parked in a stalled stdout. Every Slot has
	// finished and the printer has its Events, so a signal now cuts nothing
	// short and the printer is not told of one: its summary says everything
	// finished, and the exit code must agree with it, not say 4.
	w := newStalledWriter(nil)
	h := joinHarness(t, fakessh.Scenario{"a": {{fakessh.Stdout("x")}}}, 1, "a")
	h.opts.Output.ExitCodes = true
	var sink lockedBuffer
	h.opts.Stdout = &gatedWriter{stall: w, sink: &sink}
	t.Cleanup(w.release)
	s, wait := h.startSup(t)
	select {
	case <-w.entered:
	case <-time.After(testutil.DefaultDeadline):
		t.Fatal("the printer never wrote")
	}
	testutil.WaitFor(t, testutil.DefaultDeadline, s.NoticesClosed, "Run to finish its Slots")
	s.Interrupt(syscall.SIGINT)
	w.release()
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.Interrupted || supervisor.ExitCode(res, err) != supervisor.ExitOK {
		t.Errorf("result %+v exit %d, want not interrupted and exit 0", res, supervisor.ExitCode(res, err))
	}
	if got := sink.String(); !strings.Contains(got, "finished with 1 unique result") || strings.Contains(got, "interrupted") {
		t.Errorf("stdout %q, want the normal summary", got)
	}
}

func TestForcedAbandonOfAStalledPrinterAfterEverySlotFinishedIsAnInterruption(t *testing.T) {
	// The Slots are done, so the first signal alone is not an interruption
	// (previous test), but a second one forces and Run abandons a printer that
	// never unblocks: output is lost, and exit 0 would claim otherwise.
	w := newStalledWriter(nil)
	h := joinHarness(t, fakessh.Scenario{"a": {{fakessh.Stdout("x")}}}, 1, "a")
	h.opts.Output.ExitCodes = true
	h.opts.Stdout = w
	clk := clock.NewFake(epoch)
	h.opts.Clock = clk
	t.Cleanup(w.release)
	s, wait := h.startSup(t)
	select {
	case <-w.entered:
	case <-time.After(testutil.DefaultDeadline):
		t.Fatal("the printer never wrote")
	}
	testutil.WaitFor(t, testutil.DefaultDeadline, s.NoticesClosed, "Run to finish its Slots")
	s.Interrupt(syscall.SIGINT)
	s.Force()
	type outcome struct {
		res supervisor.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() { res, err := wait(); done <- outcome{res, err} }()
	deadline := time.After(testutil.DefaultDeadline)
	for {
		select {
		case o := <-done:
			if o.err != nil || !o.res.Interrupted || supervisor.ExitCode(o.res, o.err) != supervisor.ExitInterrupted {
				t.Errorf("result %+v error %v exit %d, want interrupted and exit 4", o.res, o.err, supervisor.ExitCode(o.res, o.err))
			}
			return
		case <-deadline:
			t.Fatal("Run did not return")
		case <-time.After(5 * time.Millisecond):
			clk.Advance(supervisor.ForceDrain)
		}
	}
}
