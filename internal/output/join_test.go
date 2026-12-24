package output_test

import (
	"bytes"
	"strings"
	"sync"
	"testing"

	"github.com/tspotts/sshp/internal/output"
	"github.com/tspotts/sshp/internal/testutil"
)

// joinRun renders a join-mode Run over labels with the events built by lines
// and returns stdout and stderr. Every Target is started, given its lines
// and finished, in input order.
func joinRun(t *testing.T, maxOutput int, labels []string, lines map[int][]output.Event, opts ...func(*output.Options)) (string, string) {
	t.Helper()
	var events []output.Event
	for i, l := range labels {
		events = append(events, output.Start(i, l))
		for _, e := range lines[i] {
			events = append(events, e.ForTarget(i))
		}
		events = append(events, output.Done(i, l))
	}
	return joinFeed(t, maxOutput, labels, events, opts...)
}

func joinFeed(t *testing.T, maxOutput int, labels []string, events []output.Event, opts ...func(*output.Options)) (string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	o := output.Options{Join: &output.JoinOptions{Labels: labels, MaxOutput: maxOutput}}
	for _, f := range opts {
		f(&o)
	}
	if err := output.NewPrinter(&out, &errOut, o).Run(feed(events...)); err != nil {
		t.Fatal(err)
	}
	return out.String(), errOut.String()
}

func so(text string) output.Event { return output.Line("", output.Stdout, text) }
func se(text string) output.Event { return output.Line("", output.Stderr, text) }

func TestJoinSummaryGolden(t *testing.T) {
	got, errOut := joinRun(t, 1<<20, []string{"host-1", "host-2", "host-3", "host-4"}, map[int][]output.Event{
		0: {so("shared output")},
		1: {so("different"), so("output")},
		2: {so("shared output")},
		// host-4 prints nothing.
	})
	if errOut != "" {
		t.Errorf("stderr %q", errOut)
	}
	testutil.Golden(t, "join-summary.golden", []byte(got))
}

func TestJoinSummaryColourGolden(t *testing.T) {
	got, _ := joinRun(t, 1<<20, []string{"a", "b"}, map[int][]output.Event{0: {so("x")}},
		func(o *output.Options) { o.Stdout = output.NewPainter(true) })
	testutil.Golden(t, "join-summary-colour.golden", []byte(got))
}

// lockedBuffer is a bytes.Buffer that can be read while the printer writes.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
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

func TestJoinPrintsNothingUntilAllTargetsFinish(t *testing.T) {
	var out, errOut lockedBuffer
	ch := make(chan output.Event, 8)
	p := output.NewPrinter(&out, &errOut, output.Options{Join: &output.JoinOptions{Labels: []string{"a", "b"}, MaxOutput: 100}})
	done := make(chan error, 1)
	go func() { done <- p.Run(ch) }()
	ch <- output.Start(0, "a")
	ch <- output.Line("a", output.Stdout, "hi").ForTarget(0)
	ch <- output.Done(0, "a")
	// The printer handles events in order, so once this diagnostic is out
	// the three above have been handled too.
	ch <- output.Message("a", "note")
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return strings.Contains(errOut.String(), "note") }, "the diagnostic")
	if out.String() != "" {
		t.Fatalf("stdout before the Run finished: %q", out.String())
	}
	ch <- output.Start(1, "b")
	ch <- output.Done(1, "b")
	close(ch)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "finished with 2 unique results\n") {
		t.Errorf("stdout %q", out.String())
	}
}

func TestJoinPluralisesResult(t *testing.T) {
	one, _ := joinRun(t, 100, []string{"a", "b"}, map[int][]output.Event{0: {so("x")}, 1: {so("x")}})
	if !strings.HasPrefix(one, "finished with 1 unique result\n") {
		t.Errorf("one: %q", one)
	}
	two, _ := joinRun(t, 100, []string{"a", "b"}, map[int][]output.Event{0: {so("x")}, 1: {so("y")}})
	if !strings.HasPrefix(two, "finished with 2 unique results\n") {
		t.Errorf("two: %q", two)
	}
}

func TestJoinMergesStreamsInArrivalOrder(t *testing.T) {
	// stdout and stderr are one stream in join mode: the same lines in the
	// same order group together whichever stream carried them, and the
	// order is part of the output.
	got, errOut := joinRun(t, 100, []string{"a", "b", "c"}, map[int][]output.Event{
		0: {so("one"), se("two")},
		1: {se("one"), so("two")},
		2: {so("two"), so("one")},
	})
	want := "finished with 2 unique results\n\n" +
		"hosts (2/3): a b\none\ntwo\n\n" +
		"hosts (1/3): c\ntwo\none\n\n"
	if got != want || errOut != "" {
		t.Errorf("stdout %q\nwant %q\nstderr %q", got, want, errOut)
	}
}

