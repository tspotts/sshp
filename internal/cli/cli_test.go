package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/hosts"
)

func noEnv(string) string { return "" }

func envOf(kv map[string]string) func(string) string {
	return func(k string) string { return kv[k] }
}

// parse runs Parse with the given stdin hosts input.
func parse(t *testing.T, stdin string, args ...string) (*Config, error) {
	t.Helper()
	return Parse(args, strings.NewReader(stdin), noEnv)
}

func mustParse(t *testing.T, stdin string, args ...string) *Config {
	t.Helper()
	cfg, err := parse(t, stdin, args...)
	if err != nil {
		t.Fatalf("Parse(%q) error: %v", args, err)
	}
	return cfg
}

func TestDefaults(t *testing.T) {
	cfg := mustParse(t, "h1\nh2\n", "uname", "-a")
	want := &Config{
		Mode:            ModeLine,
		Color:           ColorAuto,
		Slots:           50,
		Exec:            "ssh",
		SSHOptions:      []string{"BatchMode=yes"},
		MaxOutputLength: 1 << 20,
		RetryDelay:      2 * time.Second,
		Targets:         []hosts.Target{{Arg: "h1", Label: "h1"}, {Arg: "h2", Label: "h2"}},
		Command:         []string{"uname", "-a"},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("got  %+v\nwant %+v", cfg, want)
	}
}

func TestFlagParsing(t *testing.T) {
	t.Run("bundled shorts and attached values", func(t *testing.T) {
		cfg := mustParse(t, "h\n", "-ae", "-m10", "-n", "-dst", "cmd")
		if !cfg.Anonymous || !cfg.ExitCodes || cfg.Slots != 10 || !cfg.DryRun ||
			!cfg.Debug || !cfg.Silent {
			t.Errorf("flags not applied: %+v", cfg)
		}
		if got := cfg.Targets[0].Label; got != "h" {
			t.Errorf("label = %q", got)
		}
	})
	t.Run("bundle ending in a value flag", func(t *testing.T) {
		cfg := mustParse(t, "h\n", "-am", "7", "cmd")
		if !cfg.Anonymous || cfg.Slots != 7 {
			t.Errorf("got %+v", cfg)
		}
	})
	t.Run("ssh passthrough", func(t *testing.T) {
		cfg := mustParse(t, "h\n", "-o", "A=1", "-i", "k1", "-oB=2", "-ik2", "-l", "root", "-p", "2222", "-q", "-x", "/bin/fakessh", "cmd")
		if !reflect.DeepEqual(cfg.SSHOptions, []string{"A=1", "B=2", "BatchMode=yes"}) {
			t.Errorf("options = %q", cfg.SSHOptions)
		}
		if !reflect.DeepEqual(cfg.Identities, []string{"k1", "k2"}) {
			t.Errorf("identities = %q", cfg.Identities)
		}
		if cfg.Login != "root" || cfg.Port != "2222" || !cfg.Quiet || cfg.Exec != "/bin/fakessh" {
			t.Errorf("got %+v", cfg)
		}
	})
	t.Run("user BatchMode wins by coming first", func(t *testing.T) {
		cfg := mustParse(t, "h\n", "-o", "BatchMode=no", "cmd")
		if !reflect.DeepEqual(cfg.SSHOptions, []string{"BatchMode=no", "BatchMode=yes"}) {
			t.Errorf("options = %q", cfg.SSHOptions)
		}
	})
	t.Run("long flags", func(t *testing.T) {
		cfg := mustParse(t, "h\n", "--anonymous", "--group", "--max-jobs=3", "--color", "on",
			"--identity", "k", "--option", "A=1", "--login=u", "--port", "22", "--quiet",
			"--exec", "x", "--exit-codes", "--silent", "--debug", "--dry-run", "--trim", "cmd")
		if cfg.Mode != ModeGroup || cfg.Slots != 3 || cfg.Color != ColorOn || cfg.Login != "u" ||
			cfg.Port != "22" || !cfg.Quiet || cfg.Exec != "x" || !cfg.ExitCodes || !cfg.Silent ||
			!cfg.Debug || !cfg.DryRun || !cfg.Anonymous {
			t.Errorf("got %+v", cfg)
		}
	})
	t.Run("added flags", func(t *testing.T) {
		cfg := mustParse(t, "h\n", "--timeout", "1m30s", "--retries", "3", "--retry-delay=500ms",
			"--fail-fast", "--max-output-length", "4096", "cmd")
		if cfg.Timeout != 90*time.Second || cfg.Retries != 3 || cfg.RetryDelay != 500*time.Millisecond ||
			!cfg.FailFast || cfg.MaxOutputLength != 4096 {
			t.Errorf("got %+v", cfg)
		}
	})
	t.Run("join mode", func(t *testing.T) {
		if cfg := mustParse(t, "h\n", "-j", "cmd"); cfg.Mode != ModeJoin {
			t.Errorf("mode = %v", cfg.Mode)
		}
	})
}

