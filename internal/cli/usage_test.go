package cli

import (
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

// The usage text must document every flag the parser accepts.
func TestUsageMentionsEveryFlag(t *testing.T) {
	var f flags
	newFlagSet(&f).VisitAll(func(fl *pflag.Flag) {
		if !strings.Contains(Usage, "--"+fl.Name) {
			t.Errorf("usage does not mention --%s", fl.Name)
		}
		if fl.Shorthand != "" && !strings.Contains(Usage, "-"+fl.Shorthand+",") {
			t.Errorf("usage does not mention -%s", fl.Shorthand)
		}
	})
}

// Exit status 255 is ssh's own failure status and also a status a remote
// command can return; -h must say that retrying on it is therefore a guess.
func TestUsageDocumentsTheAmbiguityOf255(t *testing.T) {
	for _, want := range []string{"255", "remote command", "more than once", "never retried"} {
		if !strings.Contains(Usage, want) {
			t.Errorf("usage does not mention %q", want)
		}
	}
}

func TestUsageDocumentsInterrupting(t *testing.T) {
	for _, want := range []string{"SIGINT", "SIGTERM", "SIGHUP", "SIGKILL", "exits 4", "3s"} {
		if !strings.Contains(Usage, want) {
			t.Errorf("usage does not mention %q", want)
		}
	}
}
