package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/cli"
)

func runSSHP(stdin string, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, strings.NewReader(stdin), &out, &errOut, func(string) string { return "" })
	return code, out.String(), errOut.String()
}

func TestHelpPrintsUsageAndExitsZero(t *testing.T) {
	// -h wins even alongside invalid arguments.
	code, out, errOut := runSSHP("", "-Z", "-c", "bogus", "-h")
	if code != 0 || out != cli.Usage || errOut != "" {
		t.Errorf("code=%d stdout-is-usage=%v stderr=%q", code, out == cli.Usage, errOut)
	}
}

func TestVersion(t *testing.T) {
	code, out, errOut := runSSHP("", "-v")
	if code != 0 || out != "dev\n" || errOut != "" {
		t.Errorf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
}

func TestUsageErrorExitsTwoWithMessageOnStderr(t *testing.T) {
	for _, tc := range []struct {
		stdin string
		args  []string
		want  string
	}{
		{"h\n", []string{"-Z", "cmd"}, "-Z"},
		{"h\n", nil, "no command"},
		{"", []string{"cmd"}, "no hosts"},
		{"-bad\n", []string{"cmd"}, "line 1"},
	} {
		code, out, errOut := runSSHP(tc.stdin, tc.args...)
		if code != 2 || out != "" {
			t.Errorf("%q: code=%d stdout=%q", tc.args, code, out)
		}
		if !strings.HasPrefix(errOut, "sshp: ") || !strings.Contains(errOut, tc.want) {
			t.Errorf("%q: stderr=%q, want sshp: prefix and %q", tc.args, errOut, tc.want)
		}
	}
}

func TestDryRunPrintsMarkerAndRunsNothing(t *testing.T) {
	// The program does not exist: a dry run never looks for it.
	code, out, errOut := runSSHP("h1\n", "-n", "-x", "/no/such/ssh", "uname")
	if code != 0 || out != "(dry run)\n" || errOut != "" {
		t.Errorf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
}

func TestMissingSSHExitsThreeBeforeAnyOutput(t *testing.T) {
	code, out, errOut := runSSHP("h1\n", "-x", "/no/such/ssh", "uname")
	if code != 3 || out != "" {
		t.Errorf("code=%d stdout=%q", code, out)
	}
	if !strings.HasPrefix(errOut, "sshp: ") || !strings.Contains(errOut, "/no/such/ssh") {
		t.Errorf("stderr=%q", errOut)
	}
}
