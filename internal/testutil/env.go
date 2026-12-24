package testutil

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

const modulePath = "github.com/tspotts/sshp"

// BuildFakeSSH builds the fakessh binary into dir and returns its path. Call
// it once from TestMain.
func BuildFakeSSH(dir string) (string, error) {
	return goBuild(modulePath+"/internal/testutil/fakessh/cmd/fakessh", filepath.Join(dir, "fakessh"), false)
}

// BuildSSHP builds the real sshp binary into dir and returns its path. Call
// it once from TestMain.
//
// When the tests themselves run under -race, sshp is built with it as well:
// the end-to-end tests are where its signal handling and goroutines run
// against real processes, and a race there must fail the test (the race
// runtime exits 66). Environ turns off the race runtime's one-second sleep
// at exit, which would otherwise count against every bounded-exit assertion.
func BuildSSHP(dir string) (string, error) {
	return goBuild(modulePath+"/cmd/sshp", filepath.Join(dir, "sshp"), raceEnabled)
}

func goBuild(pkg, out string, race bool) (string, error) {
	args := []string{"build", "-o", out}
	if race {
		args = append(args, "-race")
	}
	cmd := exec.Command("go", append(args, pkg)...)
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("go build %s: %w\n%s", pkg, err, b)
	}
	return out, nil
}

// Env is one test's fakessh environment: a scenario, a private state
// directory, and the leak check. Build it with NewEnv.
type Env struct {
	t testing.TB
	// FakeSSH is the path of the fakessh binary, for sshp's -x.
	FakeSSH string
	// State is the state directory the fake records into.
	State fakessh.State
	dir   string
}

// NewEnv writes sc to a scenario file in a fresh directory and returns the
// Env. When the test ends, the cleanup fails the test (and kills the stray)
// if any child the fake recorded is still alive. Cleanups run last-in
// first-out, so a test's own cleanups, registered later, run before it.
func NewEnv(t testing.TB, fakesshBin string, sc fakessh.Scenario) *Env {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal(sc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scenario.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	e := &Env{t: t, FakeSSH: fakesshBin, State: fakessh.State{Dir: filepath.Join(dir, "state")}, dir: dir}
	t.Cleanup(e.assertNoLeaks)
	return e
}

// Environ is the environment a child (sshp or the supervisor's ssh) needs to
// reach this Env's fake: the current environment plus FAKESSH_*.
func (e *Env) Environ() []string {
	env := append(os.Environ(),
		fakessh.EnvScenario+"="+filepath.Join(e.dir, "scenario.json"),
		fakessh.EnvState+"="+e.State.Dir,
	)
	if raceEnabled {
		// Later entries win for a child, so keep any options already set.
		env = append(env, "GORACE="+strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	}
	return env
}

// WaitStarted blocks until every target's gate has been reached.
func (e *Env) WaitStarted(targets ...string) {
	e.t.Helper()
	for _, target := range targets {
		WaitFor(e.t, DefaultDeadline, func() bool { return e.State.HasStarted(target) }, "gate of "+target+" to be reached")
	}
}

// Release opens the gates of targets.
func (e *Env) Release(targets ...string) {
	e.t.Helper()
	for _, target := range targets {
		if err := e.State.Release(target); err != nil {
			e.t.Fatal(err)
		}
	}
}

// ReleaseHolders lets the pipe-holding grandchildren of targets exit.
func (e *Env) ReleaseHolders(targets ...string) {
	e.t.Helper()
	for _, target := range targets {
		if err := e.State.ReleaseHolder(target); err != nil {
			e.t.Fatal(err)
		}
	}
}

// StartedCount is how many gates have been reached so far.
func (e *Env) StartedCount() int { return len(e.State.Started()) }

// assertNoLeaks fails the test for every recorded pid that is still alive,
// kills it, and then opens every gate so that fakes the test never got to
// start can exit. It looks before it opens the gates: a fake parked at one
// that the code under test failed to terminate would otherwise be let go by
// the release and pass as if it had been stopped. Pipe holders are the
// exception: they are left running on purpose, to outlive their ssh, and
// only the test's cleanup ends them, so they are let go first.
func (e *Env) assertNoLeaks() {
	_ = e.State.ReleaseAllHolders()
	var leaked []int
	for _, pid := range e.State.Pids() {
		// Signal 0 only checks that the process exists. A fake the test
		// process spawned and reaped is gone, so existence means a leak.
		if err := syscall.Kill(pid, 0); err == nil {
			// Give a just-exited process (reaped by its parent a moment
			// ago) a chance to disappear before calling it a leak.
			if PollUntil(2*time.Second, func() bool { return syscall.Kill(pid, 0) != nil }) {
				continue
			}
			_ = syscall.Kill(pid, syscall.SIGKILL)
			leaked = append(leaked, pid)
		}
	}
	_ = e.State.ReleaseAll()
	for _, pid := range leaked {
		e.t.Errorf("fakessh pid %d is still running at the end of the test", pid)
	}
}
