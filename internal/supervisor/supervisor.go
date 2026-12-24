// Package supervisor runs one command against many Targets through ssh,
// at most Slots at a time, and feeds what happens to the output printer.
//
// # Shape
//
// New resolves the ssh program once; Run executes the whole Run. One goroutine
// per Slot (Options.Slots of them) pulls Targets from an ordered queue and
// runs a Target's Attempts to completion with runTarget. Each child's
// stdout and stderr are copied by two goroutines (os/exec's) into lineWriters,
// which split lines and send output.Events on one channel. A single printer
// goroutine (output.Printer) is the only writer of stdout and stderr.
//
// # Seams
//
//   - Attempt and attemptResult describe one execution; runAttempt performs it,
//     including its --timeout. runTarget is the only caller and the place for
//     the Attempt loop: retries (retry.go) wrap runAttempt there, keeping the
//     Slot, and never retry an attemptResult with timedOut set.
//   - Options.Clock and Options.Rand are the injected time and randomness.
//     Deadlines, the kill grace, retry delays and elapsed times go through
//     s.clock (Now and timers; see package clock and its Fake), so tests drive
//     them without sleeping. The one exception is the bounded pipe drain
//     (drain and stallMeter), which uses the real time package: it measures
//     how long real I/O stays blocked. The zero values mean the real clock.
//   - escalate (escalate.go) is the one SIGTERM-then-SIGKILL implementation,
//     shared by a timeout and by shutdown.
//   - The Supervisor value is the handle for Interrupt and Force (shutdown.go)
//     and Status and Snapshot (progress.go): it owns the shared state (queue,
//     running children, progress).
//   - Everything user-visible leaves as an output.Event, so new output (exit
//     lines, retry notices, skipped lists) is a new Event kind and not a new
//     write path.
//   - Result.Targets is indexed like Options.Targets, so Skipped Targets
//     are the entries that were never started.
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
//     drain is bounded by drain (DefaultWaitDelay, 2s, not counting time spent
//     blocked delivering output): when a leaked pipe holder (a ControlMaster,
//     say) keeps a pipe open past that, runAttempt closes it, the Slot is freed and a "[label] warning: ..." Message about
//     the abandoned pipe goes to stderr. Whether a pipe was abandoned is
//     judged by lineWriter.ReadFrom seeing EOF, not by the exit status, so the
//     warning also appears when ssh failed. The Target's result is still the
//     child's own exit status.
//   - stdout and stderr are separate streams, so their relative order within
//     one Target is not guaranteed, except in join mode (Output.Join set),
//     where both go down one pipe and arrive as one stream in write order.
//     Output lines of different Targets arrive in no particular order. Line order within one stream is preserved.
//   - A final line without a newline is completed. Lines are never truncated.
//   - Death by signal is a Target failure with ExitCode 128+signal (see
//     childExitCode in status.go).
//   - A timeout (Options.Timeout, 0 = none) is a deadline per Attempt on the
//     injected clock, set the moment the child has been started. Slot queueing
//     and retry delays are outside it by construction: the timer lives
//     inside runAttempt. When it fires, a Message "timed out after <d>" goes to
//     stderr at once (so the user sees why the Target is being stopped, even if
//     the child is slow to die), and escalate runs. <d> is the configured
//     duration with trailing zero units dropped: 200ms, 30s, 1m30s, 2m. The
//     Attempt then ends like any other (when the child has exited and its output
//     is drained); TargetResult.TimedOut is set, and the Target is failed
//     whatever the exit status, including 0 after a handled SIGTERM. If the
//     child exits at the same moment as the deadline, the exit wins.
//   - Options.Rand is any value with Float64() float64, in [0,1): both
//     *rand.Rand of math/rand/v2 and a test's constant satisfy it. Retry
//     jitter (retry.go) is its one use; nil means the package-level source.
//   - Retries (--retries, --retry-delay) are described in retry.go: what is
//     retried, the notice, the backoff and jitter formula, and the cancellable
//     delay (halt) that shutdown calls.
//   - A spawn failure is a Target failure: a Message "failed to start <prog>:
//     <err>" on stderr, TargetResult.Err set, ExitCode -1. Deviation from the
//     decision in #6 only in what it covers: a failure to create the pipes
//     (os.Pipe, made here before the start) is a Run-level failure, exit 3:
//     Run stops starting Targets and returns it. The Target also gets a
//     "[label] failed to start <prog>: creating pipes: <err>" Message in every
//     output mode and no Done Event, so join mode does not list it as a
//     finished Target with no output. A failed fork/exec from
//     cmd.Start stays a (retryable) Target failure, as tickets #11 and #15 say.
//   - Each Target that gets a child also sends an output.Debug "<pid> <target>
//     spawned" Event and, after all its output, one output.Exit Event
//     (pid, status, elapsed from first spawn to last reap, Attempt count).
//     The printer shows them only for -d and -e. Spawn failures send no Exit.
//   - --fail-fast, the Skipped listing and the status report are described in
//     failfast.go.
//   - Result.PeakRunning is the most Slots ever in use at once. Tests assert
//     the -m cap with it in addition to the gates.
//   - A printer write error is returned from Run (after the Run completes) and
//     maps to exit 3, except EPIPE, which is an interrupt (exit 4). The printer
//     goes on draining after its first write error, and Options.OnWriteError
//     reports it at once so that main can turn EPIPE into Interrupt while
//     children are still running.
//   - Graceful shutdown (Interrupt, Force, the interrupted marking of Targets
//     and exit 4) is described in shutdown.go.
package supervisor

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tspotts/sshp/internal/clock"
	"github.com/tspotts/sshp/internal/hosts"
	"github.com/tspotts/sshp/internal/output"
)