func TestParsingStopsAtFirstNonOption(t *testing.T) {
	cfg := mustParse(t, "h\n", "-a", "cmd", "-x", "", "-m", "-h", "--bogus")
	if !cfg.Anonymous || cfg.Exec != "ssh" {
		t.Errorf("options after the command were parsed: %+v", cfg)
	}
	want := []string{"cmd", "-x", "", "-m", "-h", "--bogus"}
	if !reflect.DeepEqual(cfg.Command, want) {
		t.Errorf("command = %q, want %q", cfg.Command, want)
	}
}

func TestDoubleDash(t *testing.T) {
	cfg := mustParse(t, "h\n", "-a", "--", "-notflag", "-h")
	if !reflect.DeepEqual(cfg.Command, []string{"-notflag", "-h"}) || !cfg.Anonymous {
		t.Errorf("got %+v", cfg)
	}
}

func TestHelpWins(t *testing.T) {
	cases := [][]string{
		{"-h"},
		{"--help"},
		{"-ah"},
		{"-Z", "-h"},
		{"--bogus", "--help"},
		{"-h", "-Z"},
		{"-c", "purple", "-h"},
		{"-m", "0", "-h"},
		{"-g", "-j", "-h"},
		{"-j", "-a", "-h", "cmd"},
		{"-f", "/no/such/file", "-h"},
		{"-m", "abc", "--help"},
	}
	for _, args := range cases {
		_, err := parse(t, "", args...)
		if !errors.Is(err, ErrHelp) {
			t.Errorf("Parse(%q) error = %v, want ErrHelp", args, err)
		}
	}
}

func TestHelpIsNotTakenFromValuesOrCommand(t *testing.T) {
	// "-h" consumed as a value, or after the command, is not a help request.
	cfg := mustParse(t, "h\n", "-o", "-h", "cmd", "-h")
	if !reflect.DeepEqual(cfg.SSHOptions, []string{"-h", "BatchMode=yes"}) ||
		!reflect.DeepEqual(cfg.Command, []string{"cmd", "-h"}) {
		t.Errorf("got %+v", cfg)
	}
	if _, err := parse(t, "h\n", "--", "-h"); errors.Is(err, ErrHelp) {
		t.Error("-h after -- treated as help")
	}
	if _, err := parse(t, "h\n", "cmd", "--help"); errors.Is(err, ErrHelp) {
		t.Error("--help after the command treated as help")
	}
}

// A help flag given an explicit false value asks for no help; the pre-scan
// must agree with the flag parser about that.
func TestHelpWithAFalseValueIsNotAHelpRequest(t *testing.T) {
	for _, flag := range []string{"--help=false", "-h=false"} {
		cfg, err := parse(t, "h\n", flag, "cmd")
		if errors.Is(err, ErrHelp) {
			t.Errorf("%s treated as a help request", flag)
		} else if err != nil {
			t.Errorf("%s cmd: %v", flag, err)
		} else if !reflect.DeepEqual(cfg.Command, []string{"cmd"}) {
			t.Errorf("%s cmd: command = %q", flag, cfg.Command)
		}
	}
}

