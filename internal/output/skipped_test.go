package output_test

import (
	"testing"

	"github.com/tspotts/sshp/internal/output"
)

// The Skipped listing: one stderr line naming the Targets that never started.

func TestSkippedListingIsOneStderrLineInEveryOutputMode(t *testing.T) {
	for name, opts := range map[string]output.Options{
		"line":      {},
		"group":     {Group: true},
		"anonymous": {Anonymous: true},
		"silent":    {Silent: true},
	} {
		var out, errOut recorder
		err := output.NewPrinter(&out, &errOut, opts).Run(feed(output.Skipped([]string{"web3", "web4", "web5"})))
		if err != nil {
			t.Fatal(err)
		}
		if want := "[sshp] skipped 3 targets: web3, web4, web5\n"; len(errOut.writes) != 1 || errOut.writes[0] != want {
			t.Errorf("%s: stderr writes %q, want one write of %q", name, errOut.writes, want)
		}
		if len(out.writes) != 0 {
			t.Errorf("%s: stdout written: %q", name, out.writes)
		}
	}
}

func TestSkippedListingSaysTargetForOne(t *testing.T) {
	var out, errOut recorder
	_ = output.NewPrinter(&out, &errOut, output.Options{}).Run(feed(output.Skipped([]string{"web9"})))
	if want := "[sshp] skipped 1 target: web9\n"; errOut.writes[0] != want {
		t.Errorf("got %q, want %q", errOut.writes[0], want)
	}
}

func TestSkippedListingIsColouredLikeDebugLines(t *testing.T) {
	var out, errOut recorder
	opts := output.Options{Stderr: output.NewPainter(true)}
	_ = output.NewPrinter(&out, &errOut, opts).Run(feed(output.Skipped([]string{"a", "b"})))
	p := opts.Stderr
	want := p.DebugLine("skipped " + p.Paint(output.ColorMagenta, "2") + " targets: " + p.Paint(output.ColorCyan, "a") + ", " + p.Paint(output.ColorCyan, "b"))
	if errOut.writes[0] != want {
		t.Errorf("got %q, want %q", errOut.writes[0], want)
	}
	if want == "[sshp] skipped 2 targets: a, b\n" {
		t.Error("the test's expectation is not coloured")
	}
}

func TestJoinSummaryLeavesOutSkippedTargetsAndTheListingFollowsIt(t *testing.T) {
	labels := []string{"a", "b", "c", "d"}
	var out, errOut recorder
	opts := output.Options{Join: &output.JoinOptions{Labels: labels, MaxOutput: 1 << 20}}
	err := output.NewPrinter(&out, &errOut, opts).Run(feed(
		output.Start(0, "a"), output.Line("a", output.Stdout, "x").ForTarget(0), output.Done(0, "a"),
		output.Start(1, "b"), output.Line("b", output.Stdout, "x").ForTarget(1), output.Done(1, "b"),
		// The listing arrives before the Run ends, as the supervisor sends it;
		// c and d never started.
		output.Skipped([]string{"c", "d"}),
		output.Message("b", "a diagnostic"),
	))
	if err != nil {
		t.Fatal(err)
	}
	// c and d are not a group of "- no output -": they did not run.
	if want := "finished with 1 unique result\n\nhosts (2/4): a b\nx\n\n"; len(out.writes) != 1 || out.writes[0] != want {
		t.Errorf("stdout writes %q, want one write of %q", out.writes, want)
	}
	// stderr is a separate stream; within it the listing is last, after
	// everything that arrived while the Run was in progress.
	if got := errOut.writes; len(got) != 2 || got[0] != "[b] a diagnostic\n" || got[1] != "[sshp] skipped 2 targets: c, d\n" {
		t.Errorf("stderr writes %q", got)
	}
}

func TestJoinListingIsWrittenAfterTheSummaryEvenOnOneTerminal(t *testing.T) {
	var both recorder // stdout and stderr are the same terminal
	opts := output.Options{Join: &output.JoinOptions{Labels: []string{"a", "b"}, MaxOutput: 1 << 20}}
	err := output.NewPrinter(&both, &both, opts).Run(feed(
		output.Start(0, "a"), output.Done(0, "a"),
		output.Skipped([]string{"b"}),
	))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"finished with 1 unique result\n\nhosts (1/2): a\n- no output -\n\n", "[sshp] skipped 1 target: b\n"}
	if len(both.writes) != 2 || both.writes[0] != want[0] || both.writes[1] != want[1] {
		t.Errorf("writes %q, want %q", both.writes, want)
	}
}
