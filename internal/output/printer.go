// Package output presents the events of a Run: the printer goroutine owns
// stdout and stderr, so nothing else ever writes to them and lines cannot
// interleave mid-line.
//
// # Design (for later slices)
//
// The supervisor and the printer meet at a stream of Events. The supervisor
// produces them from many goroutines; Printer.Run is the single consumer.
// Today there is one renderer, line mode. The group and join modes, colour,
// -e exit lines, retry messages and skipped lists are further Event kinds
// and further renderers behind (*Printer).handle; none of them changes the
// supervisor's side of the contract beyond sending more kinds of Event.
//
// Unspecified choices made here:
//
//   - Line mode writes each line with exactly one Write call, unbuffered, so
//     a line is never split and output is flushed per line even when stdout
//     is a pipe. Run does not wrap the writers in a buffer.
//   - A line is "[label] text\n"; text is passed through byte for byte, so
//     CR and UTF-8 survive.
//   - Message events (sshp's own diagnostics about a Target, e.g. a spawn
//     failure) go to stderr as "[label] text\n".
//   - After the first write error Run keeps consuming events and discarding
//     them, so no producer ever blocks, and returns that first error.
package output

import "io"

// Stream says which of the child's streams a line came from.
type Stream int

// Streams.
const (
	Stdout Stream = iota
	Stderr
)

// Kind is the type of an Event.
type Kind int

// Event kinds.
const (
	// KindLine is one line of child output.
	KindLine Kind = iota
	// KindMessage is a diagnostic from sshp about a Target.
	KindMessage
)

// Event is one thing for the printer to present.
type Event struct {
	Kind   Kind
	Label  string
	Stream Stream // KindLine only
	Text   string // the line without its newline, or the message
}

// Line is an Event for one line of a child's output.
func Line(label string, stream Stream, text string) Event {
	return Event{Kind: KindLine, Label: label, Stream: stream, Text: text}
}

// Message is an Event for an sshp diagnostic about the Target with label.
func Message(label, text string) Event {
	return Event{Kind: KindMessage, Label: label, Text: text}
}

// Printer renders Events onto stdout and stderr.
type Printer struct {
	stdout, stderr io.Writer
	err            error
}

// NewPrinter returns a Printer writing to stdout and stderr.
func NewPrinter(stdout, stderr io.Writer) *Printer {
	return &Printer{stdout: stdout, stderr: stderr}
}

// Run renders events until the channel is closed, and returns the first write
// error, if any. It must be the only goroutine writing to the two writers.
func (p *Printer) Run(events <-chan Event) error {
	for e := range events {
		if p.err == nil {
			p.err = p.handle(e)
		}
	}
	return p.err
}

// handle renders one Event in line mode.
func (p *Printer) handle(e Event) error {
	line := "[" + e.Label + "] " + e.Text + "\n"
	w := p.stderr
	if e.Kind == KindLine && e.Stream == Stdout {
		w = p.stdout
	}
	_, err := io.WriteString(w, line)
	return err
}
