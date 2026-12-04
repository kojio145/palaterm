package guard

import "testing"

// 3rd final review 2026-12-04 B-1: IOS-XR's "ssh host username ops" is the
// ssh's own option, not a command run on the far end.
func TestReview1204dSSHUsernameNotACommand(t *testing.T) {
	for _, line := range []string{
		"ssh 192.0.2.1 username ops",
		"ssh vrf mgmt 192.0.2.1 username ops",
		"ssh 192.0.2.1 source-interface Loopback0",
	} {
		if r := Check([]string{line}); len(r) != 0 {
			t.Errorf("%q: %+v", line, r)
		}
	}
	if len(Check([]string{"ssh -l ops 192.0.2.1 reboot"})) == 0 {
		t.Error("remote reboot no longer caught")
	}
}
