// Package e2e is the black-box suite: it builds the real sshp and the fake
// ssh once in TestMain and drives sshp through os/exec, asserting stdout,
// stderr and the exit status. Behaviour that does not need a real process
// boundary is tested in-process in internal/supervisor instead.
package e2e

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

var sshpBin, fakesshBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "sshp-e2e")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := 1
	defer func() { os.RemoveAll(dir); os.Exit(code) }()
	if sshpBin, err = testutil.BuildSSHP(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	if fakesshBin, err = testutil.BuildFakeSSH(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	code = m.Run()
}

// guardProcessGroup puts cmd in a process group of its own and, when the test
// ends, fails the test and kills the group if any process in it is still
// alive. It catches what the Env's leak check cannot see: sshp itself, and
// children that are not fakessh (the real ssh). Call it before cmd.Start and
// before registering any cleanup that kills or waits for cmd, so that those
// run first.
func guardProcessGroup(t testing.TB, cmd *exec.Cmd) {
	t.Helper()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	t.Cleanup(func() {
		if cmd.Process == nil {
			return // never started
		}
		pgid := cmd.Process.Pid
		gone := func() bool { return syscall.Kill(-pgid, 0) != nil }
		if testutil.PollUntil(2*time.Second, gone) {
			return
		}
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		t.Errorf("a process of sshp's process group %d is still running at the end of the test", pgid)
	})
}

// proc is a running sshp.
type proc struct {
	cmd    *exec.Cmd
	stdout bytes.Buffer
	stderr bytes.Buffer
	done   chan error
}

// start launches sshp with args against env's fake. stdin is what sshp reads;
// hosts are normally given with -f instead.
func start(t *testing.T, env *testutil.Env, stdin string, args ...string) *proc {
	t.Helper()
	return startWithEnviron(t, env.Environ(), stdin, args...)
}

func startWithEnviron(t *testing.T, environ []string, stdin string, args ...string) *proc {
	t.Helper()
	p := &proc{done: make(chan error, 1)}
	p.cmd = exec.Command(sshpBin, args...)
	p.cmd.Env = environ
	p.cmd.Stdin = strings.NewReader(stdin)
	p.cmd.Stdout, p.cmd.Stderr = &p.stdout, &p.stderr
	guardProcessGroup(t, p.cmd)
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { p.done <- p.cmd.Wait() }()
	t.Cleanup(func() { _ = p.cmd.Process.Kill() })
	return p
}

// wait returns sshp's exit status.
func (p *proc) wait(t *testing.T) int {
	t.Helper()
	select {
	case err := <-p.done:
		var exitErr *exec.ExitError
		switch {
		case err == nil:
			return 0
		case errors.As(err, &exitErr):
			return exitErr.ExitCode()
		default:
			t.Fatal(err)
		}
	case <-time.After(testutil.DefaultDeadline):
		_ = p.cmd.Process.Kill()
		t.Fatalf("sshp did not finish; stdout=%.200q stderr=%.200q", p.stdout.String(), p.stderr.String())
	}
	return -1
}

func hostsFile(t *testing.T, names ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(path, []byte(strings.Join(names, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func sortedLines(s string) []string {
	if s == "" {
		return nil
	}
	l := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	sort.Strings(l)
	return l
}

func TestRunsCommandOverTargetsAndPrefixesLabels(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"web1": {{fakessh.Stdout("up 1 day"), fakessh.Stderr("warning")}},
		"web2": {{fakessh.Stdout("up 2 days")}},
	})
	p := start(t, env, "", "-x", env.FakeSSH, "-f", hostsFile(t, "web1", "web2"), "uptime")
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, p.stderr.String())
	}
	if got := strings.Join(sortedLines(p.stdout.String()), "|"); got != "[web1] up 1 day|[web2] up 2 days" {
		t.Errorf("stdout %q", p.stdout.String())
	}
	if p.stderr.String() != "[web1] warning\n" {
		t.Errorf("stderr %q", p.stderr.String())
	}
	argv, err := env.State.Argv("web1", 1)
	if err != nil || strings.Join(argv, " ") != "-o BatchMode=yes web1 uptime" {
		t.Errorf("argv %q (%v)", argv, err)
	}
}

func TestUserBatchModeIsPlacedBeforeTheDefault(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{}}})
	p := start(t, env, "", "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "-o", "BatchMode=no", "-q", "-l", "bob", "-p", "2200", "-i", "key", "true")
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, p.stderr.String())
	}
	argv, _ := env.State.Argv("h", 1)
	want := "-o BatchMode=no -o BatchMode=yes -q -i key -l bob -p 2200 h true"
	if strings.Join(argv, " ") != want {
		t.Errorf("argv %q, want %q", argv, want)
	}
}

