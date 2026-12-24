package supervisor_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/hosts"
	"github.com/tspotts/sshp/internal/output"
	"github.com/tspotts/sshp/internal/supervisor"
	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

var fakesshBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "supervisor-test")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakesshBin, err = testutil.BuildFakeSSH(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func targets(names ...string) []hosts.Target {
	var ts []hosts.Target
	for _, n := range names {
		ts = append(ts, hosts.Target{Dest: n, Label: n})
	}
	return ts
}

// harness runs the supervisor in-process against the fake.
type harness struct {
	*testutil.Env
	opts   supervisor.Options
	sup    *supervisor.Supervisor // the one start made
	stdout bytes.Buffer
	stderr bytes.Buffer
}

func newHarness(t *testing.T, sc fakessh.Scenario, maxJobs int, names ...string) *harness {
	t.Helper()
	h := &harness{Env: testutil.NewEnv(t, fakesshBin, sc)}
	h.opts = supervisor.Options{
		Program: fakesshBin,
		Command: []string{"uname", "-a"},
		Targets: targets(names...),
		MaxJobs: maxJobs,
		Env:     h.Environ(),
	}
	h.opts.Stdout, h.opts.Stderr = &h.stdout, &h.stderr
	return h
}

func (h *harness) run(t *testing.T) (supervisor.Result, error) {
	t.Helper()
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	return s.Run()
}

// start runs the supervisor in the background and returns a func that waits
// for it.
func (h *harness) start(t *testing.T) (wait func() (supervisor.Result, error)) {
	t.Helper()
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	h.sup = s
	type outcome struct {
		res supervisor.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := s.Run()
		done <- outcome{res, err}
	}()
	return func() (supervisor.Result, error) {
		o := <-done
		return o.res, o.err
	}
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func TestOutputIsPrefixedWithLabelPerTarget(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"h1": {{fakessh.Stdout("one", "two"), fakessh.Stderr("warn")}},
		"h2": {{fakessh.Stdout("three")}},
	}, 2, "h1", "h2")
	res, err := h.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 0 || supervisor.ExitCode(res, err) != 0 {
		t.Errorf("result %+v", res)
	}
	got := lines(h.stdout.String())
	sort.Strings(got)
	if want := []string{"[h1] one", "[h1] two", "[h2] three"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("stdout lines %q, want %q", got, want)
	}
	if h.stderr.String() != "[h1] warn\n" {
		t.Errorf("stderr %q", h.stderr.String())
	}
}

func TestFinalLineWithoutNewlineIsCompleted(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{"h": {{fakessh.Write("stdout", "a\nb"), fakessh.Write("stderr", "e")}}}, 1, "h")
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	if h.stdout.String() != "[h] a\n[h] b\n" || h.stderr.String() != "[h] e\n" {
		t.Errorf("stdout %q stderr %q", h.stdout.String(), h.stderr.String())
	}
}

func TestArgvOrderAndBatchModePlacement(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{"user@h": {{}}}, 1, "user@h")
	h.opts.SSHOptions = []string{"ConnectTimeout=5", "BatchMode=no", "BatchMode=yes"}
	h.opts.Quiet = true
	h.opts.Identities = []string{"k1", "k2"}
	h.opts.Login = "bob"
	h.opts.Port = "2222"
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	got, err := h.State.Argv("user@h", 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"-o", "ConnectTimeout=5", "-o", "BatchMode=no", "-o", "BatchMode=yes",
		"-q", "-i", "k1", "-i", "k2", "-l", "bob", "-p", "2222",
		"user@h", "uname", "-a",
	}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("argv\n got %q\nwant %q", got, want)
	}
}

func TestStdinIsDevNull(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{"h": {{fakessh.ReportStdin()}}}, 1, "h")
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	if h.stdout.String() != "[h] stdin: /dev/null\n" {
		t.Errorf("stdout %q", h.stdout.String())
	}
}

func TestNonZeroExitFailsTheRun(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"ok":  {{fakessh.Exit(0)}},
		"bad": {{fakessh.Exit(7)}},
	}, 2, "ok", "bad")
	res, err := h.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 1 || supervisor.ExitCode(res, err) != 1 {
		t.Errorf("result %+v exit %d", res, supervisor.ExitCode(res, err))
	}
	if got := res.Targets[1]; got.ExitCode != 7 || got.Err != nil {
		t.Errorf("bad target result %+v", got)
	}
}

func TestMissingProgramIsAnErrorBeforeAnyAttempt(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{"h": {{fakessh.Stdout("x")}}}, 1, "h")
	h.opts.Program = filepath.Join(t.TempDir(), "no-such-ssh")
	_, err := supervisor.New(h.opts)
	if !errors.Is(err, supervisor.ErrProgramNotFound) {
		t.Fatalf("err=%v, want ErrProgramNotFound", err)
	}
	if supervisor.ExitCode(supervisor.Result{}, err) != 3 {
		t.Errorf("exit code %d, want 3", supervisor.ExitCode(supervisor.Result{}, err))
	}
	if h.stdout.Len() != 0 || h.State.Attempts("h") != 0 {
		t.Error("something ran")
	}
}

