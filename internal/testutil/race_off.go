//go:build !race

package testutil

// raceEnabled is whether this test binary was built with -race. The sshp
// binary the tests run is then built with it too.
const raceEnabled = false
