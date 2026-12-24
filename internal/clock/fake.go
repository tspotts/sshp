package clock

import (
	"sort"
	"sync"
	"time"
)

// Fake is a Clock that only moves when Advance is called. It is safe for
// concurrent use.
//
// A test drives code that waits on a Timer like this: start the code, wait
// until the Timer exists (testutil.WaitFor on Pending), then Advance. Waiting
// on Pending is what makes the test deterministic: advancing before the code
// has created its timer would silently miss it.
type Fake struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer // pending, unordered
}

// NewFake returns a Fake whose Now is start.
func NewFake(start time.Time) *Fake { return &Fake{now: start} }

// Now returns the fake time.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// NewTimer returns a timer due d after the fake Now. A timer with d <= 0 is
// due immediately but, unlike time.NewTimer, still fires only on the next
// Advance (Advance(0) will do), so a test sees one consistent rule.
func (f *Fake) NewTimer(d time.Duration) Timer {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := &fakeTimer{f: f, due: f.now.Add(d), c: make(chan time.Time, 1)}
	f.timers = append(f.timers, t)
	return t
}

// Pending is the number of timers that have neither fired nor been stopped.
func (f *Fake) Pending() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.timers)
}

// Advance moves the fake time forward by d and fires every timer that has
// become due, earliest first. Each timer delivers its own due time.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	sort.SliceStable(f.timers, func(i, j int) bool { return f.timers[i].due.Before(f.timers[j].due) })
	rest := f.timers[:0]
	for _, t := range f.timers {
		if t.due.After(f.now) {
			rest = append(rest, t)
			continue
		}
		t.c <- t.due // buffered and fired once, so never blocks
	}
	f.timers = rest
}

type fakeTimer struct {
	f   *Fake
	due time.Time
	c   chan time.Time
}

func (t *fakeTimer) C() <-chan time.Time { return t.c }

func (t *fakeTimer) Stop() bool {
	t.f.mu.Lock()
	defer t.f.mu.Unlock()
	for i, p := range t.f.timers {
		if p == t {
			t.f.timers = append(t.f.timers[:i], t.f.timers[i+1:]...)
			return true
		}
	}
	return false
}
