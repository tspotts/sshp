package supervisor

import (
	"bytes"
	"io"
	"sync"
	"sync/atomic"
	"time"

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
	// discard drops the stream unread (-s: the printer would drop its lines).
	discard bool
	// chunk, when positive, makes a line longer than it leave in Partial
	// pieces of about that size instead of waiting in buf for its newline, so
	// that a stream without newlines costs bounded memory. Join mode sets it:
	// it holds a capped prefix and a hash, never the line.
	chunk int

	// blocked is the time spent inside send, and blockedSince the unix
	// nanoseconds at which the send in progress began (0: none). A reader of
	// these needs no lock, so drain can ask while a Write waits for the
	// printer.
	blocked      atomic.Int64
	blockedSince atomic.Int64

	mu     sync.Mutex
	buf    []byte // the incomplete line so far
	inLine bool   // a Partial piece of the current line has been sent
	eof    bool   // the stream reached end of file: it was drained
	closed bool
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	if w.closed || w.discard {
		return n, nil
	}
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.buf = append(w.buf, p...)
			if w.chunk > 0 && len(w.buf) >= w.chunk {
				w.emitPiece(w.buf)
				w.buf = w.buf[:0]
			}
			break
		}
		w.emit(append(w.buf, p[:i]...), false)
		w.buf = w.buf[:0]
		w.inLine = false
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
	if w.closed {
		return // join mode closes one writer for both streams
	}
	if len(w.buf) > 0 || w.inLine {
		w.emit(w.buf, false) // completes the line, even when only pieces of it were sent
		w.buf = nil
		w.inLine = false
	}
	w.closed = true
}

// emit sends one line. The caller holds w.mu, which also orders emits with
// close.
func (w *lineWriter) emit(line []byte, partial bool) {
	e := output.Line(w.label, w.stream, string(line)).ForTarget(w.target)
	e.Partial = partial
	w.deliver(e)
}

// emitPiece sends the start of an unfinished line.
func (w *lineWriter) emitPiece(piece []byte) {
	w.inLine = true
	w.emit(piece, true)
}

// deliver hands e to the printer, timing how long that takes: a printer that
// is slow or paused blocks it, and drain does not count that time against the
// pipe.
func (w *lineWriter) deliver(e output.Event) {
	start := time.Now()
	w.blockedSince.Store(start.UnixNano())
	w.send(e)
	w.blocked.Add(int64(time.Since(start)))
	w.blockedSince.Store(0)
}

// blockedTime is the total time this writer has spent delivering Events,
// including a delivery still in progress. It can lag the truth
// but never overshoots, and so never decreases between calls.
func (w *lineWriter) blockedTime(now time.Time) time.Duration {
	// The total first, then the start of the delivery in progress: one that
	// ends between the reads is missed by this call and counted by the next,
	// never counted twice, so the figure never overshoots.
	total := time.Duration(w.blocked.Load())
	since := w.blockedSince.Load()
	if since != 0 {
		total += now.Sub(time.Unix(0, since))
	}
	return total
}
