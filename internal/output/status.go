package output

import (
	"strconv"
	"strings"
	"time"
)

// StatusReport is a snapshot of a Run for the status report that SIGUSR1 (and
// SIGINFO on macOS) asks for. The supervisor builds it; Status wraps it in an
// Event and the printer writes it to stderr.
type StatusReport struct {
	// Pending Targets have not started. OK and Failed are the Targets that
	// have finished.
	Pending, OK, Failed int
	// Skipped Targets will never start (the queue is closed); the report
	// says so only when there are some.
	Skipped int
	// Interrupted Targets were terminated by a shutdown; they are neither
	// finished ok nor failed. The report says so only when there are some.
	Interrupted int
	// Active are the running Targets (those holding a Slot), in the order
	// they started.
	Active []ActiveTarget
}

// ActiveTarget is one running Target in a StatusReport. There is deliberately
// no pid: the report is for people, and pids are in -d output.
type ActiveTarget struct {
	Label   string
	Attempt int
	// Elapsed is the time since the Target took its Slot, on the injected
	// clock. It includes retry delays, as the -e elapsed time does.
	Elapsed time.Duration
}

// Status is an Event for a status report. It is always shown, whatever -s,
// -d and -e say: someone asked for it.
func Status(r StatusReport) Event { return Event{Kind: KindStatus, Report: r} }

// render is the report as it is written to stderr, in a single Write so it is
// never split by anything else:
//
//	[sshp] status: 3 pending, 2 running, 5 finished ok, 1 failed
//	[sshp] running web1: attempt 2, 1m30s
//	[sshp] running web2: attempt 1, 4s
//
// The header is the -d one, so it is coloured, or not, the same way.
func (r StatusReport) render(paint Painter) string {
	var b strings.Builder
	b.WriteString(paint.DebugLine("status: " + strconv.Itoa(r.Pending) + " pending, " +
		strconv.Itoa(len(r.Active)) + " running, " + strconv.Itoa(r.OK) + " finished ok, " +
		strconv.Itoa(r.Failed) + " failed" + r.skippedText() + r.interruptedText()))
	for _, a := range r.Active {
		b.WriteString(paint.DebugLine("running " + a.Label + ": attempt " + strconv.Itoa(a.Attempt) + ", " + elapsed(a.Elapsed)))
	}
	return b.String()
}

func (r StatusReport) skippedText() string {
	if r.Skipped == 0 {
		return ""
	}
	return ", " + strconv.Itoa(r.Skipped) + " skipped"
}

func (r StatusReport) interruptedText() string {
	if r.Interrupted == 0 {
		return ""
	}
	return ", " + strconv.Itoa(r.Interrupted) + " interrupted"
}

// elapsed shows d to the precision a person watching a Run wants: whole
// milliseconds below a second ("250ms"), whole seconds above, with trailing
// zero units dropped ("1m", "2h0m3s").
func elapsed(d time.Duration) string {
	if d < time.Second {
		return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
	}
	s := d.Truncate(time.Second).String()
	if strings.HasSuffix(s, "m0s") {
		s = s[:len(s)-2]
	}
	if strings.HasSuffix(s, "h0m") {
		s = s[:len(s)-2]
	}
	return s
}