// ErrProgramNotFound is wrapped by the error New returns when the ssh program
// cannot be found.
var ErrProgramNotFound = errors.New("program not found")

// joinChunk is how much of a line without a newline join mode lets build up
// before it is passed on in pieces.
const joinChunk = 64 << 10

// Rand is the source of randomness for jitter. *rand.Rand (math/rand/v2)
// satisfies it.
type Rand interface {
	// Float64 returns a number in [0.0, 1.0).
	Float64() float64
}

// lockedRand serialises draws from a Rand that is not safe for concurrent use.
type lockedRand struct {
	mu sync.Mutex
	r  Rand
}

func (l *lockedRand) Float64() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.r.Float64()
}

type globalRand struct{}

func (globalRand) Float64() float64 { return rand.Float64() }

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
	// Slots is the number of Slots; it must be at least 1.
	Slots int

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

	// OnWriteError is called once, with the first error from writing the
	// output, while the Run is still going (the Run itself carries on, with
	// the output discarded, and returns the error at the end). main uses it
	// to turn EPIPE on stdout into Interrupt.
	OnWriteError func(error)

	// Timeout is the limit for one Attempt, from its spawn to the end of the
	// ssh process; 0 means none.
	Timeout time.Duration

	// FailFast (--fail-fast) closes the queue when a Target has failed for
	// good, so no new Target starts; see failfast.go.
	FailFast bool

	// Retries is how many more Attempts a Target gets after an ssh failure
	// (exit 255) or a failure to start; 0 means none. See retry.go.
	Retries int
	// RetryDelay is the delay before the first retry; each further retry
	// doubles it, with jitter from Rand. See retry.go.
	RetryDelay time.Duration

	// Clock is the source of time; nil means the real clock.
	Clock clock.Clock
	// Rand is the source of randomness; nil means math/rand/v2's global one.
	Rand Rand
}

// ForceDrain is how long, after Force, the Run still waits for a SIGKILLed
// child's output to drain and for the printer to finish what it has. The
// second signal means "exit at once", so a leaked pipe holder or a printer
// parked in a write to a stalled stdout must not hold the Run up for the full
// WaitDelay (or for ever); this bounds both.
const ForceDrain = 250 * time.Millisecond

