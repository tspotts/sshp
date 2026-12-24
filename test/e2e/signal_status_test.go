package e2e

import (
	"bytes"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// syncBuffer is a buffer that can be read while the child is still writing.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestSignalStatusReportOnSIGUSR1(t *testing.T) { checkStatusReportOn(t, syscall.SIGUSR1) }

// checkStatusReportOn sends sig to a real sshp in the middle of a Run and
// checks the report on stderr, untouched stdout, and a Run that carries on.
func checkStatusReportOn(t *testing.T, sig syscall.Signal) {
	t.Helper()
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"a": {{fakessh.Stdout("hello from a"), fakessh.Gate()}},
		"b": {{fakessh.Gate()}},
		"c": {{fakessh.Stdout("hello from c")}},
	})
	var stdout, stderr syncBuffer
	cmd := exec.Command(sshpBin, "-x", env.FakeSSH, "-m", "2", "-f", hostsFile(t, "a", "b", "c"), "run")
	cmd.Env = env.Environ()
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	guardProcessGroup(t, cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	// Both Slots are in use, so sshp is mid-Run and has its handler installed.
	env.WaitStarted("a", "b")
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return strings.Contains(stdout.String(), "[a] hello from a\n") }, "a's output")
	before := stdout.String()

	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool {
		return strings.HasPrefix(stderr.String(), "[sshp] status: 1 pending, 2 running, 0 finished ok, 0 failed\n")
	}, "the status report on stderr")
	report := stderr.String()
	for _, want := range []string{"[sshp] running a: attempt 1, ", "[sshp] running b: attempt 1, "} {
		if !strings.Contains(report, want) {
			t.Errorf("report %q lacks %q", report, want)
		}
	}
	if strings.Contains(report, "pid") {
		t.Errorf("report %q mentions pids", report)
	}
	if got := stdout.String(); got != before {
		t.Errorf("stdout changed by the status request: %q, was %q", got, before)
	}

	// The Run goes on normally: c still runs once a Slot frees, and exits 0.
	env.Release("a", "b")
	err := <-done
	if err != nil {
		t.Fatalf("sshp: %v, stderr %q", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "[c] hello from c\n") {
		t.Errorf("stdout %q", stdout.String())
	}
}
