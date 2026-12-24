// Command sshp runs one command over many hosts in parallel via the system ssh.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/tspotts/sshp/internal/cli"
)

// version is stamped at release time (-ldflags "-X main.version=...").
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

// run is main without the process globals, and returns the exit status.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	_, err := cli.Parse(args, stdin, getenv)
	var usageErr *cli.UsageError
	switch {
	case err == nil:
		// The Config is run by later slices.
		return 0
	case errors.Is(err, cli.ErrHelp):
		fmt.Fprint(stdout, cli.Usage)
		return 0
	case errors.Is(err, cli.ErrVersion):
		fmt.Fprintln(stdout, version)
		return 0
	case errors.As(err, &usageErr):
		fmt.Fprintf(stderr, "sshp: %v\nTry 'sshp -h' for more information.\n", err)
		return 2
	default:
		fmt.Fprintf(stderr, "sshp: %v\n", err)
		return 1
	}
}
