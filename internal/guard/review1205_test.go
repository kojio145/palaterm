package guard

import "testing"

// review 2026-12-05: "source" as an ssh keyword outright (v1.10.11) left
// "ssh jump1 source ./x.sh" unread as a command run on the far end. It is
// the network OS's option only before an address or an interface name.
func TestReview1205SSHSourceIsAnOptionOnlyBeforeAddressOrInterface(t *testing.T) {
	for _, line := range []string{
		"ssh 192.0.2.1 source Loopback0",
		"ssh 192.0.2.1 source 192.0.2.9",
		"ssh 192.0.2.1 source 2001:db8::1",
		"ssh 192.0.2.1 source Loopback 0",
		"ssh 192.0.2.1 source GigabitEthernet0/0/0",
		"ssh 192.0.2.1 source MgmtEth0/RP0/CPU0/0",
		"ssh 192.0.2.1 source interface ge-0/0/0.0",
		"ssh 192.0.2.1 source vrf mgmt",
		"ssh 192.0.2.1 source",
		"ssh 192.0.2.1 source-interface Loopback0",
		"ssh 192.0.2.1 source-ip 192.0.2.9",
		"ssh 192.0.2.1 username ops source Loopback0",
	} {
		if inner, ok := innerCommand(line); ok {
			t.Errorf("%q: read as running %q on the far end", line, inner)
		}
		if r := Check([]string{line}); len(r) != 0 {
			t.Errorf("%q: %+v", line, r)
		}
	}
	for line, want := range map[string]string{
		"ssh jump1 source ./x.sh":           "source ./x.sh",
		"ssh jump1 source x.sh":             "source x.sh",
		"ssh jump1 source /etc/profile":     "source /etc/profile",
		"ssh jump1 source ~/.profile":       "source ~/.profile",
		"ssh -p 2222 jump1 source ./env.sh": "source ./env.sh",
		"ssh jump1 source lab/env.sh":       "source lab/env.sh",
	} {
		if inner, ok := innerCommand(line); !ok || inner != want {
			t.Errorf("%q: inner = %q, %v; want %q", line, inner, ok, want)
		}
		// Sourcing a file is no change by itself: no new warning.
		if r := Check([]string{line}); len(r) != 0 {
			t.Errorf("%q: %+v", line, r)
		}
	}
	// What the far end runs after it is still caught.
	for _, line := range []string{
		"ssh jump1 source ./x.sh; reboot",
		"ssh jump1 'source ./x.sh && reboot'",
		"ssh jump1 source /etc/profile && rm -rf /tmp/lab",
	} {
		if len(Check([]string{line})) == 0 {
			t.Errorf("%q: not caught", line)
		}
	}
}
