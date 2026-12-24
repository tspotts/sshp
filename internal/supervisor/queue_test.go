package supervisor

import (
	"math"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/clock"
)

// A Slot that can see a Target's failure must never find the queue still
// open: with --fail-fast the Run is meant to start nothing after it. Run the
// race many times; one Slot finishes a failing Target while another watches
// the status for the failure and then asks for the next Target.
func TestFinishWithFailFastClosesTheQueueInTheSameStepAsTheFailure(t *testing.T) {
	clk := clock.NewFake(time.Unix(0, 0))
	for i := 0; i < 3000; i++ {
		tr := &tracker{total: 2}
		tr.take()
		id := tr.start("a", clk.Now())
		took := make(chan bool)
		go func() {
			for tr.snapshot(clk).Failed == 0 {
			}
			_, ok := tr.take()
			took <- ok
		}()
		tr.finish(id, true, false, true)
		if <-took {
			t.Fatalf("iteration %d: a Slot took another Target after the failure was visible", i)
		}
	}
}

// --retries accepts any non-negative int, so the "of at most M" in the notice
// must not wrap around at the top of the range.
func TestRetryNoticeDoesNotOverflowAtTheLargestRetries(t *testing.T) {
	got := retryNotice(1, math.MaxInt, attemptResult{exitCode: 255, pid: 1})
	if want := "retrying (2/9223372036854775808): ssh exited 255"; got != want {
		t.Errorf("retryNotice = %q, want %q", got, want)
	}
}
