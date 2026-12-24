package supervisor

import (
	"errors"
	"syscall"
)

// Exit statuses of sshp.
const (
	ExitOK          = 0
	ExitTargetFail  = 1 // a Target failed
	ExitUsage       = 2
	ExitInternal    = 3 // ssh not found, output write error, pipe failure
	ExitInterrupted = 4
)

// ExitCode decides sshp's exit status for a finished Run, in this order: a
// Run-level error is 3, an interrupted Run is 4, a failed Target is 1,
// otherwise 0. So 4 beats 1, and 3 beats both. A write error that is EPIPE
// (stdout closed, as in "sshp ... | head -1") is not a Run-level error but an
// interrupt: the Run was cut short because nobody reads its output.
func ExitCode(res Result, err error) int {
	switch {
	case err != nil && !errors.Is(err, syscall.EPIPE):
		return ExitInternal
	case err != nil || res.Interrupted:
		return ExitInterrupted
	case res.Failed > 0:
		return ExitTargetFail
	default:
		return ExitOK
	}
}
