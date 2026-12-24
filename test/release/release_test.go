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

// TestReleaseNotesComeFromTheTagMessage: goreleaser's changelog pipe is left
// enabled (disabling it skips loading --release-notes, so the release would be
// published empty); the annotated tag's message is the release notes, read by
// scripts/release-notes.sh (tested in release_notes_test.go), and a tag without
// one fails the release instead of publishing an empty body.
func TestReleaseNotesComeFromTheTagMessage(t *testing.T) {
	c := code(read(t, ".goreleaser.yaml"))
	if strings.Contains(c, "changelog:") {
		t.Error(".goreleaser.yaml must not configure changelog: disable skips loading --release-notes")
	}
	w := code(read(t, ".github", "workflows", "release.yml"))
	requireAll(t, "release.yml", w,
		`scripts/release-notes.sh "${GITHUB_REF_NAME}" "${RUNNER_TEMP}/release-notes.md"`,
		"--release-notes=${{ runner.temp }}/release-notes.md",
	)
	// The logic lives in the script, where it is tested; an inline copy would drift.
	if strings.Contains(w, "%(contents)") {
		t.Error("release.yml reads the tag message itself; it must call scripts/release-notes.sh")
	}
	if strings.Index(w, "scripts/release-notes.sh") > strings.Index(w, "goreleaser/goreleaser-action") {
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

// justRecipes returns the recipe names a justfile defines. A recipe is a line
// that starts in column 0 with a name, optional parameters and a colon that is
// not part of ":=" (which makes it a setting or an assignment instead).
func justRecipes(justfile string) map[string]bool {
	re := regexp.MustCompile(`(?m)^@?([A-Za-z_][\w-]*)[^:\n]*:(?:[^=]|$)`)
	names := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(code(justfile), -1) {
		names[m[1]] = true
	}
	return names
}

// ciRunCommands returns the commands of every `run:` step in a workflow, one
// entry per command line. A block scalar (`run: |`) contributes each of its
// lines. It is a line scanner, not a YAML parser: it relies on this repo's
// workflows being written one `run:` key per step.
func ciRunCommands(workflow string) []string {
	var cmds []string
	lines := strings.Split(code(workflow), "\n")
	indent := func(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }
	for i := 0; i < len(lines); i++ {
		t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), "- "))
		if !strings.HasPrefix(t, "run:") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(t, "run:"))
		if val != "|" && val != ">" {
			cmds = append(cmds, val)
			continue
		}
		base := indent(lines[i])
		for i+1 < len(lines) && (strings.TrimSpace(lines[i+1]) == "" || indent(lines[i+1]) > base) {
			i++
			if c := strings.TrimSpace(lines[i]); c != "" {
				cmds = append(cmds, c)
			}
		}
	}
	return cmds
}

// TestCIRunsOnlyJustRecipes: CI has no copy of the project's commands. Every
// run: line is either a trivial shell builtin or `just <recipe>...` naming
// recipes the justfile defines, and every job that calls just installs it.
func TestCIRunsOnlyJustRecipes(t *testing.T) {
	ci := read(t, ".github", "workflows", "ci.yml")
	recipes := justRecipes(read(t, "justfile"))
	// What CI needs from the justfile; a rename here would break CI silently
	// until the next push.
	for _, want := range []string{"tidy", "vet", "fmt", "lint", "shellcheck", "test", "cross", "flake", "release-check"} {
		if !recipes[want] {
			t.Errorf("justfile lacks the recipe %q that ci.yml calls", want)
		}
	}
	builtins := map[string]bool{"echo": true, "true": true, "cd": true, "exit": true}
	calls := 0
	for _, cmd := range ciRunCommands(ci) {
		f := strings.Fields(cmd)
		if len(f) == 0 || builtins[f[0]] {
			continue
		}
		if f[0] != "just" || len(f) < 2 {
			t.Errorf("ci.yml runs %q; run a just recipe instead, so local runs and CI share one definition", cmd)
			continue
		}
		for _, name := range f[1:] {
			calls++
			if !recipes[name] {
				t.Errorf("ci.yml runs `%s`, but the justfile has no recipe %q", cmd, name)
			}
		}
	}
	if calls == 0 {
		t.Error("ci.yml calls no just recipes")
	}
	// A job that calls just must install it, pinned to an exact version.
	if !regexp.MustCompile(`(?m)^  JUST_VERSION: "?\d+\.\d+\.\d+"?$`).MatchString(code(ci)) {
		t.Error("ci.yml must pin just to an exact version in env: JUST_VERSION")
	}
	jobs := regexp.MustCompile(`(?m)^  [\w-]+:\n`).Split(code(ci), -1)[1:]
	for _, job := range jobs {
		if len(ciRunCommands(job)) > 0 && !strings.Contains(job, "tool: just@${{ env.JUST_VERSION }}") {
			t.Errorf("a ci.yml job runs commands but does not install a pinned just:\n%s", job)
		}
	}
}

// TestPRChecksNeverPublish: CI validates the config and builds a snapshot by
// running `just release-check`, and every goreleaser release that recipe runs
// is a snapshot that skips publishing.
func TestPRChecksNeverPublish(t *testing.T) {
	c := code(read(t, ".github", "workflows", "ci.yml"))
	if !regexp.MustCompile(`run: just release-check\s*$`).MatchString(c[strings.Index(c, "release-check:"):]) {
		t.Error("ci.yml's release-check job must run `just release-check`")
	}
	// goreleaser is only installed in ci.yml; the commands live in the justfile.
	if strings.Contains(c, "goreleaser release") || regexp.MustCompile(`args:\s*release`).MatchString(c) {
		t.Error("ci.yml must not run goreleaser release itself; the justfile's release-check recipe does")
	}
	if !regexp.MustCompile(`install-only:\s*true`).MatchString(c) {
		t.Error("ci.yml must install goreleaser with install-only: true, not let the action run it")
	}
	j := code(read(t, "justfile"))
	requireAll(t, "justfile", j, "goreleaser check")
	runs := regexp.MustCompile(`goreleaser release([^\n]*)`).FindAllStringSubmatch(j, -1)
	if len(runs) == 0 {
		t.Fatal("justfile has no goreleaser snapshot build")
	}
	for _, m := range runs {
		for _, want := range []string{"--snapshot", "--clean", "--skip=publish"} {
			if !strings.Contains(m[1], want) {
				t.Errorf("justfile runs goreleaser release%s without %s", m[1], want)
			}
		}
	}
	// macOS is back on for the test and flake jobs (one matrix entry each).
	if got := strings.Count(c, "[ubuntu-latest, macos-latest]"); got != 2 {
		t.Errorf("ci.yml's test and flake matrices must both be [ubuntu-latest, macos-latest]; found %d", got)
	}
	// ...but the release-check job builds a snapshot and stays on ubuntu.
	if rc := c[strings.Index(c, "release-check:"):]; strings.Contains(rc, "macos") {
		t.Error("the release-check job must stay on ubuntu-latest")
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
