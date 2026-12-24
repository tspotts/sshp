package fakessh_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// setup writes sc to a scenario file and returns the fake's environment and
// state directory.
func setup(t *testing.T, sc fakessh.Scenario) (getenv func(string) string, state fakessh.State) {
	t.Helper()
	dir := t.TempDir()
	scPath := filepath.Join(dir, "scenario.json")
	data, err := json.Marshal(sc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	state = fakessh.State{Dir: filepath.Join(dir, "state")}
	env := map[string]string{fakessh.EnvScenario: scPath, fakessh.EnvState: state.Dir}
	return func(k string) string { return env[k] }, state
}

// invoke runs the fake in-process once with a fresh state directory.
func invoke(t *testing.T, sc fakessh.Scenario, args ...string) (code int, stdout, stderr string, state fakessh.State) {
	t.Helper()
	getenv, state := setup(t, sc)
	var out, errOut bytes.Buffer
	code = fakessh.Run(args, getenv, &out, &errOut)
	return code, out.String(), errOut.String(), state
}

func TestPrintsLinesAndExits(t *testing.T) {
	sc := fakessh.Scenario{"h1": {{
		fakessh.Stdout("a", "b"),
		fakessh.Stderr("oops"),
		fakessh.Exit(3),
	}}}
	code, out, errOut, _ := invoke(t, sc, "h1", "uname")
	if code != 3 || out != "a\nb\n" || errOut != "oops\n" {
		t.Errorf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
}

func TestNoExitStepMeansExitZero(t *testing.T) {
	code, _, _, _ := invoke(t, fakessh.Scenario{"h": {{fakessh.Stdout("x")}}}, "h", "cmd")
	if code != 0 {
		t.Errorf("code=%d", code)
	}
}

func TestFindsTargetAfterSSHStyleOptions(t *testing.T) {
	sc := fakessh.Scenario{"user@h": {{fakessh.Stdout("ok")}}}
	args := []string{"-o", "A=b", "-o", "BatchMode=yes", "-q", "-i", "key", "-l", "bob", "-p", "22", "user@h", "echo", "-q", "hi"}
	code, out, errOut, state := invoke(t, sc, args...)
	if code != 0 || out != "ok\n" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
	got, err := state.Argv("user@h", 1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != strings.Join(args, " ") {
		t.Errorf("recorded argv %q, want %q", got, args)
	}
}

func TestUnknownTargetFailsLoudly(t *testing.T) {
	code, _, errOut, _ := invoke(t, fakessh.Scenario{"h": {{}}}, "other", "cmd")
	if code != fakessh.ExitFakeError || !strings.Contains(errOut, "other") {
		t.Errorf("code=%d stderr=%q", code, errOut)
	}
}

func TestEachAttemptUsesItsOwnStepListAndTheLastRepeats(t *testing.T) {
	getenv, state := setup(t, fakessh.Scenario{"h": {
		{fakessh.Stdout("first"), fakessh.Exit(255)},
		{fakessh.Stdout("second")},
	}})
	var outs []string
	var codes []int
	for i := 0; i < 3; i++ {
		var out, errOut bytes.Buffer
		codes = append(codes, fakessh.Run([]string{"h", "c"}, getenv, &out, &errOut))
		outs = append(outs, out.String())
	}
	if got := strings.Join(outs, "|"); got != "first\n|second\n|second\n" {
		t.Errorf("outputs %q", got)
	}
	if codes[0] != 255 || codes[1] != 0 || codes[2] != 0 {
		t.Errorf("codes %v", codes)
	}
	if n := state.Attempts("h"); n != 3 {
		t.Errorf("attempts=%d, want 3", n)
	}
}

func TestGeneratedLines(t *testing.T) {
	sc := fakessh.Scenario{"h": {{fakessh.Generate("stdout", 3, 4)}}}
	_, out, _, _ := invoke(t, sc, "h", "c")
	if out != "line 1 xxxx\nline 2 xxxx\nline 3 xxxx\n" {
		t.Errorf("stdout=%q", out)
	}
}

func TestWriteHasNoImplicitNewline(t *testing.T) {
	_, out, _, _ := invoke(t, fakessh.Scenario{"h": {{fakessh.Write("stdout", "tail")}}}, "h", "c")
	if out != "tail" {
		t.Errorf("stdout=%q", out)
	}
}

func TestReportStdin(t *testing.T) {
	// The test process's own stdin is /dev/null under `go test`.
	_, out, _, _ := invoke(t, fakessh.Scenario{"h": {{fakessh.ReportStdin()}}}, "h", "c")
	if out != "stdin: /dev/null\n" && out != "stdin: other\n" {
		t.Errorf("stdout=%q", out)
	}
}

func TestSleepStep(t *testing.T) {
	start := time.Now()
	invoke(t, fakessh.Scenario{"h": {{fakessh.Sleep(30 * time.Millisecond)}}}, "h", "c")
	if time.Since(start) < 30*time.Millisecond {
		t.Errorf("returned after %v", time.Since(start))
	}
}

func TestGateRecordsStartedAndWaitsForRelease(t *testing.T) {
	getenv, state := setup(t, fakessh.Scenario{"h/1": {{fakessh.Stdout("before"), fakessh.Gate(), fakessh.Stdout("after")}}})

	var out, errOut bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- fakessh.Run([]string{"h/1", "c"}, getenv, &out, &errOut) }()

	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return state.HasStarted("h/1") }, "gate to report started")
	select {
	case code := <-done:
		t.Fatalf("fake exited with %d before release", code)
	default:
	}
	if err := state.Release("h/1"); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 0 {
		t.Errorf("code=%d stderr=%q", code, errOut.String())
	}
	if out.String() != "before\nafter\n" {
		t.Errorf("stdout=%q", out.String())
	}
}

