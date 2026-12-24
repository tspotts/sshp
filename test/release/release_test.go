// Package release checks the release pipeline's configuration against the
// invariants ticket #22 sets: the goreleaser config, the tag-triggered release
// workflow and the PR checks in CI. It reads the files as text; it does not run
// goreleaser (the snapshot build in CI and by hand does that).
package release

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func read(t *testing.T, rel ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, rel...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// code drops whole-line comments, so a commented-out setting cannot satisfy or
// violate a check.
func code(s string) string {
	var keep []string
	for _, line := range strings.Split(s, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, "\n")
}

func requireAll(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q", what, w)
		}
	}
}

func TestGoreleaserConfig(t *testing.T) {
	c := code(read(t, ".goreleaser.yaml"))
	requireAll(t, ".goreleaser.yaml", c,
		"version: 2",
		"main: ./cmd/sshp",
		"goos: [darwin, linux]",
		"goarch: [amd64, arm64]",
		"-X main.version=",
		"homebrew_casks:",
		"name: sshp",
		"directory: Casks",
		"name: homebrew-sshp",
		"owner: tspotts",
		`token: "{{ .Env.HOMEBREW_TAP_TOKEN }}"`,
		"binaries: [sshp]",
		"checksum:",
	)
	if regexp.MustCompile(`(?m)^brews:`).MatchString(c) {
		t.Error("use homebrew_casks; brews is deprecated")
	}
	if strings.Contains(c, "custom_block") || strings.Contains(c, "PrivateRepository") {
		t.Error("the repository is public: no private-download custom_block")
	}
}

// TestReleaseNotesComeFromTheTagMessage: goreleaser's generated changelog is
// off; the annotated tag's message is the release notes, and a tag without one
// fails the release instead of publishing an empty body.
func TestReleaseNotesComeFromTheTagMessage(t *testing.T) {
	c := code(read(t, ".goreleaser.yaml"))
	requireAll(t, ".goreleaser.yaml", c, "changelog:", "disable: true")
	w := code(read(t, ".github", "workflows", "release.yml"))
	requireAll(t, "release.yml", w,
		"%(contents)",
		"--release-notes=${{ runner.temp }}/release-notes.md",
		"gh release edit",
		"--notes-file",
		"has no message",
		"cat-file -t",
		"is not annotated",
		"grep -q '[^[:space:]]'",
	)
	if strings.Index(w, "%(contents)") > strings.Index(w, "goreleaser/goreleaser-action") {
		t.Error("release.yml must read the tag message before goreleaser runs")
	}
}

// TestCaskClearsQuarantine: the binary is unsigned, so the cask must remove the
// quarantine flag after install, on macOS only.
func TestCaskClearsQuarantine(t *testing.T) {
	c := code(read(t, ".goreleaser.yaml"))
	requireAll(t, ".goreleaser.yaml", c,
		"install_steps:",
		"on_macos do",
		`run "/usr/bin/xattr", args: ["-dr", "com.apple.quarantine", "{{ `+"`{{staged_path}}`"+` }}/sshp"]`,
	)
}

func TestReleaseWorkflow(t *testing.T) {
	w := code(read(t, ".github", "workflows", "release.yml"))
	requireAll(t, "release.yml", w,
		`tags: ["v*"]`,
		"fetch-depth: 0",
		`version: "~> v2"`,
		"args: release --clean",
		"GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}",
		"HOMEBREW_TAP_TOKEN: ${{ secrets.HOMEBREW_TAP_TOKEN }}",
		"contents: write",
	)
	// Only a v* tag push may start it: no branch push, PR, dispatch or schedule.
	on := w[strings.Index(w, "\non:"):strings.Index(w, "\npermissions:")]
	for _, banned := range []string{"branches", "pull_request", "workflow_dispatch", "schedule", "workflow_run"} {
		if strings.Contains(on, banned) {
			t.Errorf("release.yml trigger mentions %q; it must run on v* tags only", banned)
		}
	}
	if n := strings.Count(on, "push:"); n != 1 {
		t.Errorf("release.yml has %d push triggers, want 1", n)
	}
	// The tag is the only source of the version, so a snapshot must not slip in.
	if strings.Contains(w, "--snapshot") {
		t.Error("release.yml must publish for real, not build a snapshot")
	}
}

// TestPRChecksNeverPublish: CI validates the config and builds a snapshot, and
// every goreleaser release it runs is a snapshot that skips publishing.
func TestPRChecksNeverPublish(t *testing.T) {
	c := code(read(t, ".github", "workflows", "ci.yml"))
	requireAll(t, "ci.yml", c, "args: check")
	runs := regexp.MustCompile(`args: (release[^\n]*)`).FindAllStringSubmatch(c, -1)
	if len(runs) == 0 {
		t.Fatal("ci.yml has no goreleaser snapshot build")
	}
	for _, m := range runs {
		for _, want := range []string{"--snapshot", "--clean", "--skip=publish"} {
			if !strings.Contains(m[1], want) {
				t.Errorf("ci.yml runs goreleaser %q without %s", m[1], want)
			}
		}
	}
	if strings.Contains(c, "macos-latest") {
		t.Error("macOS CI is deliberately off; do not re-enable it for the release checks")
	}
	if strings.Contains(c, "HOMEBREW_TAP_TOKEN") {
		t.Error("PR builds must not see the tap token")
	}
}

// TestActionsArePinnedBySHA: every third-party action is pinned to a full
// commit SHA, in every workflow.
func TestActionsArePinnedBySHA(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.yml"))
	if err != nil || len(files) < 2 {
		t.Fatalf("workflows not found: %v %v", files, err)
	}
	pinned := regexp.MustCompile(`uses: [\w./-]+@[0-9a-f]{40}( |$)`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(code(string(b)), "\n") {
			if strings.Contains(line, "uses:") && !pinned.MatchString(line) {
				t.Errorf("%s: action not pinned by SHA: %s", filepath.Base(f), strings.TrimSpace(line))
			}
		}
	}
}

// TestReleaseNoteDocumentsFirstTag: the maintainer note says how to cut v0.1.0
// and names the prerequisites.
func TestReleaseNoteDocumentsFirstTag(t *testing.T) {
	n := read(t, "docs", "releasing.md")
	requireAll(t, "docs/releasing.md", n,
		"v0.1.0",
		"HOMEBREW_TAP_TOKEN",
		"tspotts/homebrew-sshp",
		"git tag -a v0.1.0",
		"git push origin v0.1.0",
		"goreleaser release --snapshot --clean --skip=publish",
	)
}
