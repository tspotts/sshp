package e2e

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// Retries (--retries, --retry-delay) through the real binary, with short real
// delays. Exact delays are asserted in-process against the fake clock.

func TestRetryFlagsRetryOn255AndShowAttemptsWithDashE(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"flaky": {
			{fakessh.Stderr("connection refused"), fakessh.Exit(255)},
			{fakessh.Exit(255)},
			{fakessh.Stdout("finally")},
		},
		"solid": {{fakessh.Stdout("fine")}},
	})
	p := start(t, env, "", "--retries", "2", "--retry-delay", "10ms", "-e", "-x", env.FakeSSH, "-f", hostsFile(t, "flaky", "solid"), "cmd")
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, p.stderr.String())
	}
	if got := env.State.Attempts("flaky"); got != 3 {
		t.Errorf("%d Attempts, want 3", got)
	}
	stderr := strings.Split(strings.TrimSuffix(p.stderr.String(), "\n"), "\n")
	want := []string{
		"[flaky] connection refused",
		"[flaky] retrying (2/3): ssh exited 255",
		"[flaky] retrying (3/3): ssh exited 255",
	}
	if strings.Join(stderr, "|") != strings.Join(want, "|") {
		t.Errorf("stderr %q, want %q", stderr, want)
	}
	ms := regexp.MustCompile(`\(\d+ ms`).ReplaceAllString(p.stdout.String(), "(T ms")
	for _, line := range []string{"[flaky] finally", "[flaky] exited: 0 (T ms, 3 attempts)", "[solid] fine", "[solid] exited: 0 (T ms)"} {
		if !strings.Contains(ms, line+"\n") {
			t.Errorf("stdout %q lacks %q", ms, line)
		}
	}
}

func TestRetryIsNotMadeForARemoteFailureOrWhenRetriesIsZero(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"remote": {{fakessh.Exit(1)}},
		"ssh":    {{fakessh.Exit(255)}},
	})
	p := start(t, env, "", "--retries", "3", "--retry-delay", "1ms", "-x", env.FakeSSH, "-f", hostsFile(t, "remote"), "cmd")
	if code := p.wait(t); code != 1 || env.State.Attempts("remote") != 1 || p.stderr.Len() != 0 {
		t.Errorf("exit %d, %d Attempts, stderr %q", code, env.State.Attempts("remote"), p.stderr.String())
	}
	p = start(t, env, "", "-x", env.FakeSSH, "-f", hostsFile(t, "ssh"), "cmd") // default: no retries
	if code := p.wait(t); code != 1 || env.State.Attempts("ssh") != 1 || p.stderr.Len() != 0 {
		t.Errorf("exit %d, %d Attempts, stderr %q", code, env.State.Attempts("ssh"), p.stderr.String())
	}
}

func TestRetryJoinModeShowsOnlyTheFinalAttempt(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"a": {{fakessh.Stdout("stale"), fakessh.Exit(255)}, {fakessh.Stdout("fresh")}},
		"b": {{fakessh.Stdout("fresh")}},
	})
	p := start(t, env, "", "-j", "-c", "off", "--retries", "1", "--retry-delay", "1ms", "-x", env.FakeSSH, "-f", hostsFile(t, "a", "b"), "cmd")
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, p.stderr.String())
	}
	if want := "finished with 1 unique result\n\nhosts (2/2): a b\nfresh\n\n"; p.stdout.String() != want {
		t.Errorf("stdout %q, want %q", p.stdout.String(), want)
	}
	if want := "[a] retrying (2/2): ssh exited 255\n"; p.stderr.String() != want {
		t.Errorf("stderr %q, want %q", p.stderr.String(), want)
	}
}

func TestInvalidRetryFlagsAreUsageErrors(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{}}})
	for _, args := range [][]string{{"--retries", "-1"}, {"--retries", "x"}, {"--retry-delay", "soon"}, {"--retry-delay", "-1s"}} {
		p := start(t, env, "", append(append([]string{}, args...), "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "cmd")...)
		if code := p.wait(t); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}

// The one test that uses the real ssh: no server and no network are needed.
// ProxyCommand=false is a local proxy that fails at once, so ssh never
// resolves or connects to anything, whatever the machine's ssh configuration
// says (a command-line -o wins over the config files), and ends with its own
// failure status, 255, which is what sshp must retry on.
func TestRealSSHFailureIsExit255AndIsRetried(t *testing.T) {
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("ssh is not on PATH")
	}
	const host = "nonexistent.invalid"
	opts := []string{"-F", "/dev/null", "-o", "BatchMode=yes", "-o", "ProxyCommand=false", "-o", "ConnectTimeout=2"}

	ctx, cancel := context.WithTimeout(context.Background(), testutil.DefaultDeadline)
	defer cancel()
	out, err := exec.CommandContext(ctx, sshPath, append(opts, host, "true")...).CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 255 {
		t.Fatalf("ssh did not exit 255 for an unresolvable host (err %v, output %q)", err, out)
	}

	p := startWithEnviron(t, os.Environ(), host+"\n", "-x", sshPath, "-o", "ProxyCommand=false", "-o", "ConnectTimeout=2", "--retries", "1", "--retry-delay", "10ms", "-e", "true")
	if code := p.wait(t); code != 1 {
		t.Errorf("exit %d, want 1 (the Target failed after its retry)", code)
	}
	if !strings.Contains(p.stderr.String(), "["+host+"] retrying (2/2): ssh exited 255\n") {
		t.Errorf("stderr %q lacks the retry notice", p.stderr.String())
	}
	if !regexp.MustCompile(`\[` + host + `\] exited: 255 \(\d+ ms, 2 attempts\)`).MatchString(p.stdout.String()) {
		t.Errorf("stdout %q lacks the 255 exit line with 2 attempts", p.stdout.String())
	}
}
