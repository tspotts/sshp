package release_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// cleanGitEnv is the environment minus every GIT_* variable. A git hook (or a
// `git rebase --exec`) sets GIT_DIR and friends, which would send the scratch
// repo's git commands to the repository this test runs in.
func cleanGitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return env
}

// scratchGit runs git in dir with a fixed identity and signing off, so the
// scratch repo behaves the same on every machine.
func scratchGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{
		"-c", "user.name=t", "-c", "user.email=t@example.invalid",
		"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false",
	}, args...)...)
	cmd.Dir = dir
	cmd.Env = cleanGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// signedTag makes a GPG-signed annotated tag with a throwaway key in its own
// GNUPGHOME, so the developer's keyring is never touched. It skips the test
// when gpg is not installed.
func signedTag(t *testing.T, repo, tag, msg string) {
	t.Helper()
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg not installed")
	}
	home := gpgHome(t)
	cmd := exec.Command("git",
		"-c", "user.name=t", "-c", "user.email=t@example.invalid",
		"-c", "user.signingkey=t@example.invalid", "-c", "gpg.format=openpgp", "-c", "gpg.program=gpg",
		"tag", "-s", tag, "-m", msg)
	cmd.Dir = repo
	cmd.Env = append(cleanGitEnv(), "GNUPGHOME="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git tag -s: %v\n%s", err, out)
	}
}

// gpgHome returns a GNUPGHOME holding one passphrase-less key. It lives under
// a short path because gpg's agent socket path has a length limit.
func gpgHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sshpg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		kill := exec.Command("gpgconf", "--kill", "gpg-agent")
		kill.Env = append(cleanGitEnv(), "GNUPGHOME="+dir)
		_ = kill.Run()
		_ = os.RemoveAll(dir)
	})
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("gpg", "--batch", "--passphrase", "", "--quick-gen-key",
		"t@example.invalid", "ed25519", "sign", "never")
	cmd.Env = append(cleanGitEnv(), "GNUPGHOME="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot make a throwaway gpg key: %v\n%s", err, out)
	}
	return dir
}

func ptr(s string) *string { return &s }

// TestReleaseNotesScript: the release workflow takes the release notes from an
// annotated tag's message via scripts/release-notes.sh. A lightweight tag
// (whose "message" git reports as its commit's) and a tag whose message is
// empty or blank, signed or not, must fail before anything is published,
// because the notes would be wrong or empty. A message that passes is written
// verbatim: its line and paragraph layout survives and a signed tag's
// signature does not.
func TestReleaseNotesScript(t *testing.T) {
	script, err := filepath.Abs("../../scripts/release-notes.sh")
	if err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	scratchGit(t, repo, "init", "-q", ".")
	scratchGit(t, repo, "commit", "-q", "--allow-empty", "-m", "the commit message, not release notes")
	scratchGit(t, repo, "tag", "-a", "v1.0.0", "-m", "Highlights\n\n- one thing\n- another")
	scratchGit(t, repo, "tag", "-a", "v1.0.1", "-m", "")
	// Git's default cleanup strips whitespace-only messages down to empty, so
	// keep them verbatim or this case would just repeat v1.0.1.
	scratchGit(t, repo, "tag", "-a", "--cleanup=verbatim", "v1.0.2", "-m", "  \n\t ")
	scratchGit(t, repo, "tag", "v1.0.3")
	scratchGit(t, repo, "tag", "-a", "v1.0.7", "-m", "- fix A\n- fix B\n\nSecond paragraph\n- fix C")

	cases := []struct {
		name, tag string
		signedMsg *string // when set, the subtest first makes tag a signed tag with this message
		wantOK    bool
		wantNotes string // substring of the notes file when wantOK
		wantErr   string // substring of stderr otherwise
	}{
		{"annotated with a message", "v1.0.0", nil, true, "Highlights\n\n- one thing\n- another", ""},
		{"first paragraph keeps its lines", "v1.0.7", nil, true, "- fix A\n- fix B\n\nSecond paragraph\n- fix C", ""},
		{"annotated with an empty message", "v1.0.1", nil, false, "", "has no message"},
		{"annotated with a blank message", "v1.0.2", nil, false, "", "has no message"},
		{"lightweight", "v1.0.3", nil, false, "", "is not annotated"},
		{"signed with an empty message", "v1.0.4", ptr(""), false, "", "has no message"},
		{"signed with a message", "v1.0.6", ptr("Signed notes\n\n- a\n- b"), true, "Signed notes\n\n- a\n- b", ""},
		{"missing", "v9.9.9", nil, false, "", "is not annotated"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// Made here, not before the loop: without gpg only these subtests skip.
			if c.signedMsg != nil {
				signedTag(t, repo, c.tag, *c.signedMsg)
			}
			out := filepath.Join(t.TempDir(), "release-notes.md")
			cmd := exec.Command("bash", script, c.tag, out)
			cmd.Dir = repo
			cmd.Env = cleanGitEnv()
			var stderr strings.Builder
			cmd.Stderr = &stderr
			runErr := cmd.Run()

			if !c.wantOK {
				if runErr == nil {
					t.Fatalf("script succeeded for %s, want it to fail", c.tag)
				}
				if !strings.Contains(stderr.String(), c.wantErr) {
					t.Errorf("stderr = %q, want it to contain %q", stderr.String(), c.wantErr)
				}
				return
			}
			if runErr != nil {
				t.Fatalf("script failed for %s: %v\n%s", c.tag, runErr, stderr.String())
			}
			b, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(b), c.wantNotes) {
				t.Errorf("notes = %q, want it to contain %q", b, c.wantNotes)
			}
			if strings.Contains(string(b), "BEGIN PGP") {
				t.Errorf("notes %q contain the signature", b)
			}
			if strings.Contains(string(b), "the commit message") {
				t.Errorf("notes %q contain the commit message", b)
			}
		})
	}
}
