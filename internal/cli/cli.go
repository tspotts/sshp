// Package cli turns the command line, environment and hosts input into a
// Config that the rest of sshp runs.
package cli

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/tspotts/sshp/internal/hosts"
)

// OutputMode is how a Run presents Target output.
type OutputMode int

// Output modes.
const (
	ModeLine OutputMode = iota
	ModeGroup
	ModeJoin
)

func (m OutputMode) String() string {
	switch m {
	case ModeGroup:
		return "group"
	case ModeJoin:
		return "join"
	default:
		return "line"
	}
}

// ColorMode is the -c setting. ColorAuto means "on if stdout is a terminal";
// resolving it is left to the output layer.
type ColorMode int

// Color modes.
const (
	ColorAuto ColorMode = iota
	ColorOn
	ColorOff
)

func (c ColorMode) String() string {
	switch c {
	case ColorOn:
		return "on"
	case ColorOff:
		return "off"
	default:
		return "auto"
	}
}

// Defaults for settings that have one.
const (
	defaultSlots           = 50
	defaultMaxOutputLength = 1 << 20
	defaultRetryDelay      = 2 * time.Second
)

// Config is a fully validated Run: what to execute, against which Targets,
// and how to present it.
type Config struct {
	Mode      OutputMode
	Color     ColorMode
	Anonymous bool // -a: hide the Label prefix
	Silent    bool // -s: discard child output
	ExitCodes bool // -e: show each Target's exit status
	Debug     bool // -d: debug output (to stderr)
	DryRun    bool // -n: do not execute anything

	Slots           int // -m: concurrency cap (Slots)
	MaxOutputLength int // --max-output-length: per-Target join-mode buffer, bytes

	Timeout    time.Duration // --timeout: per-Target limit, 0 means none
	Retries    int           // --retries
	RetryDelay time.Duration // --retry-delay
	FailFast   bool          // --fail-fast

	// Exec is the program to run in place of ssh (-x).
	Exec string
	// SSHOptions holds the -o values in the order given, followed by the
	// default BatchMode=yes. ssh keeps the first value per option, so a
	// user-supplied BatchMode wins.
	SSHOptions []string
	Identities []string // -i, repeatable
	Login      string   // -l
	Port       string   // -p
	Quiet      bool     // -q

	Targets []hosts.Target
	Command []string
}

// ErrHelp is returned by Parse when usage was requested (-h). It takes
// priority over every other problem with the command line.
var ErrHelp = errors.New("help requested")

// ErrVersion is returned by Parse when the version was requested (-v).
var ErrVersion = errors.New("version requested")

// UsageError is a problem with the command line or hosts input. It maps to
// exit status 2.
type UsageError struct {
	Msg string
}

func (e *UsageError) Error() string { return e.Msg }

func usageErrorf(format string, a ...any) error {
	return &UsageError{Msg: fmt.Sprintf(format, a...)}
}

// flags holds the raw flag values before validation.
type flags struct {
	help, version                    bool
	anonymous, group, join           bool
	silent, exitCodes, debug, dryRun bool
	trim, quiet, failFast            bool
	color, file, exec                string
	slots, maxOutputLength, retries  string
	timeout, retryDelay              string
	login, port                      string
	options, identities              []string
}

