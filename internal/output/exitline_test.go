package output_test

import (
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/output"
	"github.com/tspotts/sshp/internal/testutil"
)

func exited(label string, pid, code int, elapsed time.Duration, attempts int) output.Event {
	return output.Exit(label, pid, code, elapsed, attempts)
}

func TestExitLineIsOnlyShownWithExitCodes(t *testing.T) {
	stdout, stderr := run(t, output.Options{}, exited("h", 42, 0, 5*time.Millisecond, 1))
	if stdout != "" || stderr != "" {
		t.Errorf("stdout %q stderr %q", stdout, stderr)
	}
}

func TestExitLineFormat(t *testing.T) {
	// Upstream's -e line, uncoloured: "[label] exited: N (T ms)", on stdout.
	stdout, stderr := run(t, output.Options{ExitCodes: true},
		exited("web1", 10, 0, 1234*time.Millisecond, 1),
		exited("web2", 11, 255, 7*time.Millisecond+900*time.Microsecond, 1),
	)
	if want := "[web1] exited: 0 (1234 ms)\n[web2] exited: 255 (7 ms)\n"; stdout != want || stderr != "" {
		t.Errorf("stdout %q stderr %q", stdout, stderr)
	}
}

func TestExitLineShowsAttemptCountOnlyAfterRetries(t *testing.T) {
	stdout, _ := run(t, output.Options{ExitCodes: true},
		exited("a", 1, 0, time.Second, 1),
		exited("b", 2, 255, time.Second, 3),
	)
	if want := "[a] exited: 0 (1000 ms)\n[b] exited: 255 (1000 ms, 3 attempts)\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
}

func TestExitLineKeepsLabelUnderAnonymousAndSilent(t *testing.T) {
	stdout, _ := run(t, output.Options{ExitCodes: true, Anonymous: true, Silent: true},
		output.Line("h", output.Stdout, "hidden"),
		exited("h", 1, 3, time.Millisecond, 1),
	)
	if want := "[h] exited: 3 (1 ms)\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
}

func TestExitLineColoursGolden(t *testing.T) {
	// Upstream: host cyan, status green when 0 and red otherwise, ms magenta.
	opts := output.Options{ExitCodes: true, Stdout: output.NewPainter(true)}
	stdout, _ := run(t, opts,
		exited("ok", 1, 0, 12*time.Millisecond, 1),
		exited("bad", 2, 1, 340*time.Millisecond, 1),
		exited("flaky", 3, 255, 2*time.Second, 3),
	)
	testutil.Golden(t, "exit-lines-colour.golden", []byte(stdout))
}

func TestDebugExitLineGoesToStderrInDebugForm(t *testing.T) {
	// Upstream's -d form: "[sshp] <pid> <host> exited: N (T ms)", moved to
	// stderr. With -e as well both print: they go to different streams, so
	// neither hides the other (upstream's -d replaced the -e line).
	stdout, stderr := run(t, output.Options{Debug: true, ExitCodes: true}, exited("h", 4321, 2, 15*time.Millisecond, 1))
	if want := "[h] exited: 2 (15 ms)\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
	if want := "[sshp] 4321 h exited: 2 (15 ms)\n"; stderr != want {
		t.Errorf("stderr %q, want %q", stderr, want)
	}
	stdout, stderr = run(t, output.Options{Debug: true}, exited("h", 4321, 2, 15*time.Millisecond, 1))
	if stdout != "" || stderr != "[sshp] 4321 h exited: 2 (15 ms)\n" {
		t.Errorf("-d alone: stdout %q stderr %q", stdout, stderr)
	}
}

func TestDebugEventsOnlyShowWithDebug(t *testing.T) {
	ev := output.Debug("4321 h spawned")
	if stdout, stderr := run(t, output.Options{}, ev); stdout != "" || stderr != "" {
		t.Errorf("without -d: stdout %q stderr %q", stdout, stderr)
	}
	stdout, stderr := run(t, output.Options{Debug: true}, ev)
	if stdout != "" || stderr != "[sshp] 4321 h spawned\n" {
		t.Errorf("stdout %q stderr %q", stdout, stderr)
	}
}

func TestDebugLinesGolden(t *testing.T) {
	opts := output.Options{Debug: true, ExitCodes: true, Stdout: output.NewPainter(true), Stderr: output.NewPainter(true)}
	_, stderr := run(t, opts,
		output.Debug("4321 h spawned"),
		exited("h", 4321, 0, 15*time.Millisecond, 1),
	)
	testutil.Golden(t, "debug-lines-colour.golden", []byte(stderr))
}

func TestDebugLineHelperMatchesTheRenderer(t *testing.T) {
	// main writes the startup lines with the same helper the printer uses.
	_, stderr := run(t, output.Options{Debug: true}, output.Debug("mode: line"))
	if got := output.NewPainter(false).DebugLine("mode: line"); got != stderr {
		t.Errorf("helper %q, printer %q", got, stderr)
	}
}
