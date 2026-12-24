package e2e

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/supervisor"
	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// Graceful shutdown against the built binary: the OS wiring only. What the
// shutdown does to Targets and output is tested in-process in
// internal/supervisor.

// live is a running sshp whose output can be read while it runs.
type live struct {
	cmd            *exec.Cmd
	stdout, stderr syncBuffer
	done           chan error
}

// startLive starts sshp against env with args. If stdout is not nil sshp
// writes to it instead of to l.stdout.
func startLive(t *testing.T, env *testutil.Env, stdout io.Writer, args ...string) *live {
	t.Helper()
	l := &live{done: make(chan error, 1)}
	// sshp keeps a signal ignored that it inherited ignored (nohup, a
	// background job), so start it from a process that handles them.
	testutil.UnignoreSignals(t, syscall.SIGHUP, syscall.SIGINT)
	l.cmd = exec.Command(sshpBin, args...)
	l.cmd.Env = env.Environ()
	l.cmd.Stdout, l.cmd.Stderr = &l.stdout, &l.stderr
	if stdout != nil {
		l.cmd.Stdout = stdout
	}
	guardProcessGroup(t, l.cmd)
	if err := l.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { l.done <- l.cmd.Wait() }()
	t.Cleanup(func() { _ = l.cmd.Process.Kill() })
	return l
}

func (l *live) signal(t *testing.T, sig syscall.Signal) {
	t.Helper()
	if err := l.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
}

func (l *live) waitStderr(t *testing.T, substr string) {
	t.Helper()
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return strings.Contains(l.stderr.String(), substr) }, "stderr to contain "+substr)
}

func (l *live) exitCode(t *testing.T) int {
	t.Helper()
	select {
	case err := <-l.done:
		var exitErr *exec.ExitError
		switch {
		case err == nil:
			return 0
		case errors.As(err, &exitErr):
			return exitErr.ExitCode()
		default:
			t.Fatal(err)
		}
	case <-time.After(testutil.DefaultDeadline):
		_ = l.cmd.Process.Kill()
		t.Fatalf("sshp did not exit; stdout=%.200q stderr=%.200q", l.stdout.String(), l.stderr.String())
	}
	return -1
}

func TestSignalFirstSignalTerminatesRunningTargetsListsSkippedAndExitsFour(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		name string
	}{
		{syscall.SIGINT, "SIGINT"},
		{syscall.SIGTERM, "SIGTERM"},
		{syscall.SIGHUP, "SIGHUP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
				"a": {{fakessh.Stdout("hello from a"), fakessh.Gate()}},
				"b": {{fakessh.Gate()}},
				"c": {{fakessh.Stdout("never")}},
			})
			l := startLive(t, env, nil, "-x", env.FakeSSH, "-m", "2", "-f", hostsFile(t, "a", "b", "c"), "run")
			env.WaitStarted("a", "b")

			l.signal(t, tc.sig)
			if code := l.exitCode(t); code != 4 {
				t.Errorf("exit %d, want 4; stderr %q", code, l.stderr.String())
			}
			wantErr := "[sshp] " + tc.name + " received, terminating 2 running (signal again to force)\n" +
				"[sshp] skipped 1 target: c\n"
			if got := l.stderr.String(); got != wantErr {
				t.Errorf("stderr %q, want %q", got, wantErr)
			}
			if got := l.stdout.String(); got != "[a] hello from a\n" {
				t.Errorf("stdout %q", got)
			}
			for _, name := range []string{"a", "b"} {
				if got := strings.Join(env.State.Signals(name, 1), ","); got != "SIGTERM" {
					t.Errorf("%s received %q, want SIGTERM", name, got)
				}
			}
			if n := env.State.Attempts("c"); n != 0 {
				t.Errorf("c was started %d times", n)
			}
		})
	}
}

// forcedWithin is how long after a second signal sshp may take to exit: well
// under the 3s grace a SIGTERM gets (so a pass is not the grace running out)
// and under the 2s drain bound (so a pass is not that running out either).
const forcedWithin = 1500 * time.Millisecond

func TestSignalSecondSignalForceKillsAChildThatIgnoresSIGTERM(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"stubborn": {{fakessh.IgnoreSIGTERM(), fakessh.Stdout("up"), fakessh.Gate()}},
		"later":    {{fakessh.Stdout("never")}},
	})
	l := startLive(t, env, nil, "-x", env.FakeSSH, "-m", "1", "-f", hostsFile(t, "stubborn", "later"), "run")
	env.WaitStarted("stubborn")

	l.signal(t, syscall.SIGINT)
	l.waitStderr(t, "SIGINT received, terminating 1 running (signal again to force)\n")
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return len(env.State.Signals("stubborn", 1)) == 1 }, "the child to receive SIGTERM")
	// The child ignores SIGTERM, so without the second signal sshp would
	// wait out the grace period (the in-process tests pin that down).
	forced := time.Now()
	l.signal(t, syscall.SIGINT)

	if code := l.exitCode(t); code != 4 {
		t.Errorf("exit %d, want 4", code)
	}
	if d := time.Since(forced); d > forcedWithin {
		t.Errorf("sshp took %v to exit after the second signal, want at once (the grace is %v)", d, supervisor.KillGrace)
	}
	if got := strings.Count(l.stderr.String(), "received"); got != 1 {
		t.Errorf("stderr %q: want one notice", l.stderr.String())
	}
	if !strings.HasSuffix(l.stderr.String(), "[sshp] skipped 1 target: later\n") {
		t.Errorf("stderr %q", l.stderr.String())
	}
}

