package bundle

import "testing"

// 3rd final review 2026-12-04, data A-1: inside a bundle the last two
// numbers are always the pauses (v1.10.10's rule), also when a line without
// pauses was added by hand or the BOM is gone.
func TestReview1204dBundleSetReadsPauses(t *testing.T) {
	for name, data := range map[string]string{
		"hand-added line": "show version\r\nswitchport trunk allowed vlan 10,3,3\r\nshow vlan brief,1,1\r\n",
		"no BOM":          "terminal length 0,1,1\r\nswitchport trunk allowed vlan 10,3,3\r\nshow vlan brief,1,1\r\n",
	} {
		set, err := parseBundleSet(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		found := false
		for _, c := range set.Commands {
			if c.Text == "switchport trunk allowed vlan 10,3,3" {
				t.Errorf("%s: pauses read as part of the command", name)
			}
			if c.Text == "switchport trunk allowed vlan 10" {
				found = true
				if c.PauseSec != 3 || c.SerialSec != 3 {
					t.Errorf("%s: pauses %d,%d", name, c.PauseSec, c.SerialSec)
				}
			}
		}
		if !found {
			t.Errorf("%s: %+v", name, set.Commands)
		}
	}
}
