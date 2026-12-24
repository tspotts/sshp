package output_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/tspotts/sshp/internal/output"
)

// recorder is a writer that remembers each Write call separately.
type recorder struct {
	writes []string
	err    error
}

func (r *recorder) Write(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	r.writes = append(r.writes, string(p))
	return len(p), nil
}

func feed(events ...output.Event) <-chan output.Event {
	ch := make(chan output.Event, len(events))
	for _, e := range events {
		ch <- e
	}
	close(ch)
	return ch
}

func TestLineModePrefixesLabelAndSplitsStreams(t *testing.T) {
	var out, errOut recorder
	p := output.NewPrinter(&out, &errOut, output.Options{})
	err := p.Run(feed(
		output.Line("h1", output.Stdout, "hello"),
		output.Line("h2", output.Stderr, "oops"),
		output.Line("h1", output.Stdout, ""),
		output.Message("h2", "ssh failed"),
	))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(out.writes, ""), "[h1] hello\n[h1] \n"; got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
	if got, want := strings.Join(errOut.writes, ""), "[h2] oops\n[h2] ssh failed\n"; got != want {
		t.Errorf("stderr %q, want %q", got, want)
	}
}

func TestEachLineIsOneWrite(t *testing.T) {
	// One Write per line is what makes output flush per line when stdout is
	// a pipe, and keeps a line whole.
	var out, errOut recorder
	err := output.NewPrinter(&out, &errOut, output.Options{}).Run(feed(
		output.Line("a", output.Stdout, "1"),
		output.Line("b", output.Stdout, "2"),
	))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.writes) != 2 || out.writes[0] != "[a] 1\n" || out.writes[1] != "[b] 2\n" {
		t.Errorf("writes %q", out.writes)
	}
}

func TestLinesKeepCarriageReturnsAndUTF8(t *testing.T) {
	var out, errOut recorder
	_ = output.NewPrinter(&out, &errOut, output.Options{}).Run(feed(output.Line("h", output.Stdout, "caf\u00e9 \u2603\r")))
	if got := strings.Join(out.writes, ""); got != "[h] caf\u00e9 \u2603\r\n" {
		t.Errorf("stdout %q", got)
	}
}

func TestWriteErrorIsReportedAndEventsKeepBeingConsumed(t *testing.T) {
	boom := errors.New("boom")
	out := &recorder{err: boom}
	var errOut recorder
	ch := make(chan output.Event) // unbuffered: senders block unless Run keeps draining
	done := make(chan error, 1)
	go func() { done <- output.NewPrinter(out, &errOut, output.Options{}).Run(ch) }()
	for i := 0; i < 5; i++ {
		ch <- output.Line("h", output.Stdout, "x")
	}
	close(ch)
	if err := <-done; !errors.Is(err, boom) {
		t.Errorf("err=%v, want boom", err)
	}
}