func TestSpawnFailureOfOneTargetIsATargetFailure(t *testing.T) {
	// The program resolves at startup and then vanishes while the first
	// Target runs, so the second Target cannot be spawned.
	copyPath := filepath.Join(t.TempDir(), "ssh")
	data, err := os.ReadFile(fakesshBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyPath, data, 0o755); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, fakessh.Scenario{
		"first":  {{fakessh.Gate(), fakessh.Stdout("done")}},
		"second": {{fakessh.Stdout("never")}},
	}, 1, "first", "second")
	h.opts.Program = copyPath

	wait := h.start(t)
	h.WaitStarted("first")
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	h.Release("first")
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 1 || res.Targets[1].Err == nil || res.Targets[0].Err != nil {
		t.Errorf("result %+v", res)
	}
	if supervisor.ExitCode(res, err) != 1 {
		t.Errorf("exit code %d, want 1", supervisor.ExitCode(res, err))
	}
	if !strings.HasPrefix(h.stderr.String(), "[second] ") || !strings.Contains(h.stderr.String(), "start") {
		t.Errorf("stderr %q", h.stderr.String())
	}
	if h.stdout.String() != "[first] done\n" {
		t.Errorf("stdout %q", h.stdout.String())
	}
}

func TestConcurrencyNeverExceedsMaxJobsAndTargetsStartInOrder(t *testing.T) {
	const maxJobs = 3
	names := []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7"}
	sc := fakessh.Scenario{}
	for _, n := range names {
		sc[n] = [][]fakessh.Step{{fakessh.Gate(), fakessh.Stdout("ran")}}
	}
	h := newHarness(t, sc, maxJobs, names...)
	wait := h.start(t)

	// The started set is always a prefix of the input order, and its size is
	// exactly the Slots in use (never more than maxJobs).
	h.WaitStarted(names[:maxJobs]...)
	for released := 0; released < len(names); released++ {
		wantStarted := min(released+maxJobs, len(names))
		h.WaitStarted(names[:wantStarted]...)
		if got := h.StartedCount(); got != wantStarted {
			t.Fatalf("after %d releases %d Targets started, want %d", released, got, wantStarted)
		}
		h.Release(names[released])
	}
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	if res.PeakRunning != maxJobs {
		t.Errorf("PeakRunning=%d, want %d", res.PeakRunning, maxJobs)
	}
}

func TestSingleSlotRunsTargetsOneAtATimeInInputOrder(t *testing.T) {
	names := []string{"a", "b", "c", "d"}
	sc := fakessh.Scenario{}
	for _, n := range names {
		sc[n] = [][]fakessh.Step{{fakessh.Stdout(n)}}
	}
	h := newHarness(t, sc, 1, names...)
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	if got, want := h.stdout.String(), "[a] a\n[b] b\n[c] c\n[d] d\n"; got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
}

func TestConcurrencyLinesFromConcurrentTargetsAreNeverSplitOrInterleaved(t *testing.T) {
	const count, pad = 3000, 3000
	sc := fakessh.Scenario{}
	names := []string{"h1", "h2", "h3"}
	for _, n := range names {
		sc[n] = [][]fakessh.Step{{fakessh.Gate(), fakessh.Generate("stdout", count, pad), fakessh.Generate("stderr", count, pad)}}
	}
	h := newHarness(t, sc, len(names), names...)
	wait := h.start(t)
	h.WaitStarted(names...) // all three are running, so they write at once
	h.Release(names...)
	if _, err := wait(); err != nil {
		t.Fatal(err)
	}
	for _, stream := range []struct {
		name string
		text string
	}{{"stdout", h.stdout.String()}, {"stderr", h.stderr.String()}} {
		next := map[string]int{}
		for _, l := range lines(stream.text) {
			label, rest, ok := strings.Cut(strings.TrimPrefix(l, "["), "] ")
			if !ok {
				t.Fatalf("%s: malformed line %.60q", stream.name, l)
			}
			next[label]++
			if want := fmt.Sprintf("line %d %s", next[label], strings.Repeat("x", pad)); rest != want {
				t.Fatalf("%s: %s line %d is %.60q", stream.name, label, next[label], rest)
			}
		}
		for _, n := range names {
			if next[n] != count {
				t.Errorf("%s: %s has %d lines, want %d", stream.name, n, next[n], count)
			}
		}
	}
}

func TestLargeOutputIsHandledWithoutLoss(t *testing.T) {
	const count = 200000
	h := newHarness(t, fakessh.Scenario{"h": {{fakessh.Generate("stdout", count, 0)}}}, 1, "h")
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	got := lines(h.stdout.String())
	if len(got) != count {
		t.Fatalf("%d lines, want %d", len(got), count)
	}
	for i, l := range got {
		if want := fmt.Sprintf("[h] line %d", i+1); l != want {
			t.Fatalf("line %d is %q, want %q", i+1, l, want)
		}
	}
}

