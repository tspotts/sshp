package e2e

import (
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// Join mode (-j), driven through the real binary. The summary does not
// depend on which Target finishes first, so these run at full concurrency
// and the summary can still be a byte-exact golden.

func runJoin(t *testing.T, env *testutil.Env, names []string, extra ...string) *proc {
	t.Helper()
	args := append([]string{"-j", "-x", env.FakeSSH, "-f", hostsFile(t, names...)}, extra...)
	return start(t, env, "", append(args, "uptime")...)
}

func TestJoinSummaryGolden(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"web1": {{fakessh.Stdout("load: 0.1"), fakessh.Sleep(0), fakessh.Stderr("warning: disk")}},
		"web2": {{fakessh.Stdout("load: 0.9")}},
		"web3": {{fakessh.Stdout("load: 0.1"), fakessh.Sleep(0), fakessh.Stderr("warning: disk")}},
		"web4": {{}},
		"web5": {{fakessh.Stdout("load: 0.9"), fakessh.Exit(3)}},
	})
	p := runJoin(t, env, []string{"web1", "web2", "web3", "web4", "web5"}, "-c", "off")
	if code := p.wait(t); code != 1 {
		t.Fatalf("exit %d, want 1 (web5 failed)", code)
	}
	testutil.Golden(t, "join-summary.stdout.golden", p.stdout.Bytes())
	if p.stderr.Len() != 0 {
		t.Errorf("stderr %q", p.stderr.String())
	}
}

func TestJoinSummaryColourGolden(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"web1": {{fakessh.Stdout("same")}},
		"web2": {{fakessh.Stdout("same")}},
		"web3": {{}},
	})
	p := runJoin(t, env, []string{"web1", "web2", "web3"}, "-c", "on")
	p.wait(t)
	testutil.Golden(t, "join-summary-colour.stdout.golden", p.stdout.Bytes())
}

func TestJoinConflictsExitTwoWithAMessage(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{})
	for _, other := range []string{"-g", "-s", "-a"} {
		p := start(t, env, "", "-j", other, "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "uptime")
		if code := p.wait(t); code != 2 {
			t.Errorf("-j %s: exit %d, want 2", other, code)
		}
		if got := p.stderr.String(); !strings.Contains(got, "-j cannot be combined with -g, -s or -a") || p.stdout.Len() != 0 {
			t.Errorf("-j %s: stdout %q stderr %q", other, p.stdout.String(), got)
		}
	}
}

func TestJoinDryRunSkipsTheSummary(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{})
	p := runJoin(t, env, []string{"h"}, "-n")
	if code := p.wait(t); code != 0 || p.stdout.String() != "(dry run)\n" {
		t.Errorf("exit %d stdout %q", code, p.stdout.String())
	}
}

func TestJoinOutputCap(t *testing.T) {
	// "aaaa\n" is 5 bytes of stream.
	cases := []struct {
		name string
		cap  string
		body string
	}{
		{"under", "6", "aaaa\n"},
		{"at", "5", "aaaa\n"},
		{"over", "4", "aaaa\n[truncated]\n"},
	}
	for _, c := range cases {
		env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{fakessh.Stdout("aaaa")}}})
		p := runJoin(t, env, []string{"h"}, "-c", "off", "--max-output-length", c.cap)
		p.wait(t)
		want := "finished with 1 unique result\n\nhosts (1/1): h\n" + c.body + "\n"
		if p.stdout.String() != want {
			t.Errorf("%s: stdout %q, want %q", c.name, p.stdout.String(), want)
		}
	}
}

func TestJoinDefaultCapIsOneMiB(t *testing.T) {
	const mib = 1 << 20
	line := func(n int) string { return strings.Repeat("a", n-1) + "\n" }
	sc := fakessh.Scenario{
		"exact": {{fakessh.Write("stdout", line(mib))}},
		"over":  {{fakessh.Write("stdout", line(mib)+"b\n")}},
	}
	env := testutil.NewEnv(t, fakesshBin, sc)
	p := runJoin(t, env, []string{"exact", "over"}, "-c", "off")
	p.wait(t)
	got := p.stdout.String()
	if !strings.HasPrefix(got, "finished with 2 unique results\n\nhosts (1/2): exact\n"+line(mib)+"\nhosts (1/2): over\n"+line(mib)+"[truncated]\n\n") {
		t.Errorf("unexpected summary (%d bytes), starting %.80q", len(got), got)
	}
}

func TestJoinGroupsByFullStreamPastTheCap(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"a": {{fakessh.Stdout("same", "tail one")}},
		"b": {{fakessh.Stdout("same", "tail two")}},
		"c": {{fakessh.Stdout("same", "tail one")}},
	})
	p := runJoin(t, env, []string{"a", "b", "c"}, "-c", "off", "--max-output-length", "5")
	p.wait(t)
	want := "finished with 2 unique results\n\n" +
		"hosts (2/3): a c\nsame\n[truncated]\n\n" +
		"hosts (1/3): b\nsame\n[truncated]\n\n"
	if p.stdout.String() != want {
		t.Errorf("stdout %q, want %q", p.stdout.String(), want)
	}
}

func TestMaxOutputLengthIsValidated(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{})
	for _, v := range []string{"0", "-1", "x"} {
		p := start(t, env, "", "-j", "--max-output-length", v, "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "uptime")
		if code := p.wait(t); code != 2 {
			t.Errorf("--max-output-length %s: exit %d", v, code)
		}
	}
}
