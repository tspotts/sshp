package main

import (
	"runtime/debug"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	info := func(v string) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: v}}
	}
	for _, tc := range []struct {
		name    string
		stamped string
		info    *debug.BuildInfo
		want    string
	}{
		{"ldflags value wins", "v0.1.0", info("v9.9.9"), "v0.1.0"},
		{"ldflags value wins without build info", "v0.1.0", nil, "v0.1.0"},
		{"go install uses the module version", "dev", info("v0.2.0"), "v0.2.0"},
		{"go install of a pseudo-version", "dev", info("v0.2.1-0.20260102030405-abcdef123456"), "v0.2.1-0.20260102030405-abcdef123456"},
		{"local go build reports (devel)", "dev", info("(devel)"), "dev"},
		{"empty module version", "dev", info(""), "dev"},
		{"no build info at all", "dev", nil, "dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveVersion(tc.stamped, tc.info); got != tc.want {
				t.Errorf("resolveVersion(%q) = %q, want %q", tc.stamped, got, tc.want)
			}
		})
	}
}

// TestVersionIsStamped: -v prints the value the linker stamped into version.
func TestVersionIsStamped(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })
	version = "v1.2.3"
	code, out, errOut := runSSHP("", "-v")
	if code != 0 || out != "v1.2.3\n" || errOut != "" {
		t.Errorf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
}
