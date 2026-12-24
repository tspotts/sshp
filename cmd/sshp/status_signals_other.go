//go:build !darwin

package main

import "os"

// platformStatusSignals is empty where there is no SIGINFO.
func platformStatusSignals() []os.Signal { return nil }