func TestCloseOutputDiscardsLaterOutputButKeepsRunning(t *testing.T) {
	code, out, errOut, _ := invoke(t, fakessh.Scenario{"h": {{fakessh.Stdout("before"), fakessh.CloseOutput(), fakessh.Stdout("after"), fakessh.Stderr("after"), fakessh.Exit(5)}}}, "h", "c")
	if code != 5 || out != "before\n" || errOut != "" {
		t.Errorf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
}

func TestIgnoreSIGTERMSurvivesTheSignalButNotSIGINT(t *testing.T) {
	getenv, state := setup(t, fakessh.Scenario{"h": {{fakessh.IgnoreSIGTERM(), fakessh.Gate(), fakessh.Stdout("survived")}}})

	var out, errOut bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- fakessh.Run([]string{"h", "c"}, getenv, &out, &errOut) }()

	// The gate comes after the ignore step, so once it is reached the fake
	// is ignoring SIGTERM and has installed its handler.
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return state.HasStarted("h") }, "gate to report started")
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return len(state.Signals("h", 1)) == 1 }, "SIGTERM to be recorded")
	select {
	case code := <-done:
		t.Fatalf("fake exited with %d on SIGTERM", code)
	default:
	}

	// SIGINT is not ignored: the fake records it and exits 128+SIGINT.
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 128+int(syscall.SIGINT) {
		t.Errorf("code=%d after SIGINT", code)
	}
	if got := strings.Join(state.Signals("h", 1), ","); got != "SIGTERM,SIGINT" {
		t.Errorf("signals %q", got)
	}
}

func TestIgnoredSIGTERMDoesNotCutASleepShort(t *testing.T) {
	getenv, state := setup(t, fakessh.Scenario{"h": {{fakessh.IgnoreSIGTERM(), fakessh.Gate(), fakessh.Sleep(300 * time.Millisecond), fakessh.Stdout("slept"), fakessh.Exit(5)}}})

	var out, errOut bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- fakessh.Run([]string{"h", "c"}, getenv, &out, &errOut) }()
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return state.HasStarted("h") }, "gate to report started")
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := state.Release("h"); err != nil {
		t.Fatal(err)
	}
	// Wherever the signal lands (gate or sleep), it is recorded and ignored.
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool { return len(state.Signals("h", 1)) == 1 }, "SIGTERM to be recorded")
	if code := <-done; code != 5 || out.String() != "slept\n" {
		t.Errorf("code=%d stdout=%q", code, out.String())
	}
}
