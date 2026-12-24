package output

import (
	"crypto/sha256"
	"hash"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Join mode (-j): every Target's output is held back, and when the Run ends
// the Targets whose output is identical are shown together, once.
//
// # Choices made here (the decision issue leaves them open)
//
//   - One stream per Target. stdout and stderr are merged into a single
//     stream, as upstream did with its one shared pipe, and the result is
//     uncoloured. The supervisor makes the merge true: with Options.Join set
//     it points both of the child's streams at one pipe, so the order is the
//     order the child wrote in. The printer then buffers KindLine Events in
//     arrival order and ignores their Stream. Were the streams separate pipes,
//     two Targets writing the same bytes could arrive in different orders and
//     fail to group.
//   - The stream is the lines, each followed by "\n". A final line the child
//     left unterminated is completed (the supervisor does that before the
//     printer sees it), so "x" and "x\n" are the same output.
//   - Grouping key: SHA-256 of the full stream, computed as lines arrive, so
//     it covers bytes past the cap. Exit status does not take part, as
//     upstream. Targets with no output share the hash of the empty stream.
//   - Cap: JoinOptions.MaxOutput counts bytes of that stream, newlines
//     included. A Target holds at most that many bytes. Output of exactly the
//     cap is complete; one byte more is truncated.
//   - A truncated Target is shown as its first MaxOutput bytes (backed off to
//     a whole UTF-8 character), a newline if the cut did not fall on one, and
//     "[truncated]" on a line of its own. The marker is part of the group's
//     displayed output only, never of the key: two Targets that agree up to
//     the cap but differ after it are separate groups that look alike, each
//     with the marker.
//   - Groups are ordered by the first Target (in input order) that has the
//     output, and Labels inside a group are in input order. Output that
//     is empty prints "- no output -".
//   - Diagnostics (KindMessage), -e and -d lines are not output of the
//     Target and are written when they arrive, as in line mode. Nothing of a
//     Target's own output is written before the Run ends.
//
// # Retries and interrupts
//
// joinState holds one joinTarget per Target, indexed like Options.Targets
// (JoinOptions.Labels), each in one of the three TargetStates. It is
// driven by KindStart (a Target took a Slot), KindLine and KindDone.
//
//   - Retries: join keeps only the final Attempt's output. The
//     supervisor sends a KindAttempt Event (AttemptStart) before a retry
//     Attempt's output; observe answers it with joinTarget.reset, which drops
//     the buffer, hash and truncation flag and leaves the Target in flight.
//     The retry notice itself is an ordinary KindMessage on stderr.
//   - Interrupt: an Interrupted Event makes the printer write
//     interruptedSummary instead of summary. A Target that shutdown
//     terminated does not get a Done Event, so it is still InFlight at the
//     end; Targets that never started are Unstarted. See interruptedSummary
//     for the layout. summary (the complete-Run rendering) is group over the
//     finished Targets.

// JoinOptions turn on join mode. A nil Options.Join is line mode.
type JoinOptions struct {
	// Labels are the Labels of every Target in input order. A Target's
	// Events carry its index in this list.
	Labels []string
	// MaxOutput (--max-output-length) is the most bytes of one Target's
	// output that are kept for display.
	MaxOutput int
}

// TargetState is how far a Target has got.
type TargetState int

// Target states.
const (
	// Unstarted Targets have not taken a Slot.
	Unstarted TargetState = iota
	// InFlight Targets have started and are not finished.
	InFlight
	// Finished Targets are done; their output is final.
	Finished
)

// joinTarget is the buffered output of one Target.
type joinTarget struct {
	label     string
	state     TargetState
	buf       []byte // the first max bytes of the stream
	truncated bool   // the stream was longer than max
	sum       hash.Hash
}

func newJoinTarget(label string) *joinTarget {
	return &joinTarget{label: label, sum: sha256.New()}
}

// add appends one line, and its newline, to the stream.
func (t *joinTarget) add(line string, partial bool, max int) {
	end := 1 // the newline that ends a line, but not a piece of one
	if partial {
		end = 0
	}
	t.sum.Write([]byte(line)) // a hash.Hash never returns an error
	if !partial {
		t.sum.Write([]byte{'\n'})
	}
	if t.truncated {
		return
	}
	room := max - len(t.buf)
	if len(line)+end <= room {
		t.buf = append(t.buf, line...)
		if !partial {
			t.buf = append(t.buf, '\n')
		}
		return
	}
	// The line does not fit whole: keep what does, and mark the rest.
	if room > len(line) {
		room = len(line)
	}
	t.buf = append(t.buf, line[:room]...)
	t.truncated = true
}

// reset discards everything the Target has output so far. The Target stays
// in whatever state it was in.
func (t *joinTarget) reset() {
	t.buf, t.truncated = nil, false
	t.sum.Reset()
}

// key identifies the Target's full stream.
func (t *joinTarget) key() [sha256.Size]byte {
	var k [sha256.Size]byte
	t.sum.Sum(k[:0])
	return k
}

// shown is the output as displayed, without the colour of the placeholder.
// empty is true when there is nothing to show at all.
func (t *joinTarget) shown() (text string, empty bool) {
	b := t.buf
	if t.truncated {
		// Do not show half a character.
		for n := 1; n < utf8.UTFMax && n <= len(b); n++ {
			if i := len(b) - n; utf8.RuneStart(b[i]) {
				if !utf8.FullRune(b[i:]) {
					b = b[:i]
				}
				break
			}
		}
	}
	text = string(b)
	if t.truncated {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		return text + "[truncated]\n", false
	}
	return text, text == ""
}

// joinState is the whole Run as join mode sees it.
type joinState struct {
	max     int
	targets []*joinTarget
}

func newJoinState(o JoinOptions) *joinState {
	s := &joinState{max: o.MaxOutput}
	for _, l := range o.Labels {
		s.targets = append(s.targets, newJoinTarget(l))
	}
	return s
}

// observe consumes the Events that are about a Target's life and output, and
// reports whether it did. Everything else is for the line-mode handler.
func (s *joinState) observe(e Event) bool {
	switch e.Kind {
	case KindStart, KindLine, KindDone, KindAttempt:
	default:
		return false
	}
	if e.Target < 0 || e.Target >= len(s.targets) {
		return true // not one of ours; nothing sensible to do with it
	}
	t := s.targets[e.Target]
	switch e.Kind {
	case KindStart:
		t.state = InFlight
	case KindLine:
		if t.state == Unstarted {
			t.state = InFlight
		}
		t.add(e.Text, e.Partial, s.max)
	case KindAttempt:
		// A retry: only the final Attempt's output is kept.
		t.state = InFlight
		t.reset()
	case KindDone:
		t.state = Finished
	}
	return true
}

// in returns the Targets in state, in input order.
func (s *joinState) in(state TargetState) []*joinTarget {
	var ts []*joinTarget
	for _, t := range s.targets {
		if t.state == state {
			ts = append(ts, t)
		}
	}
	return ts
}

// counts is how many Targets are in each state.
func (s *joinState) counts() (unstarted, inFlight, finished int) {
	return len(s.in(Unstarted)), len(s.in(InFlight)), len(s.in(Finished))
}

// render is the rendering at the end of the Run: interruptedSummary if the
// Run was interrupted, else summary. It builds only the one it returns: the
// groups hold up to a mebibyte of output per Target.
func (s *joinState) render(paint Painter, interrupted bool) string {
	if interrupted {
		return s.interruptedSummary(paint)
	}
	return s.summary(paint)
}

// summary is the rendering at the end of the Run: the Targets that finished.
// Skipped ones (never started) are left out, since they have no output, not
// even none; (K/N) still counts against all of them.
func (s *joinState) summary(paint Painter) string {
	return s.group(paint, s.in(Finished))
}

// interruptedSummary is the rendering at the end of an interrupted Run (a
// signal, a closed stdout), written instead of summary. The header
// "interrupted: M of N finished" replaces "finished with K unique results";
// the finished Targets follow, grouped as usual, and then two lists, each
// only if it is not empty:
//
//	interrupted while running (2): web2 web4
//	skipped (3): web5 web6 web7
//
// The first lists the Targets that were still in flight when the Run ended
// (their partial output is not shown: it is incomplete, and it would make the
// groups unreliable); the second lists the Targets that never started. The
// second repeats the Skipped listing on stderr, so that the summary on stdout
// is complete in itself. M counts the Targets in the Finished state; N is all
// of the Run's Targets.
func (s *joinState) interruptedSummary(paint Painter) string {
	_, _, finished := s.counts()
	var sb strings.Builder
	sb.WriteString("interrupted: " + paint.Paint(ColorMagenta, strconv.Itoa(finished)) + " of " +
		paint.Paint(ColorMagenta, strconv.Itoa(len(s.targets))) + " finished\n\n")
	_, body := s.groups(paint, s.in(Finished))
	sb.WriteString(body)
	for _, l := range []struct {
		title string
		state TargetState
	}{{"interrupted while running", InFlight}, {"skipped", Unstarted}} {
		ts := s.in(l.state)
		if len(ts) == 0 {
			continue
		}
		sb.WriteString(l.title + " (" + paint.Paint(ColorMagenta, strconv.Itoa(len(ts))) + "):")
		for _, t := range ts {
			sb.WriteString(" " + paint.Paint(ColorCyan, t.label))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// group renders ts as the join summary: the number of unique outputs, then
// each distinct output with the Labels that produced it. "(K/N)" counts
// against all of the Run's Targets, not just ts.
func (s *joinState) group(paint Painter, ts []*joinTarget) string {
	n, body := s.groups(paint, ts)
	head := "finished with " + paint.Paint(ColorMagenta, strconv.Itoa(n)) + " unique result"
	if n != 1 {
		head += "s"
	}
	return head + "\n\n" + body
}

// groups renders each distinct output among ts with the Labels that produced
// it, and returns how many distinct outputs there are.
func (s *joinState) groups(paint Painter, ts []*joinTarget) (int, string) {
	type bucket struct {
		first *joinTarget
		among []string
	}
	var buckets []*bucket
	byKey := map[[sha256.Size]byte]*bucket{}
	for _, t := range ts {
		k := t.key()
		b, ok := byKey[k]
		if !ok {
			b = &bucket{first: t}
			byKey[k] = b
			buckets = append(buckets, b)
		}
		b.among = append(b.among, t.label)
	}

	var sb strings.Builder
	for _, b := range buckets {
		sb.WriteString("hosts (" + paint.Paint(ColorMagenta, strconv.Itoa(len(b.among))) + "/" +
			paint.Paint(ColorMagenta, strconv.Itoa(len(s.targets))) + "):")
		for _, l := range b.among {
			sb.WriteString(" " + paint.Paint(ColorCyan, l))
		}
		sb.WriteString("\n")
		text, empty := b.first.shown()
		if empty {
			sb.WriteString(paint.Paint(ColorMagenta, "- no output -") + "\n")
		} else {
			sb.WriteString(text)
		}
		sb.WriteString("\n")
	}
	return len(buckets), sb.String()
}
