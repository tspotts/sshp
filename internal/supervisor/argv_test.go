package supervisor_test

import (
	"slices"
	"testing"

	"github.com/tspotts/sshp/internal/supervisor"
)

func TestArgv(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts supervisor.Options
		dest string
		want []string
	}{
		{
			name: "minimal",
			opts: supervisor.Options{Command: []string{"uptime"}},
			dest: "h",
			want: []string{"h", "uptime"},
		},
		{
			name: "fixed order whatever the field order",
			opts: supervisor.Options{
				Port: "22", Login: "u", Identities: []string{"a", "b"}, Quiet: true,
				SSHOptions: []string{"X=1", "BatchMode=yes"}, Command: []string{"ls", "-l", "a b"},
			},
			dest: "ssh://h",
			want: []string{"-o", "X=1", "-o", "BatchMode=yes", "-q", "-i", "a", "-i", "b", "-l", "u", "-p", "22", "ssh://h", "ls", "-l", "a b"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := supervisor.Argv(tc.opts, tc.dest); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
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
