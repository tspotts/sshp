package supervisor

import (
	"bytes"

	"github.com/tspotts/sshp/internal/output"
)

// lineWriter is an io.Writer that turns a child's byte stream into one
// output.Event per line. os/exec calls Write from a single goroutine per
// stream; flush must be called after the command has been waited for, to emit
// an unterminated final line.
type lineWriter struct {
	label  string
	target int // index of the Target, for output.Event.Target
	stream output.Stream
	events chan<- output.Event
	buf    []byte // the incomplete line so far
}

func (w *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.buf = append(w.buf, p...)
			break
		}
		w.emit(append(w.buf, p[:i]...))
		w.buf = w.buf[:0]
		p = p[i+1:]
	}
	return n, nil
}

func (w *lineWriter) emit(line []byte) {
	w.events <- output.Line(w.label, w.stream, string(line)).ForTarget(w.target)
}

func (w *lineWriter) flush() {
	if len(w.buf) > 0 {
		w.emit(w.buf)
		w.buf = nil
	}
}
