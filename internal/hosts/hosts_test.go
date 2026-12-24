package hosts

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func parse(t *testing.T, input string) []Target {
	t.Helper()
	got, err := Parse(strings.NewReader(input), false)
	if err != nil {
		t.Fatalf("Parse(%q) error: %v", input, err)
	}
	return got
}

func targetArgs(ts []Target) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Arg
	}
	return out
}

func TestParseAcceptsAndOrders(t *testing.T) {
	input := "web1\n\n   \n# comment\n   # indented comment\nroot@web2.example.com\n\t\nssh://u@h:22\n[2001:db8::1]\n10.0.0.1\n"
	want := []string{"web1", "root@web2.example.com", "ssh://u@h:22", "[2001:db8::1]", "10.0.0.1"}
	if got := targetArgs(parse(t, input)); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Every Target form upstream's test_05 accepts reaches ssh verbatim,
// including ones that are not valid addresses: ssh is the judge of those.
func TestParsePassesTargetFormsThroughVerbatim(t *testing.T) {
	want := []string{
		"alias", "user@host", "192.168.1.1", "user@192.168.1.1", "[2001:db8::1]",
		"[2001:db8::2001:db8::11]", "ssh://user@host:2222", "ssh://[2001:db8::1]:22", "host.example.com",
	}
	if got := targetArgs(parse(t, strings.Join(want, "\n")+"\n")); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseKeepsDuplicates(t *testing.T) {
	want := []string{"a", "b", "a"}
	if got := targetArgs(parse(t, "a\nb\na\n")); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseToleratesCRLFAndMissingFinalNewline(t *testing.T) {
	want := []string{"a", "b", "c"}
	if got := targetArgs(parse(t, "a\r\nb\r\n# c\r\n\r\nc")); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseAcceptsLongLines(t *testing.T) {
	long := strings.Repeat("a", 1<<20)
	got := targetArgs(parse(t, long+"\n# "+long+"\nx\n"))
	if len(got) != 2 || got[0] != long || got[1] != "x" {
		t.Errorf("long entry or long comment mishandled: %d entries", len(got))
	}
}

func TestParseDerivesLabels(t *testing.T) {
	got, err := Parse(strings.NewReader("dave@h.example.com\n"), true)
	if err != nil {
		t.Fatal(err)
	}
	want := []Target{{Arg: "dave@h.example.com", Label: "h"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	got, _ = Parse(strings.NewReader("dave@h.example.com\n"), false)
	if got[0].Label != "dave@h.example.com" {
		t.Errorf("untrimmed label = %q", got[0].Label)
	}
}

func TestParseRejects(t *testing.T) {
	tests := []struct {
		name  string
		input string
		line  string
	}{
		{"leading dash", "ok\n-oProxyCommand=x\n", "line 2"},
		{"inner space", "a b\n", "line 1"},
		{"trailing space", "a \n", "line 1"},
		{"leading space on entry", "ok\nok\n a\n", "line 3"},
		{"tab", "a\tb\n", "line 1"},
		{"control char", "a\x01b\n", "line 1"},
		{"stray carriage return", "a\rb\n", "line 1"},
		{"nul", "a\x00\n", "line 1"},
		{"unicode space", "a\u00a0b\n", "line 1"},
		{"inline comment", "host # note\n", "line 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(tt.input), false)
			if err == nil {
				t.Fatal("expected error")
			}
			if errors.Is(err, ErrEmpty) {
				t.Fatalf("got ErrEmpty, want a line error: %v", err)
			}
			if !strings.Contains(err.Error(), tt.line) {
				t.Errorf("error %q does not mention %q", err, tt.line)
			}
		})
	}
}

func TestParseEmptyList(t *testing.T) {
	for _, input := range []string{"", "\n\n", "# only\n  \n# comments\n"} {
		_, err := Parse(strings.NewReader(input), false)
		if !errors.Is(err, ErrEmpty) {
			t.Errorf("Parse(%q) error = %v, want ErrEmpty", input, err)
		}
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestParseReadError(t *testing.T) {
	if _, err := Parse(errReader{}, false); err == nil || errors.Is(err, ErrEmpty) {
		t.Errorf("error = %v, want a read error", err)
	}
}

// Windows editors save UTF-8 files with a byte-order mark. It is not part of
// the first entry (or comment) and must not reach ssh or the Label.
func TestParseIgnoresALeadingByteOrderMark(t *testing.T) {
	for _, input := range []string{"\ufeffweb1\nweb2\n", "\ufeff# hosts\nweb1\nweb2\n"} {
		got := targetArgs(parse(t, input))
		if want := []string{"web1", "web2"}; !reflect.DeepEqual(got, want) {
			t.Errorf("Parse(%q) = %q, want %q", input, got, want)
		}
	}
}

// An error message that quotes a long entry shortens it on a character
// boundary, so a multibyte character is never cut in half.
func TestParseErrorShortensLongEntriesOnACharacterBoundary(t *testing.T) {
	entry := "-" + strings.Repeat("a", 62) + "é" + strings.Repeat("b", 10)
	_, err := Parse(strings.NewReader(entry+"\n"), false)
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), `\xc3`) {
		t.Errorf("error cuts a character in half: %v", err)
	}
}
