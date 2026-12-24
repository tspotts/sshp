// Package output presents the events of a Run: the printer goroutine owns
// stdout and stderr, so nothing else ever writes to them and lines cannot
// interleave mid-line.
//
// # Design
//
// The supervisor and the printer meet at a stream of Events. The supervisor
// produces them from many goroutines; Printer.Run is the single consumer.
// Line mode is rendered here, group mode (-g) in group.go and join mode (-j)
// in join.go. Retry messages, skipped lists and status reports are further
// Event kinds behind (*Printer).handle; a new kind of output is a new Event
// kind and a renderer, never a new write path.
//
// The Skipped listing (KindSkipped, see skippedLine) is one such Event: sent
// once, last, for the Targets that never started. It is sshp's own message, so
// it goes to stderr in every mode, and in join mode it is written after the
// summary, which only covers the Targets that finished.
//
// Presentation settings travel in Options. Colour is a Painter per stream
// (see painter.go): a renderer never writes an escape code itself, it asks the
// Painter, so -c, NO_COLOR and "stdout is not a terminal" work for every
// renderer. Painter.Header is the "[label]" that group mode puts on a line
// of its own and join mode reuses for its lists of Labels.
//
// -e and -d are rendered from one KindExit Event, which carries the pid, exit
// status, elapsed time and Attempt count; the supervisor always sends it and
// Options decides what is shown. Attempts counts retries too, and exitLine
// appends it to the parenthesis once it is above 1 ("(T ms, 3 attempts)").
// The retry notice "[label] retrying (2/3): ssh exited 255" is a Message, so it
// goes to stderr in every mode and leaves group headers and join output alone.
//
// Unspecified choices made here:
//
//   - Line mode writes each line with exactly one Write call, unbuffered, so
//     a line is never split and output is flushed per line even when stdout
//     is a pipe. Run does not wrap the writers in a buffer.
//   - A line is "[label] text\n"; text is passed through byte for byte, so
//     CR and UTF-8 survive. With colour on, the text and its newline are
//     wrapped in the stream colour, as upstream does.
//   - Child stdout goes to stdout and child stderr to stderr (green and red
//     when coloured), in line and group mode. Upstream put both on stdout; the
//     decision issues (#5, #6, #12, #13) do not say whether that was to be
//     kept, so this is a deliberate deviation that lets "sshp ... >out" and
//     "2>err" separate the two. Join mode has one merged stream per Target
//     and prints it on stdout.
//   - Message events (sshp's own diagnostics about a Target, e.g. a spawn
//     failure) go to stderr as "[label] text\n", labelled even under -a.
//   - -e prints "[label] exited: N (T ms)" on stdout, always with the Label
//     (upstream ignored -a there). The status is green for 0 and red
//     otherwise. T is whole milliseconds. Targets that never started (spawn
//     failures) have no exit line; their diagnostic says why.
//   - -d lines go to stderr, as "[sshp] <text>", for the startup summary
//     (written by main with Painter.DebugLine), "<pid> <target> spawned", and
//     "<pid> <label> exited: N (T ms)". Upstream's -d replaced the -e line;
//     here -d and -e both print, on different streams.
//   - -s discards child output only. Diagnostics, -e and -d lines still print.
//   - After the first write error Run keeps consuming events and discarding
//     them, so no producer ever blocks, and returns that first error.
package output

import (
	"io"
	"strconv"
	"strings"
	"time"
)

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
	// KindExit reports that a Target's child exited (shown by -e and -d).
	KindExit
	// KindDebug is a -d line that is not about an exit, such as "spawned".
	KindDebug
	// KindStart says a Target took a Slot. Only join mode uses it.
	KindStart
	// KindDone says a Target is finished, after all its output. Only join
	// mode uses it.
	KindDone
	// KindStatus is a status report (SIGUSR1); see StatusReport.
	KindStatus
	// KindAttempt says a retry Attempt of a Target is starting (Attempts is
	// its number, at least 2). Only join mode uses it: it throws away the
	// output of the Attempts before.
	KindAttempt
	// KindSkipped lists the Targets that never started; see Skipped.
	KindSkipped
	// KindInterrupted says the Run is shutting down; see Interrupted.
	KindInterrupted
)

// Event is one thing for the printer to present.
type Event struct {
	Kind   Kind
	Label  string
	Stream Stream // KindLine only
	Text   string // the line without its newline, or the message
	// Partial (KindLine only) says the line goes on in the next Event of the
	// Target: a piece of an over-long line, with no newline after it. Only join
	// mode, which never needs a whole line, is sent pieces; it is how a stream
	// with no newlines is held and hashed in bounded chunks.
	Partial bool
	// Target is the Target's index in the Run's Targets. Join mode keys on it
	// (Labels need not be unique); line mode ignores it.
	Target int

	// KindExit only.
	Pid      int
	ExitCode int
	Elapsed  time.Duration // from the Target's first spawn to its last reap
	Attempts int           // how many Attempts the Target took, at least 1; for KindAttempt, the number of the one starting

	// KindStatus only.
	Report StatusReport

	// KindSkipped only: the Labels of the Skipped Targets, in input order.
	Labels []string
}

