package e2e

import (
	"syscall"
	"testing"
)

// SIGINFO is macOS's Ctrl-T; it asks for the same report as SIGUSR1.
func TestSignalStatusReportOnSIGINFO(t *testing.T) { checkStatusReportOn(t, syscall.SIGINFO) }
