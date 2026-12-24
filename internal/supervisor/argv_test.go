package supervisor_test

import (
	"fmt"
	"slices"
	"syscall"
	"testing"

	"github.com/tspotts/sshp/internal/supervisor"
)

func TestArgv(t *testing.T) {
	for _, tc := range []struct {
		name   string
		opts   supervisor.Options
		target string
		want   []string
	}{
		{
			name:   "minimal",
			opts:   supervisor.Options{Command: []string{"uptime"}},
			target: "h",
			want:   []string{"h", "uptime"},
		},
		{
			name: "fixed order whatever the field order",
			opts: supervisor.Options{
				Port: "22", Login: "u", Identities: []string{"a", "b"}, Quiet: true,
				SSHOptions: []string{"X=1", "BatchMode=yes"}, Command: []string{"ls", "-l", "a b"},
			},
			target: "ssh://h",
			want:   []string{"-o", "X=1", "-o", "BatchMode=yes", "-q", "-i", "a", "-i", "b", "-l", "u", "-p", "22", "ssh://h", "ls", "-l", "a b"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := supervisor.Argv(tc.opts, tc.target); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// Upstream refuses more than 253 remote words or 126 -o options (its argv
// array is fixed at 256). Ours has no such cap, so the boundaries upstream
// tested (253/254 and 126/127) and well beyond them all pass through.
func TestArgvHasNoArgumentCaps(t *testing.T) {
	for _, n := range []int{126, 127, 253, 254, 1000} {
		var words, options, identities []string
		for i := range n {
			words = append(words, fmt.Sprintf("w%d", i))
			options = append(options, fmt.Sprintf("O%d=1", i))
			identities = append(identities, fmt.Sprintf("key%d", i))
		}
		got := supervisor.Argv(supervisor.Options{Command: words, SSHOptions: options, Identities: identities}, "h")
		if want := 2*n + 2*n + 1 + n; len(got) != want {
			t.Fatalf("%d of each: argv has %d entries, want %d", n, len(got), want)
		}
		if tail := got[len(got)-n-1:]; tail[0] != "h" || !slices.Equal(tail[1:], words) {
			t.Errorf("%d of each: Target and remote words were not kept in order", n)
		}
	}
}

func TestArgvKeepsEmptyAndSpacedWordsAsSingleEntries(t *testing.T) {
	got := supervisor.Argv(supervisor.Options{Command: []string{"echo", "", "a b", "\"c\"", "$HOME", "*"}}, "h")
	if want := []string{"h", "echo", "", "a b", "\"c\"", "$HOME", "*"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestExitCode(t *testing.T) {
	boom := supervisor.ErrProgramNotFound
	for _, tc := range []struct {
		name string
		res  supervisor.Result
		err  error
		want int
	}{
		{"all succeeded", supervisor.Result{}, nil, 0},
		{"a target failed", supervisor.Result{Failed: 2}, nil, 1},
		{"run error", supervisor.Result{}, boom, 3},
		{"run error beats target failures", supervisor.Result{Failed: 1}, boom, 3},
		{"interrupted", supervisor.Result{Interrupted: true}, nil, 4},
		{"interrupted beats target failures", supervisor.Result{Interrupted: true, Failed: 2}, nil, 4},
		{"run error beats interrupted", supervisor.Result{Interrupted: true}, boom, 3},
		{"run error beats interrupted and target failures", supervisor.Result{Interrupted: true, Failed: 1}, boom, 3},
		{"closed stdout is an interrupt", supervisor.Result{}, fmt.Errorf("writing output: %w", syscall.EPIPE), 4},
		{"closed stdout beats target failures", supervisor.Result{Failed: 1}, fmt.Errorf("writing output: %w", syscall.EPIPE), 4},
	} {
		if got := supervisor.ExitCode(tc.res, tc.err); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestBaseArgvIsArgvWithoutTargetAndCommand(t *testing.T) {
	opts := supervisor.Options{
		Port: "22", Quiet: true, SSHOptions: []string{"X=1"}, Command: []string{"ls"},
	}
	if got, want := supervisor.BaseArgv(opts), []string{"-o", "X=1", "-q", "-p", "22"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
