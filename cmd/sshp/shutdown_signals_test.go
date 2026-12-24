package main

import (
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/testutil"
)

// The wiring from OS signals to the supervisor's two calls, with real
// signals sent to the test process. (The whole thing against the built binary
// is in test/e2e.)

func TestSignalFirstShutdownSignalInterruptsAndLaterOnesForce(t *testing.T) {
	// sshp leaves a signal ignored that it inherited ignored (nohup, a
	// background job); the test sends all three and so needs them handled.
	testutil.UnignoreSignals(t, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	interrupted := make(chan os.Signal, 4)
	forced := make(chan struct{}, 4)
	stop := handleShutdownSignals(func(s os.Signal) { interrupted <- s }, func() { forced <- struct{}{} })
	defer stop()

	send := func(sig syscall.Signal) {
		t.Helper()
		if err := syscall.Kill(os.Getpid(), sig); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(testutil.DefaultDeadline):
			t.Fatalf("timed out waiting for %s", what)
		}
	}

	send(syscall.SIGHUP)
	select {
	case got := <-interrupted:
		if got != syscall.SIGHUP {
			t.Errorf("interrupted with %v, want SIGHUP", got)
		}
	case <-time.After(testutil.DefaultDeadline):
		t.Fatal("timed out waiting for the first signal")
	}
	select {
	case <-forced:
		t.Fatal("the first signal forced")
	default:
	}
	send(syscall.SIGTERM)
	wait(forced, "the second signal to force")
	send(syscall.SIGINT)
	wait(forced, "the third signal to force")
	if len(interrupted) != 0 {
		t.Errorf("%d further interrupts", len(interrupted))
	}
}

func TestSignalShutdownSignalsAreSIGINTSIGTERMAndSIGHUP(t *testing.T) {
	testutil.UnignoreSignals(t, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM) // see the test above
	want := map[os.Signal]bool{syscall.SIGINT: true, syscall.SIGTERM: true, syscall.SIGHUP: true}
	for _, s := range shutdownSignals() {
		delete(want, s)
	}
	if len(want) != 0 {
		t.Errorf("missing %v", want)
	}
}