// DefaultWaitDelay is the drain bound for every child: the time a Slot waits,
// after ssh exited, for its output to reach end of file.
const DefaultWaitDelay = 2 * time.Second

// Argv returns the arguments for ssh to run Options.Command on target:
// [-o...] [-q] [-i] [-l] [-p] target command...
func Argv(o Options, target string) []string {
	argv := append(BaseArgv(o), target)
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
	// TimedOut is set when the (last) Attempt hit Options.Timeout and was
	// terminated. ExitCode is then whatever the terminated child reported.
	TimedOut bool
	// Interrupted is set when the (last) Attempt's child was terminated, or
	// exited non-zero, after a shutdown had begun. Such a Target is not a
	// failure and is not retried. See shutdown.go.
	Interrupted bool
	// pipeFailed is set when the Attempt's pipes could not be made: the Run
	// ends with exit 3 and join mode does not list the Target as finished.
	pipeFailed bool
}

// Failed reports whether the Target counts as a failure.
func (r TargetResult) Failed() bool {
	return r.Started && !r.Interrupted && (r.Err != nil || r.ExitCode != 0 || r.TimedOut)
}

// Result summarises a Run. Targets is indexed like Options.Targets.
type Result struct {
	Targets []TargetResult
	// Failed is the number of Targets that failed.
	Failed int
	// PeakRunning is the largest number of Slots in use at one time.
	PeakRunning int
	// Interrupted is set when a shutdown began (Interrupt or Force) before
	// Run returned. The exit status is then 4; see ExitCode.
	Interrupted bool
}

// Supervisor runs one Run.
type Supervisor struct {
	opts    Options
	program string // resolved path
	clock   clock.Clock
	rand    Rand

	running, peak atomic.Int64

	stop     chan struct{} // closed by halt: cancels retry delays, starts the shutdown of running children
	stopOnce sync.Once

	force     chan struct{} // closed by Force: SIGKILL at once (shutdown.go)
	forceOnce sync.Once
	shutdown  sync.Once    // begin (shutdown.go) acts once
	children  atomic.Int64 // ssh children started and not yet reaped (one that only drains its pipes is not counted)
	// interrupted is set when a shutdown begins while Targets may still be running (see begin).
	interrupted atomic.Bool

	track  tracker                           // progress, for Status (progress.go)
	emit   sync.Mutex                        // guards events
	events chan output.Event                 // the printer's input while Run is in progress, else nil
	ran    bool                              // Run has started the printer (guarded by emit)
	pipe   func() (r, w *os.File, err error) // os.Pipe; a test replaces it
	// afterDeadline, nil outside tests, is called by an Attempt's monitor
	// once it has seen the deadline and before it decides between timeout and
	// shutdown, so a test can make both ready at once.
	afterDeadline func()
	printMu       sync.Mutex
	printErr      error // first write error the printer met, see awaitPrinter
	fatalMu       sync.Mutex
	fatal         error          // first Run-level error, see fail
	notices       sync.WaitGroup // Interrupted notices still being delivered; see begin
	noticeMu      sync.Mutex
	noticesClosed bool           // Run has stopped waiting for notices (guarded by noticeMu)
	early         []output.Event // Events sent before Run started (guarded by emit)
}

// New validates o and resolves its program with exec.LookPath.
func New(o Options) (*Supervisor, error) {
	if o.Slots < 1 {
		return nil, fmt.Errorf("supervisor: Slots must be at least 1, got %d", o.Slots)
	}
	path, err := exec.LookPath(o.Program)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProgramNotFound, err)
	}
	s := &Supervisor{opts: o, program: path, clock: o.Clock, rand: o.Rand, stop: make(chan struct{}), force: make(chan struct{}), pipe: os.Pipe}
	s.track.total = len(o.Targets)
	if s.clock == nil {
		s.clock = clock.Real{}
	}
	if s.rand == nil {
		s.rand = globalRand{}
	} else {
		// Slots draw jitter concurrently and a supplied source (such as a
		// *rand.Rand) need not be safe for that.
		s.rand = &lockedRand{r: s.rand}
	}
	return s, nil
}

