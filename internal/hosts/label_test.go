package hosts

import "testing"

func TestLabel(t *testing.T) {
	tests := []struct {
		name   string
		target string
		trim   bool
		want   string
	}{
		{"no trim keeps the target verbatim", "dave@host.example.com", false, "dave@host.example.com"},
		{"no trim keeps ssh url", "ssh://dave@host.example.com:2222", false, "ssh://dave@host.example.com:2222"},
		{"trim plain fqdn", "host.example.com", true, "host"},
		{"trim drops user", "dave@foo.example.com", true, "foo"},
		{"trim drops ssh scheme", "ssh://h.example.com", true, "h"},
		{"trim drops scheme and user", "ssh://dave@h.example.com", true, "h"},
		{"trim scheme is case-insensitive", "SSH://h.example.com", true, "h"},
		{"trim drops port with the domain", "ssh://h.example.com:2222", true, "h"},
		{"trim leaves undotted name", "web01", true, "web01"},
		{"trim undotted name keeps port", "ssh://web01:2222", true, "web01:2222"},
		{"trim drops user from undotted name", "root@web01", true, "web01"},
		{"trim never cuts ipv4", "192.168.1.1", true, "192.168.1.1"},
		{"trim never cuts ipv4 with user", "root@192.168.1.1", true, "192.168.1.1"},
		{"trim never cuts ipv4 with port", "ssh://root@192.168.1.1:22", true, "192.168.1.1:22"},
		{"trim never cuts bare ipv6", "2001:db8::1", true, "2001:db8::1"},
		{"trim never cuts ipv4-mapped ipv6", "::ffff:10.0.0.1", true, "::ffff:10.0.0.1"},
		{"trim never cuts bracketed ipv6", "ssh://[2001:db8::1]:22", true, "[2001:db8::1]:22"},
		{"trim treats numeric-leading dns names as dns", "10.example.com", true, "10"},
		{"trim does not empty the label on a leading dot", ".example.com", true, ".example.com"},
		{"trim keeps the target when nothing is left", "dave@", true, "dave@"},
		{"trim uses the last @ for the user", "a@b@host.example.com", true, "host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Label(tt.target, tt.trim); got != tt.want {
				t.Errorf("Label(%q, %v) = %q, want %q", tt.target, tt.trim, got, tt.want)
			}
		})
	}
}
