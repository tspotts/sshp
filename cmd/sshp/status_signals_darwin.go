package main

import (
	"os"
	"syscall"
)

// platformStatusSignals adds SIGINFO, which macOS sends to the foreground
// process group on Ctrl-T. Linux has no SIGINFO: this file is the only place
// that names it, so the linux build never references it.
func platformStatusSignals() []os.Signal { return []os.Signal{syscall.SIGINFO} }