// Run executes the command against every Target and returns when all are
// finished and all output has been written. The error is a Run-level failure
// (a failed write of the output, or failing to create a child's pipes);
// Target failures are in the Result.
func (s *Supervisor) Run() (Result, error) {
	events := make(chan output.Event, 256)
	s.emit.Lock()
	s.events, s.ran = events, true
	for _, e := range s.early {
		events <- e // a signal that came before the Run: at most a notice, and the buffer is empty
	}
	s.early = nil
	s.emit.Unlock()
	printed := make(chan error, 1)
	printer := output.NewPrinter(s.opts.Stdout, s.opts.Stderr, s.opts.Output)
	printer.OnWriteError = func(err error) {
		// Kept before the callback runs, so that the first write error
		// survives a printer that Run has to abandon after Force.
		s.printMu.Lock()
		if s.printErr == nil {
			s.printErr = err
		}
		s.printMu.Unlock()
		if s.opts.OnWriteError != nil {
			s.opts.OnWriteError(err)
		}
	}
	go func() { printed <- printer.Run(events) }()

	results := make([]TargetResult, len(s.opts.Targets))
	var wg sync.WaitGroup
	for range min(s.opts.Slots, len(s.opts.Targets)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i, ok := s.track.take()
				if !ok {
					return
				}
				if s.stopping() {
					// A shutdown began between take and here: this Target
					// never starts, and is listed as Skipped.
					s.track.skipTaken()
					return
				}
				t := s.opts.Targets[i]
				// Start and Done bracket a Target's Events for join mode.
				s.put(events, output.Start(i, t.Label))
				results[i] = s.runTarget(i, t, events)
				if !results[i].Interrupted && !results[i].pipeFailed {
					// A Target that shutdown terminated, or that could not even
					// get its pipes, is not finished.
					s.put(events, output.Done(i, t.Label))
				}
			}
		}()
	}
	wg.Wait()
	s.awaitNotices()
	s.reportSkipped(results, events)
	s.emit.Lock() // no Status may send once the channel is closed
	s.events = nil
	s.emit.Unlock()
	close(events)
	err := s.awaitPrinter(printed)

	res := Result{Targets: results, PeakRunning: int(s.peak.Load()), Interrupted: s.interrupted.Load()}
	for _, r := range results {
		if r.Failed() {
			res.Failed++
		}
	}
	// A Run-level failure comes first: a printer error beside it (EPIPE on a
	// closed stderr, say) must not turn exit 3 into a quiet 4.
	if f := s.fatalErr(); f != nil {
		return res, fmt.Errorf("creating pipes: %w", f)
	}
	if err != nil {
		return res, fmt.Errorf("writing output: %w", err)
	}
	return res, nil
}

// fail records the first Run-level error and stops further Targets from
// starting; Targets already running finish.
func (s *Supervisor) fail(err error) {
	s.fatalMu.Lock()
	if s.fatal == nil {
		s.fatal = err
	}
	s.fatalMu.Unlock()
	s.closeQueue()
}

func (s *Supervisor) fatalErr() error {
	s.fatalMu.Lock()
	defer s.fatalMu.Unlock()
	return s.fatal
}

// Attempt is one execution of the command against a Target. Number counts
// from 1.
type Attempt struct {
	Target hosts.Target
	// Index is the Target's position in Options.Targets; it goes on every
	// Event the Attempt sends so the printer can tell duplicate Targets apart.
	Index  int
	Number int
}

// attemptResult is how an Attempt ended.
type attemptResult struct {
	exitCode int   // 128+signal for a signal death, -1 for a spawn failure
	pid      int   // the child's pid, 0 if it never started
	err      error // spawn failure
	fatal    error // the pipes could not be made: ends the Run (exit 3)
	timedOut bool  // the deadline passed and the child was terminated
	// interrupted: the child exited non-zero after a shutdown began.
	interrupted bool
}

