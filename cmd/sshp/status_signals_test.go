package main

import (
	"os"
	"slices"
	"syscall"
	"testing"
)

func TestSignalSIGUSR1AsksForAStatusReport(t *testing.T) {
	if !slices.Contains(statusSignals(), os.Signal(syscall.SIGUSR1)) {
		t.Errorf("SIGUSR1 is not a status signal: %v", statusSignals())
	}
}