func TestChildStdinIsDevNullEvenWhenSshpReadsHostsFromStdin(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{fakessh.ReportStdin()}}})
	p := start(t, env, "h\n", "-x", env.FakeSSH, "cat")
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, p.stderr.String())
	}
	if p.stdout.String() != "[h] stdin: /dev/null\n" {
		t.Errorf("stdout %q", p.stdout.String())
	}
}

func TestExitStatusIsOneWhenAnyTargetFails(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"good": {{fakessh.Stdout("fine")}},
		"bad":  {{fakessh.Stderr("nope"), fakessh.Exit(2)}},
	})
	p := start(t, env, "", "-x", env.FakeSSH, "-f", hostsFile(t, "good", "bad"), "run")
	if code := p.wait(t); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if !strings.Contains(p.stdout.String(), "[good] fine\n") || p.stderr.String() != "[bad] nope\n" {
		t.Errorf("stdout %q stderr %q", p.stdout.String(), p.stderr.String())
	}
}

func TestMissingSSHExitsThreeBeforeAnyAttempt(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{fakessh.Stdout("x")}}})
	hosts := hostsFile(t, "h")
	for name, tc := range map[string]struct {
		environ []string
		args    []string
	}{
		"-x program that does not exist": {env.Environ(), []string{"-x", "/no/such/ssh", "-f", hosts, "cmd"}},
		"default ssh not on PATH":        {append(env.Environ(), "PATH="), []string{"-f", hosts, "cmd"}}, // the last PATH wins
	} {
		t.Run(name, func(t *testing.T) {
			p := startWithEnviron(t, tc.environ, "", tc.args...)
			if code := p.wait(t); code != 3 {
				t.Errorf("exit %d, want 3", code)
			}
			if p.stdout.Len() != 0 || !strings.HasPrefix(p.stderr.String(), "sshp: ") {
				t.Errorf("stdout %q stderr %q", p.stdout.String(), p.stderr.String())
			}
			if env.State.Attempts("h") != 0 {
				t.Error("an Attempt was started")
			}
		})
	}
}

func TestDryRunPrintsMarkerAndRunsNothing(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{fakessh.Exit(9)}}})
	p := start(t, env, "", "-n", "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "cmd")
	if code := p.wait(t); code != 0 {
		t.Errorf("exit %d, want 0", code)
	}
	if p.stdout.String() != "(dry run)\n" || p.stderr.Len() != 0 || env.State.Attempts("h") != 0 {
		t.Errorf("stdout %q stderr %q attempts %d", p.stdout.String(), p.stderr.String(), env.State.Attempts("h"))
	}
}

