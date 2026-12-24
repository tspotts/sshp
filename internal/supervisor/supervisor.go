// Package supervisor runs one command against many Targets through ssh,
// at most MaxJobs at a time, and feeds what happens to the output printer.
//
// # Shape
//
// New resolves the ssh program once; Run executes the whole Run. MaxJobs
// worker goroutines each pull Targets from an ordered queue (a worker is a
// Slot) and run a Target's Attempts to completion with runTarget. Each child's
// stdout and stderr are copied by two goroutines (os/exec's) into lineWriters,
// which split lines and send output.Events on one channel. A single printer
// goroutine (output.Printer) is the only writer of stdout and stderr.
//
// # Seams for later slices
//
//   - Attempt and attemptResult describe one execution; runAttempt performs it.
//     runTarget is the only caller and the place for the Attempt loop: retries
//     (#18) wrap runAttempt there, keeping the Slot, and timeouts and the
//     injected clock (#16) go into runAttempt and Options. Options is where
//     Clock and Rand injection will be added; the zero value means real time.
//   - The Supervisor value is the handle for Interrupt, Force and Status
//     (#20, #21): it will own the shared state (queue, running children).
//   - Everything user-visible leaves as an output.Event, so new output (exit
//     lines, retry notices, skipped lists) is a new Event kind and not a new
//     write path.
//   - Result.Targets is indexed like Options.Targets, so Skipped Targets
//     (#19) are the entries that were never started.
//
// # Unspecified choices made here
//
//   - Options.Program is resolved with exec.LookPath in New, once; a failure
//     wraps ErrProgramNotFound (exit 3) and nothing has run. The -x program is
//     resolved the same way.
//   - Options.Env is the children's environment; nil inherits sshp's own. Tests
//     use it to point the supervisor at a scenario without touching the
//     process environment.
//   - Children's stdin is nil, which os/exec connects to /dev/null.
//   - A child is waited for with cmd.Wait, which returns once the process has
//     exited and both pipes reached EOF: that is the Slot-release rule. A child
//     that closes its pipes but keeps running therefore keeps its Slot. The
//     drain is bounded by cmd.WaitDelay (DefaultWaitDelay, 2s): when a leaked
//     pipe holder (a ControlMaster, say) keeps a pipe open past that, os/exec
//     closes it, the Slot is freed and a "[label] warning: ..." Message about
//     the abandoned pipe goes to stderr. Whether a pipe was abandoned is
//     judged by lineWriter.ReadFrom seeing EOF, not by the exit status, so the
//     warning also appears when ssh failed. The Target's result is still the
//     child's own exit status.
//   - stdout and stderr are separate streams, so their relative order within
//     one Target is not guaranteed. Output lines of different Targets arrive
//     in no particular order. Line order within one stream is preserved.
//   - A final line without a newline is completed. Lines are never truncated.
//   - Death by signal is a Target failure with ExitCode 128+signal (see
//     childExitCode in status.go).
//   - A spawn failure is a Target failure: a Message "failed to start <prog>:
//     <err>" on stderr, TargetResult.Err set, ExitCode -1.
//   - Each Target that gets a child also sends an output.Debug "<pid> <dest>
//     spawned" Event and, after all its output, one output.Exit Event
//     (pid, status, elapsed from first spawn to last reap, Attempt count).
//     The printer shows them only for -d and -e. Spawn failures send no Exit.
//   - Result.PeakRunning is the most Slots ever in use at once. Tests assert
//     the -m cap with it in addition to the gates.
//   - A printer write error is returned from Run (after the Run completes) and
//     maps to exit 3; EPIPE special-casing (exit 4) belongs to #20.
package supervisor

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tspotts/sshp/internal/hosts"
	"github.com/tspotts/sshp/internal/output"
)

// ErrProgramNotFound is wrapped by the error New returns when the ssh program
// cannot be found.
var ErrProgramNotFound = errors.New("program not found")

// Options describes a Run.
type Options struct {
	// Program is ssh, or the -x override.
	Program string
	// SSHOptions are passed as -o values in order. The caller appends the
	// BatchMode=yes default last so a user-supplied BatchMode wins.
	SSHOptions []string
	Quiet      bool     // -q
	Identities []string // -i
	Login      string   // -l
	Port       string   // -p
	// Command is the remote command, one argv entry per word.
	Command []string

	Targets []hosts.Target
	// MaxJobs is the number of Slots; it must be at least 1.
	MaxJobs int

	Stdout, Stderr io.Writer
	// Output is how the printer presents the Run (colour, -a, -s, -e, -d).
	// The zero value is plain line mode. The supervisor always emits the
	// exit and spawn Events; the printer decides whether to show them.
	Output output.Options
	// Env is the environment of the children; nil inherits sshp's.
	Env []string
	// WaitDelay bounds how long the output of an exited child may take to
	// drain before the pipe is abandoned; zero means DefaultWaitDelay. Only
	// tests set it.
	WaitDelay time.Duration
}

// DefaultWaitDelay is cmd.WaitDelay for every child: the time a Slot waits,
// after ssh exited, for its output to reach end of file.
const DefaultWaitDelay = 2 * time.Second

// Argv returns the arguments for ssh to run Options.Command on dest:
// [-o...] [-q] [-i] [-l] [-p] dest command...
func Argv(o Options, dest string) []string {
	argv := append(BaseArgv(o), dest)
	return append(argv, o.Command...)
}

// BaseArgv is Argv without the Target and the command: the part that is the
// same for every Target. -d prints it.
func BaseArgv(o Options) []string {
	var argv []string
	for _, opt := range o.SSHOptions {
		argv = append(argv, "-o", opt)
	}
	if o.Quiet {
		argv = append(argv, "-q")
	}
	for _, id := range o.Identities {
		argv = append(argv, "-i", id)
	}
	if o.Login != "" {
		argv = append(argv, "-l", o.Login)
	}
	if o.Port != "" {
		argv = append(argv, "-p", o.Port)
	}
	return argv
}

