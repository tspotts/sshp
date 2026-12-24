package e2e

import (
	"regexp"
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// Presentation flags: -a, -s, -e, -d, -c and NO_COLOR, driven through the
// real binary. Byte-exact goldens use -m 1 so the Targets run one after the
// other; the elapsed time of -e lines is the only thing normalised.

// elapsedRe matches the milliseconds of an -e line, coloured or not.
var elapsedRe = regexp.MustCompile(`(\(\x1b\[0;35m|\()\d+`)

func normaliseElapsed(s string) string { return elapsedRe.ReplaceAllString(s, "${1}T") }

// twoTargets is a scenario with output on both streams and a failure.
func twoTargets(t *testing.T) *testutil.Env {
	return testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"web1": {{fakessh.Stdout("up 1 day", ""), fakessh.Stderr("warning: disk")}},
		"web2": {{fakessh.Stdout("up 2 days"), fakessh.Exit(3)}},
	})
}

func runTwo(t *testing.T, env *testutil.Env, extra ...string) *proc {
	t.Helper()
	args := append([]string{"-m", "1", "-x", env.FakeSSH, "-f", hostsFile(t, "web1", "web2")}, extra...)
	return start(t, env, "", append(args, "uptime")...)
}

func TestColourOnGolden(t *testing.T) {
	env := twoTargets(t)
	p := runTwo(t, env, "-c", "on")
	if code := p.wait(t); code != 1 {
		t.Fatalf("exit %d", code)
	}
	testutil.Golden(t, "colour-on.stdout.golden", p.stdout.Bytes())
	testutil.Golden(t, "colour-on.stderr.golden", p.stderr.Bytes())
}

func TestColourOffAndAutoArePlainWhenPiped(t *testing.T) {
	want := "[web1] up 1 day\n[web1] \n[web2] up 2 days\n"
	for _, args := range [][]string{{"-c", "off"}, {"-c", "auto"}, {}} {
		p := runTwo(t, twoTargets(t), args...)
		p.wait(t)
		if p.stdout.String() != want || p.stderr.String() != "[web1] warning: disk\n" {
			t.Errorf("%q: stdout %q stderr %q", args, p.stdout.String(), p.stderr.String())
		}
	}
}

func TestNoColourEnvironmentVariable(t *testing.T) {
	// Not a terminal here, so only the explicit settings are distinguishable:
	// NO_COLOR must not beat an explicit -c on.
	env := twoTargets(t)
	environ := append(env.Environ(), "NO_COLOR=1")
	args := []string{"-m", "1", "-x", env.FakeSSH, "-f", hostsFile(t, "web1", "web2")}

	p := startWithEnviron(t, environ, "", append(args, "-c", "on", "uptime")...)
	p.wait(t)
	if !strings.Contains(p.stdout.String(), "\x1b[0;32m") {
		t.Errorf("-c on with NO_COLOR: stdout %q", p.stdout.String())
	}
	p = startWithEnviron(t, environ, "", append(args, "uptime")...)
	p.wait(t)
	if strings.Contains(p.stdout.String(), "\x1b[") {
		t.Errorf("NO_COLOR alone: stdout %q", p.stdout.String())
	}
}

func TestAnonymousHidesPrefix(t *testing.T) {
	p := runTwo(t, twoTargets(t), "-a")
	p.wait(t)
	if p.stdout.String() != "up 1 day\n\nup 2 days\n" || p.stderr.String() != "warning: disk\n" {
		t.Errorf("stdout %q stderr %q", p.stdout.String(), p.stderr.String())
	}
}

func TestSilentDiscardsChildOutputButKeepsExitLines(t *testing.T) {
	p := runTwo(t, twoTargets(t), "-s", "-e")
	if code := p.wait(t); code != 1 {
		t.Errorf("exit %d", code)
	}
	if got, want := normaliseElapsed(p.stdout.String()), "[web1] exited: 0 (T ms)\n[web2] exited: 3 (T ms)\n"; got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
	if p.stderr.Len() != 0 {
		t.Errorf("stderr %q", p.stderr.String())
	}
}

func TestExitCodesGolden(t *testing.T) {
	p := runTwo(t, twoTargets(t), "-e", "-c", "on")
	p.wait(t)
	testutil.Golden(t, "exit-codes.stdout.golden", []byte(normaliseElapsed(p.stdout.String())))
}

func TestExitCodesPlainLine(t *testing.T) {
	// Upstream's golden for -e with colour off: "[label] exited: 0 (TIME ms)".
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"example-host": {{}}})
	p := start(t, env, "", "-e", "-c", "off", "-x", env.FakeSSH, "-f", hostsFile(t, "example-host"), "true")
	p.wait(t)
	if got, want := normaliseElapsed(p.stdout.String()), "[example-host] exited: 0 (T ms)\n"; got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
}

func TestDebugGoesToStderr(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{fakessh.Stdout("out")}}})
	p := start(t, env, "", "-d", "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "echo", "hi")
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if p.stdout.String() != "[h] out\n" {
		t.Errorf("stdout %q: debug output must stay off stdout", p.stdout.String())
	}
	for _, want := range []string{
		"[sshp] hosts (1): [ 'h' ]\n",
		"[sshp] remote command: [ 'echo' 'hi' ]\n",
		"[sshp] mode: line\n",
		"[sshp] max-jobs: 50\n",
		" h spawned\n",
		" h exited: 0 (",
		"[sshp] finished (",
	} {
		if !strings.Contains(p.stderr.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, p.stderr.String())
		}
	}
}

func TestCarriageReturnsAndUTF8PassThroughIntact(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{
		fakessh.Write("stdout", "dos\r\nprogress 50%\rprogress 100%\n"),
		fakessh.Stdout("caf\u00e9 \u2603 \u65e5\u672c\u8a9e \U0001F600"),
		fakessh.Write("stderr", "err \u00fc\r\n"),
	}}})
	p := start(t, env, "", "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "cmd")
	p.wait(t)
	want := "[h] dos\r\n[h] progress 50%\rprogress 100%\n[h] caf\u00e9 \u2603 \u65e5\u672c\u8a9e \U0001F600\n"
	if p.stdout.String() != want || p.stderr.String() != "[h] err \u00fc\r\n" {
		t.Errorf("stdout %q stderr %q", p.stdout.String(), p.stderr.String())
	}
}

func TestCarriageReturnsAndUTF8SurviveColour(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{fakessh.Write("stdout", "a\r\n\u00e9\n")}}})
	p := start(t, env, "", "-c", "on", "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "cmd")
	p.wait(t)
	want := "[\x1b[0;36mh\x1b[0m] \x1b[0;32ma\r\n\x1b[0m[\x1b[0;36mh\x1b[0m] \x1b[0;32m\u00e9\n\x1b[0m"
	if p.stdout.String() != want {
		t.Errorf("stdout %q, want %q", p.stdout.String(), want)
	}
}
