package supervisor_test

import (
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/output"
	"github.com/tspotts/sshp/internal/supervisor"
	"github.com/tspotts/sshp/internal/testutil"
	"github.com/tspotts/sshp/internal/testutil/fakessh"
)

// startSup is harness.start that also returns the Supervisor, the handle for
// Status.
func (h *harness) startSup(t *testing.T) (*supervisor.Supervisor, func() (supervisor.Result, error)) {
	t.Helper()
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		res supervisor.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := s.Run()
		done <- outcome{res, err}
	}()
	return s, func() (supervisor.Result, error) {
		o := <-done
		return o.res, o.err
	}
}

// active flattens a report's running Targets to "label/attempt/elapsed",
// sorted: which of two simultaneously started Targets is first is not defined.
func active(r output.StatusReport) []string {
	var got []string
	for _, a := range r.Active {
		got = append(got, a.Label+"/"+strconv.Itoa(a.Attempt)+"/"+a.Elapsed.String())
	}
	sort.Strings(got)
	return got
}

func waitFinished(t *testing.T, s *supervisor.Supervisor, ok, failed int) {
	t.Helper()
	testutil.WaitFor(t, testutil.DefaultDeadline, func() bool {
		r := s.Snapshot()
		return r.OK == ok && r.Failed == failed
	}, "the Targets to finish")
}

func TestStatusReportsExactCountsAndElapsedTimes(t *testing.T) {
	h, clk := newTimedHarness(t, fakessh.Scenario{
		"a":   {{fakessh.Gate()}},
		"b":   {{fakessh.Gate()}},
		"bad": {{fakessh.Gate(), fakessh.Exit(2)}},
		"d":   {{fakessh.Gate()}},
	}, 0, 2, "a", "b", "bad", "d")
	s, wait := h.startSup(t)

	h.WaitStarted("a", "b")
	clk.Advance(5 * time.Second)
	got := s.Snapshot()
	if got.Pending != 2 || got.OK != 0 || got.Failed != 0 {
		t.Errorf("counts %+v, want 2 pending", got)
	}
	if want := "a/1/5s b/1/5s"; strings.Join(active(got), " ") != want {
		t.Errorf("active %v, want %s", active(got), want)
	}

	// a succeeds; bad takes its Slot. Elapsed is per Target, from taking the
	// Slot, so b has 8s and bad 3s.
	h.Release("a")
	h.WaitStarted("bad")
	waitFinished(t, s, 1, 0)
	clk.Advance(3 * time.Second)
	got = s.Snapshot()
	if got.Pending != 1 || got.OK != 1 || got.Failed != 0 {
		t.Errorf("counts %+v", got)
	}
	if want := "b/1/8s bad/1/3s"; strings.Join(active(got), " ") != want {
		t.Errorf("active %v, want %s", active(got), want)
	}

	// The report itself: one request, written to stderr while the Run goes on.
	s.Status()

	h.Release("bad")
	waitFinished(t, s, 1, 1)
	h.WaitStarted("d")
	got = s.Snapshot()
	if got.Pending != 0 || len(got.Active) != 2 {
		t.Errorf("counts %+v", got)
	}

	h.Release("b", "d")
	res, err := wait()
	if err != nil {
		t.Fatal(err)
	}
	// The Run went on normally after the status request.
	if res.Failed != 1 || supervisor.ExitCode(res, err) != supervisor.ExitTargetFail {
		t.Errorf("result %+v", res)
	}
	got = s.Snapshot()
	if got.Pending != 0 || got.OK != 3 || got.Failed != 1 || len(got.Active) != 0 {
		t.Errorf("final counts %+v", got)
	}
	// Both of b's and bad's report lines, in start order within one write.
	if !strings.HasPrefix(h.stderr.String(), "[sshp] status: 1 pending, 2 running, 1 finished ok, 0 failed\n") ||
		!strings.Contains(h.stderr.String(), "[sshp] running b: attempt 1, 8s\n") ||
		!strings.Contains(h.stderr.String(), "[sshp] running bad: attempt 1, 3s\n") {
		t.Errorf("stderr %q", h.stderr.String())
	}
	if h.stdout.String() != "" {
		t.Errorf("stdout %q, the report must not touch it", h.stdout.String())
	}
}

func TestStatusBeforeAndAfterTheRunIsHarmless(t *testing.T) {
	h := newHarness(t, fakessh.Scenario{"h": {{fakessh.Stdout("x")}}}, 1, "h")
	s, err := supervisor.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}
	s.Status() // no Run yet: nothing to report to
	if r := s.Snapshot(); r.Pending != 1 || len(r.Active) != 0 {
		t.Errorf("before the Run: %+v, want 1 pending", r)
	}
	if _, err := s.Run(); err != nil {
		t.Fatal(err)
	}
	s.Status() // the printer is gone; must not panic or write
	if h.stdout.String() != "[h] x\n" || h.stderr.String() != "" {
		t.Errorf("stdout %q stderr %q", h.stdout.String(), h.stderr.String())
	}
}

func TestConcurrencyStatusIsSafeToCallDuringARun(t *testing.T) {
	names := []string{"a", "b", "c", "d", "e", "f"}
	sc := fakessh.Scenario{}
	for _, n := range names {
		sc[n] = [][]fakessh.Step{{fakessh.Stdout(n), fakessh.Gate()}}
	}
	h := newHarness(t, sc, 3, names...)
	s, wait := h.startSup(t)

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				s.Status()
				_ = s.Snapshot()
			}
		}()
	}
	h.WaitStarted("a", "b", "c")
	h.Release(names...)
	res, err := wait()
	wg.Wait()
	if err != nil || res.Failed != 0 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if got := len(lines(h.stdout.String())); got != len(names) {
		t.Errorf("stdout %q", h.stdout.String())
	}
}