func TestLineModeFlushesPerLineWhenStdoutIsAPipe(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"h": {{fakessh.Stdout("first"), fakessh.Gate(), fakessh.Stdout("second")}},
	})
	cmd := exec.Command(sshpBin, "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "cmd")
	cmd.Env = env.Environ()
	guardProcessGroup(t, cmd)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	// The gate is closed, so the Run cannot have finished; the first line
	// must already be readable from the pipe.
	lines := make(chan string, 4)
	go func() {
		sc := bufio.NewScanner(pipe)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	next := func() string {
		select {
		case l := <-lines:
			return l
		case <-time.After(testutil.DefaultDeadline):
			t.Fatal("timed out waiting for a line")
			return ""
		}
	}
	if got := next(); got != "[h] first" {
		t.Fatalf("first line %q", got)
	}
	if env.State.IsReleased("h") {
		t.Fatal("test bug: gate already released")
	}
	env.Release("h")
	if got := next(); got != "[h] second" {
		t.Errorf("second line %q", got)
	}
}

func TestLargeOutputIsHandledWithoutLoss(t *testing.T) {
	const count = 200000
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{fakessh.Generate("stdout", count, 0)}}})
	p := start(t, env, "", "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "cmd")
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
	sc := bufio.NewScanner(&p.stdout)
	n := 0
	for sc.Scan() {
		n++
		if want := fmt.Sprintf("[h] line %d", n); sc.Text() != want {
			t.Fatalf("line %d is %q, want %q", n, sc.Text(), want)
		}
	}
	if n != count {
		t.Errorf("%d lines, want %d", n, count)
	}
}

func TestConcurrencyMaxJobsCapsRunningTargets(t *testing.T) {
	names := []string{"a", "b", "c", "d", "e"}
	sc := fakessh.Scenario{}
	for _, n := range names {
		sc[n] = [][]fakessh.Step{{fakessh.Gate(), fakessh.Stdout("ran")}}
	}
	env := testutil.NewEnv(t, fakesshBin, sc)
	p := start(t, env, "", "-m", "2", "-x", env.FakeSSH, "-f", hostsFile(t, names...), "cmd")

	for released := 0; released < len(names); released++ {
		wantStarted := min(released+2, len(names))
		env.WaitStarted(names[:wantStarted]...)
		if got := env.StartedCount(); got != wantStarted {
			t.Fatalf("after %d releases %d Targets started, want %d", released, got, wantStarted)
		}
		env.Release(names[released])
	}
	if code := p.wait(t); code != 0 {
		t.Errorf("exit %d", code)
	}
	if got := strings.Join(sortedLines(p.stdout.String()), "|"); got != "[a] ran|[b] ran|[c] ran|[d] ran|[e] ran" {
		t.Errorf("stdout %q", p.stdout.String())
	}
}

func TestConcurrencyLeakedPipeHolderCannotWedgeTheRun(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"leaky": {{fakessh.Stdout("done"), fakessh.HoldPipe()}},
		"next":  {{fakessh.Stdout("also done")}},
	})
	began := time.Now()
	p := start(t, env, "", "-x", env.FakeSSH, "-m", "1", "-f", hostsFile(t, "leaky", "next"), "cmd")
	// The grandchild is meant to outlive the Run (it is what abandons the
	// pipe); let it go when the test is over, before the process group check.
	t.Cleanup(func() { env.ReleaseHolders("leaky") })
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, p.stderr.String())
	}
	if elapsed := time.Since(began); elapsed > 6*time.Second {
		t.Errorf("Run took %v, want about 2s", elapsed)
	}
	if got := strings.Join(sortedLines(p.stdout.String()), "|"); got != "[leaky] done|[next] also done" {
		t.Errorf("stdout %q", p.stdout.String())
	}
	if !strings.HasPrefix(p.stderr.String(), "[leaky] ") || !strings.Contains(p.stderr.String(), "abandon") {
		t.Errorf("stderr %q", p.stderr.String())
	}
}