func newFlagSet(f *flags) *pflag.FlagSet {
	fs := pflag.NewFlagSet("sshp", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	fs.SetInterspersed(false)

	fs.BoolVarP(&f.anonymous, "anonymous", "a", false, "")
	fs.StringVarP(&f.color, "color", "c", "auto", "")
	fs.BoolVarP(&f.debug, "debug", "d", false, "")
	fs.BoolVarP(&f.exitCodes, "exit-codes", "e", false, "")
	fs.StringVarP(&f.file, "file", "f", "", "")
	fs.BoolVarP(&f.group, "group", "g", false, "")
	fs.BoolVarP(&f.help, "help", "h", false, "")
	fs.StringArrayVarP(&f.identities, "identity", "i", nil, "")
	fs.BoolVarP(&f.join, "join", "j", false, "")
	fs.StringVarP(&f.login, "login", "l", "", "")
	fs.StringVarP(&f.slots, "max-jobs", "m", strconv.Itoa(defaultSlots), "")
	fs.BoolVarP(&f.dryRun, "dry-run", "n", false, "")
	fs.StringArrayVarP(&f.options, "option", "o", nil, "")
	fs.StringVarP(&f.port, "port", "p", "", "")
	fs.BoolVarP(&f.quiet, "quiet", "q", false, "")
	fs.BoolVarP(&f.silent, "silent", "s", false, "")
	fs.BoolVarP(&f.trim, "trim", "t", false, "")
	fs.BoolVarP(&f.version, "version", "v", false, "")
	fs.StringVarP(&f.exec, "exec", "x", "ssh", "")

	fs.StringVar(&f.maxOutputLength, "max-output-length", strconv.Itoa(defaultMaxOutputLength), "")
	fs.StringVar(&f.timeout, "timeout", "0", "")
	fs.StringVar(&f.retries, "retries", "0", "")
	fs.StringVar(&f.retryDelay, "retry-delay", defaultRetryDelay.String(), "")
	fs.BoolVar(&f.failFast, "fail-fast", false, "")
	return fs
}

// Parse builds a Config from the command line (without the program name).
// stdin supplies the hosts input unless -f names a file, and getenv is used to
// honour NO_COLOR.
//
// It returns ErrHelp or ErrVersion when those were requested, and a
// *UsageError for any other problem.
func Parse(args []string, stdin io.Reader, getenv func(string) string) (*Config, error) {
	var f flags
	fs := newFlagSet(&f)

	// pflag stops at the first unknown flag, so -h is found beforehand to let
	// it win over any other problem.
	if helpRequested(fs, args) {
		return nil, ErrHelp
	}
	if err := fs.Parse(args); err != nil {
		return nil, &UsageError{Msg: err.Error()}
	}
	if f.help { // --help=true, --help=1 and the like: valued forms the pre-scan leaves to pflag
		return nil, ErrHelp
	}
	if f.version {
		return nil, ErrVersion
	}

	cfg := &Config{
		Anonymous:  f.anonymous,
		Silent:     f.silent,
		ExitCodes:  f.exitCodes,
		Debug:      f.debug,
		DryRun:     f.dryRun,
		FailFast:   f.failFast,
		Exec:       f.exec,
		Identities: f.identities,
		Login:      f.login,
		Port:       f.port,
		Quiet:      f.quiet,
		SSHOptions: append(append([]string(nil), f.options...), "BatchMode=yes"),
		Command:    fs.Args(),
	}

	// An empty value is never what was meant: -f "" would quietly read stdin
	// and -x "" would fail only when the program is looked up.
	for _, name := range []string{"file", "exec"} {
		if fs.Changed(name) && fs.Lookup(name).Value.String() == "" {
			return nil, usageErrorf("--%s needs a non-empty value", name)
		}
	}

	var err error
	if cfg.Slots, err = parseInt("-m", f.slots, 1); err != nil {
		return nil, err
	}
	if cfg.MaxOutputLength, err = parseInt("--max-output-length", f.maxOutputLength, 1); err != nil {
		return nil, err
	}
	if cfg.Retries, err = parseInt("--retries", f.retries, 0); err != nil {
		return nil, err
	}
	if cfg.Timeout, err = parseDuration("--timeout", f.timeout); err != nil {
		return nil, err
	}
	if cfg.RetryDelay, err = parseDuration("--retry-delay", f.retryDelay); err != nil {
		return nil, err
	}

	switch {
	case f.join && (f.group || f.silent || f.anonymous):
		return nil, usageErrorf("-j cannot be combined with -g, -s or -a")
	case f.join:
		cfg.Mode = ModeJoin
	case f.group:
		cfg.Mode = ModeGroup
	}

	switch f.color {
	case "auto":
		cfg.Color = ColorAuto
	case "on":
		cfg.Color = ColorOn
	case "off":
		cfg.Color = ColorOff
	default:
		return nil, usageErrorf("invalid value for -c: %q (want on, off or auto)", f.color)
	}
	if !fs.Changed("color") && getenv("NO_COLOR") != "" {
		cfg.Color = ColorOff
	}

	if len(cfg.Command) == 0 {
		return nil, usageErrorf("no command specified")
	}

	cfg.Targets, err = readHosts(f.file, stdin, f.trim)
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

func readHosts(path string, stdin io.Reader, trim bool) ([]hosts.Target, error) {
	r := stdin
	if path != "" && path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return nil, usageErrorf("cannot open hosts file: %v", err)
		}
		defer file.Close()
		r = file
	}
	targets, err := hosts.Parse(r, trim)
	if err != nil {
		return nil, &UsageError{Msg: err.Error()}
	}
	return targets, nil
}

// parseInt parses an integer flag value that must be at least min.
func parseInt(name, value string, min int) (int, error) {
	n, err := strconv.ParseInt(value, 10, 32)
	if err != nil || n < int64(min) || n > math.MaxInt32 {
		return 0, usageErrorf("invalid value for %s: %q (want an integer >= %d)", name, value, min)
	}
	return int(n), nil
}

// parseDuration parses a non-negative Go duration such as "30s" or "1m30s".
func parseDuration(name, value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d < 0 {
		return 0, usageErrorf("invalid value for %s: %q (want a duration such as 30s, 2m or 500ms)", name, value)
	}
	return d, nil
}

// isTrue reports whether the parser would read value as a true boolean.
func isTrue(value string) bool {
	b, err := strconv.ParseBool(value)
	return err == nil && b
}

// helpRequested reports whether -h or --help appears among the leading
// options of args, using the same rules as parsing: scanning ends at "--" or
// the first non-option word, and the word after an option that takes a value
// is that value, not an option. Unknown options are skipped.
func helpRequested(fs *pflag.FlagSet, args []string) bool {
	takesValue := func(f *pflag.Flag) bool { return f != nil && f.NoOptDefVal == "" }
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return false
		case strings.HasPrefix(arg, "--"):
			name, _, hasValue := strings.Cut(arg[2:], "=")
			if name == "help" {
				// With a value, help is requested only if the value is one
				// the parser reads as true. False and invalid values are the
				// parser's to judge (see Parse).
				if !hasValue || isTrue(arg[len("--help="):]) {
					return true
				}
				continue
			}
			if !hasValue && takesValue(fs.Lookup(name)) {
				i++
			}
		case strings.HasPrefix(arg, "-") && arg != "-":
			shorts := arg[1:]
			for j := 0; j < len(shorts); j++ {
				if shorts[j] == 'h' {
					// -h=<value>, as for --help=<value> above.
					if rest, ok := strings.CutPrefix(shorts[j+1:], "="); ok {
						if isTrue(rest) {
							return true
						}
						break
					}
					return true
				}
				if takesValue(fs.ShorthandLookup(shorts[j : j+1])) {
					if j == len(shorts)-1 {
						i++ // the value is the next word
					}
					break // otherwise the rest of the bundle is the value
				}
			}
		default:
			return false
		}
	}
	return false
}
