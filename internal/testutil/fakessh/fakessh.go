// Package fakessh is a fake ssh for tests. Run is the whole program; the
// binary in cmd/fakessh is a one-line main around it, and sshp is pointed at
// the built binary with -x.
//
// # How it behaves
//
// sshp calls it with an ssh-shaped argv:
//
//	fakessh [-o v] [-q] [-i v] [-l v] [-p v] <target> <command words...>
//
// Run finds the Target (the first word after the options) and looks it up in
// the scenario file named by FAKESSH_SCENARIO. A Scenario maps each Target to
// a list of Attempt scripts; the n-th invocation for a Target (counted in the
// state directory) runs script n, and the last script repeats for any later
// Attempt. A script is an ordered list of Steps; falling off the end exits 0.
// A Target missing from the scenario exits ExitFakeError with a message, so a
// typo in a test fails loudly instead of passing silently.
//
// # Scenario file format (JSON)
//
//	{"host-1": [
//	   [{"step":"stdout","lines":["a"]}, {"step":"exit","code":255}],   // Attempt 1
//	   [{"step":"gate"}, {"step":"exit","code":0}]                      // Attempt 2+
//	]}
//
// Build scenarios in Go with the Step constructors (Stdout, Exit, Gate, ...);
// later slices add Steps by adding a case to (*runner).step and a
// constructor, nothing else changes. The current Steps are stdout, stderr,
// write (raw text, no newline), generate (count numbered lines, optionally
// padded to make them long), sleep, exit, gate, stdin (report whether stdin
// is /dev/null) and ignore-sigterm.
//
// # State directory (FAKESSH_STATE)
//
// Every invocation records, keyed by the Target's file-safe Key and its
// Attempt number n (1-based), so tests assert on what sshp actually did:
//
//	attempt/<key>.<n>   created exclusively; this is the Attempt counter
//	argv/<key>.<n>      the full argv as JSON
//	pid/<key>.<n>       the fake's pid
//	signals/<key>.<n>   one line per signal received (SIGTERM, ...)
//	started/<key>       written by the gate step (shared across Attempts)
//	release/<key>       created by the test to open the gate
//
// The gate step flushes output, writes started/<key>, then blocks until
// release/<key> exists or a signal arrives. To bound the damage of a test
// that never releases, the gate gives up after GateTimeout and exits
// ExitGateTimeout, so a leaked fake cannot outlive the suite by long.
//
// The die step kills the fake with a signal; holdpipe spawns a grandchild (the
// fakessh binary re-executed with FAKESSH_HOLDER set) that inherits stdout and
// stderr and keeps them open until State.ReleaseHolder or ReleaseAll, with its
// pid recorded as pid/<key>.<n>.holder; closeoutput closes the fake's own
// stdout and stderr and carries on.
//
// On SIGINT, SIGTERM or SIGHUP the fake records the signal and exits with
// 128+signal. It does not die by the signal, so tests can read the record.
// After an ignore-sigterm step it records SIGTERM and carries on, so only
// SIGKILL can stop it early (or the gate timeout).
package fakessh

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// Environment variables that configure the fake.
const (
	EnvScenario = "FAKESSH_SCENARIO"
	EnvState    = "FAKESSH_STATE"
	// EnvHolder, when set, makes the program a pipe holder (see HoldPipe)
	// for the Target it names, instead of a fake ssh. Only the holdpipe step
	// sets it, in the grandchild's environment.
	EnvHolder = "FAKESSH_HOLDER"
)

// Exit statuses the fake uses for its own failures. They are distinct from
// the statuses real ssh and sshp use.
const (
	ExitFakeError   = 97 // bad argv, missing scenario, unknown Target
	ExitGateTimeout = 98 // a gate was never released
)

// GateTimeout bounds how long a gate waits for its release file.
const GateTimeout = 30 * time.Second

