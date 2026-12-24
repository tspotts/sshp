package supervisor

import "github.com/tspotts/sshp/internal/output"

// --fail-fast and Skipped Targets.
//
// Fail-fast closes the queue (closeQueue) once a Target has failed for good,
// in the same step that records the failure (tracker.finish), so no Slot can
// take another Target after the failure is visible:
// no new Target is handed to a Slot, every Target already running or
// between retries carries on to its end, and the Run exits 1 because of the
// failure that closed the queue. Fail-fast never calls halt: halt cancels
// retry delays and belongs to shutdown (shutdown.go), which also closes the queue.
//
// Unspecified choices made here:
//
//   - A Target's result is that of its final Attempt, so fail-fast fires only
//     when the Target has no Attempt left: a non-retryable failure, a timeout
//     (never retried) or the last allowed retry failing. A Target that failed
//     an Attempt and is waiting to retry has not failed yet; the other Slots
//     keep starting Targets meanwhile.
//   - Every kind of failure counts: a non-zero exit, death by signal, a
//     timeout and a failure to start.
//   - A Skipped Target is one that was never started. Its TargetResult is
//     the zero value (Started false), it is not in Result.Failed, and it does
//     not change the exit status.
//   - The Skipped listing is one output.Skipped Event, sent at the end of the
//     Run for whichever Targets never started, whatever closed the queue, so
//     shutdown gets the same listing for free by closing the queue with
//     closeQueue. It is not sent when every Target started.
//     See output.Skipped for what it looks like.

// closeQueue stops handing out Targets. It is safe to call more than once and
// from any goroutine.
func (s *Supervisor) closeQueue() { s.track.closeQueue() }

// reportSkipped sends the Skipped listing for the Targets of results that
// never started. Call it once every Slot has finished.
func (s *Supervisor) reportSkipped(results []TargetResult, events chan<- output.Event) {
	var labels []string
	for i, r := range results {
		if !r.Started {
			labels = append(labels, s.opts.Targets[i].Label)
		}
	}
	if len(labels) > 0 {
		s.put(events, output.Skipped(labels))
	}
}
