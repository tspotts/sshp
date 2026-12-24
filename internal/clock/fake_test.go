package clock_test

import (
	"testing"
	"time"

	"github.com/tspotts/sshp/internal/clock"
	"github.com/tspotts/sshp/internal/testutil"
)

var epoch = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

func fired(t *testing.T, tm clock.Timer) bool {
	t.Helper()
	select {
	case <-tm.C():
		return true
	default:
		return false
	}
}

func TestFakeNowOnlyMovesWhenAdvanced(t *testing.T) {
	f := clock.NewFake(epoch)
	if !f.Now().Equal(epoch) {
		t.Fatalf("Now=%v", f.Now())
	}
	f.Advance(90 * time.Second)
	if want := epoch.Add(90 * time.Second); !f.Now().Equal(want) {
		t.Errorf("Now=%v, want %v", f.Now(), want)
	}
}

func TestFakeTimerFiresExactlyAtItsDeadline(t *testing.T) {
	f := clock.NewFake(epoch)
	tm := f.NewTimer(3 * time.Second)
	f.Advance(3*time.Second - time.Nanosecond)
	if fired(t, tm) {
		t.Fatal("fired early")
	}
	f.Advance(time.Nanosecond)
	if !fired(t, tm) {
		t.Fatal("did not fire at its deadline")
	}
}

func TestFakeTimerDeliversTheTimeItFiredAt(t *testing.T) {
	f := clock.NewFake(epoch)
	tm := f.NewTimer(time.Second)
	f.Advance(time.Hour)
	got := <-tm.C()
	if want := epoch.Add(time.Second); !got.Equal(want) {
		t.Errorf("fired at %v, want %v", got, want)
	}
}

func TestFakeAdvanceFiresTimersInDeadlineOrder(t *testing.T) {
	f := clock.NewFake(epoch)
	late := f.NewTimer(2 * time.Second)
	early := f.NewTimer(time.Second)
	f.Advance(5 * time.Second)
	e, l := <-early.C(), <-late.C()
	if !e.Before(l) {
		t.Errorf("early fired at %v, late at %v", e, l)
	}
}

func TestFakePendingCountsTimersThatHaveNotFiredOrStopped(t *testing.T) {
	f := clock.NewFake(epoch)
	a := f.NewTimer(time.Second)
	f.NewTimer(2 * time.Second)
	if got := f.Pending(); got != 2 {
		t.Fatalf("Pending=%d, want 2", got)
	}
	if !a.Stop() {
		t.Error("Stop of a pending timer returned false")
	}
	if got := f.Pending(); got != 1 {
		t.Errorf("after Stop Pending=%d, want 1", got)
	}
	f.Advance(time.Hour)
	if got := f.Pending(); got != 0 {
		t.Errorf("after firing Pending=%d, want 0", got)
	}
}

func TestFakeStoppedTimerNeverFires(t *testing.T) {
	f := clock.NewFake(epoch)
	tm := f.NewTimer(time.Second)
	tm.Stop()
	f.Advance(time.Hour)
	if fired(t, tm) {
		t.Error("stopped timer fired")
	}
}

func TestFakeStopAfterFiringReturnsFalse(t *testing.T) {
	f := clock.NewFake(epoch)
	tm := f.NewTimer(time.Second)
	f.Advance(time.Second)
	if tm.Stop() {
		t.Error("Stop of a fired timer returned true")
	}
}

func TestFakeNonPositiveTimerFiresOnTheNextAdvance(t *testing.T) {
	f := clock.NewFake(epoch)
	tm := f.NewTimer(0)
	f.Advance(0)
	if !fired(t, tm) {
		t.Error("zero timer did not fire")
	}
}

func TestRealClockTimerFires(t *testing.T) {
	var c clock.Clock = clock.Real{}
	before := c.Now()
	tm := c.NewTimer(time.Millisecond)
	select {
	case <-tm.C():
	case <-time.After(testutil.DefaultDeadline):
		t.Fatal("real timer never fired")
	}
	if c.Now().Before(before) {
		t.Error("Now went backwards")
	}
}
