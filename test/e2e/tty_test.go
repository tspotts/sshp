package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// -c auto and NO_COLOR when a stream really is a terminal. The piped cases
// are in presentation_test.go; the terminal is the only place where auto
// turns colour on and where NO_COLOR makes a difference, so sshp is run under
// script(1), which gives it a pseudo-terminal for whichever stream the test
// does not redirect to a file.

const esc = "\x1b["

// shQuote quotes s for sh.
func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// runOnTerminal runs sshp with args and environment extra so that stdout is a
// terminal (stdoutTTY) or stderr is, and the other is a file. It returns what
// reached the terminal and what reached the file.
func runOnTerminal(t *testing.T, env *testutil.Env, stdoutTTY bool, extra []string, args ...string) (tty, file string) {
	t.Helper()
	scriptPath, err := exec.LookPath("script")
	if err != nil {
		t.Skip("script(1) is not on PATH")
	}
	filePath := filepath.Join(t.TempDir(), "redirected")
	redirect := "2>"
	if !stdoutTTY {
		redirect = ">"
	}
	sh := "exec " + shQuote(sshpBin)
	for _, a := range args {
		sh += " " + shQuote(a)
	}
	sh += " " + redirect + shQuote(filePath)

	var scriptArgs []string
	switch runtime.GOOS {
	case "darwin":
		scriptArgs = []string{"-q", "/dev/null", "sh", "-c", sh}
	case "linux":
		scriptArgs = []string{"-qec", sh, "/dev/null"}
	default:
		t.Skipf("no known script(1) invocation for %s", runtime.GOOS)
	}
	cmd := exec.Command(scriptPath, scriptArgs...)
	// A developer's NO_COLOR would turn the default cases' colour off.
	var base []string
	for _, kv := range env.Environ() {
		if !strings.HasPrefix(kv, "NO_COLOR=") {
			base = append(base, kv)
		}
	}
	cmd.Env = append(base, extra...)
	// script copies its stdin to the terminal: keep it open and silent so it
	// never sees an end of file before sshp is done.
	stdin, stdinWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close(); stdinWriter.Close() })
	cmd.Stdin = stdin
	var out bytes.Buffer
	cmd.Stdout = &out
	guardProcessGroup(t, cmd)
	if err := cmd.Run(); err != nil {
		t.Fatalf("script: %v, output %q", err, out.String())
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	return out.String(), string(data)
}

func TestColourAutoIsOnForATerminalAndOffForAFile(t *testing.T) {
	scenario := fakessh.Scenario{"h": {{fakessh.Stdout("out"), fakessh.Stderr("err")}}}
	for _, tc := range []struct {
		name       string
		extraEnv   []string
		flags      []string
		wantColour bool
	}{
		{"default", nil, nil, true},
		{"-c auto", nil, []string{"-c", "auto"}, true},
		{"-c off", nil, []string{"-c", "off"}, false},
		{"NO_COLOR alone", []string{"NO_COLOR=1"}, nil, false},
		{"explicit -c auto beats NO_COLOR", []string{"NO_COLOR=1"}, []string{"-c", "auto"}, true},
		{"explicit -c on beats NO_COLOR", []string{"NO_COLOR=1"}, []string{"-c", "on"}, true},
		{"empty NO_COLOR is ignored", []string{"NO_COLOR="}, nil, true},
	} {
		for _, stdoutTTY := range []bool{true, false} {
			stream := map[bool]string{true: "stdout", false: "stderr"}[stdoutTTY]
			t.Run(tc.name+" with "+stream+" a terminal", func(t *testing.T) {
				env := testutil.NewEnv(t, fakesshBin, scenario)
				args := append(append([]string{"-x", env.FakeSSH, "-f", hostsFile(t, "h")}, tc.flags...), "cmd")
				tty, file := runOnTerminal(t, env, stdoutTTY, tc.extraEnv, args...)

				// Only the terminal's stream is ever coloured by auto; the file's
				// is coloured only when -c on forces it.
				wantFile := len(tc.flags) == 2 && tc.flags[1] == "on"
				if got := strings.Contains(tty, esc); got != tc.wantColour {
					t.Errorf("terminal output coloured=%v, want %v: %q", got, tc.wantColour, tty)
				}
				if got := strings.Contains(file, esc); got != wantFile {
					t.Errorf("redirected output coloured=%v, want %v: %q", got, wantFile, file)
				}
				if !strings.Contains(tty+file, "out") || !strings.Contains(tty+file, "err") {
					t.Errorf("child output is missing: terminal %q file %q", tty, file)
				}
			})
		}
	}
}
