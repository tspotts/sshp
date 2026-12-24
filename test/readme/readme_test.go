// Package readme checks README.md against the tree and against `sshp -h`, so
// the Differences-from-upstream section cannot drift from what the binary
// says. It reads the README and the usage text; it does not build or run sshp.
package readme

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/cli"
	"github.com/tspotts/sshp/internal/supervisor"
)

const repoURL = "https://github.com/tspotts/sshp/blob/main/"

func readme(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestREADMELinksResolve: every relative link, and every absolute link into
// this repo's main branch, names a file that exists in the tree.
// headingAnchors returns the GitHub anchor of every heading in md: lower
// case, spaces to hyphens, punctuation dropped.
func headingAnchors(md string) map[string]bool {
	anchors := map[string]bool{}
	drop := regexp.MustCompile(`[^a-z0-9 _-]`)
	for _, line := range strings.Split(md, "\n") {
		if h := strings.TrimLeft(line, "#"); h != line && strings.HasPrefix(h, " ") {
			anchors[strings.ReplaceAll(drop.ReplaceAllString(strings.ToLower(strings.TrimSpace(h)), ""), " ", "-")] = true
		}
	}
	return anchors
}

func TestREADMELinksResolve(t *testing.T) {
	links := regexp.MustCompile(`\]\(([^)\s]+)\)`).FindAllStringSubmatch(readme(t), -1)
	if len(links) == 0 {
		t.Fatal("README has no links")
	}
	for _, m := range links {
		target := m[1]
		switch {
		case strings.HasPrefix(target, "#"):
			if !headingAnchors(readme(t))[target[1:]] {
				t.Errorf("link %q matches no heading in the README", m[1])
			}
			continue
		case strings.HasPrefix(target, repoURL):
			target = strings.TrimPrefix(target, repoURL)
		case strings.Contains(target, "://"):
			continue // external: not checked offline
		}
		target, _, _ = strings.Cut(target, "#")
		if _, err := os.Stat(filepath.Join("..", "..", target)); err != nil {
			t.Errorf("link %q does not resolve in the tree: %v", m[1], err)
		}
	}
}

// TestREADMERequiredLinks: the pieces the ticket asks for are linked.
func TestREADMERequiredLinks(t *testing.T) {
	r := readme(t)
	if !strings.HasPrefix(r, "# sshp") {
		t.Error("README must start with the title")
	}
	for _, want := range []string{
		"A Go rewrite of [sshp](https://github.com/bahamas10/sshp) by Dave Eddy",
		"GLOSSARY.md",
		"docs/adr/0001-shell-out-to-system-ssh.md",
		"docs/adr/0002-children-share-sshp-process-group.md",
		"(LICENSE)",
		"(NOTICE)",
		"brew install tspotts/sshp/sshp",
		"go install github.com/tspotts/sshp/cmd/sshp@latest",
		"GitHub Releases",
		"## Differences from upstream",
	} {
		if !strings.Contains(r, want) {
			t.Errorf("README lacks %q", want)
		}
	}
	if i := strings.Index(r, "A Go rewrite of"); i < 0 || i > 40 {
		t.Error("the upstream credit must open the README")
	}
}

// TestREADMEFlagsExistInHelp: every option the README names in code spans is
// one that `sshp -h` documents.
func TestREADMEFlagsExistInHelp(t *testing.T) {
	r := readme(t)
	// Only code spans, so prose such as "ssh -o" in a shell example is
	// judged by what sshp itself accepts.
	long := regexp.MustCompile("`(--[a-z][a-z-]+)[ =`]").FindAllStringSubmatch(r, -1)
	if len(long) == 0 {
		t.Fatal("README names no long options")
	}
	removed := map[string]bool{"--max-line-length": true} // named only to say it is gone
	for _, m := range long {
		if removed[m[1]] {
			if strings.Contains(cli.Usage, m[1]) {
				t.Errorf("README says %s is gone, but -h still documents it", m[1])
			}
			continue
		}
		if !strings.Contains(cli.Usage, m[1]) {
			t.Errorf("README names %s, which -h does not document", m[1])
		}
	}
	short := regexp.MustCompile("`(-[a-zA-Z])[ `]").FindAllStringSubmatch(r, -1)
	for _, m := range short {
		if !strings.Contains(cli.Usage, "  "+m[1]+",") && !strings.Contains(cli.Usage, "  "+m[1]+" ") {
			t.Errorf("README names %s, which -h does not document", m[1])
		}
	}
}

// TestREADMEMatchesHelp: strings the Differences section quotes from the
// behaviour must read the same in -h, so a change to one is caught in the
// other.
func TestREADMEMatchesHelp(t *testing.T) {
	r := readme(t)
	for _, s := range []string{
		"BatchMode=yes",
		"-o BatchMode=no -m 1",
		"1048576",
		"retrying (2/3): ssh exited 255",
		"skipped 2 targets: web3, web4",
		"NO_COLOR",
		"SIGTERM",
		"SIGKILL",
		"3s",
		"255",
	} {
		if !strings.Contains(cli.Usage, s) {
			t.Fatalf("test is stale: -h no longer contains %q", s)
		}
		if !strings.Contains(r, s) {
			t.Errorf("README does not mention %q, which -h does", s)
		}
	}
}

// TestREADMEExitCodes: the exit status table agrees with the supervisor.
func TestREADMEExitCodes(t *testing.T) {
	r := readme(t)
	// Each status's row must say what that status means, not just exist.
	for code, meaning := range map[int]string{
		supervisor.ExitOK:          "every Target succeeded",
		supervisor.ExitTargetFail:  "a Target failed",
		supervisor.ExitUsage:       "usage error",
		supervisor.ExitInternal:    "internal error",
		supervisor.ExitInterrupted: "interrupted",
	} {
		row := fmt.Sprintf("| %d |", code)
		var line string
		for _, l := range strings.Split(r, "\n") {
			if strings.HasPrefix(l, row) {
				line = l
			}
		}
		if line == "" {
			t.Errorf("README exit status table lacks a row starting %q", row)
		} else if !strings.Contains(line, meaning) {
			t.Errorf("README row %q does not say %q", line, meaning)
		}
	}
}

// TestREADMELinksLatestRelease: install must point at the release page, and
// must not claim that no release exists.
func TestREADMELinksLatestRelease(t *testing.T) {
	r := readme(t)
	if strings.Contains(r, "No release has been tagged yet") {
		t.Error("README still says no release has been tagged")
	}
	if !strings.Contains(r, "https://github.com/tspotts/sshp/releases/tag/v0.1.0") {
		t.Error("README must link the v0.1.0 release")
	}
}
