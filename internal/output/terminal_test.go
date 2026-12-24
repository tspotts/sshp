package output_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/tspotts/sshp/internal/output"
)

func TestIsTerminalIsFalseForEverythingButATerminal(t *testing.T) {
	devNull, err := os.Open(os.DevNull) // a character device, but not a terminal
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	file, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	for name, w := range map[string]any{"buffer": &bytes.Buffer{}, "/dev/null": devNull, "file": file, "pipe": w} {
		if output.IsTerminal(w.(interface{ Write([]byte) (int, error) })) {
			t.Errorf("%s reported as a terminal", name)
		}
	}
}
