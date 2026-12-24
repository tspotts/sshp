package supervisor

import (
	"errors"
	"os/exec"
	"syscall"
)

// childExitCode is the exit status sshp reports for a finished child: its own
// status, or 128+signal if a signal killed it (the shell convention, and what
// ssh itself shows for its remote command). It is -1 when the process state
// carries neither.
func childExitCode(cmd *exec.Cmd) int {
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return cmd.ProcessState.ExitCode()
}

// waitOutcome turns the result of cmd.Wait into an attemptResult. Once the
// process has exited its status decides everything, whatever else Wait
// reports: exec.ErrWaitDelay (the drain was abandoned) and copy errors do not
// change how the child ended. An error with no process state is a failure of
// Wait itself.
func waitOutcome(cmd *exec.Cmd, waitErr error) attemptResult {
	if cmd.ProcessState == nil {
		if waitErr == nil {
			waitErr = errors.New("process state unavailable")
		}
		return attemptResult{exitCode: -1, err: waitErr}
	}
	return attemptResult{exitCode: childExitCode(cmd)}
}
