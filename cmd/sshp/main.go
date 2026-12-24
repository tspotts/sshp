// Command sshp runs one command over many hosts in parallel via the system ssh.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/tspotts/sshp/internal/cli"
	"github.com/tspotts/sshp/internal/output"
	"github.com/tspotts/sshp/internal/supervisor"
)

// version is stamped at release time (-ldflags "-X main.version=..."); "dev"
// means it was not, and resolveVersion looks elsewhere.
var version = "dev"

// resolveVersion is what -v prints: the stamped value if there is one, else
// the main module version the Go toolchain recorded (set by "go install
// ...@v0.1.0"), else "dev". A plain local build records "(devel)", which says
// nothing, so it falls through to "dev".
func resolveVersion(stamped string, info *debug.BuildInfo) string {
	if stamped != "dev" {
		return stamped
	}
	if info != nil && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func main() {
	disableSIGPIPEDeath()
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

// run is main without the process globals, and returns the exit status.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	cfg, err := cli.Parse(args, stdin, getenv)
	var usageErr *cli.UsageError
	switch {
	case err == nil:
		return execute(cfg, stdout, stderr)
	case errors.Is(err, cli.ErrHelp):
		fmt.Fprint(stdout, cli.Usage)
		return 0
	case errors.Is(err, cli.ErrVersion):
		info, _ := debug.ReadBuildInfo()
		fmt.Fprintln(stdout, resolveVersion(version, info))
		return 0
	case errors.As(err, &usageErr):
		fmt.Fprintf(stderr, "sshp: %v\nTry 'sshp -h' for more information.\n", err)
		return supervisor.ExitUsage
	default:
		fmt.Fprintf(stderr, "sshp: %v\n", err)
		return supervisor.ExitInternal
	}
}

// execute performs the Run described by cfg and returns the exit status.
//
// Presentation choices that are not in the issues, made here:
//
//   - -c auto is decided per stream: stdout colours when it is a terminal,
//     stderr when it is. -c on and -c off apply to both.
//   - NO_COLOR is applied by cli.Parse; an explicit "-c auto" counts as an
//     explicit -c, so it ignores NO_COLOR and falls back to terminal
//     detection.
//   - -j hands the printer every Target's Label (input order) and the
//     --max-output-length cap; the summary is written when the Run ends, to
//     stdout.
//   - -d writes a startup summary (the lines upstream prints, on stderr) before
//     the Run, then one line per spawn and exit while it runs, and
//     "finished (T ms)" after it. "finished" is printed whenever the Run ended
//     without an output error, including after an interrupt (exit 4). They share the printer's stderr and its
//     colours; the startup and finished lines are written outside the
//     printer, which is safe because no Run is in progress at those times.
func execute(cfg *cli.Config, stdout, stderr io.Writer) int {
	began := time.Now()
	opts := output.Options{
		Stdout:    output.NewPainter(colorEnabled(cfg.Color, stdout)),
		Stderr:    output.NewPainter(colorEnabled(cfg.Color, stderr)),
		Anonymous: cfg.Anonymous,
		Silent:    cfg.Silent,
		ExitCodes: cfg.ExitCodes,
		Debug:     cfg.Debug,
		Group:     cfg.Mode == cli.ModeGroup,
	}
	if cfg.Mode == cli.ModeJoin {
		labels := make([]string, len(cfg.Targets))
		for i, t := range cfg.Targets {
			labels[i] = t.Label
		}
		opts.Join = &output.JoinOptions{Labels: labels, MaxOutput: cfg.MaxOutputLength}
	}
	supOpts := supervisor.Options{
		Program:    cfg.Exec,
		SSHOptions: cfg.SSHOptions,
		Quiet:      cfg.Quiet,
		Identities: cfg.Identities,
		Login:      cfg.Login,
		Port:       cfg.Port,
		Command:    cfg.Command,
		Targets:    cfg.Targets,
		Slots:      cfg.Slots,
		Timeout:    cfg.Timeout,
		Retries:    cfg.Retries,
		RetryDelay: cfg.RetryDelay,
		FailFast:   cfg.FailFast,
		Stdout:     stdout,
		Stderr:     stderr,
		Output:     opts,
	}
	debug := func(text string) {
		if cfg.Debug {
			fmt.Fprint(stderr, opts.Stderr.DebugLine(text))
		}
	}
	finished := func() { debug(fmt.Sprintf("finished (%d ms)", time.Since(began).Milliseconds())) }
	if cfg.Debug {
		for _, line := range debugSummary(cfg, supOpts, os.Getpid()) {
			debug(line)
		}
	}

	if cfg.DryRun {
		// Upstream's dry run: read and validate everything, run nothing, say so.
		fmt.Fprintln(stdout, "(dry run)")
		finished()
		return supervisor.ExitOK
	}
	// A write error that is EPIPE (stdout or stderr closed, as in
	// "sshp ... | head -1") takes the SIGTERM path, silently: Interrupt with
	// SIGPIPE. sup is set before Run starts the printer, which calls this.
	var sup *supervisor.Supervisor
	supOpts.OnWriteError = func(err error) {
		if errors.Is(err, syscall.EPIPE) {
			sup.Interrupt(syscall.SIGPIPE)
		}
	}
	sup, err := supervisor.New(supOpts)
	if err != nil {
		fmt.Fprintf(stderr, "sshp: %v\n", err)
		return supervisor.ExitCode(supervisor.Result{}, err)
	}
	// SIGUSR1 (and SIGINFO on macOS) print a status report to stderr and let
	// the Run carry on.
	defer handleStatusSignals(sup.Status)()
	// The first SIGINT, SIGTERM or SIGHUP shuts the Run down gracefully; any
	// signal after it kills what is left at once.
	defer handleShutdownSignals(sup.Interrupt, sup.Force)()
	res, err := sup.Run()
	switch {
	case errors.Is(err, syscall.EPIPE):
		// Nobody reads the output any more: exit 4, quietly.
	case sup.Forced():
		// The printer may have been abandoned in a write to a stalled stream;
		// a synchronous write here, of the error or of -d's final line, would
		// block the exit the second signal asked for. The exit status keeps err.
	case err != nil:
		fmt.Fprintf(stderr, "sshp: %v\n", err)
	default:
		finished()
	}
	return supervisor.ExitCode(res, err)
}

// colorEnabled resolves -c for one output stream.
func colorEnabled(mode cli.ColorMode, w io.Writer) bool {
	switch mode {
	case cli.ColorOn:
		return true
	case cli.ColorOff:
		return false
	default:
		return output.IsTerminal(w)
	}
}

// debugSummary is the startup summary -d prints, in upstream's order:
// the Targets as given (untrimmed), the ssh command without Target and remote
// command, the remote command, sshp's pid, the Output mode and the cap.
func debugSummary(cfg *cli.Config, o supervisor.Options, pid int) []string {
	targets := make([]string, len(cfg.Targets))
	for i, t := range cfg.Targets {
		targets[i] = t.Arg
	}
	return []string{
		fmt.Sprintf("hosts (%d): %s", len(targets), quoteList(targets)),
		"ssh command: " + quoteList(append([]string{cfg.Exec}, supervisor.BaseArgv(o)...)),
		"remote command: " + quoteList(cfg.Command),
		fmt.Sprintf("pid: %d", pid),
		"mode: " + cfg.Mode.String(),
		fmt.Sprintf("max-jobs: %d", cfg.Slots),
	}
}

// quoteList renders words as upstream's -d does: [ 'a' 'b' ].
func quoteList(words []string) string {
	var b strings.Builder
	b.WriteString("[ ")
	for _, w := range words {
		b.WriteString("'" + w + "' ")
	}
	b.WriteString("]")
	return b.String()
}
