package output

import (
	"io"
	"os"

	"golang.org/x/term"
)

// ANSI colour codes, as upstream sshp writes them.
const (
	ColorRed     = "\x1b[0;31m"
	ColorGreen   = "\x1b[0;32m"
	ColorYellow  = "\x1b[0;33m"
	ColorMagenta = "\x1b[0;35m"
	ColorCyan    = "\x1b[0;36m"
	colorReset   = "\x1b[0m"
)

// Painter adds ANSI colour to text for one output stream. The zero value
// paints nothing, so a Painter built for a stream that is not a terminal (or
// with -c off) makes every helper return plain text.
//
// Every renderer takes its colours from a Painter, so a new renderer (group
// headers, the join summary) gets -c and NO_COLOR behaviour for free.
type Painter struct{ on bool }

// NewPainter returns a Painter that colours when on is true.
func NewPainter(on bool) Painter { return Painter{on: on} }

// Paint returns s wrapped in color and a reset, or s itself when colour is
// off. Escape sequences inside s are not touched.
func (p Painter) Paint(color, s string) string {
	if !p.on {
		return s
	}
	return color + s + colorReset
}

// Header is the "[label]" that identifies a Target: the label is cyan inside
// plain brackets. Line mode prefixes output with it, group mode puts it on a
// line of its own, and -e lines start with it.
func (p Painter) Header(label string) string {
	return "[" + p.Paint(ColorCyan, label) + "]"
}

// DebugLine is a -d line: "[sshp] text\n", sshp in cyan. Lines written
// before the Run starts (the startup summary) use it directly; the Printer
// uses it for KindDebug events.
func (p Painter) DebugLine(text string) string {
	return p.Header("sshp") + " " + text + "\n"
}

// IsTerminal reports whether w is a terminal. It is how -c auto decides
// whether colour is wanted; only an *os.File can be one.
func IsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}
