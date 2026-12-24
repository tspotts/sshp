package supervisor_test

// Tests for the Slot-release and drain rules: leaked pipe holders, children
// that close their output but keep running, and children killed by signals.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/supervisor"
	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// lockedBuffer is an output sink that can be read while the Run is still
// writing to it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// liveOutput makes h's stdout and stderr readable while the Run is going.
func (h *harness) liveOutput() (stdout, stderr *lockedBuffer) {
	stdout, stderr = &lockedBuffer{}, &lockedBuffer{}
	h.opts.Stdout, h.opts.Stderr = stdout, stderr
	return stdout, stderr
}

func TestChildKilledBySignalIsReportedAs128PlusSignalAndFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		sig  syscall.Signal
		want int
	}{
		{"SIGKILL", syscall.SIGKILL, 137},
		{"SIGTERM", syscall.SIGTERM, 143},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, fakessh.Scenario{
				"ok":     {{fakessh.Stdout("fine")}},
				"killed": {{fakessh.Stdout("last words"), fakessh.DieBySignal(tc.sig)}},
			}, 2, "ok", "killed")
			res, err := h.run(t)
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Targets[1]; got.ExitCode != tc.want || got.Err != nil || !got.Failed() {
				t.Errorf("killed target result %+v, want exit code %d and a failure", got, tc.want)
			}
			if res.Targets[0].Failed() || res.Failed != 1 || supervisor.ExitCode(res, err) != supervisor.ExitTargetFail {
				t.Errorf("result %+v, exit %d", res, supervisor.ExitCode(res, err))
			}
			if !strings.Contains(h.stdout.String(), "[killed] last words\n") {
				t.Errorf("output before death was lost: %q", h.stdout.String())
			}
		})
	}
}

func TestConcurrencyLeakedPipeHolderDelaysTheRunByAboutTheDefaultWaitDelay(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"leaky": {{fakessh.Stdout("hello"), fakessh.HoldPipe(), fakessh.Exit(0)}},
	}, 1, "leaky")
	stdout, stderr := h.liveOutput()

	start := time.Now()
	res, err := h.run(t)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	// The holder is released only at cleanup, so the Run can only have ended
	// by abandoning the pipe, which it must do after the 2s WaitDelay.
	if elapsed < 1500*time.Millisecond || elapsed > 4*time.Second {
		t.Errorf("Run took %v, want about %v", elapsed, supervisor.DefaultWaitDelay)
	}
	if res.Failed != 0 || res.Targets[0].ExitCode != 0 {
		t.Errorf("ssh exited 0, so the Target succeeded: %+v", res.Targets[0])
	}
	if !strings.HasPrefix(stderr.String(), "[leaky] ") || !strings.Contains(stderr.String(), "abandon") {
		t.Errorf("stderr %q, want an abandoned-pipe warning for the Target", stderr.String())
	}
	if got := stdout.String(); got != "[leaky] hello\n" {
		t.Errorf("stdout %q", got)
	}
}

func TestConcurrencyAbandonedPipeFreesTheSlotAndKeepsTheExitStatus(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"leaky": {{fakessh.Stdout("one"), fakessh.HoldPipe(), fakessh.Exit(3)}},
		"next":  {{fakessh.Stdout("two")}},
	}, 1, "leaky", "next")
	h.opts.WaitDelay = 50 * time.Millisecond
	_, stderr := h.liveOutput()

	res, err := h.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Targets[0]; got.ExitCode != 3 || !got.Failed() {
		t.Errorf("leaky %+v, want its own exit status 3", got)
	}
	if got := res.Targets[1]; !got.Started || got.Failed() {
		t.Errorf("next %+v: the Slot was never freed", got)
	}
	if !strings.Contains(stderr.String(), "[leaky] ") || !strings.Contains(stderr.String(), "abandon") {
		t.Errorf("stderr %q, want the warning even though ssh failed", stderr.String())
	}
}

func TestDrainedOutputPrintsNoAbandonedPipeWarning(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"a": {{fakessh.Stdout("x"), fakessh.Exit(2)}},
		"b": {{fakessh.Stderr("y")}},
	}, 2, "a", "b")
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	if got := h.stderr.String(); got != "[b] y\n" {
		t.Errorf("stderr %q", got)
	}
}

