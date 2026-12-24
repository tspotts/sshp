// Command sshp runs one command over many hosts in parallel via the system ssh.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/tspotts/sshp/internal/cli"
	"github.com/tspotts/sshp/internal/supervisor"
)

// version is stamped at release time (-ldflags "-X main.version=...").
var version = "dev"

func main() {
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
		fmt.Fprintln(stdout, version)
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
func execute(cfg *cli.Config, stdout, stderr io.Writer) int {
	if cfg.DryRun {
		// Upstream's dry run: read and validate everything, run nothing, say so.
		// Its -d startup lines arrive with the -d slice.
		fmt.Fprintln(stdout, "(dry run)")
		return supervisor.ExitOK
	}
	sup, err := supervisor.New(supervisor.Options{
		Program:    cfg.Exec,
		SSHOptions: cfg.SSHOptions,
		Quiet:      cfg.Quiet,
		Identities: cfg.Identities,
		Login:      cfg.Login,
		Port:       cfg.Port,
		Command:    cfg.Command,
		Targets:    cfg.Targets,
		MaxJobs:    cfg.MaxJobs,
		Timeout:    cfg.Timeout,
		Stdout:     stdout,
		Stderr:     stderr,
	})
	if err != nil {
		fmt.Fprintf(stderr, "sshp: %v\n", err)
		return supervisor.ExitCode(supervisor.Result{}, err)
	}
	res, err := sup.Run()
	if err != nil {
		fmt.Fprintf(stderr, "sshp: %v\n", err)
	}
	return supervisor.ExitCode(res, err)
}
