package supervisor

// Exit statuses of sshp.
const (
	ExitOK          = 0
	ExitTargetFail  = 1 // a Target failed
	ExitUsage       = 2
	ExitInternal    = 3 // ssh not found, output write error, pipe failure
	ExitInterrupted = 4
)

// ExitCode decides sshp's exit status for a finished Run: a Run-level error
// is 3, otherwise 1 if any Target failed, otherwise 0. Interrupts (4) and
// their precedence are added with graceful shutdown.
func ExitCode(res Result, err error) int {
	switch {
	case err != nil:
		return ExitInternal
	case res.Failed > 0:
		return ExitTargetFail
	default:
		return ExitOK
	}
}
