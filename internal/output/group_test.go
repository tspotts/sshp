package output_test

import (
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/output"
	"github.com/tspotts/sshp/internal/testutil"
)

func TestGroupModePrintsHeaderOnEachChangeOfTarget(t *testing.T) {
	// Upstream test_17: interleaved Targets repeat their headers.
	stdout, stderr := run(t, output.Options{Group: true},
		output.Line("h1", output.Stdout, "a"),
		output.Line("h1", output.Stdout, "b"),
		output.Line("h2", output.Stdout, "c"),
		output.Line("h1", output.Stdout, "d"),
		output.Line("h2", output.Stdout, "e"),
	)
	if want := "[h1]\na\nb\n[h2]\nc\n[h1]\nd\n[h2]\ne\n"; stdout != want || stderr != "" {
		t.Errorf("stdout %q stderr %q, want %q", stdout, stderr, want)
	}
}

func TestGroupModeHeadersTellTargetsWithTheSameLabelApart(t *testing.T) {
	// Duplicate entries and -t can give two Targets one Label.
	a, b := output.Line("h", output.Stdout, "a"), output.Line("h", output.Stdout, "b")
	a.Target, b.Target = 0, 1
	stdout, _ := run(t, output.Options{Group: true}, a, b)
	if want := "[h]\na\n[h]\nb\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
}

func TestGroupModeAnonymousPrintsNoHeaders(t *testing.T) {
	stdout, _ := run(t, output.Options{Group: true, Anonymous: true},
		output.Line("h1", output.Stdout, "a"),
		output.Line("h2", output.Stdout, "b"),
	)
	if want := "a\nb\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
}

func TestGroupModeSilentPrintsNoHeadersEither(t *testing.T) {
	stdout, stderr := run(t, output.Options{Group: true, Silent: true},
		output.Line("h1", output.Stdout, "a"),
		output.Line("h2", output.Stderr, "b"),
	)
	if stdout != "" || stderr != "" {
		t.Errorf("stdout %q stderr %q", stdout, stderr)
	}
}

func TestGroupModeStreamsKeepTheirOwnHeaders(t *testing.T) {
	// Child stderr goes to sshp's stderr, so each stream needs its own
	// header for its output to make sense once redirected on its own.
	stdout, stderr := run(t, output.Options{Group: true},
		output.Line("h1", output.Stdout, "out1"),
		output.Line("h1", output.Stderr, "err1"),
		output.Line("h1", output.Stdout, "out2"),
		output.Line("h1", output.Stderr, "err2"),
		output.Line("h2", output.Stderr, "err3"),
	)
	if want := "[h1]\nout1\nout2\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
	if want := "[h1]\nerr1\nerr2\n[h2]\nerr3\n"; stderr != want {
		t.Errorf("stderr %q, want %q", stderr, want)
	}
}

func TestGroupModeMergedStreamsHeadATargetThatFollowsAnotherOnEitherStream(t *testing.T) {
	// With 2>&1 (or on a terminal) the streams are one listing in the order
	// the lines were produced: A on stdout, B on stderr, A on stdout again
	// would put A's second line under B's header. So A is headed again, and
	// stdout, redirected alone, may repeat a header but never lacks one.
	stdout, stderr := run(t, output.Options{Group: true},
		output.Line("A", output.Stdout, "a1"),
		output.Line("B", output.Stderr, "b1"),
		output.Line("A", output.Stdout, "a2"),
		output.Line("A", output.Stdout, "a3"),
	)
	if want := "[A]\na1\n[A]\na2\na3\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
	if want := "[B]\nb1\n"; stderr != want {
		t.Errorf("stderr %q, want %q", stderr, want)
	}
}

func TestGroupModeOtherEventsDoNotChangeTheProducer(t *testing.T) {
	// Messages and -e lines carry their own Label; they are not output of
	// the Target and neither start nor end a group.
	stdout, stderr := run(t, output.Options{Group: true, ExitCodes: true},
		output.Line("h1", output.Stdout, "a"),
		output.Message("h2", "ssh failed"),
		output.Exit("h2", 7, 255, time.Millisecond, 1),
		output.Line("h1", output.Stdout, "b"),
	)
	if want := "[h1]\na\n[h2] exited: 255 (1 ms)\nb\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
	if want := "[h2] ssh failed\n"; stderr != want {
		t.Errorf("stderr %q, want %q", stderr, want)
	}
}

func TestGroupModeHeaderAndLineAreOneWrite(t *testing.T) {
	var out, errOut recorder
	err := output.NewPrinter(&out, &errOut, output.Options{Group: true}).Run(feed(
		output.Line("a", output.Stdout, "1"),
		output.Line("a", output.Stdout, "2"),
	))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.writes) != 2 || out.writes[0] != "[a]\n1\n" || out.writes[1] != "2\n" {
		t.Errorf("writes %q", out.writes)
	}
}

func TestGroupModeKeepsCarriageReturnsAndEmptyLines(t *testing.T) {
	stdout, _ := run(t, output.Options{Group: true},
		output.Line("h", output.Stdout, "caf\u00e9\r"),
		output.Line("h", output.Stdout, ""),
	)
	if want := "[h]\ncaf\u00e9\r\n\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
}

func TestGroupModeColourGolden(t *testing.T) {
	// Header: cyan label inside plain brackets, as everywhere else. Lines:
	// stream colour around text and newline, as in line mode.
	opts := output.Options{Group: true, ExitCodes: true, Stdout: output.NewPainter(true), Stderr: output.NewPainter(true)}
	stdout, stderr := run(t, opts,
		output.Line("web1", output.Stdout, "up 1 day"),
		output.Line("web1", output.Stderr, "warning: disk"),
		output.Line("web2", output.Stdout, "up 2 days"),
		output.Exit("web2", 9, 3, 5*time.Millisecond, 1),
		output.Line("web1", output.Stdout, "bye"),
	)
	testutil.Golden(t, "group-colour.stdout.golden", []byte(stdout))
	testutil.Golden(t, "group-colour.stderr.golden", []byte(stderr))
}
