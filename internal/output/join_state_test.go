package output

import "testing"

// These tests pin the seams that retries (#18) and interrupt (#20) build on:
// per-Target state, discarding a Target's buffered output, and rendering a
// subset of the Targets.

func observeAll(s *joinState, events ...Event) {
	for _, e := range events {
		s.observe(e)
	}
}

func TestJoinStateTracksUnstartedInFlightAndFinished(t *testing.T) {
	s := newJoinState(JoinOptions{Labels: []string{"a", "b", "c"}, MaxOutput: 100})
	if u, f, d := s.counts(); u != 3 || f != 0 || d != 0 {
		t.Fatalf("initially %d/%d/%d", u, f, d)
	}
	observeAll(s, Start(0, "a"), Line("a", Stdout, "x").ForTarget(0), Start(1, "b"), Done(0, "a"))
	if u, f, d := s.counts(); u != 1 || f != 1 || d != 1 {
		t.Fatalf("unstarted/in flight/finished %d/%d/%d, want 1/1/1", u, f, d)
	}
	if got := s.in(InFlight); len(got) != 1 || got[0].label != "b" {
		t.Errorf("in flight %v", got)
	}
	if got := s.in(Unstarted); len(got) != 1 || got[0].label != "c" {
		t.Errorf("unstarted %v", got)
	}
}

func TestJoinStateResetDiscardsAnEarlierAttempt(t *testing.T) {
	s := newJoinState(JoinOptions{Labels: []string{"a", "b"}, MaxOutput: 4})
	observeAll(s, Start(0, "a"), Line("a", Stderr, "first attempt, long").ForTarget(0))
	s.targets[0].reset()
	observeAll(s, Line("a", Stdout, "ok").ForTarget(0), Done(0, "a"),
		Start(1, "b"), Line("b", Stdout, "ok").ForTarget(1), Done(1, "b"))
	want := "finished with 1 unique result\n\nhosts (2/2): a b\nok\n\n"
	if got := s.summary(Painter{}); got != want {
		t.Errorf("got %q want %q", got, want)
	}
	if s.targets[0].state != Finished {
		t.Errorf("reset changed the state to %v", s.targets[0].state)
	}
}

func TestJoinStateGroupRendersOnlyTheTargetsGiven(t *testing.T) {
	s := newJoinState(JoinOptions{Labels: []string{"a", "b", "c"}, MaxOutput: 100})
	observeAll(s, Start(0, "a"), Line("a", Stdout, "x").ForTarget(0), Done(0, "a"), Start(1, "b"),
		Line("b", Stdout, "partial").ForTarget(1))
	want := "finished with 1 unique result\n\nhosts (1/3): a\nx\n\n"
	if got := s.group(Painter{}, s.in(Finished)); got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestJoinStateAttemptStartDiscardsTheEarlierAttemptAndKeepsTheTargetInFlight(t *testing.T) {
	s := newJoinState(JoinOptions{Labels: []string{"a", "b"}, MaxOutput: 4})
	// The first Attempt overflowed the cap, so it was truncated as well.
	observeAll(s, Start(0, "a"), Line("a", Stderr, "first attempt, long").ForTarget(0))
	if !s.targets[0].truncated {
		t.Fatal("setup: the first Attempt should have been truncated")
	}
	observeAll(s, AttemptStart(0, "a", 2))
	if s.targets[0].state != InFlight {
		t.Errorf("state %v after a retry starts, want InFlight", s.targets[0].state)
	}
	observeAll(s, Line("a", Stdout, "ok").ForTarget(0), Done(0, "a"),
		Start(1, "b"), Line("b", Stdout, "ok").ForTarget(1), Done(1, "b"))
	want := "finished with 1 unique result\n\nhosts (2/2): a b\nok\n\n"
	if got := s.summary(Painter{}); got != want {
		t.Errorf("got %q want %q", got, want)
	}
}