// pflag reads any strconv.ParseBool value, so a valued help flag that is true
// still asks for help, even with a command after it.
func TestHelpWithATrueValueIsAHelpRequest(t *testing.T) {
	for _, args := range [][]string{
		{"--help=true"}, {"--help=1"}, {"--help=TRUE"}, {"--help=t"},
		{"-h=true"}, {"-h=1"}, {"--help=1", "cmd"}, {"-ah=1", "cmd"},
		// An invalid option before it must not turn a request for help into
		// a usage error.
		{"--bogus", "--help=true"}, {"-Z", "-h=1"}, {"--bogus", "-ah=1"}, {"-m", "x", "--help=TRUE"},
	} {
		if _, err := parse(t, "h\n", args...); !errors.Is(err, ErrHelp) {
			t.Errorf("Parse(%q) error = %v, want ErrHelp", args, err)
		}
	}
}

func TestVersion(t *testing.T) {
	for _, args := range [][]string{{"-v"}, {"--version"}, {"-g", "-j", "-v"}, {"-v", "cmd"}} {
		if _, err := parse(t, "", args...); !errors.Is(err, ErrVersion) {
			t.Errorf("Parse(%q) error = %v, want ErrVersion", args, err)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	tests := []struct {
		name  string
		stdin string
		args  []string
		want  string // substring of the message
	}{
		{"unknown short", "h\n", []string{"-Z", "cmd"}, "-Z"},
		{"empty file", "h\n", []string{"-f", "", "cmd"}, "--file"},
		{"empty exec", "h\n", []string{"-x", "", "cmd"}, "--exec"},
		{"unknown long", "h\n", []string{"--bogus", "cmd"}, "bogus"},
		{"missing value", "h\n", []string{"-m"}, "-m"},
		{"no command", "h\n", nil, "no command"},
		{"no command after options", "h\n", []string{"-a"}, "no command"},
		{"join with group", "h\n", []string{"-j", "-g", "cmd"}, "-j"},
		{"join with silent", "h\n", []string{"-j", "-s", "cmd"}, "-j"},
		{"join with anonymous", "h\n", []string{"-j", "-a", "cmd"}, "-j"},
		{"bad color", "h\n", []string{"-c", "purple", "cmd"}, "-c"},
		{"color is case sensitive", "h\n", []string{"-c", "ON", "cmd"}, "-c"},
		{"max-jobs zero", "h\n", []string{"-m", "0", "cmd"}, "-m"},
		{"max-jobs negative", "h\n", []string{"-m", "-1", "cmd"}, "-m"},
		{"max-jobs garbage", "h\n", []string{"-m", "10x", "cmd"}, "-m"},
		{"max-jobs empty", "h\n", []string{"-m", "", "cmd"}, "-m"},
		{"max-jobs overflow", "h\n", []string{"-m", "99999999999999999999", "cmd"}, "-m"},
		{"max-output-length zero", "h\n", []string{"--max-output-length", "0", "cmd"}, "--max-output-length"},
		{"max-output-length garbage", "h\n", []string{"--max-output-length", "x", "cmd"}, "--max-output-length"},
		{"timeout garbage", "h\n", []string{"--timeout", "soon", "cmd"}, "--timeout"},
		{"timeout negative", "h\n", []string{"--timeout", "-5s", "cmd"}, "--timeout"},
		{"timeout without unit", "h\n", []string{"--timeout", "5", "cmd"}, "--timeout"},
		{"retries negative", "h\n", []string{"--retries", "-1", "cmd"}, "--retries"},
		{"retries garbage", "h\n", []string{"--retries", "x", "cmd"}, "--retries"},
		{"retry-delay garbage", "h\n", []string{"--retry-delay", "x", "cmd"}, "--retry-delay"},
		{"retry-delay negative", "h\n", []string{"--retry-delay", "-1s", "cmd"}, "--retry-delay"},
		{"empty hosts", "\n# nothing\n", []string{"cmd"}, "no hosts"},
		{"bad host entry", "ok\n-bad\n", []string{"cmd"}, "line 2"},
		{"hosts file missing", "", []string{"-f", "/no/such/hosts/file", "cmd"}, "/no/such/hosts/file"},
		{"hosts file is a directory", "", []string{"-f", os.TempDir(), "cmd"}, os.TempDir()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parse(t, tt.stdin, tt.args...)
			var ue *UsageError
			if !errors.As(err, &ue) {
				t.Fatalf("error = %v (%T), want *UsageError", err, err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not contain %q", err, tt.want)
			}
		})
	}
}

func TestHostsFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.txt")
	if err := os.WriteFile(path, []byte("# fleet\r\nweb1.example.com\r\nroot@db1.example.com\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// stdin is deliberately different: -f must win.
	cfg := mustParse(t, "ignored\n", "-t", "-f", path, "cmd")
	want := []hosts.Target{
		{Arg: "web1.example.com", Label: "web1"},
		{Arg: "root@db1.example.com", Label: "db1"},
	}
	if !reflect.DeepEqual(cfg.Targets, want) {
		t.Errorf("targets = %+v, want %+v", cfg.Targets, want)
	}
}

func TestHostsFromStdinWhenFileIsDash(t *testing.T) {
	cfg := mustParse(t, "from-stdin\n", "-f", "-", "cmd")
	if len(cfg.Targets) != 1 || cfg.Targets[0].Arg != "from-stdin" {
		t.Errorf("targets = %+v", cfg.Targets)
	}
}

func TestColor(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		args []string
		want ColorMode
	}{
		{"default", nil, nil, ColorAuto},
		{"NO_COLOR turns color off", map[string]string{"NO_COLOR": "1"}, nil, ColorOff},
		{"empty NO_COLOR is ignored", map[string]string{"NO_COLOR": ""}, nil, ColorAuto},
		{"explicit -c on overrides NO_COLOR", map[string]string{"NO_COLOR": "1"}, []string{"-c", "on"}, ColorOn},
		{"explicit -c auto overrides NO_COLOR", map[string]string{"NO_COLOR": "1"}, []string{"-c", "auto"}, ColorAuto},
		{"-c off", nil, []string{"-c", "off"}, ColorOff},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append(append([]string{}, tt.args...), "cmd")
			cfg, err := Parse(args, strings.NewReader("h\n"), envOf(tt.env))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Color != tt.want {
				t.Errorf("color = %v, want %v", cfg.Color, tt.want)
			}
		})
	}
}