// TargetResult is what happened to one Target.
type TargetResult struct {
	Started  bool
	Attempts int
	// ExitCode is the child's exit status, 128+signal if it died from a
	// signal, or -1 if it never started.
	ExitCode int
	// Err is set when the child could not be started.
	Err error
}

// Failed reports whether the Target counts as a failure.
func (r TargetResult) Failed() bool { return r.Started && (r.Err != nil || r.ExitCode != 0) }

// Result summarises a Run. Targets is indexed like Options.Targets.
type Result struct {
	Targets []TargetResult
	// Failed is the number of Targets that failed.
	Failed int
	// PeakRunning is the largest number of Slots in use at one time.
	PeakRunning int
}

// Supervisor runs one Run.
type Supervisor struct {
	opts    Options
	program string // resolved path

	running, peak atomic.Int64
}

// New validates o and resolves its program with exec.LookPath.
func New(o Options) (*Supervisor, error) {
	if o.MaxJobs < 1 {
		return nil, fmt.Errorf("supervisor: MaxJobs must be at least 1, got %d", o.MaxJobs)
	}
	path, err := exec.LookPath(o.Program)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProgramNotFound, err)
	}
	return &Supervisor{opts: o, program: path}, nil
}

// Run executes the command against every Target and returns when all are
// finished and all output has been written. The error is a Run-level failure
// (currently only a failed write of the output); Target failures are in the
// Result.
func (s *Supervisor) Run() (Result, error) {
	events := make(chan output.Event, 256)
	printed := make(chan error, 1)
	go func() { printed <- output.NewPrinter(s.opts.Stdout, s.opts.Stderr, s.opts.Output).Run(events) }()

	results := make([]TargetResult, len(s.opts.Targets))
	queue := make(chan int, len(s.opts.Targets))
	for i := range s.opts.Targets {
		queue <- i
	}
	close(queue)

	var wg sync.WaitGroup
	for range min(s.opts.MaxJobs, len(s.opts.Targets)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range queue {
				results[i] = s.runTarget(s.opts.Targets[i], events)
			}
		}()
	}
	wg.Wait()
	close(events)
	err := <-printed

	res := Result{Targets: results, PeakRunning: int(s.peak.Load())}
	for _, r := range results {
		if r.Failed() {
			res.Failed++
		}
	}
	if err != nil {
		return res, fmt.Errorf("writing output: %w", err)
	}
	return res, nil
}

// Attempt is one execution of the command against a Target. Number counts
// from 1.
type Attempt struct {
	Target hosts.Target
	Number int
}

// attemptResult is how an Attempt ended.
type attemptResult struct {
	exitCode int   // 128+signal for a signal death, -1 for a spawn failure
	pid      int   // the child's pid, 0 if it never started
	err      error // spawn failure
}

// runTarget occupies a Slot for the Target's whole life: all its Attempts and
// the delays between them. Today a Target has exactly one Attempt.
func (s *Supervisor) runTarget(t hosts.Target, events chan<- output.Event) TargetResult {
	n := s.running.Add(1)
	defer s.running.Add(-1)
	for {
		p := s.peak.Load()
		if n <= p || s.peak.CompareAndSwap(p, n) {
			break
		}
	}

	a := Attempt{Target: t, Number: 1}
	began := time.Now()
	r := s.runAttempt(a, events)
	if r.pid != 0 && r.err == nil {
		// One exit report per Target, after all its output, for -e and -d.
		// Elapsed spans the Target's whole life, so with retries it will
		// include the delays between Attempts.
		events <- output.Exit(t.Label, r.pid, r.exitCode, time.Since(began), a.Number)
	}
	return TargetResult{Started: true, Attempts: a.Number, ExitCode: r.exitCode, Err: r.err}
}

// runAttempt spawns the child for a and returns once it has exited and its
// output has been fully handed to the printer.
func (s *Supervisor) runAttempt(a Attempt, events chan<- output.Event) attemptResult {
	cmd := exec.Command(s.program, Argv(s.opts, a.Target.Dest)...)
	cmd.Env = s.opts.Env // Stdin is left nil: /dev/null
	stdout := &lineWriter{label: a.Target.Label, stream: output.Stdout, events: events}
	stderr := &lineWriter{label: a.Target.Label, stream: output.Stderr, events: events}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = s.waitDelay()

	if err := cmd.Start(); err != nil {
		events <- output.Message(a.Target.Label, fmt.Sprintf("failed to start %s: %v", s.opts.Program, err))
		return attemptResult{exitCode: -1, err: err}
	}
	pid := cmd.Process.Pid
	events <- output.Debug(fmt.Sprintf("%d %s spawned", pid, a.Target.Dest))
	err := cmd.Wait()
	stdout.close()
	stderr.close()
	if !stdout.drained() || !stderr.drained() {
		events <- output.Message(a.Target.Label, abandonedMessage(s.waitDelay()))
	}
	res := waitOutcome(cmd, err)
	res.pid = pid
	return res
}

// abandonedMessage is the stderr warning for a drain that gave up: ssh has
// exited but a process it left behind (typically a ControlMaster) still holds
// its output pipe.
func abandonedMessage(delay time.Duration) string {
	return fmt.Sprintf("warning: ssh exited but something still holds its output open; abandoned the pipe after %v, later output is lost", delay)
}

// waitDelay is how long a Slot waits for output to drain after ssh exits.
func (s *Supervisor) waitDelay() time.Duration {
	if s.opts.WaitDelay > 0 {
		return s.opts.WaitDelay
	}
	return DefaultWaitDelay
}
