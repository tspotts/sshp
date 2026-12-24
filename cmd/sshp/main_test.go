package main

import (
	"bytes"
	"regexp"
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

// runEnv is runSSHP with an environment.
func runEnv(env map[string]string, stdin string, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, strings.NewReader(stdin), &out, &errOut, func(k string) string { return env[k] })
	return code, out.String(), errOut.String()
}

var (
	pidRe = regexp.MustCompile(`pid: \d+`)
	msRe  = regexp.MustCompile(`\(\d+ ms\)`)
)

func TestDebugPrintsTheStartupSummaryToStderrAroundADryRun(t *testing.T) {
	code, out, errOut := runSSHP("h1\nuser@h2.example.com\n", "-d", "-n", "-m", "3", "-x", "ssh-wrapper", "-o", "A=b", "-q", "-g", "uname", "-a")
	if code != 0 || out != "(dry run)\n" {
		t.Fatalf("code=%d stdout=%q", code, out)
	}
	errOut = pidRe.ReplaceAllString(errOut, "pid: N")
	errOut = msRe.ReplaceAllString(errOut, "(T ms)")
	want := `[sshp] hosts (2): [ 'h1' 'user@h2.example.com' ]
[sshp] ssh command: [ 'ssh-wrapper' '-o' 'A=b' '-o' 'BatchMode=yes' '-q' ]
[sshp] remote command: [ 'uname' '-a' ]
[sshp] pid: N
[sshp] mode: group
[sshp] max-jobs: 3
[sshp] finished (T ms)
`
	if errOut != want {
		t.Errorf("stderr:\n%s\nwant:\n%s", errOut, want)
	}
}

func TestDebugIsOffByDefault(t *testing.T) {
	_, _, errOut := runSSHP("h1\n", "-n", "uname")
	if errOut != "" {
		t.Errorf("stderr %q", errOut)
	}
}

func TestColorFlagAndNoColor(t *testing.T) {
	// Debug lines are the easiest coloured output to get from a dry run.
	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
		want bool
	}{
		{"on", nil, []string{"-c", "on"}, true},
		{"off", nil, []string{"-c", "off"}, false},
		{"auto is off when stderr is not a terminal", nil, []string{"-c", "auto"}, false},
		{"default is auto", nil, nil, false},
		{"NO_COLOR beats nothing explicit", map[string]string{"NO_COLOR": "1"}, nil, false},
		{"explicit on beats NO_COLOR", map[string]string{"NO_COLOR": "1"}, []string{"-c", "on"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append(append([]string{"-d", "-n"}, tc.args...), "uname")
			_, _, errOut := runEnv(tc.env, "h1\n", args...)
			if got := strings.Contains(errOut, "\x1b["); got != tc.want {
				t.Errorf("coloured=%v, want %v: %q", got, tc.want, errOut)
			}
		})
	}
}