// runTarget occupies a Slot for the Target's whole life: all its Attempts and
// the delays between them (see retry.go). A timed-out Attempt is final: the
// remote command may have run, so it is never retried.
func (s *Supervisor) runTarget(index int, t hosts.Target, events chan<- output.Event) TargetResult {
	n := s.running.Add(1)
	defer s.running.Add(-1)
	for {
		p := s.peak.Load()
		if n <= p || s.peak.CompareAndSwap(p, n) {
			break
		}
	}

	a := Attempt{Target: t, Index: index, Number: 1}
	began := s.clock.Now()
	id := s.track.start(t.Label, began)
	r := s.runAttempt(a, events)
	ran := r // the last Attempt that started a child: its pid and status are the exit report's
	for a.Number <= s.opts.Retries && retryable(r) && !s.stopping() {
		s.put(events, output.Message(t.Label, retryNotice(a.Number, s.opts.Retries, r)).ForTarget(index))
		if !s.waitRetry(backoff(s.opts.RetryDelay, a.Number, s.rand)) {
			break
		}
		a.Number++
		s.track.attempt(id, a.Number)
		s.put(events, output.AttemptStart(index, t.Label, a.Number))
		r = s.runAttempt(a, events)
		if r.pid != 0 {
			ran = r
		}
	}
	if ran.pid != 0 && ran.err == nil {
		// One exit report per Target, after all its output, for -e and -d.
		// Elapsed spans the Target's whole life, so with retries it
		// includes the delays between Attempts. It is measured on the injected
		// clock.
		s.put(events, output.Exit(t.Label, ran.pid, ran.exitCode, s.clock.Now().Sub(began), a.Number).ForTarget(a.Index))
	}
	if r.fatal != nil {
		s.fail(r.fatal)
	}
	res := TargetResult{Started: true, Attempts: a.Number, ExitCode: r.exitCode, Err: r.err, TimedOut: r.timedOut, Interrupted: r.interrupted, pipeFailed: r.fatal != nil}
	s.track.finish(id, res.Failed(), res.Interrupted, s.opts.FailFast && res.Failed())
	return res
}