func TestJoinKeepsDuplicateLabelsApart(t *testing.T) {
	// Duplicate Targets run twice and can share a Label; each is its own Target.
	got, _ := joinRun(t, 100, []string{"a", "a"}, map[int][]output.Event{0: {so("x")}, 1: {so("y")}})
	want := "finished with 2 unique results\n\nhosts (1/2): a\nx\n\nhosts (1/2): a\ny\n\n"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestJoinGroupsOrderedByFirstAppearance(t *testing.T) {
	got, _ := joinRun(t, 100, []string{"a", "b", "c", "d"}, map[int][]output.Event{
		0: {so("x")}, 1: {so("y")}, 2: {so("x")}, 3: {so("y")},
	})
	want := "finished with 2 unique results\n\nhosts (2/4): a c\nx\n\nhosts (2/4): b d\ny\n\n"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestJoinOutputCap(t *testing.T) {
	// The cap counts bytes of the merged stream including each line's
	// newline. "abcd\n" is 5 bytes.
	cases := []struct {
		name string
		cap  int
		want string // the group body
	}{
		{"under the cap", 6, "abcd\n"},
		{"exactly at the cap", 5, "abcd\n"},
		{"one byte over the cap", 4, "abcd\n[truncated]\n"},
		{"far over the cap", 2, "ab\n[truncated]\n"},
	}
	for _, c := range cases {
		got, _ := joinRun(t, c.cap, []string{"a"}, map[int][]output.Event{0: {so("abcd")}})
		want := "finished with 1 unique result\n\nhosts (1/1): a\n" + c.want + "\n"
		if got != want {
			t.Errorf("%s: got %q want %q", c.name, got, want)
		}
	}
}

func TestJoinTruncationNeverSplitsARune(t *testing.T) {
	// "é" is two bytes; a cap of 3 would cut the second "é" in half.
	got, _ := joinRun(t, 3, []string{"a"}, map[int][]output.Event{0: {so("éé")}})
	want := "finished with 1 unique result\n\nhosts (1/1): a\né\n[truncated]\n\n"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestJoinGroupsByTheFullStreamNotTheCappedBuffer(t *testing.T) {
	// The first 4 bytes agree; only what comes after the cap differs.
	got, _ := joinRun(t, 4, []string{"a", "b", "c"}, map[int][]output.Event{
		0: {so("same"), so("tail one")},
		1: {so("same"), so("tail two")},
		2: {so("same"), so("tail one")},
	})
	want := "finished with 2 unique results\n\n" +
		"hosts (2/3): a c\nsame\n[truncated]\n\n" +
		"hosts (1/3): b\nsame\n[truncated]\n\n"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestJoinCompletesAnUnterminatedFinalLine(t *testing.T) {
	// The supervisor delivers lines without their newline, so "x" and "x\n"
	// are the same output.
	got, _ := joinRun(t, 100, []string{"a", "b"}, map[int][]output.Event{
		0: {so("x")}, 1: {so("x"), so("")},
	})
	if !strings.HasPrefix(got, "finished with 2 unique results") {
		t.Errorf("a trailing blank line is output: %q", got)
	}
}

func TestJoinSendsDiagnosticsToStderrImmediately(t *testing.T) {
	got, errOut := joinRun(t, 100, []string{"a"}, map[int][]output.Event{0: {output.Message("a", "failed to start ssh: boom")}})
	if errOut != "[a] failed to start ssh: boom\n" {
		t.Errorf("stderr %q", errOut)
	}
	if !strings.Contains(got, "- no output -") {
		t.Errorf("stdout %q", got)
	}
}

func TestJoinStillShowsExitLinesWhenAsked(t *testing.T) {
	got, _ := joinRun(t, 100, []string{"a"}, map[int][]output.Event{0: {output.Exit("a", 1, 0, 0, 1)}},
		func(o *output.Options) { o.ExitCodes = true })
	if !strings.HasPrefix(got, "[a] exited: 0 (0 ms)\nfinished with") {
		t.Errorf("stdout %q", got)
	}
}

func TestAttemptStartIsInvisibleOutsideJoinMode(t *testing.T) {
	for _, group := range []bool{false, true} {
		var out, errOut strings.Builder
		events := []output.Event{
			output.Start(0, "a"),
			output.Line("a", output.Stdout, "one").ForTarget(0),
			output.AttemptStart(0, "a", 2),
			output.Line("a", output.Stdout, "two").ForTarget(0),
			output.Done(0, "a"),
		}
		if err := output.NewPrinter(&out, &errOut, output.Options{Group: group}).Run(feed(events...)); err != nil {
			t.Fatal(err)
		}
		want := "[a] one\n[a] two\n"
		if group {
			want = "[a]\none\ntwo\n"
		}
		if out.String() != want || errOut.String() != "" {
			t.Errorf("group=%v: stdout %q stderr %q, want %q and nothing", group, out.String(), errOut.String(), want)
		}
	}
}

func TestJoinPiecesOfALineAreTheSameStreamAsTheWholeLine(t *testing.T) {
	// A line sent in Partial pieces and completed by a final one groups with
	// the same line sent whole, and the pieces add no newline of their own.
	piece := func(text string) output.Event { e := output.Line("x", output.Stdout, text); e.Partial = true; return e }
	whole := output.Line("x", output.Stdout, "abcdef")
	stdout, _ := joinRun(t, 100, []string{"a", "b"}, map[int][]output.Event{
		0: {piece("abc"), piece("de"), output.Line("x", output.Stdout, "f")},
		1: {whole},
	})
	if want := "hosts (2/2): a b\nabcdef\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout %q lacks one group %q", stdout, want)
	}
}

func TestJoinPiecesCountAgainstTheCap(t *testing.T) {
	piece := func(text string) output.Event { e := output.Line("x", output.Stdout, text); e.Partial = true; return e }
	stdout, _ := joinRun(t, 4, []string{"a"}, map[int][]output.Event{
		0: {piece("abc"), piece("def"), output.Line("x", output.Stdout, "")},
	})
	if !strings.Contains(stdout, "abcd\n[truncated]") {
		t.Errorf("stdout %q, want the first 4 bytes and the marker", stdout)
	}
}