// Line is an Event for one line of a child's output.
func Line(label string, stream Stream, text string) Event {
	return Event{Kind: KindLine, Label: label, Stream: stream, Text: text}
}

// Message is an Event for an sshp diagnostic about the Target with label.
func Message(label, text string) Event {
	return Event{Kind: KindMessage, Label: label, Text: text}
}

// ForTarget returns e marked as belonging to the Target at index i.
func (e Event) ForTarget(i int) Event {
	e.Target = i
	return e
}

// Start is an Event for the Target at index i taking a Slot.
func Start(i int, label string) Event { return Event{Kind: KindStart, Label: label, Target: i} }

// AttemptStart is an Event for Attempt number n (a retry, so n >= 2) of the
// Target at index i starting, sent before any Event about its output.
func AttemptStart(i int, label string, n int) Event {
	return Event{Kind: KindAttempt, Label: label, Target: i, Attempts: n}
}

// Done is an Event for the Target at index i being finished, sent after every
// Event about its output.
func Done(i int, label string) Event { return Event{Kind: KindDone, Label: label, Target: i} }

// Skipped is an Event listing the Labels, in input order, of the Targets that
// were never started because the Run stopped launching them (--fail-fast, an
// interrupt). The supervisor sends at most one, after every other Event of
// the Run; an empty list is not sent. It is always shown, whatever -s, -a,
// -d and -e say: it is sshp's own account of what did not run.
func Skipped(labels []string) Event { return Event{Kind: KindSkipped, Labels: labels} }

// Interrupted is an Event for the Run starting to shut down (a signal, or a
// closed stdout). The supervisor sends it once, as the first Event of the
// shutdown. A non-empty text is sshp's notice for the user, written to stderr
// as "[sshp] text" in every Output mode; an empty one is a silent interrupt.
// Join mode also changes its summary at the end of the Run: see
// joinState.interrupted.
func Interrupted(text string) Event { return Event{Kind: KindInterrupted, Text: text} }

// Options are the presentation settings of a Run. The zero value is plain
// line mode: no colour, every line prefixed with its Label.
type Options struct {
	// Stdout and Stderr colour what is written to each stream. They are
	// separate because stdout can be a terminal while stderr is a file.
	Stdout, Stderr Painter

	// Anonymous (-a) drops the Label prefix from child output. Diagnostics
	// about a Target keep theirs, and so do -e lines, which are about nothing
	// else.
	Anonymous bool
	// Silent (-s) discards child output; everything sshp itself says about a
	// Target (diagnostics, -e lines, -d lines) still prints.
	Silent bool
	// ExitCodes (-e) prints "[label] exited: N (T ms)" on stdout when a
	// Target finishes.
	ExitCodes bool
	// Debug (-d) enables KindDebug events and the "[sshp] pid label exited"
	// line, both on stderr.
	Debug bool
	// Group (-g) selects group mode: see group.go.
	Group bool
	// Join (-j) selects join mode (see join.go); nil is line mode.
	Join *JoinOptions
}

// Exit is an Event for the end of a Target: the exit status of its final
// Attempt (pid is that child's), how long the Target took, and how many
// Attempts it needed.
func Exit(label string, pid, code int, elapsed time.Duration, attempts int) Event {
	return Event{Kind: KindExit, Label: label, Pid: pid, ExitCode: code, Elapsed: elapsed, Attempts: attempts}
}

// Debug is an Event for a -d line such as "4321 web1 spawned". It is shown
// only with Options.Debug.
func Debug(text string) Event { return Event{Kind: KindDebug, Text: text} }

// Printer renders Events onto stdout and stderr.
type Printer struct {
	stdout, stderr io.Writer
	opts           Options
	join           *joinState
	err            error
	group          groupState
	skipped        []string // join mode: the listing, written after the summary
	interrupted    bool     // an Interrupted Event was seen

	// OnWriteError, if set, is called once, from the goroutine that runs Run,
	// with the first error returned by a write. Run goes on draining its
	// events after it, so a producer is never blocked. It is how the
	// supervisor learns of a closed stdout while children are still running.
	OnWriteError func(error)
}

// NewPrinter returns a Printer writing to stdout and stderr.
func NewPrinter(stdout, stderr io.Writer, opts Options) *Printer {
	p := &Printer{stdout: stdout, stderr: stderr, opts: opts}
	if opts.Join != nil {
		p.join = newJoinState(*opts.Join)
	}
	return p
}

