package supervisor

import (
	"bytes"
	"io"
	"sync"

	"github.com/tspotts/sshp/internal/output"
)

// lineWriter is an io.Writer that turns a child's byte stream into one
// output.Event per line. os/exec feeds it from a single goroutine per stream
// (through ReadFrom), which can outlive cmd.Wait when a leaked pipe holder
// makes os/exec abandon the drain; so everything is under a mutex, and close
// makes later writes no-ops so a straggler never touches a closed channel.
type lineWriter struct {
	label  string
	target int // index of the Target, for output.Event.Target
	stream output.Stream
	send   func(output.Event) // hands an Event to the printer; see Supervisor.put

	mu     sync.Mutex
	buf    []byte // the incomplete line so far
	eof    bool   // the stream reached end of file: it was drained
	closed bool
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	if w.closed {
		return n, nil
	}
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

// ReadFrom copies r until end of file, like io.Copy does, and records
// whether it got there. os/exec's copying goroutine finds this method, which
// is how the supervisor tells a drained stream from an abandoned one: an
// abandoned one ends in an error when os/exec closes the pipe.
func (w *lineWriter) ReadFrom(r io.Reader) (int64, error) {
	buf := make([]byte, 32<<10)
	var total int64
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return total, werr // Write never fails today; propagate if it ever does
			}
			total += int64(n)
		}
		if err == io.EOF {
			w.mu.Lock()
			w.eof = true
			w.mu.Unlock()
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

// drained reports whether the stream reached end of file.
func (w *lineWriter) drained() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.eof
}

// close emits an unterminated final line and stops the writer from emitting
// anything more. Call it once the command has been waited for.
func (w *lineWriter) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		w.emit(w.buf)
		w.buf = nil
	}
	w.closed = true
}

// emit sends one line. The caller holds w.mu, which also orders emits with
// close.
func (w *lineWriter) emit(line []byte) {
	w.send(output.Line(w.label, w.stream, string(line)).ForTarget(w.target))
}