// Run is the fake ssh. args excludes the program name. It returns the exit
// status instead of exiting so it can also be driven in-process.
func Run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if target := getenv(EnvHolder); target != "" {
		return runHolder(target, State{Dir: getenv(EnvState)})
	}
	target, err := parseTarget(args)
	if err != nil {
		fmt.Fprintf(stderr, "fakessh: %v\n", err)
		return ExitFakeError
	}
	scenarioPath, stateDir := getenv(EnvScenario), getenv(EnvState)
	if scenarioPath == "" || stateDir == "" {
		fmt.Fprintf(stderr, "fakessh: %s and %s must be set\n", EnvScenario, EnvState)
		return ExitFakeError
	}
	scenario, err := LoadScenario(scenarioPath)
	if err != nil {
		fmt.Fprintf(stderr, "fakessh: %v\n", err)
		return ExitFakeError
	}
	attempts, ok := scenario[target]
	if !ok || len(attempts) == 0 {
		fmt.Fprintf(stderr, "fakessh: no scenario for target %q\n", target)
		return ExitFakeError
	}

	state := State{Dir: stateDir}
	attempt, err := state.NextAttempt(target)
	if err != nil {
		fmt.Fprintf(stderr, "fakessh: %v\n", err)
		return ExitFakeError
	}

	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)

	if err := state.record(target, attempt, args); err != nil {
		fmt.Fprintf(stderr, "fakessh: %v\n", err)
		return ExitFakeError
	}

	script := attempts[min(attempt, len(attempts))-1]
	r := &runner{
		state: state, target: target, attempt: attempt, sigs: sigs,
		rawStdout: stdout, rawStderr: stderr,
		stdout: bufio.NewWriterSize(stdout, 64<<10),
		stderr: bufio.NewWriterSize(stderr, 64<<10),
	}
	code := r.run(script)
	r.flush()
	return code
}

// parseTarget returns the Target in an ssh-shaped argv: the first word that
// is not an option or an option's value.
func parseTarget(args []string) (string, error) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "-q":
		case "-o", "-i", "-l", "-p":
			i++
		default:
			if len(a) > 0 && a[0] == '-' {
				return "", fmt.Errorf("unexpected option %q", a)
			}
			return a, nil
		}
	}
	return "", fmt.Errorf("no target in argv %q", args)
}

type runner struct {
	state   State
	target  string
	attempt int
	sigs    chan os.Signal
	// ignoreTerm is set by the ignore-sigterm step.
	ignoreTerm bool
	stdout     *bufio.Writer
	stderr     *bufio.Writer
	// rawStdout and rawStderr are the writers under stdout and stderr, kept
	// so closeoutput can close them.
	rawStdout, rawStderr io.Writer
}

func (r *runner) flush() {
	r.stdout.Flush()
	r.stderr.Flush()
}

// run executes script and returns the exit status.
func (r *runner) run(script []Step) int {
	for _, s := range script {
		if code, exit := r.step(s); exit {
			return code
		}
	}
	return 0
}

// step runs one Step. exit reports that the program must stop with code.
func (r *runner) step(s Step) (code int, exit bool) {
	switch s.Step {
	case "stdout":
		for _, l := range s.Lines {
			r.stdout.WriteString(l + "\n")
		}
	case "stderr":
		for _, l := range s.Lines {
			r.stderr.WriteString(l + "\n")
		}
	case "write":
		r.stream(s.Stream).WriteString(s.Text)
	case "generate":
		w := r.stream(s.Stream)
		pad := make([]byte, s.Pad)
		for i := range pad {
			pad[i] = 'x'
		}
		for i := 1; i <= s.Count; i++ {
			w.WriteString("line " + strconv.Itoa(i))
			if s.Pad > 0 {
				w.WriteByte(' ')
				w.Write(pad)
			}
			w.WriteByte('\n')
		}
	case "stdin":
		r.stdout.WriteString("stdin: " + describeStdin() + "\n")
	case "ignore-sigterm":
		r.ignoreTerm = true
	case "sleep":
		r.flush()
		timer := time.NewTimer(time.Duration(s.MS) * time.Millisecond)
		defer timer.Stop()
		for sleeping := true; sleeping; {
			select {
			case <-timer.C:
				sleeping = false
			case sig := <-r.sigs:
				if code, exit := r.signalled(sig); exit {
					return code, true
				}
			}
		}
	case "gate":
		r.flush()
		return r.gate()
	case "die":
		r.flush()
		sig := syscall.Signal(s.Signal)
		signal.Reset(sig)
		_ = syscall.Kill(os.Getpid(), sig)
		time.Sleep(GateTimeout) // the signal is already on its way
		return ExitFakeError, true
	case "holdpipe":
		r.flush()
		if err := r.holdPipe(); err != nil {
			fmt.Fprintf(r.stderr, "fakessh: holdpipe: %v\n", err)
			return ExitFakeError, true
		}
	case "closeoutput":
		r.closeOutput()
	case "exit":
		return s.Code, true
	default:
		fmt.Fprintf(r.stderr, "fakessh: unknown step %q\n", s.Step)
		return ExitFakeError, true
	}
	return 0, false
}

