package testutil

import (
	"os"
	"os/signal"
	"testing"
)

// UnignoreSignals makes the test process handle sigs for the rest of the
// test, whatever its parent left it with. A run under `nohup` ignores SIGHUP
// and a background job in a non-interactive shell ignores SIGINT. sshp keeps
// a signal it inherited ignored, so without this its shutdown tests
// would never see the signals they send, or the children they start would
// inherit the ignored disposition.
//
// Handled, not ignored, is what signal.Ignored reports once Notify has been
// called, and a child started while the handler is installed gets the default
// disposition at exec. The handler is removed when the test ends, so a Ctrl-C
// is not swallowed by a test binary that is no longer running a signal test.
func UnignoreSignals(t testing.TB, sigs ...os.Signal) {
	t.Helper()
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, sigs...)
	t.Cleanup(func() { signal.Stop(ch) })
}
