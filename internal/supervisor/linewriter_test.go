package supervisor

import (
	"strings"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/output"
)

func collect() (*[]output.Event, func(output.Event)) {
	var got []output.Event
	return &got, func(e output.Event) { got = append(got, e) }
}

func TestLineWriterDiscardEmitsNothingAndBuffersNothing(t *testing.T) {
	got, send := collect()
	w := &lineWriter{send: send, discard: true}
	if _, err := w.Write([]byte(strings.Repeat("x", 1<<20))); err != nil {
		t.Fatal(err)
	}
	w.close()
	if len(*got) != 0 || len(w.buf) != 0 {
		t.Errorf("%d events, %d buffered bytes; want none", len(*got), len(w.buf))
	}
}

func TestLineWriterChunkSendsALongLineInPiecesAndCompletesIt(t *testing.T) {
	got, send := collect()
	w := &lineWriter{send: send, chunk: 4}
	_, _ = w.Write([]byte("abcdefgh")) // exactly two pieces, no newline yet
	_, _ = w.Write([]byte("ij"))
	w.close()
	var text strings.Builder
	for i, e := range *got {
		text.WriteString(e.Text)
		if last := i == len(*got)-1; e.Partial == last {
			t.Errorf("event %d Partial = %v", i, e.Partial)
		}
	}
	if text.String() != "abcdefghij" {
		t.Errorf("pieces join to %q", text.String())
	}
}

func TestLineWriterChunkEndingExactlyOnAPieceStillCompletesTheLine(t *testing.T) {
	got, send := collect()
	w := &lineWriter{send: send, chunk: 4}
	_, _ = w.Write([]byte("abcd"))
	w.close()
	if n := len(*got); n != 2 || !(*got)[0].Partial || (*got)[1].Partial || (*got)[1].Text != "" {
		t.Errorf("events %+v, want a piece then an empty final one", *got)
	}
}

func TestLineWriterCloseTwiceEmitsTheFinalLineOnce(t *testing.T) {
	// Join mode shares one writer between both streams and closes it twice.
	got, send := collect()
	w := &lineWriter{send: send, chunk: 4}
	_, _ = w.Write([]byte("abcdefgh")) // two pieces, no newline
	w.close()
	n := len(*got)
	w.close()
	if len(*got) != n {
		t.Errorf("second close sent %d more events: %+v", len(*got)-n, (*got)[n:])
	}
}

func TestStallMeterCountsOverlappingStallsOnce(t *testing.T) {
	// stdout and stderr both blocked on one slow reader for d: that is d of
	// stall, not 2d, which would keep a Slot waiting twice as long as needed.
	var m stallMeter
	start := time.Now()
	m.begin()
	m.begin()
	time.Sleep(100 * time.Millisecond)
	m.end()
	m.end()
	wall := time.Since(start)
	if got := m.elapsed(time.Now()); got > wall {
		t.Errorf("stalled %v over %v of wall time: overlapping stalls were counted twice", got, wall)
	}
}

func TestStallMeterIncludesAStallInProgressAndNeverCountsOneTwice(t *testing.T) {
	var m stallMeter
	m.begin()
	time.Sleep(20 * time.Millisecond)
	during := m.elapsed(time.Now())
	if during < 20*time.Millisecond {
		t.Errorf("elapsed during a stall = %v, want at least 20ms", during)
	}
	m.end()
	after := m.elapsed(time.Now())
	if after < during {
		t.Errorf("elapsed went from %v to %v when the stall ended", during, after)
	}
	if again := m.elapsed(time.Now()); again != after {
		t.Errorf("elapsed changed with no stall running: %v then %v", after, again)
	}
}
