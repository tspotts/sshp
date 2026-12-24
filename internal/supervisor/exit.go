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

// ExitCode decides sshp's exit status for a finished Run. The order is:
//
//	3  a Run-level error (a failed write of the output other than EPIPE, or
//	   failing to create a child's pipes)
//	4  the Run was interrupted (a signal, or EPIPE on stdout)
//	1  a Target failed
//	0  otherwise
//
// The decisions (issues #6 and #20) give two of the three relations: 4 beats 1,
// and Run-level failures are 3. They leave 3 against 4 open; 3 wins here
// because a lost write means the output the user got is incomplete in a way
// the interrupt does not explain, which is exactly what "internal error"
// is for. A write error that is EPIPE (stdout closed, as in "sshp ... |
// head -1") is not a Run-level error but an interrupt: the Run was cut short
// because nobody reads its output, so it is 4 even with Targets failed.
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
