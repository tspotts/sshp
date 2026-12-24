package fakessh

import "time"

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

// IgnoreSIGTERM makes the fake ignore SIGTERM from here on: it records the
// signal and carries on. Put it before a Gate or Sleep, so that a test that
// has seen the gate reached knows the fake is already ignoring. SIGINT and
// SIGHUP still end the fake, and SIGKILL cannot be ignored.
func IgnoreSIGTERM() Step { return Step{Step: "ignore-sigterm"} }
