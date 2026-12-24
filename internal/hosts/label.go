// Package hosts reads the hosts input and derives a Label for each Target.
package hosts

import (
	"net/netip"
	"strings"
)

// Label returns the display name for target.
//
// Without trim the Label is the Target verbatim. With trim, a leading ssh://
// and a leading user@ are dropped, and a DNS name is cut at its first dot
// (so "dave@web1.example.com" becomes "web1"). IP literals are never cut.
func Label(target string, trim bool) string {
	if !trim {
		return target
	}
	label := target
	if len(label) >= len("ssh://") && strings.EqualFold(label[:len("ssh://")], "ssh://") {
		label = label[len("ssh://"):]
	}
	if i := strings.LastIndexByte(label, '@'); i >= 0 {
		label = label[i+1:]
	}
	if label == "" {
		return target
	}
	if isIPLiteral(label) {
		return label
	}
	if i := strings.IndexByte(label, '.'); i > 0 {
		return label[:i]
	}
	return label
}

// isIPLiteral reports whether s, optionally followed by ":port", is an IPv4 or
// IPv6 address, or a bracketed IPv6 address with an optional port.
func isIPLiteral(s string) bool {
	if strings.HasPrefix(s, "[") {
		return true
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	// host:port, where host has no further colons (so it is not bare IPv6).
	if host, _, ok := strings.Cut(s, ":"); ok && !strings.Contains(s[len(host)+1:], ":") {
		_, err := netip.ParseAddr(host)
		return err == nil
	}
	return false
}