// runAttempt spawns the child for a and returns once it has exited and its
// output has been fully handed to the printer.
func (s *Supervisor) runAttempt(a Attempt, events chan<- output.Event) attemptResult {
	cmd := exec.Command(s.program, Argv(s.opts, a.Target.Arg)...)
	cmd.Env = s.opts.Env // Stdin is left nil: /dev/null
	send := func(e output.Event) { s.put(events, e) }
	stalls := &stallMeter{}
	stdout := &lineWriter{label: a.Target.Label, target: a.Index, stream: output.Stdout, send: send, stalls: stalls}
	stderr := &lineWriter{label: a.Target.Label, target: a.Index, stream: output.Stderr, send: send, stalls: stalls}
	if s.opts.Output.Silent {
		stdout.discard, stderr.discard = true, true
	}
	if s.opts.Output.Join != nil {
		stdout.chunk, stderr.chunk = joinChunk, joinChunk
		// Join mode wants one stream per Target in the order the child wrote
		// it. os/exec gives both of a child's streams one pipe, and one
		// goroutine, when they are the same writer.
		stderr = stdout
	}
	// The child's output goes through pipes made here, not os/exec's: with an
	// *os.File for each stream cmd.Wait returns when the process exits, so the
	// deadline can tell "ssh is gone" from "something still holds its pipe",
	// and the drain below is a separate, bounded step.
	type pipeCopy struct {
		r *os.File
		w *lineWriter
	}
	outR, outW, perr := s.pipe()
	if perr != nil {
		return s.pipesFailed(a, events, perr)
	}
	readers, writers := []*os.File{outR}, []*os.File{outW}
	cmd.Stdout, cmd.Stderr = outW, outW
	copies := []pipeCopy{{outR, stdout}}
	if stderr != stdout {
		errR, errW, perr := s.pipe()
		if perr != nil {
			closeFiles(readers)
			closeFiles(writers)
			return s.pipesFailed(a, events, perr)
		}
		readers, writers = append(readers, errR), append(writers, errW)
		cmd.Stderr = errW
		copies = append(copies, pipeCopy{errR, stderr})
	}

	// Counted before the start, so that a child that has shown itself is
	// always in the count the shutdown notice gives. It leaves the count when
	// it is reaped, not when its output has drained: the notice counts the
	// children that will be sent SIGTERM.
	s.children.Add(1)
	startErr := cmd.Start()
	closeFiles(writers) // the child has its own copies now
	if startErr != nil {
		s.children.Add(-1)
		closeFiles(readers)
		return s.startFailed(a, events, startErr)
	}
	copied := make(chan struct{}, len(copies))
	for _, c := range copies {
		go func() { _, _ = c.w.ReadFrom(c.r); copied <- struct{}{} }()
	}
	pid := cmd.Process.Pid

	// Wait in the background so the deadline can be selected against it. exited
	// is closed once the process is gone, whatever still holds its pipes; err
	// is written before that and read after it.
	var err error
	exited := make(chan struct{})
	go func() { err = cmd.Wait(); s.children.Add(-1); close(exited) }()

	// The deadline and shutdown are watched from their own goroutine, started
	// before anything is sent to the printer: a full queue blocks a send, and a
	// child must not run past its deadline, or miss the SIGTERM of a shutdown,
	// because the printer is stalled. timedOut, abandoned and late are written
	// by the monitor and read after monitored is closed.
	var deadline <-chan time.Time
	var stopDeadline = func() {}
	if s.opts.Timeout > 0 {
		t := s.clock.NewTimer(s.opts.Timeout)
		stopDeadline = func() { t.Stop() }
		deadline = t.C()
	}
	timedOut, abandoned := false, false
	stoppedAtExit := false // shutdown had begun when ssh was reaped (or killed by it)
	var late *output.Event // the timeout notice, if it could not be sent at once
	monitored := make(chan struct{})
	go func() {
		defer close(monitored)
		defer stopDeadline() // the deadline is over once ssh has exited, drain or not
		select {
		case <-exited:
			stoppedAtExit = s.stopping()
		case <-deadline:
			if s.afterDeadline != nil {
				s.afterDeadline()
			}
			select {
			case <-exited: // it finished as the deadline passed: not a timeout
				stoppedAtExit = s.stopping()
			case <-s.stop:
				// Shutdown began as the deadline passed. Select picks among
				// ready cases at random; shutdown is the cause, so it wins
				// and the Attempt is not recorded as a timeout.
				stoppedAtExit = true
				abandoned = s.terminate(cmd.Process, exited)
			default:
				timedOut = true
				// Before the child is terminated when the queue has room,
				// so the notice precedes what the child writes while it
				// dies; otherwise Run sends it once the child is gone.
				e := output.Message(a.Target.Label, "timed out after "+shortDuration(s.opts.Timeout))
				select {
				case events <- e:
				default:
					late = &e
				}
				abandoned = s.terminate(cmd.Process, exited)
			}
		case <-s.stop:
			stoppedAtExit = true
			abandoned = s.terminate(cmd.Process, exited) // shutdown: see shutdown.go
		}
	}()
	s.put(events, output.Debug(fmt.Sprintf("%d %s spawned", pid, a.Target.Arg)))
	<-monitored
	if late != nil {
		s.put(events, *late)
	}
	// Drain: ssh is gone (or abandoned); give the copies WaitDelay to reach end
	// of file, or until Force, then close the pipes to cut off a holder.
	gaveUp := false
	if !abandoned {
		gaveUp = s.drain(copied, len(copies), stalls, readers)
	} else {
		closeFiles(readers)
	}
	stdout.close()
	stderr.close()
	if gaveUp && (!stdout.drained() || !stderr.drained()) {
		s.put(events, output.Message(a.Target.Label, abandonedMessage(s.waitDelay())))
	}
	var res attemptResult
	if abandoned {
		// Force gave up waiting for cmd.Wait, which still owns err: the child
		// was SIGKILLed.
		res = attemptResult{exitCode: 128 + int(syscall.SIGKILL)}
	} else {
		res = waitOutcome(cmd, err)
	}
	res.pid, res.timedOut = pid, timedOut
	// The state at the reap, not now: a signal during the drain of an ssh
	// that had already failed does not make that failure an interruption.
	res.interrupted = !timedOut && res.exitCode != 0 && stoppedAtExit
	return res
}

