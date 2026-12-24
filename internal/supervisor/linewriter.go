package supervisor

import (
	"bytes"
	"io"
	"sync"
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

	// stalls, when set, is told while send is blocked on the printer; the
	// Attempt's writers share one, so drain can ask how long the printer has
	// held up their output (see stallMeter).
	stalls *stallMeter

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

// deliver hands e to the printer, telling the stall meter while it is
// blocked: a printer that is slow or paused blocks it, and drain does not
// count that time against the pipe.
func (w *lineWriter) deliver(e output.Event) {
	if w.stalls != nil {
		w.stalls.begin()
		defer w.stalls.end()
	}
	w.send(e)
}

// stallMeter measures how long deliveries to the printer have been blocked,
// as the union of the intervals in which at least one of an Attempt's copies
// was waiting: stdout and stderr stalled together on one slow reader are one
// stall, not two. Its mutex is held only for the bookkeeping, never across
// the send, and the start is a time.Time so the monotonic clock measures it.
type stallMeter struct {
	mu     sync.Mutex
	active int           // deliveries in flight
	since  time.Time     // when active went from 0 to 1
	total  time.Duration // stalls already over
}

func (m *stallMeter) begin() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == 0 {
		m.since = time.Now()
	}
	m.active++
}

func (m *stallMeter) end() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active--
	if m.active == 0 {
		m.total += time.Since(m.since)
	}
}

// elapsed is the total stalled time up to now, including a stall in progress.
// The total and the stall in progress are read under one lock, so a delivery
// that finishes is counted once, whichever side of the read it falls on.
func (m *stallMeter) elapsed(now time.Time) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.total
	if m.active > 0 {
		// now may have been taken before the stall began; never go backwards.
		d += max(now.Sub(m.since), 0)
	}
	return d
}