func TestConcurrencyChildThatClosesOutputButKeepsRunningKeepsItsSlot(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"quiet": {{fakessh.Stdout("closing"), fakessh.CloseOutput(), fakessh.Gate()}},
		"next":  {{fakessh.Gate()}},
	}, 1, "quiet", "next")
	stdout, _ := h.liveOutput()
	wait := h.start(t)

	h.WaitStarted("quiet")
	// The line proves the supervisor is reading; the fake closed its pipes
	// right after it, so by now the supervisor has seen end of file.
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return stdout.String() == "[quiet] closing\n" }, "output of quiet")
	// No event to wait for: assert that "next" does not start in a window
	// that is long compared with the few milliseconds a freed Slot would need.
	if testutil.PollUntil(300*time.Millisecond, func() bool { return h.State.Attempts("next") > 0 }) {
		t.Fatal("next started while quiet was still running")
	}

	h.Release("quiet")
	h.WaitStarted("next")
	h.Release("next")
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.PeakRunning != 1 || res.Failed != 0 {
		t.Errorf("result %+v", res)
	}
}

func TestPipeCreationFailureEndsTheRunWithExit3(t *testing.T) {
	// Issue #6: failing to create the pipes is a Run-level error, not a
	// Target failure. It is not retried, and no later Target starts.
	h := newHarness(t, fakessh.Scenario{
		"a": {{fakessh.Stdout("never")}},
		"b": {{fakessh.Stdout("never")}},
	}, 1, "a", "b")
	h.opts.Retries = 2
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s.SetPipe(func() (*os.File, *os.File, error) {
		calls++
		return nil, nil, errors.New("too many open files")
	})
	res, err := s.Run()
	if err == nil || !strings.Contains(err.Error(), "too many open files") {
		t.Fatalf("Run error = %v, want the pipe error", err)
	}
	if got := supervisor.ExitCode(res, err); got != supervisor.ExitInternal {
		t.Errorf("exit %d, want %d", got, supervisor.ExitInternal)
	}
	if calls != 1 {
		t.Errorf("os.Pipe called %d times, want 1: no retry and no second Target", calls)
	}
	if h.stdout.Len() != 0 {
		t.Errorf("stdout %q", h.stdout.String())
	}
}

// epipeWriter is an output stream whose reader has gone away.
type epipeWriter struct{}

func (epipeWriter) Write([]byte) (int, error) { return 0, syscall.EPIPE }

func TestPipeCreationFailureStaysExit3WhenStderrIsClosedToo(t *testing.T) {
	// The Skipped listing goes to stderr; its EPIPE must not hide the
	// Run-level error and turn exit 3 into a quiet 4.
	h := newHarness(t, fakessh.Scenario{"a": {{fakessh.Stdout("x")}}, "b": {{fakessh.Stdout("x")}}}, 1, "a", "b")
	h.opts.Stderr = epipeWriter{}
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	s.SetPipe(func() (*os.File, *os.File, error) { return nil, nil, errors.New("too many open files") })
	res, err := s.Run()
	if err == nil || errors.Is(err, syscall.EPIPE) {
		t.Fatalf("Run error = %v, want the pipe error", err)
	}
	if got := supervisor.ExitCode(res, err); got != supervisor.ExitInternal {
		t.Errorf("exit %d, want %d", got, supervisor.ExitInternal)
	}
}

func TestExitLineIsReportedWhenTheLastRetryFailsToStart(t *testing.T) {
	// Attempt 1 runs ssh, which exits 255 and removes itself, so the retry's
	// start fails. The Target did run a child, so its exit is reported, with
	// the number of Attempts the Target made (2), not of the one that ran.
	script := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nrm -- \"$0\"\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, fakessh.Scenario{}, 1, "a")
	h.opts.Program = script
	h.opts.Retries = 1
	h.opts.Output.ExitCodes = true
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	if got := h.stdout.String(); !strings.Contains(got, "exited: 255") || !strings.Contains(got, "2 attempts") {
		t.Errorf("stdout %q, want an exit line for the ssh that ran (exit 255) that counts both Attempts", got)
	}
}