func TestSignalSecondSignalDoesNotWaitOutAPipeHeldByAGrandchild(t *testing.T) {
	// After SIGKILL ssh is gone at once, but a grandchild (a ControlMaster,
	// say) still holds its output pipe. Normally a Slot waits up to the 2s
	// WaitDelay for that; "exit 4 at once" does not.
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"leaky": {{fakessh.IgnoreSIGTERM(), fakessh.Stdout("up"), fakessh.HoldPipe(), fakessh.Gate()}},
	})
	l := startLive(t, env, nil, "-x", env.FakeSSH, "-f", hostsFile(t, "leaky"), "run")
	t.Cleanup(func() { env.ReleaseHolders("leaky") }) // after startLive, so before its process group check
	env.WaitStarted("leaky")

	l.signal(t, syscall.SIGINT)
	l.waitStderr(t, "SIGINT received, terminating 1 running (signal again to force)\n")
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return len(env.State.Signals("leaky", 1)) == 1 }, "the child to receive SIGTERM")
	forced := time.Now()
	l.signal(t, syscall.SIGINT)

	if code := l.exitCode(t); code != 4 {
		t.Errorf("exit %d, want 4; stderr %q", code, l.stderr.String())
	}
	if d := time.Since(forced); d > forcedWithin {
		t.Errorf("sshp took %v to exit after the second signal, want at once (the drain bound is %v)", d, supervisor.DefaultWaitDelay)
	}
	if got := l.stdout.String(); got != "[leaky] up\n" {
		t.Errorf("stdout %q", got)
	}
}

func TestSignalJoinModePrintsPartialSummaryOnInterrupt(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"a": {{fakessh.Stdout("done")}},
		"b": {{fakessh.Stdout("partial"), fakessh.Gate()}},
		"c": {{fakessh.Stdout("never")}},
	})
	l := startLive(t, env, nil, "-x", env.FakeSSH, "-j", "-m", "1", "-f", hostsFile(t, "a", "b", "c"), "run")
	env.WaitStarted("b")

	l.signal(t, syscall.SIGINT)
	if code := l.exitCode(t); code != 4 {
		t.Errorf("exit %d, want 4", code)
	}
	want := "interrupted: 1 of 3 finished\n\nhosts (1/3): a\ndone\n\ninterrupted while running (1): b\nskipped (1): c\n"
	if got := l.stdout.String(); got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
}

func TestSignalClosedStdoutEndsTheRunQuietlyWithExitFourAndNoChildrenLeft(t *testing.T) {
	// The shape of "sshp ... | head -1": the reader takes one line and goes.
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"a": {{fakessh.Stdout("first"), fakessh.Gate(), fakessh.Stdout("second"), fakessh.Sleep(time.Minute)}},
		"b": {{fakessh.Gate()}},
		"c": {{fakessh.Stdout("never")}},
	})
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close()
	l := startLive(t, env, pw, "-x", env.FakeSSH, "-m", "2", "-f", hostsFile(t, "a", "b", "c"), "run")
	pw.Close() // sshp holds the only write end now

	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil || line != "[a] first\n" {
		t.Fatalf("read %q, %v", line, err)
	}
	pr.Close() // the reader is gone: the next write to stdout is EPIPE
	env.WaitStarted("a", "b")
	env.Release("a") // a prints "second", and sshp's write fails

	if code := l.exitCode(t); code != 4 {
		t.Errorf("exit %d, want 4; stderr %q", code, l.stderr.String())
	}
	if l.stderr.String() != "" {
		t.Errorf("stderr %q, want nothing", l.stderr.String())
	}
	for _, name := range []string{"a", "b"} {
		if got := strings.Join(env.State.Signals(name, 1), ","); got != "SIGTERM" {
			t.Errorf("%s received %q, want SIGTERM", name, got)
		}
	}
	if n := env.State.Attempts("c"); n != 0 {
		t.Errorf("c was started %d times", n)
	}
	// NewEnv's cleanup fails the test if any child outlived sshp.
}

func TestSignalSecondSignalEndsARunWhoseStdoutIsStalled(t *testing.T) {
	// Nobody reads sshp's stdout, so the printer is parked in a write, its
	// event buffer fills and everything behind it blocks. A first signal can
	// only ask nicely; a second one must still get through and end the Run,
	// well inside the 3s grace a SIGTERM gets. (The fake is blocked in its own
	// write too, so it does not even act on SIGTERM.)
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"a": {{fakessh.Generate("stdout", 200000, 0)}},
	})
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pr.Close() // held open and never read
	l := startLive(t, env, pw, "-x", env.FakeSSH, "-f", hostsFile(t, "a"), "run")
	pw.Close()
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return len(env.State.Pids()) == 1 }, "the child to start")
	time.Sleep(500 * time.Millisecond) // let the pipes and the event buffer fill; there is nothing to poll for

	// Keep signalling until sshp is gone: two signals can be coalesced by the
	// OS, and the notice that would say the first was handled cannot be
	// printed while stdout is stalled.
	began := time.Now()
	var waitErr error
	exited := false
	for !exited && time.Since(began) < supervisor.KillGrace {
		l.signal(t, syscall.SIGINT)
		select {
		case waitErr = <-l.done:
			exited = true
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !exited {
		t.Fatalf("sshp still running %v after the first SIGINT, longer than the %v kill grace", time.Since(began), supervisor.KillGrace)
	}
	l.done <- waitErr // for exitCode
	if code := l.exitCode(t); code != 4 {
		t.Errorf("exit %d, want 4; stderr %.200q", code, l.stderr.String())
	}
}