func TestChildKilledBySignalExitsOne(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{fakessh.DieBySignal(syscall.SIGKILL)}}})
	p := start(t, env, "", "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "cmd")
	if code := p.wait(t); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

func TestTimeoutTerminatesASlowTargetAndExitsOne(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"fast": {{fakessh.Stdout("ok")}},
		"hung": {{fakessh.Stdout("starting"), fakessh.Gate(), fakessh.Stdout("never")}},
	})
	p := start(t, env, "", "--timeout", "200ms", "-x", env.FakeSSH, "-f", hostsFile(t, "fast", "hung"), "cmd")
	if code := p.wait(t); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %q", code, p.stderr.String())
	}
	if got := strings.Join(sortedLines(p.stdout.String()), "|"); got != "[fast] ok|[hung] starting" {
		t.Errorf("stdout %q", p.stdout.String())
	}
	if p.stderr.String() != "[hung] timed out after 200ms\n" {
		t.Errorf("stderr %q", p.stderr.String())
	}
	if got := strings.Join(env.State.Signals("hung", 1), ","); got != "SIGTERM" {
		t.Errorf("signals %q, want SIGTERM", got)
	}
	if got := env.State.Attempts("hung"); got != 1 {
		t.Errorf("%d Attempts, a timeout must not be retried", got)
	}
}

func TestTimeoutThatIsNotReachedChangesNothing(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{fakessh.Stdout("ok")}}})
	p := start(t, env, "", "--timeout", "1h", "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "cmd")
	if code := p.wait(t); code != 0 || p.stdout.String() != "[h] ok\n" || p.stderr.Len() != 0 {
		t.Errorf("exit %d stdout %q stderr %q", code, p.stdout.String(), p.stderr.String())
	}
}

func TestInvalidTimeoutIsAUsageError(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{}}})
	for _, v := range []string{"soon", "5", "-1s", ""} {
		p := start(t, env, "", "--timeout", v, "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "cmd")
		if code := p.wait(t); code != 2 {
			t.Errorf("--timeout %q: exit %d, want 2", v, code)
		}
		if !strings.Contains(p.stderr.String(), "--timeout") || p.stdout.Len() != 0 {
			t.Errorf("--timeout %q: stdout %q stderr %q", v, p.stdout.String(), p.stderr.String())
		}
	}
	if env.State.Attempts("h") != 0 {
		t.Error("an Attempt started")
	}
}

// The exit status is the same in all three output modes: 0 when every Target
// succeeded, 1 when any failed or was killed by a signal, and the exit line
// of a killed Target shows 128+signal (upstream's issue 19).
func TestExitStatusInEveryOutputMode(t *testing.T) {
	for _, mode := range []struct{ name, flag string }{{"line", ""}, {"group", "-g"}, {"join", "-j"}} {
		for _, tc := range []struct {
			name     string
			steps    []fakessh.Step
			wantExit int
			wantLine string
		}{
			{"success", []fakessh.Step{fakessh.Stdout("ok")}, 0, "exited: 0 ("},
			{"non-zero exit", []fakessh.Step{fakessh.Stdout("ok"), fakessh.Exit(7)}, 1, "exited: 7 ("},
			{"killed by SIGTERM", []fakessh.Step{fakessh.DieBySignal(syscall.SIGTERM)}, 1, "exited: 143 ("},
			{"killed by SIGKILL", []fakessh.Step{fakessh.DieBySignal(syscall.SIGKILL)}, 1, "exited: 137 ("},
		} {
			t.Run(mode.name+"/"+tc.name, func(t *testing.T) {
				env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {tc.steps}, "good": {{fakessh.Stdout("fine")}}})
				args := []string{"-e", "-c", "off", "-x", env.FakeSSH, "-f", hostsFile(t, "good", "h"), "cmd"}
				if mode.flag != "" {
					args = append([]string{mode.flag}, args...)
				}
				p := start(t, env, "", args...)
				if code := p.wait(t); code != tc.wantExit {
					t.Errorf("exit %d, want %d; stderr %q", code, tc.wantExit, p.stderr.String())
				}
				if !strings.Contains(p.stdout.String(), "[h] "+tc.wantLine) {
					t.Errorf("stdout lacks %q:\n%s", "[h] "+tc.wantLine, p.stdout.String())
				}
			})
		}
	}
}
