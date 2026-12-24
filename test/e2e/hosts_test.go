package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// Hosts input and display names, through the real binary: -t, long comment
// lines, and a closed stdin.

// destinations are the forms -t treats differently: DNS names are cut at the
// first dot, IP literals never are, and "user@" and "ssh://" are dropped.
var destinations = []struct{ dest, trimmed string }{
	{"web1.example.com", "web1"},
	{"deploy@web2.example.com", "web2"},
	{"ssh://web3.example.com:2222", "web3"},
	{"ssh://deploy@web4.example.com", "web4"},
	{"10.0.0.5", "10.0.0.5"},
	{"root@192.168.1.1", "192.168.1.1"},
	{"ssh://root@10.1.2.3:22", "10.1.2.3:22"},
	{"[2001:db8::1]", "[2001:db8::1]"},
	{"ssh://[2001:db8::2]:22", "[2001:db8::2]:22"},
	{"plain", "plain"},
}

func TestTrimShortensDNSNamesButNotIPsAndDropsUserAndScheme(t *testing.T) {
	sc := fakessh.Scenario{}
	var dests []string
	for _, d := range destinations {
		sc[d.dest] = [][]fakessh.Step{{fakessh.Stdout("ok")}}
		dests = append(dests, d.dest)
	}
	for _, trim := range []bool{true, false} {
		env := testutil.NewEnv(t, fakesshBin, sc)
		args := []string{"-m", "1", "-x", env.FakeSSH, "-f", hostsFile(t, dests...)}
		if trim {
			args = append(args, "-t")
		}
		p := start(t, env, "", append(args, "cmd")...)
		if code := p.wait(t); code != 0 {
			t.Fatalf("trim=%v: exit %d, stderr %q", trim, code, p.stderr.String())
		}
		var want strings.Builder
		for _, d := range destinations {
			label := d.dest
			if trim {
				label = d.trimmed
			}
			want.WriteString("[" + label + "] ok\n")

			// Only the display name changes: ssh is given the whole destination.
			argv, err := env.State.Argv(d.dest, 1)
			if err != nil || !strings.Contains(strings.Join(argv, " "), " "+d.dest+" cmd") {
				t.Errorf("trim=%v: argv for %s is %q (%v)", trim, d.dest, argv, err)
			}
		}
		if p.stdout.String() != want.String() {
			t.Errorf("trim=%v: stdout\n%q\nwant\n%q", trim, p.stdout.String(), want.String())
		}
	}
}

func TestTrimLabelsAppearInJoinAndExitLines(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
		"deploy@web1.example.com": {{fakessh.Stdout("same")}},
		"10.0.0.5":                {{fakessh.Stdout("same")}},
	})
	hosts := hostsFile(t, "deploy@web1.example.com", "10.0.0.5")
	p := start(t, env, "", "-t", "-j", "-e", "-c", "off", "-x", env.FakeSSH, "-f", hosts, "cmd")
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, p.stderr.String())
	}
	if !strings.Contains(p.stdout.String(), "hosts (2/2): web1 10.0.0.5\nsame\n") {
		t.Errorf("stdout lacks the trimmed host list:\n%s", p.stdout.String())
	}
	out := normaliseElapsed(p.stdout.String())
	for _, want := range []string{"[web1] exited: 0 (T ms)", "[10.0.0.5] exited: 0 (T ms)"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

// Upstream died on any hosts line over 253 bytes, comments included. Ours
// reads lines of any length, so a huge comment is ignored like a short one.
func TestLongCommentLinesInTheHostsFileAreIgnored(t *testing.T) {
	long := strings.Repeat("x", 2<<20)
	hosts := "# " + long + "\nweb1\n    # " + long + "\n\nweb2\n#" + long // no final newline
	for _, viaStdin := range []bool{false, true} {
		env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{
			"web1": {{fakessh.Stdout("one")}},
			"web2": {{fakessh.Stdout("two")}},
		})
		args := []string{"-x", env.FakeSSH, "-m", "1", "cmd"}
		stdin := ""
		if viaStdin {
			stdin = hosts
		} else {
			path := filepath.Join(t.TempDir(), "hosts")
			if err := os.WriteFile(path, []byte(hosts), 0o644); err != nil {
				t.Fatal(err)
			}
			args = append([]string{"-f", path}, args...)
		}
		p := start(t, env, stdin, args...)
		if code := p.wait(t); code != 0 {
			t.Fatalf("stdin=%v: exit %d, stderr %.200q", viaStdin, code, p.stderr.String())
		}
		if p.stdout.String() != "[web1] one\n[web2] two\n" {
			t.Errorf("stdin=%v: stdout %q", viaStdin, p.stdout.String())
		}
	}
}

// Upstream's issues 32 and 33: with fd 0 closed, a child could end up with
// sshp's own descriptor as its stdin. Children must get /dev/null whatever
// state sshp's stdin is in.
func TestChildStdinIsDevNullWhenSshpWasStartedWithStdinClosed(t *testing.T) {
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{fakessh.ReportStdin()}}})
	// sh closes fd 0 and then becomes sshp.
	cmd := exec.Command("sh", "-c", `exec "$0" "$@" <&-`, sshpBin, "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "cat")
	cmd.Env = env.Environ()
	guardProcessGroup(t, cmd)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v, output %q", err, out)
	}
	if string(out) != "[h] stdin: /dev/null\n" {
		t.Errorf("stdout %q", out)
	}
}
