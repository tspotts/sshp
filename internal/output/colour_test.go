package output_test

import (
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/output"
)

// run feeds events through a Printer and returns what reached stdout and
// stderr.
func run(t *testing.T, opts output.Options, events ...output.Event) (stdout, stderr string) {
	t.Helper()
	var out, errOut recorder
	if err := output.NewPrinter(&out, &errOut, opts).Run(feed(events...)); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out.writes, ""), strings.Join(errOut.writes, "")
}

func TestColourWrapsPrefixAndLine(t *testing.T) {
	// Upstream's bytes: cyan label inside the brackets, then the line and its
	// newline in the stream colour (stdout green, stderr red), then reset.
	opts := output.Options{Stdout: output.NewPainter(true), Stderr: output.NewPainter(true)}
	stdout, stderr := run(t, opts,
		output.Line("h", output.Stdout, "hello"),
		output.Line("h", output.Stderr, "oops"),
	)
	if want := "[\x1b[0;36mh\x1b[0m] \x1b[0;32mhello\n\x1b[0m"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
	if want := "[\x1b[0;36mh\x1b[0m] \x1b[0;31moops\n\x1b[0m"; stderr != want {
		t.Errorf("stderr %q, want %q", stderr, want)
	}
}

func TestColourIsPerStream(t *testing.T) {
	// stdout may be a terminal while stderr is a file, or the reverse.
	opts := output.Options{Stdout: output.NewPainter(true)}
	stdout, stderr := run(t, opts,
		output.Line("h", output.Stdout, "a"),
		output.Line("h", output.Stderr, "b"),
	)
	if !strings.Contains(stdout, "\x1b[") || strings.Contains(stderr, "\x1b[") {
		t.Errorf("stdout %q stderr %q", stdout, stderr)
	}
}

func TestChildEscapeSequencesPassThroughUntouched(t *testing.T) {
	stdout, _ := run(t, output.Options{}, output.Line("h", output.Stdout, "\x1b[1mbold\x1b[0m"))
	if want := "[h] \x1b[1mbold\x1b[0m\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
}

func TestAnonymousHidesThePrefixOfChildOutputOnly(t *testing.T) {
	// A diagnostic about a Target stays labelled: without its Label it would
	// not say which Target it is about.
	stdout, stderr := run(t, output.Options{Anonymous: true},
		output.Line("h", output.Stdout, "hello"),
		output.Line("h", output.Stderr, "oops"),
		output.Message("h", "failed to start ssh"),
	)
	if stdout != "hello\n" || stderr != "oops\n[h] failed to start ssh\n" {
		t.Errorf("stdout %q stderr %q", stdout, stderr)
	}
}

func TestSilentDiscardsChildOutputButNotDiagnostics(t *testing.T) {
	stdout, stderr := run(t, output.Options{Silent: true},
		output.Line("h", output.Stdout, "hello"),
		output.Line("h", output.Stderr, "oops"),
		output.Message("h", "failed to start ssh"),
	)
	if stdout != "" || stderr != "[h] failed to start ssh\n" {
		t.Errorf("stdout %q stderr %q", stdout, stderr)
	}
}
