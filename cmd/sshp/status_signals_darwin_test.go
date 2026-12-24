package main

import (
	"os"
	"slices"
	"syscall"
	"testing"
)

func TestSignalSIGINFOAsksForAStatusReportOnDarwin(t *testing.T) {
	if !slices.Contains(statusSignals(), os.Signal(syscall.SIGINFO)) {
		t.Errorf("SIGINFO is not a status signal: %v", statusSignals())
	}
}