// holdPipe starts the grandchild that keeps stdout and stderr open. It is not
// waited for: when the fake exits it is reparented, as a leaked ssh helper
// would be.
func (r *runner) holdPipe() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), EnvHolder+"="+r.target)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	if err := r.state.recordHolder(r.target, r.attempt, pid); err != nil {
		_ = cmd.Process.Kill()
		return err
	}
	return cmd.Process.Release()
}

// runHolder is the pipe-holding grandchild: it does nothing until its release
// file appears, or GateTimeout passes so it can never outlive a suite for
// long.
func runHolder(target string, state State) int {
	deadline := time.After(GateTimeout)
	tick := time.NewTicker(2 * time.Millisecond)
	defer tick.Stop()
	for !state.holderReleased(target) {
		select {
		case <-tick.C:
		case <-deadline:
			return ExitGateTimeout
		}
	}
	return 0
}

// closeOutput flushes and closes stdout and stderr, and sends anything
// written later to nowhere.
func (r *runner) closeOutput() {
	r.flush()
	for _, w := range []io.Writer{r.rawStdout, r.rawStderr} {
		if c, ok := w.(io.Closer); ok {
			_ = c.Close() // best effort: the process is about to exit
		}
	}
	r.stdout = bufio.NewWriter(io.Discard)
	r.stderr = bufio.NewWriter(io.Discard)
}

func (r *runner) stream(name string) *bufio.Writer {
	if name == "stderr" {
		return r.stderr
	}
	return r.stdout
}

func (r *runner) gate() (int, bool) {
	if err := r.state.markStarted(r.target); err != nil {
		fmt.Fprintf(r.stderr, "fakessh: %v\n", err)
		return ExitFakeError, true
	}
	timeout := time.After(GateTimeout)
	tick := time.NewTicker(2 * time.Millisecond)
	defer tick.Stop()
	for !r.state.IsReleased(r.target) {
		select {
		case <-tick.C:
		case sig := <-r.sigs:
			if code, exit := r.signalled(sig); exit {
				return code, true
			}
		case <-timeout:
			fmt.Fprintf(r.stderr, "fakessh: gate for %q never released\n", r.target)
			return ExitGateTimeout, true
		}
	}
	return 0, false
}

// signalled records sig. Unless it is an ignored SIGTERM, it ends the fake
// with the conventional status 128+signal.
func (r *runner) signalled(sig os.Signal) (code int, exit bool) {
	name := sig.String()
	num := 0
	if s, ok := sig.(syscall.Signal); ok {
		name, num = signalName(s), int(s)
	}
	r.state.recordSignal(r.target, r.attempt, name)
	if sig == syscall.SIGTERM && r.ignoreTerm {
		return 0, false
	}
	return 128 + num, true
}

func signalName(s syscall.Signal) string {
	switch s {
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGHUP:
		return "SIGHUP"
	}
	return s.String()
}

// describeStdin says whether stdin is /dev/null.
func describeStdin() string {
	in, err := os.Stdin.Stat()
	if err != nil {
		return "unknown"
	}
	null, err := os.Stat(os.DevNull)
	if err != nil {
		return "unknown"
	}
	if os.SameFile(in, null) {
		return "/dev/null"
	}
	return "other"
}

// LoadScenario reads a scenario file.
func LoadScenario(path string) (Scenario, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var sc Scenario
	if err := json.Unmarshal(data, &sc); err != nil {
		return nil, fmt.Errorf("scenario %s: %w", path, err)
	}
	return sc, nil
}
