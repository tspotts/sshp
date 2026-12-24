package output_test

import (
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/output"
)

func TestStatusReportGoesToStderrInOneWrite(t *testing.T) {
	var out, errOut recorder
	p := output.NewPrinter(&out, &errOut, output.Options{})
	err := p.Run(feed(output.Status(output.StatusReport{
		Pending: 3, OK: 5, Failed: 1,
		Active: []output.ActiveTarget{
			{Label: "web1", Attempt: 2, Elapsed: 90*time.Second + 400*time.Millisecond},
			{Label: "web2", Attempt: 1, Elapsed: 4 * time.Second},
		},
	})))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.writes) != 0 {
		t.Errorf("stdout written: %q", out.writes)
	}
	want := "[sshp] status: 3 pending, 2 running, 5 finished ok, 1 failed\n" +
		"[sshp] running web1: attempt 2, 1m30s\n" +
		"[sshp] running web2: attempt 1, 4s\n"
	if len(errOut.writes) != 1 || errOut.writes[0] != want {
		t.Errorf("stderr writes %q, want one write of %q", errOut.writes, want)
	}
}

func TestStatusReportWithNothingRunningIsOneLine(t *testing.T) {
	var out, errOut recorder
	err := output.NewPrinter(&out, &errOut, output.Options{Silent: true}).Run(feed(output.Status(output.StatusReport{OK: 2})))
	if err != nil {
		t.Fatal(err)
	}
	// -s silences child output only; the report is sshp's own.
	if want := "[sshp] status: 0 pending, 0 running, 2 finished ok, 0 failed\n"; len(errOut.writes) != 1 || errOut.writes[0] != want {
		t.Errorf("stderr writes %q, want %q", errOut.writes, want)
	}
}

func TestStatusElapsedFormat(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                                     "0ms",
		250*time.Millisecond + 900_000:        "250ms",
		time.Second:                           "1s",
		59*time.Second + 999*time.Millisecond: "59s",
		time.Minute:                           "1m",
		2*time.Hour + 3*time.Second:           "2h0m3s",
	} {
		var out, errOut recorder
		_ = output.NewPrinter(&out, &errOut, output.Options{}).Run(feed(output.Status(output.StatusReport{
			Active: []output.ActiveTarget{{Label: "h", Attempt: 1, Elapsed: d}},
		})))
		wantLine := "[sshp] running h: attempt 1, " + want + "\n"
		if got := errOut.writes[0]; got[len(got)-len(wantLine):] != wantLine {
			t.Errorf("elapsed %v: got %q, want suffix %q", d, got, wantLine)
		}
	}
}

func TestStatusHeaderIsColouredLikeDebugLines(t *testing.T) {
	var out, errOut recorder
	opts := output.Options{Stderr: output.NewPainter(true)}
	_ = output.NewPrinter(&out, &errOut, opts).Run(feed(output.Status(output.StatusReport{})))
	if want := opts.Stderr.DebugLine("status: 0 pending, 0 running, 0 finished ok, 0 failed"); errOut.writes[0] != want {
		t.Errorf("got %q, want %q", errOut.writes[0], want)
	}
}

func TestStatusReportMentionsSkippedOnlyWhenThereAreSome(t *testing.T) {
	var out, errOut recorder
	err := output.NewPrinter(&out, &errOut, output.Options{}).Run(feed(output.Status(output.StatusReport{OK: 1, Failed: 1, Skipped: 3})))
	if err != nil {
		t.Fatal(err)
	}
	if want := "[sshp] status: 0 pending, 0 running, 1 finished ok, 1 failed, 3 skipped\n"; errOut.writes[0] != want {
		t.Errorf("got %q, want %q", errOut.writes[0], want)
	}
}
