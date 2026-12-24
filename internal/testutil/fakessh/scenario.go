package fakessh

import (
	"syscall"
	"time"
)

// Scenario maps each Target to its Attempt scripts: Scenario[target][n-1] is
// the Step list for Attempt n.
type Scenario map[string][][]Step

// Step is one action in a script. Step names the action; the other fields are
// its parameters and are read only by the actions that use them. Use the
// constructors below rather than filling the struct by hand.
type Step struct {
	Step   string   `json:"step"`
	Lines  []string `json:"lines,omitempty"`  // stdout, stderr
	Stream string   `json:"stream,omitempty"` // write, generate: "stdout" (default) or "stderr"
	Text   string   `json:"text,omitempty"`   // write
	Count  int      `json:"count,omitempty"`  // generate
	Pad    int      `json:"pad,omitempty"`    // generate: bytes of padding per line
	MS     int      `json:"ms,omitempty"`     // sleep
	Code   int      `json:"code,omitempty"`   // exit
	Signal int      `json:"signal,omitempty"` // die
}

// Stdout prints each line to stdout.
func Stdout(lines ...string) Step { return Step{Step: "stdout", Lines: lines} }

// Stderr prints each line to stderr.
func Stderr(lines ...string) Step { return Step{Step: "stderr", Lines: lines} }

// Write writes text verbatim, with no newline added, to stream ("stdout" or
// "stderr").
func Write(stream, text string) Step { return Step{Step: "write", Stream: stream, Text: text} }

// Generate prints count lines "line 1", "line 2", ... to stream. A positive
// pad appends a space and pad 'x' characters to each, to make long lines.
func Generate(stream string, count, pad int) Step {
	return Step{Step: "generate", Stream: stream, Count: count, Pad: pad}
}

// Sleep pauses for d (rounded to milliseconds). Output so far is flushed
// first. Prefer Gate when a test needs to synchronise.
func Sleep(d time.Duration) Step { return Step{Step: "sleep", MS: int(d / time.Millisecond)} }

// Exit stops the script with status code.
func Exit(code int) Step { return Step{Step: "exit", Code: code} }

// Gate flushes output, reports started, and blocks until released. See the
// package comment.
func Gate() Step { return Step{Step: "gate"} }

// ReportStdin prints "stdin: /dev/null" or "stdin: other" to stdout.
func ReportStdin() Step { return Step{Step: "stdin"} }

// DieBySignal makes the fake kill itself with sig, so its parent sees death
// by signal and not an exit status. Output so far is flushed first, and the
// fake's own handling of sig is reset so the default action applies; use
// SIGKILL or SIGTERM. It cannot be driven in-process (it would kill the
// test), only through the fakessh binary.
func DieBySignal(sig syscall.Signal) Step { return Step{Step: "die", Signal: int(sig)} }

// HoldPipe spawns a grandchild that inherits the fake's stdout and stderr and
// keeps them open, the way a ControlMaster background master does after ssh
// exits. The grandchild lives until the test opens its holder gate (see
// State.ReleaseHolder) or the leak check's cleanup does, and its pid is
// recorded so the leak check covers it. Needs the fakessh binary: the
// grandchild is that binary re-executed.
func HoldPipe() Step { return Step{Step: "holdpipe"} }

// CloseOutput closes the fake's stdout and stderr and carries on running:
// whatever it prints afterwards goes nowhere. Together with Gate it makes a
// child whose pipes are at end of file while the process is still alive.
func CloseOutput() Step { return Step{Step: "closeoutput"} }

// IgnoreSIGTERM makes the fake ignore SIGTERM from here on: it records the
// signal and carries on. Put it before a Gate or Sleep, so that a test that
// has seen the gate reached knows the fake is already ignoring. SIGINT and
// SIGHUP still end the fake, and SIGKILL cannot be ignored.
func IgnoreSIGTERM() Step { return Step{Step: "ignore-sigterm"} }
