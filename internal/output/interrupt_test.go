package output_test

import (
	"errors"
	"syscall"
	"testing"

	"github.com/tspotts/sshp/internal/output"
	"github.com/tspotts/sshp/internal/testutil"
)

// Shutdown as the printer sees it: the Interrupted Event, join mode's
// partial summary, and write errors reported while the Run is going.

func TestInterruptedNoticeIsOneSshpLineOnStderr(t *testing.T) {
	var out, errOut recorder
	err := output.NewPrinter(&out, &errOut, output.Options{Silent: true}).Run(feed(
		output.Interrupted("SIGINT received, terminating 2 running (signal again to force)")))
	if err != nil {
		t.Fatal(err)
	}
	if want := "[sshp] SIGINT received, terminating 2 running (signal again to force)\n"; len(errOut.writes) != 1 || errOut.writes[0] != want {
		t.Errorf("stderr writes %q, want one write of %q", errOut.writes, want)
	}
	if len(out.writes) != 0 {
		t.Errorf("stdout written: %q", out.writes)
	}
}

func TestInterruptedWithoutTextWritesNothing(t *testing.T) {
	var out, errOut recorder
	_ = output.NewPrinter(&out, &errOut, output.Options{}).Run(feed(output.Interrupted("")))
	if len(out.writes)+len(errOut.writes) != 0 {
		t.Errorf("wrote %q and %q", out.writes, errOut.writes)
	}
}

// interruptedJoin is a join Run over five Targets interrupted with a and c
// finished, b and d in flight and e never started.
func interruptedJoin(t *testing.T, finished []int, opts ...func(*output.Options)) (string, string) {
	t.Helper()
	labels := []string{"a", "b", "c", "d", "e"}
	events := []output.Event{output.Interrupted("")}
	for _, i := range finished {
		events = append(events, output.Start(i, labels[i]), output.Line(labels[i], output.Stdout, "same").ForTarget(i), output.Done(i, labels[i]))
	}
	for _, i := range []int{1, 3} {
		events = append(events, output.Start(i, labels[i]), output.Line(labels[i], output.Stdout, "partial").ForTarget(i))
	}
	events = append(events, output.Skipped([]string{"e"}))
	return joinFeed(t, 1<<20, labels, events, opts...)
}

func TestJoinOnInterruptPrintsFinishedTargetsAndListsTheOthersSeparately(t *testing.T) {
	out, errOut := interruptedJoin(t, []int{0, 2})
	testutil.Golden(t, "join-interrupted.golden", []byte(out))
	// The Skipped listing is unchanged: stderr, after the summary.
	if errOut != "[sshp] skipped 1 target: e\n" {
		t.Errorf("stderr %q", errOut)
	}
}

func TestJoinOnInterruptWithNothingFinished(t *testing.T) {
	out, _ := interruptedJoin(t, nil)
	testutil.Golden(t, "join-interrupted-none-finished.golden", []byte(out))
}

func TestJoinOnInterruptColour(t *testing.T) {
	out, _ := interruptedJoin(t, []int{0, 2}, func(o *output.Options) { o.Stdout = output.NewPainter(true) })
	testutil.Golden(t, "join-interrupted-colour.golden", []byte(out))
}

func TestJoinWithoutInterruptKeepsTheCompleteRunHeader(t *testing.T) {
	out, _ := joinRun(t, 1<<20, []string{"a"}, map[int][]output.Event{0: {so("x")}})
	if want := "finished with 1 unique result\n\nhosts (1/1): a\nx\n\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func TestWriteErrorCallbackFiresOnceWithTheFirstErrorWhileTheRunGoes(t *testing.T) {
	epipe := &recorder{err: syscall.EPIPE}
	var errOut recorder
	var got []error
	p := output.NewPrinter(epipe, &errOut, output.Options{})
	p.OnWriteError = func(err error) { got = append(got, err) }
	err := p.Run(feed(
		output.Line("a", output.Stdout, "1"),
		output.Line("a", output.Stdout, "2"),
		output.Message("a", "diagnostic"),
	))
	if !errors.Is(err, syscall.EPIPE) || len(got) != 1 || !errors.Is(got[0], syscall.EPIPE) {
		t.Errorf("Run returned %v, callback saw %v", err, got)
	}
}

func TestWriteErrorCallbackAlsoSeesAFailureOfTheJoinSummary(t *testing.T) {
	epipe := &recorder{err: syscall.EPIPE}
	var errOut recorder
	var got []error
	opts := output.Options{Join: &output.JoinOptions{Labels: []string{"a"}, MaxOutput: 100}}
	p := output.NewPrinter(epipe, &errOut, opts)
	p.OnWriteError = func(err error) { got = append(got, err) }
	err := p.Run(feed(output.Start(0, "a"), output.Done(0, "a")))
	if !errors.Is(err, syscall.EPIPE) || len(got) != 1 {
		t.Errorf("Run returned %v, callback saw %v", err, got)
	}
}