func TestStdoutWriteErrorIsARunError(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{"h": {{fakessh.Stdout("x")}}}, 1, "h")
	h.opts.Stdout = failingWriter{}
	res, err := h.run(t)
	if err == nil {
		t.Fatal("no error")
	}
	if supervisor.ExitCode(res, err) != 3 {
		t.Errorf("exit code %d, want 3", supervisor.ExitCode(res, err))
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestExitLinesReportEachTargetsStatus(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{
		"ok":  {{fakessh.Stdout("fine")}},
		"bad": {{fakessh.Exit(7)}},
	}, 1, "ok", "bad")
	h.opts.Output.ExitCodes = true
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	// -m 1 makes the order deterministic; the elapsed time is not.
	got := regexp.MustCompile(`\(\d+ ms\)`).ReplaceAllString(h.stdout.String(), "(T ms)")
	if want := "[ok] fine\n[ok] exited: 0 (T ms)\n[bad] exited: 7 (T ms)\n"; got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
}

func TestExitLineIsNotShownWhenTheChildNeverStarted(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{"h": {{}}}, 1, "h")
	h.opts.Output.ExitCodes = true
	prog := filepath.Join(t.TempDir(), "ssh")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.opts.Program = prog
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	// Found by New, but not runnable by the time it is spawned.
	if err := os.Chmod(prog, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := s.Run()
	if err != nil || res.Failed != 1 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if h.stdout.Len() != 0 {
		t.Errorf("stdout %q: a spawn failure has no exit status to show", h.stdout.String())
	}
	if !strings.Contains(h.stderr.String(), "[h] failed to start") {
		t.Errorf("stderr %q", h.stderr.String())
	}
}

func TestDebugLinesCarryTheRealPid(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{"h": {{fakessh.Exit(0)}}}, 1, "h")
	h.opts.Output.Debug = true
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	pids := h.State.Pids()
	if len(pids) != 1 {
		t.Fatalf("pids %v", pids)
	}
	pid := strconv.Itoa(pids[0])
	got := regexp.MustCompile(`\(\d+ ms\)`).ReplaceAllString(h.stderr.String(), "(T ms)")
	want := "[sshp] " + pid + " h spawned\n[sshp] " + pid + " h exited: 0 (T ms)\n"
	if got != want {
		t.Errorf("stderr %q, want %q", got, want)
	}
}

func TestOutputOptionsApplyToChildOutput(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{"h": {{fakessh.Stdout("hi")}}}, 1, "h")
	h.opts.Output = output.Options{Anonymous: true, Stdout: output.NewPainter(true)}
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	if want := "\x1b[0;32mhi\n\x1b[0m"; h.stdout.String() != want {
		t.Errorf("stdout %q, want %q", h.stdout.String(), want)
	}
}

func joinHarness(t *testing.T, sc fakessh.Scenario, maxJobs int, names ...string) *harness {
	t.Helper()
	h := newHarness(t, sc, maxJobs, names...)
	h.opts.Output.Join = &output.JoinOptions{Labels: names, MaxOutput: 1 << 20}
	return h
}

func TestJoinModeMergesStreamsInWriteOrder(t *testing.T) {
	// Sleep(0) only flushes, so each Target writes stdout, stderr, stdout in
	// that order. Were the streams read separately the order would vary
	// between Targets and they would not group.
	script := []fakessh.Step{
		fakessh.Stdout("1"), fakessh.Sleep(0), fakessh.Stderr("2"), fakessh.Sleep(0), fakessh.Stdout("3"),
	}
	sc := fakessh.Scenario{}
	var names []string
	for i := range 20 {
		n := fmt.Sprintf("h%02d", i)
		names = append(names, n)
		sc[n] = [][]fakessh.Step{script}
	}
	h := joinHarness(t, sc, 20, names...)
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	want := "finished with 1 unique result\n\nhosts (20/20): " + strings.Join(names, " ") + "\n1\n2\n3\n\n"
	if h.stdout.String() != want || h.stderr.String() != "" {
		t.Errorf("stdout %q\nwant %q\nstderr %q", h.stdout.String(), want, h.stderr.String())
	}
}

func TestJoinModeSeparatesDuplicateTargets(t *testing.T) {
	// The same Target twice: attempt scripts are per Target name, so both
	// print the same, but each is its own entry in the summary.
	h := joinHarness(t, fakessh.Scenario{"h": {{fakessh.Stdout("x")}}}, 2, "h", "h")
	if _, err := h.run(t); err != nil {
		t.Fatal(err)
	}
	want := "finished with 1 unique result\n\nhosts (2/2): h h\nx\n\n"
	if h.stdout.String() != want {
		t.Errorf("stdout %q want %q", h.stdout.String(), want)
	}
}
