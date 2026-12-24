package e2e

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// Group mode (-g), through the real binary. The byte-exact goldens use -m 1;
// the concurrent run asserts each Target's lines, not their global order.

func TestGroupModeGolden(t *testing.T) {
	p := runTwo(t, twoTargets(t), "-g", "-c", "off")
	if code := p.wait(t); code != 1 {
		t.Fatalf("exit %d", code)
	}
	testutil.Golden(t, "group.stdout.golden", p.stdout.Bytes())
	testutil.Golden(t, "group.stderr.golden", p.stderr.Bytes())
}

func TestGroupModeColourAndExitCodesGolden(t *testing.T) {
	p := runTwo(t, twoTargets(t), "-g", "-c", "on", "-e")
	p.wait(t)
	testutil.Golden(t, "group-colour-e.stdout.golden", []byte(normaliseElapsed(p.stdout.String())))
	testutil.Golden(t, "group-colour-e.stderr.golden", p.stderr.Bytes())
}

func TestGroupModeAnonymousHasNoHeaders(t *testing.T) {
	p := runTwo(t, twoTargets(t), "-g", "-a")
	p.wait(t)
	if p.stdout.String() != "up 1 day\n\nup 2 days\n" || p.stderr.String() != "warning: disk\n" {
		t.Errorf("stdout %q stderr %q", p.stdout.String(), p.stderr.String())
	}
}

func TestConcurrencyGroupModeRunKeepsEachTargetsLinesUnderItsHeader(t *testing.T) {
	const targets, lines = 6, 200
	scenario := fakessh.Scenario{}
	var names []string
	for i := 1; i <= targets; i++ {
		name := fmt.Sprintf("h%d", i)
		names = append(names, name)
		scenario[name] = [][]fakessh.Step{{fakessh.Generate("stdout", lines, 0)}}
	}
	env := testutil.NewEnv(t, fakesshBin, scenario)
	p := start(t, env, "", "-g", "-c", "off", "-x", env.FakeSSH, "-f", hostsFile(t, names...), "cmd")
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, p.stderr.String())
	}

	header := regexp.MustCompile(`^\[(h\d)\]$`)
	got := map[string][]string{}
	var current string
	for _, l := range strings.Split(strings.TrimSuffix(p.stdout.String(), "\n"), "\n") {
		if m := header.FindStringSubmatch(l); m != nil {
			if m[1] == current {
				t.Fatalf("header %q repeated without another Target in between", l)
			}
			current = m[1]
			continue
		}
		if current == "" {
			t.Fatalf("line %q before any header", l)
		}
		got[current] = append(got[current], l)
	}
	var want []string
	for i := 1; i <= lines; i++ {
		want = append(want, fmt.Sprintf("line %d", i))
	}
	sort.Strings(want)
	for _, name := range names {
		g := append([]string(nil), got[name]...)
		sort.Strings(g)
		if strings.Join(g, "|") != strings.Join(want, "|") {
			t.Errorf("%s: %d lines under its headers, want the %d lines of its output", name, len(g), lines)
		}
	}
	if p.stderr.Len() != 0 {
		t.Errorf("stderr %q", p.stderr.String())
	}
}

// Upstream's issue 17: output beyond what the pipe buffers hold must not be
// cut off, in line mode (TestLargeOutputIsHandledWithoutLoss) and in group
// mode.
func TestGroupModeLargeOutputIsHandledWithoutLoss(t *testing.T) {
	const count = 200000
	env := testutil.NewEnv(t, fakesshBin, fakessh.Scenario{"h": {{fakessh.Generate("stdout", count, 0)}}})
	p := start(t, env, "", "-g", "-x", env.FakeSSH, "-f", hostsFile(t, "h"), "cmd")
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
	got := strings.Split(strings.TrimSuffix(p.stdout.String(), "\n"), "\n")
	if len(got) != count+1 || got[0] != "[h]" {
		t.Fatalf("%d lines (first %q), want a header and %d lines", len(got), got[0], count)
	}
	for i, l := range got[1:] {
		if want := fmt.Sprintf("line %d", i+1); l != want {
			t.Fatalf("line %d is %q, want %q", i+1, l, want)
		}
	}
}