// Upstream's numeric bounds were [1, INT_MAX]; INT_MAX itself was accepted
// and one past it was not (the overflow row of its test_00).
func TestLimitsAcceptTheUpstreamMaximum(t *testing.T) {
	cfg := mustParse(t, "h\n", "-m", "2147483647", "--max-output-length", "2147483647", "cmd")
	if cfg.Slots != 2147483647 || cfg.MaxOutputLength != 2147483647 {
		t.Errorf("got Slots=%d MaxOutputLength=%d", cfg.Slots, cfg.MaxOutputLength)
	}
	if cfg := mustParse(t, "h\n", "-m", "1", "cmd"); cfg.Slots != 1 {
		t.Errorf("Slots = %d", cfg.Slots)
	}
}

// Upstream capped the argument vector (126 -o, 253 remote words); ours has no
// cap, so -o and -i repeat, and the command grows, without limit.
func TestRepeatedSSHFlagsAndLongCommandsAreNotCapped(t *testing.T) {
	var args, wantOpts, wantIDs, wantCmd []string
	for i := range 300 {
		args = append(args, "-o", fmt.Sprintf("O%d=1", i), "-i", fmt.Sprintf("k%d", i))
		wantOpts = append(wantOpts, fmt.Sprintf("O%d=1", i))
		wantIDs = append(wantIDs, fmt.Sprintf("k%d", i))
		wantCmd = append(wantCmd, fmt.Sprintf("w%d", i))
	}
	cfg := mustParse(t, "h\n", append(args, wantCmd...)...)
	if !reflect.DeepEqual(cfg.SSHOptions, append(wantOpts, "BatchMode=yes")) ||
		!reflect.DeepEqual(cfg.Identities, wantIDs) || !reflect.DeepEqual(cfg.Command, wantCmd) {
		t.Errorf("got %d options, %d identities, %d command words", len(cfg.SSHOptions), len(cfg.Identities), len(cfg.Command))
	}
}
