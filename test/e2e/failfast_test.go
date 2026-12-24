package e2e

import (
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// --fail-fast through the real binary. With -m 1 Targets run strictly one
// after the other, so which ones are Skipped is deterministic.

func failFastEnv(t *testing.T) *testutil.Env {
	return testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"ok":   {{fakessh.Stdout("fine")}},
		"bad":  {{fakessh.Stdout("partial"), fakessh.Stderr("boom"), fakessh.Exit(1)}},
		"web3": {{fakessh.Stdout("never")}},
		"web4": {{fakessh.Stdout("never")}},
	})
}

func assertSkippedNeverSpawned(t *testing.T, env *testutil.Env) {
	t.Helper()
	for name, want := range map[string]int{"ok": 1, "bad": 1, "web3": 0, "web4": 0} {
		if got := env.State.Attempts(name); got != want {
			t.Errorf("%s was spawned %d times, want %d", name, got, want)
		}
	}
}

func TestFailFastLineModeSkipsLaterTargetsAndExitsOne(t *testing.T) {
	env := failFastEnv(t)
	p := start(t, env, "", "-m", "1", "--fail-fast", "-c", "off", "-x", env.FakeSSH, "-f", hostsFile(t, "ok", "bad", "web3", "web4"), "cmd")
	if code := p.wait(t); code != 1 {
		t.Fatalf("exit %d, want 1 (the failure that stopped the Run)", code)
	}
	assertSkippedNeverSpawned(t, env)
	if want := "[ok] fine\n[bad] partial\n"; p.stdout.String() != want {
		t.Errorf("stdout %q, want %q", p.stdout.String(), want)
	}
	if want := "[bad] boom\n[sshp] skipped 2 targets: web3, web4\n"; p.stderr.String() != want {
		t.Errorf("stderr %q, want %q", p.stderr.String(), want)
	}
}

func TestFailFastGroupModeListsSkippedTargets(t *testing.T) {
	env := failFastEnv(t)
	p := start(t, env, "", "-g", "-m", "1", "--fail-fast", "-c", "off", "-x", env.FakeSSH, "-f", hostsFile(t, "ok", "bad", "web3", "web4"), "cmd")
	if code := p.wait(t); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	assertSkippedNeverSpawned(t, env)
	if want := "[ok]\nfine\n[bad]\npartial\n"; p.stdout.String() != want {
		t.Errorf("stdout %q, want %q", p.stdout.String(), want)
	}
	if want := "[bad]\nboom\n[sshp] skipped 2 targets: web3, web4\n"; p.stderr.String() != want {
		t.Errorf("stderr %q, want %q", p.stderr.String(), want)
	}
}

func TestFailFastJoinModeSummarisesOnlyTheTargetsThatRan(t *testing.T) {
	env := failFastEnv(t)
	p := start(t, env, "", "-j", "-m", "1", "--fail-fast", "-c", "off", "-x", env.FakeSSH, "-f", hostsFile(t, "ok", "bad", "web3", "web4"), "cmd")
	if code := p.wait(t); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	assertSkippedNeverSpawned(t, env)
	want := "finished with 2 unique results\n\nhosts (1/4): ok\nfine\n\nhosts (1/4): bad\npartial\nboom\n\n"
	if p.stdout.String() != want {
		t.Errorf("stdout %q, want %q", p.stdout.String(), want)
	}
	if want := "[sshp] skipped 2 targets: web3, web4\n"; p.stderr.String() != want {
		t.Errorf("stderr %q, want %q", p.stderr.String(), want)
	}
}

func TestFailFastRetriesAreExhaustedBeforeTheRunStops(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"flaky": {{fakessh.Exit(255)}, {fakessh.Exit(255)}},
		"later": {{fakessh.Stdout("never")}},
	})
	p := start(t, env, "", "-m", "1", "--fail-fast", "--retries", "1", "--retry-delay", "1ms", "-x", env.FakeSSH, "-f", hostsFile(t, "flaky", "later"), "cmd")
	if code := p.wait(t); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if env.State.Attempts("flaky") != 2 || env.State.Attempts("later") != 0 {
		t.Errorf("flaky ran %d times, later %d", env.State.Attempts("flaky"), env.State.Attempts("later"))
	}
	if want := "[flaky] retrying (2/2): ssh exited 255\n[sshp] skipped 1 target: later\n"; p.stderr.String() != want {
		t.Errorf("stderr %q, want %q", p.stderr.String(), want)
	}
}

func TestFailFastOffRunsEveryTarget(t *testing.T) {
	env := failFastEnv(t)
	p := start(t, env, "", "-m", "1", "-x", env.FakeSSH, "-f", hostsFile(t, "ok", "bad", "web3", "web4"), "cmd")
	if code := p.wait(t); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	for _, name := range []string{"ok", "bad", "web3", "web4"} {
		if env.State.Attempts(name) != 1 {
			t.Errorf("%s was spawned %d times, want 1", name, env.State.Attempts(name))
		}
	}
	if strings.Contains(p.stderr.String(), "skipped") {
		t.Errorf("stderr %q", p.stderr.String())
	}
}

func TestFailFastWhenNothingFailsRunsEverythingAndExitsZero(t *testing.T) {
	env := failFastEnv(t)
	p := start(t, env, "", "-m", "1", "--fail-fast", "-x", env.FakeSSH, "-f", hostsFile(t, "ok", "web3"), "cmd")
	if code := p.wait(t); code != 0 || p.stderr.Len() != 0 || env.State.Attempts("web3") != 1 {
		t.Errorf("exit %d, stderr %q, web3 ran %d times", code, p.stderr.String(), env.State.Attempts("web3"))
	}
}
