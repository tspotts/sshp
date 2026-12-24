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