// pipesFailed reports that the child's pipes could not be made. The Run ends
// with exit 3 and main prints the error, but a Target that is listed in the
// output must also say why it has none, in every Output mode.
func (s *Supervisor) pipesFailed(a Attempt, events chan<- output.Event, err error) attemptResult {
	// Record the failure, and close the queue, before publishing: a blocked
	// printer must not leave a window in which another Slot starts a Target
	// after the Run has already failed.
	s.fail(err)
	s.put(events, output.Message(a.Target.Label, fmt.Sprintf("failed to start %s: creating pipes: %v", s.opts.Program, err)).ForTarget(a.Index))
	return attemptResult{exitCode: -1, err: err, fatal: err}
}

// startFailed reports that the child could not be started.
func (s *Supervisor) startFailed(a Attempt, events chan<- output.Event, err error) attemptResult {
	s.put(events, output.Message(a.Target.Label, fmt.Sprintf("failed to start %s: %v", s.opts.Program, err)).ForTarget(a.Index))
	return attemptResult{exitCode: -1, err: err}
}

// drain waits for copies to finish, at most waitDelay and not
// past Force, and then closes the read ends, which ends any copy still blocked
// because a process the child left behind holds the write end open.
//
// The time a copy spends handing Events to the printer is not counted: it is
// waiting for a slow or paused reader of sshp's output, not for the pipe, and
// closing the pipe then would throw away output ssh had already written. Each
// time the timer fires it is re-armed for the stalled time that has passed
// since the last look, until a whole interval goes by with none. Stalls of
// stdout and stderr that overlap count once (see stallMeter). Only Force
// ends the wait for a printer that never unblocks, which is the point: output
// is not dropped because the reader is slow.
//
// It reports whether it gave up because WaitDelay ran out with a copy still
// going, which is the only case that means something holds the pipe. Force
// ending the wait says nothing about the pipe.
func (s *Supervisor) drain(copied <-chan struct{}, copies int, stalls *stallMeter, readers []*os.File) (gaveUp bool) {
	t := time.NewTimer(s.waitDelay())
	defer t.Stop()
	// The meter runs from the start of the Attempt; only stalled time from
	// here on belongs to this wait. A stall already past (a printer that
	// stalled while ssh ran) must not buy a pipe holder more time.
	counted := stalls.elapsed(time.Now()) // stalled time already given back
	for left := copies; left > 0; {
		select {
		case <-copied:
			left--
		case <-t.C:
			if total := stalls.elapsed(time.Now()); total > counted {
				t.Reset(total - counted)
				counted = total
				continue
			}
			select {
			case <-s.force: // Force ended it too: the user said stop, nothing was given up on
			default:
				gaveUp = true
			}
			left = 0
		case <-s.force:
			left = 0
		}
	}
	closeFiles(readers)
	return gaveUp
}

func closeFiles(fs []*os.File) {
	for _, f := range fs {
		_ = f.Close()
	}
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

// shortDuration formats d like time.Duration.String without the trailing zero
// units: 2m0s is 2m and 1h0m0s is 1h, matching what a user types.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = s[:len(s)-2]
	}
	if strings.HasSuffix(s, "h0m") {
		s = s[:len(s)-2]
	}
	return s
}
