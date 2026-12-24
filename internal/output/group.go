package output

import "io"

// Group mode (-g): a header "[label]" on a line of its own is printed
// whenever the Target producing output differs from the one whose output was
// printed last, and the lines themselves carry no prefix. Interleaving
// Targets therefore repeat their headers (upstream's test_17: [host-1],
// [host-2], [host-1], [host-2]). With -a there are no headers at all and the
// output is the bare lines.
//
// Unspecified choices made here:
//
//   - Child stdout and stderr go to different streams (see the package doc),
//     so each stream keeps its own "current Target": a header is printed on a
//     stream when the last header written to that stream was another
//     Target's. Redirecting either stream alone still gives a readable group
//     listing. On a terminal this means a Target that writes to both streams
//     gets a header on each, where upstream (one merged stream) printed one.
//   - When the streams are merged (a terminal, 2>&1) the order of lines across
//     them matters too, so a line also gets a header when the last child
//     output on either stream was another Target's: A on stdout, B on stderr,
//     then A on stdout again must not leave A's second line under B's header.
//     A stream redirected alone may then repeat a header, never lose one.
//   - Only child output (KindLine) starts or ends a group. Diagnostics, -e
//     and -d lines name their Target themselves and leave the current
//     Target alone; the lines they are printed between keep their header.
//   - -s prints no child output, so it prints no headers.
//   - A header and the line that caused it are written with one Write call.
//   - Upstream inserted a newline before a header when the previous chunk did
//     not end in one, and (on main, after v1.1.5) ended the output with one.
//     The printer receives whole lines and always ends them with a newline,
//     so both hold by construction and there is no state for it.
type groupKey struct {
	target int
	label  string
}

type groupState struct {
	// last is the Target (by index) and Label whose header was last written
	// to each stream, valid once headed is set. Labels need not be unique
	// (duplicate entries, -t), so the index tells two Targets with the same
	// Label apart.
	last   [2]groupKey
	headed [2]bool
	// latest is the Target whose child output came last on either stream,
	// valid once any has come.
	latest groupKey
	any    bool
}

// groupLine renders one line of child output in group mode.
func (p *Printer) groupLine(e Event) error {
	w, paint, color := p.stdout, p.opts.Stdout, ColorGreen
	if e.Stream == Stderr {
		w, paint, color = p.stderr, p.opts.Stderr, ColorRed
	}
	line := paint.Paint(color, e.Text+"\n")
	key := groupKey{e.Target, e.Label}
	g := &p.group
	if !p.opts.Anonymous && (!g.headed[e.Stream] || g.last[e.Stream] != key || (g.any && g.latest != key)) {
		g.last[e.Stream], g.headed[e.Stream] = key, true
		line = paint.Header(e.Label) + "\n" + line
	}
	g.latest, g.any = key, true
	_, err := io.WriteString(w, line)
	return err
}
