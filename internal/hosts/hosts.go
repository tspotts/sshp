package hosts

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// Target is one entry from the hosts input, with the Label shown in output.
type Target struct {
	// Dest is the exact destination string handed to ssh.
	Dest string
	// Label is the display name derived from Dest (see Label).
	Label string
}

// ErrEmpty is returned by Parse when the input holds no Targets.
var ErrEmpty = errors.New("no hosts specified")

// Parse reads the hosts input: one Target per line, in order. Blank lines and
// lines whose first non-blank character is '#' are skipped, and a trailing CR
// is tolerated. Duplicates are kept and lines may be any length. An entry that
// starts with '-' or contains whitespace or control characters is rejected, as
// is an input with no entries (ErrEmpty). trim selects Label trimming (-t).
func Parse(r io.Reader, trim bool) ([]Target, error) {
	br := bufio.NewReader(r)
	var targets []Target
	for n := 1; ; n++ {
		line, err := br.ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, fmt.Errorf("reading hosts: %w", err)
		}
		if line != "" {
			line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if t := strings.TrimSpace(line); t != "" && t[0] != '#' {
				if err := validate(line); err != nil {
					return nil, fmt.Errorf("hosts line %d: %w", n, err)
				}
				targets = append(targets, Target{Dest: line, Label: Label(line, trim)})
			}
		}
		if err == io.EOF {
			break
		}
	}
	if len(targets) == 0 {
		return nil, ErrEmpty
	}
	return targets, nil
}

func validate(entry string) error {
	if entry[0] == '-' {
		return fmt.Errorf("entry %q starts with '-'", abbrev(entry))
	}
	for _, r := range entry {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("entry %q contains whitespace or a control character", abbrev(entry))
		}
	}
	return nil
}

// abbrev shortens s for error messages, since entries may be very long.
func abbrev(s string) string {
	const max = 64
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
