package fakessh

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// State is the per-test state directory (see the package comment for the
// layout). It is used by the fake to record and by tests to read back, so the
// paths live in one place.
type State struct{ Dir string }

// Key turns a Target into a file name: path-escaped, so "ssh://u@h" and
// "a/b" are safe.
func Key(target string) string { return url.PathEscape(target) }

func (s State) path(kind, name string) string { return filepath.Join(s.Dir, kind, name) }

func attemptName(target string, n int) string { return Key(target) + "." + strconv.Itoa(n) }

func (s State) create(kind, name string, data []byte) error {
	if err := os.MkdirAll(filepath.Join(s.Dir, kind), 0o755); err != nil {
		return err
	}
	return os.WriteFile(s.path(kind, name), data, 0o644)
}

// NextAttempt claims and returns the next Attempt number for target. The
// claim is an exclusive file creation, so concurrent invocations never share
// a number.
func (s State) NextAttempt(target string) (int, error) {
	if err := os.MkdirAll(filepath.Join(s.Dir, "attempt"), 0o755); err != nil {
		return 0, err
	}
	for n := 1; ; n++ {
		f, err := os.OpenFile(s.path("attempt", attemptName(target, n)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		return n, f.Close()
	}
}

// Attempts returns how many Attempts have started for target.
func (s State) Attempts(target string) int {
	entries, _ := os.ReadDir(filepath.Join(s.Dir, "attempt"))
	prefix := Key(target) + "."
	n := 0
	for _, e := range entries {
		if num, ok := strings.CutPrefix(e.Name(), prefix); ok {
			if _, err := strconv.Atoi(num); err == nil {
				n++
			}
		}
	}
	return n
}

func (s State) record(target string, attempt int, argv []string) error {
	data, err := json.Marshal(argv)
	if err != nil {
		return err
	}
	name := attemptName(target, attempt)
	if err := s.create("argv", name, data); err != nil {
		return err
	}
	return s.create("pid", name, []byte(strconv.Itoa(os.Getpid())))
}

func (s State) recordSignal(target string, attempt int, name string) {
	_ = os.MkdirAll(filepath.Join(s.Dir, "signals"), 0o755)
	f, err := os.OpenFile(s.path("signals", attemptName(target, attempt)), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, name)
}

func (s State) markStarted(target string) error { return s.create("started", Key(target), nil) }

// HasStarted reports whether target's gate has been reached.
func (s State) HasStarted(target string) bool { return exists(s.path("started", Key(target))) }

// Started lists the Targets whose gate has been reached, as file-safe keys.
func (s State) Started() []string {
	entries, _ := os.ReadDir(filepath.Join(s.Dir, "started"))
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, e.Name())
	}
	return keys
}

// Release opens target's gate.
func (s State) Release(target string) error { return s.create("release", Key(target), nil) }

// ReleaseAll opens every gate, now and in the future. Test cleanup uses it so
// a failed test cannot leave fakes blocked at a gate.
func (s State) ReleaseAll() error { return s.create("release", "*all", nil) }

// IsReleased reports whether target's gate has been opened.
func (s State) IsReleased(target string) bool {
	return exists(s.path("release", Key(target))) || exists(s.path("release", "*all"))
}

func (s State) recordHolder(target string, attempt, pid int) error {
	return s.create("pid", attemptName(target, attempt)+".holder", []byte(strconv.Itoa(pid)))
}

// ReleaseHolder lets the grandchild spawned by target's HoldPipe step exit,
// which closes the pipe it holds.
func (s State) ReleaseHolder(target string) error {
	return s.create("release-holder", Key(target), nil)
}

// ReleaseAllHolders lets every pipe-holding grandchild exit, and nothing else.
func (s State) ReleaseAllHolders() error { return s.create("release-holder", "*all", nil) }

// holderReleased reports whether target's pipe holder may exit. ReleaseAll
// releases every holder too.
func (s State) holderReleased(target string) bool {
	return exists(s.path("release-holder", Key(target))) || exists(s.path("release-holder", "*all")) || exists(s.path("release", "*all"))
}

// Argv returns the argv (without the program name) recorded for an Attempt.
func (s State) Argv(target string, attempt int) ([]string, error) {
	data, err := os.ReadFile(s.path("argv", attemptName(target, attempt)))
	if err != nil {
		return nil, err
	}
	var argv []string
	return argv, json.Unmarshal(data, &argv)
}

// Pids returns every pid the fake recorded, across all Targets and Attempts.
func (s State) Pids() []int {
	entries, _ := os.ReadDir(filepath.Join(s.Dir, "pid"))
	var pids []int
	for _, e := range entries {
		data, err := os.ReadFile(s.path("pid", e.Name()))
		if err != nil {
			continue
		}
		if pid, err := strconv.Atoi(string(data)); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

// Signals returns the signal names recorded for an Attempt, in order.
func (s State) Signals(target string, attempt int) []string {
	data, err := os.ReadFile(s.path("signals", attemptName(target, attempt)))
	if err != nil {
		return nil
	}
	return strings.Fields(string(data))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
