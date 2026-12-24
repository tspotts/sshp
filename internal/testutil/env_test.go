package testutil_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// recorder stands in for *testing.T so a test can run another Env's cleanup
// and see whether it complained.
type recorder struct {
	testing.TB
	cleanups []func()
	errs     []string
}

type fatal struct{ msg string }

func (r *recorder) Cleanup(f func()) { r.cleanups = append(r.cleanups, f) }
func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, strings.TrimSpace(sprintf(format, args...)))
}
func (r *recorder) Fatalf(format string, args ...any) { panic(fatal{sprintf(format, args...)}) }

func (r *recorder) runCleanups() {
	for i := len(r.cleanups) - 1; i >= 0; i-- {
		r.cleanups[i]()
	}
}

func recordPid(t *testing.T, env *testutil.Env, name string, pid int) {
	t.Helper()
	dir := filepath.Join(env.State.Dir, "pid")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(strconv.Itoa(pid)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLeakCheckFailsAndKillsAnyRecordedPidStillAlive(t *testing.T) {
	rec := &recorder{TB: t}
	env := testutil.NewEnv(rec, "unused", fakessh.Scenario{})
	stray := exec.Command("sleep", "60")
	if err := stray.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = stray.Wait(); close(exited) }() // the error is the kill signal, expected
	t.Cleanup(func() { _ = stray.Process.Kill() })  // already dead is fine
	recordPid(t, env, "h.1", stray.Process.Pid)

	rec.runCleanups()

	if len(rec.errs) != 1 || !strings.Contains(rec.errs[0], strconv.Itoa(stray.Process.Pid)) {
		t.Errorf("errors %q, want one naming pid %d", rec.errs, stray.Process.Pid)
	}
	select {
	case <-exited:
	case <-time.After(testutil.DefaultDeadline):
		t.Error("the stray process was not killed")
	}
}

func TestLeakCheckPassesWhenEveryRecordedPidIsGone(t *testing.T) {
	rec := &recorder{TB: t}
	env := testutil.NewEnv(rec, "unused", fakessh.Scenario{})
	done := exec.Command("true")
	if err := done.Run(); err != nil {
		t.Fatal(err)
	}
	recordPid(t, env, "h.1", done.Process.Pid)

	rec.runCleanups()

	if len(rec.errs) != 0 {
		t.Errorf("unexpected errors %q", rec.errs)
	}
}

func TestLeakCheckOpensEveryGateSoParkedFakesCanExit(t *testing.T) {
	rec := &recorder{TB: t}
	env := testutil.NewEnv(rec, "unused", fakessh.Scenario{})
	rec.runCleanups()
	if !env.State.IsReleased("anything") {
		t.Error("gates not released at cleanup")
	}
}

func TestLeakCheckFailsForAFakeParkedAtAGateThatNothingTerminated(t *testing.T) {
	// Opening the gates before looking would let such a fake exit on its own
	// and hide that sshp (here: nobody) never terminated it.
	bin, err := testutil.BuildFakeSSH(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{TB: t}
	env := testutil.NewEnv(rec, bin, fakessh.Scenario{"h": {{fakessh.Gate()}}})
	parked := exec.Command(bin, "h", "cmd")
	parked.Env = env.Environ()
	if err := parked.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan struct{})
	go func() { _ = parked.Wait(); close(waited) }()
	t.Cleanup(func() { _ = parked.Process.Kill() })
	env.WaitStarted("h")

	rec.runCleanups()

	if len(rec.errs) != 1 || !strings.Contains(rec.errs[0], strconv.Itoa(parked.Process.Pid)) {
		t.Errorf("errors %q, want one naming pid %d", rec.errs, parked.Process.Pid)
	}
	select {
	case <-waited:
	case <-time.After(testutil.DefaultDeadline):
		t.Error("the parked fake was not cleaned up")
	}
}

func TestWaitForFailsWithItsMessageWhenTheDeadlinePasses(t *testing.T) {
	rec := &recorder{TB: t}
	defer func() {
		f, ok := recover().(fatal)
		if !ok || !strings.Contains(f.msg, "the moon") {
			t.Errorf("recovered %v, want a fatal mentioning the condition", f)
		}
	}()
	testutil.WaitFor(rec, 20*time.Millisecond, func() bool { return false }, "the moon")
}

func TestWaitForReturnsAsSoonAsTheConditionHolds(t *testing.T) {
	n := 0
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { n++; return n == 3 }, "third poll")
}

func sprintf(format string, args ...any) string { return fmt.Sprintf(format, args...) }
