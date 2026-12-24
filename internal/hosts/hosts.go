package hosts

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Target is one entry from the hosts input, with the Label shown in output.
type Target struct {
	// Arg is the exact string handed to ssh.
	Arg string
	// Label is shown in output, derived from Arg (see Label).
	Label string
}

// ErrEmpty is returned by Parse when the input holds no Targets.
var ErrEmpty = errors.New("no hosts specified")

const utf8BOM = "\ufeff"

// Parse reads the hosts input: one Target per line, in order. Blank lines and
// lines whose first non-blank character is '#' are skipped, a trailing CR is
// tolerated, and a leading UTF-8 byte-order mark is ignored. Duplicates are
// kept and lines may be any length. An entry that starts with '-' or contains
// whitespace or control characters is rejected, as is an input with no
// entries (ErrEmpty). trim selects Label trimming (-t).
func Parse(r io.Reader, trim bool) ([]Target, error) {
	br := bufio.NewReader(r)
	// A UTF-8 byte-order mark (Windows editors add one) is not part of the
	// first entry; without this it would reach ssh and the Label.
	if bom, err := br.Peek(len(utf8BOM)); err == nil && string(bom) == utf8BOM {
		_, _ = br.Discard(len(utf8BOM))
	}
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
				targets = append(targets, Target{Arg: line, Label: Label(line, trim)})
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
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut-- // back up to a character boundary
	}
	return s[:cut] + "..."
}
