// Command fakessh is the fake ssh used by sshp's tests. See package fakessh.
package main

import (
	"os"

	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

func main() {
	os.Exit(fakessh.Run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}