// Run renders events until the channel is closed, and returns the first write
// error, if any. It must be the only goroutine writing to the two writers.
func (p *Printer) Run(events <-chan Event) error {
	for e := range events {
		if p.err == nil {
			p.fail(p.handle(e))
		}
	}
	if p.join != nil && p.err == nil {
		summary := p.join.summary(p.opts.Stdout)
		if p.interrupted {
			summary = p.join.interruptedSummary(p.opts.Stdout)
		}
		_, err := io.WriteString(p.stdout, summary)
		p.fail(err)
	}
	if p.skipped != nil && p.err == nil {
		// Join mode holds the listing back so that it follows the summary.
		_, err := io.WriteString(p.stderr, skippedLine(p.opts.Stderr, p.skipped))
		p.fail(err)
	}
	return p.err
}

// fail records err as the Run's write error if it is the first.
func (p *Printer) fail(err error) {
	if err == nil || p.err != nil {
		return
	}
	p.err = err
	if p.OnWriteError != nil {
		p.OnWriteError(err)
	}
}

// handle renders one Event in line mode.
func (p *Printer) handle(e Event) error {
	if p.join != nil && p.join.observe(e) {
		return nil
	}
	switch e.Kind {
	case KindStart, KindDone, KindAttempt:
		return nil
	case KindLine:
		if p.opts.Silent {
			return nil
		}
		if p.opts.Group {
			return p.groupLine(e)
		}
		w, paint, color := p.stdout, p.opts.Stdout, ColorGreen
		if e.Stream == Stderr {
			w, paint, color = p.stderr, p.opts.Stderr, ColorRed
		}
		line := paint.Paint(color, e.Text+"\n")
		if !p.opts.Anonymous {
			line = paint.Header(e.Label) + " " + line
		}
		_, err := io.WriteString(w, line)
		return err
	case KindExit:
		if p.opts.Debug {
			if _, err := io.WriteString(p.stderr, p.opts.Stderr.DebugLine(debugExit(p.opts.Stderr, e))); err != nil {
				return err
			}
		}
		if p.opts.ExitCodes {
			_, err := io.WriteString(p.stdout, exitLine(p.opts.Stdout, e))
			return err
		}
		return nil
	case KindDebug:
		if p.opts.Debug {
			_, err := io.WriteString(p.stderr, p.opts.Stderr.DebugLine(e.Text))
			return err
		}
		return nil
	case KindSkipped:
		if p.join != nil {
			p.skipped = e.Labels
			return nil
		}
		_, err := io.WriteString(p.stderr, skippedLine(p.opts.Stderr, e.Labels))
		return err
	case KindInterrupted:
		p.interrupted = true
		if e.Text == "" {
			return nil
		}
		_, err := io.WriteString(p.stderr, p.opts.Stderr.DebugLine(e.Text))
		return err
	case KindStatus:
		_, err := io.WriteString(p.stderr, e.Report.render(p.opts.Stderr))
		return err
	default: // KindMessage
		_, err := io.WriteString(p.stderr, p.opts.Stderr.Header(e.Label)+" "+e.Text+"\n")
		return err
	}
}

// skippedLine is the listing of Skipped Targets, one line on stderr:
//
//	[sshp] skipped 3 targets: web3, web4, web5
//
// It reads "1 target" for one. It is the -d header, so it is coloured, or not,
// the same way; the count is magenta and the Labels cyan.
func skippedLine(paint Painter, labels []string) string {
	noun := " targets:"
	if len(labels) == 1 {
		noun = " target:"
	}
	var text strings.Builder
	text.WriteString("skipped " + paint.Paint(ColorMagenta, strconv.Itoa(len(labels))) + noun)
	for i, l := range labels {
		if i > 0 {
			text.WriteString(",")
		}
		text.WriteString(" " + paint.Paint(ColorCyan, l))
	}
	return paint.DebugLine(text.String())
}

// exitLine is the -e line: "[label] exited: N (T ms)". After retries the
// Attempt count joins the parenthesis: "(T ms, 3 attempts)". Status is green
// for 0 and red otherwise, the numbers are magenta.
func exitLine(paint Painter, e Event) string {
	return paint.Header(e.Label) + " exited: " + status(paint, e.ExitCode) + " " + timing(paint, e) + "\n"
}

// debugExit is the -d form of the exit line, without the "[sshp] " prefix.
func debugExit(paint Painter, e Event) string {
	return paint.Paint(ColorMagenta, strconv.Itoa(e.Pid)) + " " + paint.Paint(ColorCyan, e.Label) +
		" exited: " + status(paint, e.ExitCode) + " " + timing(paint, e)
}

func status(paint Painter, code int) string {
	color := ColorRed
	if code == 0 {
		color = ColorGreen
	}
	return paint.Paint(color, strconv.Itoa(code))
}

func timing(paint Painter, e Event) string {
	s := "(" + paint.Paint(ColorMagenta, strconv.FormatInt(e.Elapsed.Milliseconds(), 10)) + " ms"
	if e.Attempts > 1 {
		s += ", " + paint.Paint(ColorMagenta, strconv.Itoa(e.Attempts)) + " attempts"
	}
	return s + ")"
}
