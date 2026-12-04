package history

import (
	"strings"
	"testing"
)

// Final review 2026-12-05, third pass: VLAN blocks under a list heading,
// "vlan configuration", VLAN 1's block, Yamaha's nested lines and IKE
// items, a hybrid port's VLAN 1. Lab values only.

// B-1: a list-headed VLAN block whose list changed keeps the lines both
// sides have.
func TestReview1205VlanListHeadedBlock(t *testing.T) {
	a := r5nx("vlan 1,10,20", "vlan 10,20", "  mtu 9000")
	b := r5nx("vlan 1,10,20,40", "vlan 10,20,40", "  mtu 9000")
	r5eq(t, r5roll(a, b, "cisco-nxos"), "configure terminal", "no vlan 40", "end")
	r5eq(t, r5roll(b, a, "cisco-nxos"), "configure terminal", "vlan 40", "mtu 9000", "exit", "end")
	// A range heading.
	a = r5ios("vlan 20", " mtu 9000")
	b = r5ios("vlan 20-21", " mtu 9000")
	r5eq(t, r5roll(a, b, "cisco-ios"), "configure terminal", "no vlan 21", "end")
	r5eq(t, r5roll(b, a, "cisco-ios"), "configure terminal", "vlan 21", "mtu 9000", "exit", "end")
	// A line only B's heading has is negated for the VLANs A keeps.
	a = r5nx("vlan 1,10,20", "vlan 10,20", "  mtu 9000")
	b = r5nx("vlan 1,10,20,40", "vlan 10,20,40", "  mtu 9000", "  state suspend")
	got := r5roll(a, b, "cisco-nxos")
	r5eq(t, got, "configure terminal", "vlan 10,20", "no state suspend", "exit", "no vlan 40", "end")
	// A block inside the VLAN block: left to the hand, nothing deleted.
	a = r5nx("vlan 1,10", "vlan 10", "  mtu 9000")
	b = r5nx("vlan 1,10,40", "vlan 10,40", "  mtu 9000", "  private-vlan lab", "    association 30")
	g := GenerateCommands(a, b, "rollback", "cisco-nxos")
	if g.Manual == 0 {
		t.Fatalf("no line left to the hand:\n%s", joinLines(g))
	}
	h2lacks(t, cmdTexts(g), "no vlan 10,40", "no vlan 10", "no mtu 9000")
}

// E-3: "vlan configuration" with a longer list.
func TestReview1205VlanConfigurationList(t *testing.T) {
	a := r5nx("vlan 1,10,20", "vlan configuration 10", "  ip igmp snooping querier 192.0.2.1")
	b := r5nx("vlan 1,10,20", "vlan configuration 10,20", "  ip igmp snooping querier 192.0.2.1")
	r5eq(t, r5roll(a, b, "cisco-nxos"), "configure terminal", "no vlan configuration 20", "end")
	r5eq(t, r5roll(b, a, "cisco-nxos"), "configure terminal", "vlan configuration 20", "ip igmp snooping querier 192.0.2.1", "exit", "end")
	// Another line under the longer list: off for the VLAN A has.
	b = r5nx("vlan 1,10,20", "vlan configuration 10,20", "  ip igmp snooping querier 192.0.2.1", "  ip igmp snooping fast-leave")
	r5eq(t, r5roll(a, b, "cisco-nxos"), "configure terminal", "vlan configuration 10", "no ip igmp snooping fast-leave", "exit", "no vlan configuration 20", "end")
	// A block only B has, for VLANs A has none for: removed as before.
	b = r5nx("vlan 1,10,20", "vlan configuration 10", "  ip igmp snooping querier 192.0.2.1", "vlan configuration 20", "  ip igmp snooping fast-leave")
	r5eq(t, r5roll(a, b, "cisco-nxos"), "configure terminal", "no vlan configuration 20", "end")
}

// E-4: the settings of VLAN 1 go, VLAN 1 is not deleted.
func TestReview1205Vlan1Block(t *testing.T) {
	a := r5ios("vlan 10", " name users")
	b := r5ios("vlan 1", " mtu 1400", "!", "vlan 10", " name users")
	r5eq(t, r5roll(a, b, "cisco-ios"), "configure terminal", "vlan 1", "no mtu 1400", "exit", "end")
	r5eq(t, r5roll(b, a, "cisco-ios"), "configure terminal", "vlan 1", "mtu 1400", "exit", "end")
	a = r5cw("vlan batch 10 20")
	b = r5cw("vlan batch 10 20", "#", "vlan 1", " description lab-mgmt")
	r5eq(t, r5roll(a, b, "huawei-vrp"), "system-view", "vlan 1", "undo description lab-mgmt", "quit", "return")
	r5eq(t, r5roll(b, a, "huawei-vrp"), "system-view", "vlan 1", "description lab-mgmt", "quit", "return")
}

// E-2: Yamaha lines two levels in are not lost.
func TestReview1205YamahaNestedLines(t *testing.T) {
	tunnel := func(lines ...string) string {
		return r5ya("tunnel select 1\n ipsec tunnel 101\n  " + strings.Join(lines, "\n  ") + "\n tunnel enable 1")
	}
	a := tunnel("ipsec sa policy 101 1 esp aes-cbc sha-hmac", "ipsec ike keepalive use 1 on", "ipsec ike remote address 1 192.0.2.50")
	b := tunnel("ipsec sa policy 101 1 esp 3des-cbc sha-hmac", "ipsec ike keepalive use 1 off", "ipsec ike pfs 1 on", "ipsec ike remote address 1 192.0.2.51")
	got := r5roll(a, b, "yamaha-rtx")
	r5eq(t, got[:1], "tunnel select 1")
	h2has(t, got, "ipsec sa policy 101 1 esp aes-cbc sha-hmac", "ipsec ike keepalive use 1 on", "no ipsec ike pfs 1 on", "ipsec ike remote address 1 192.0.2.50", "save")
	got = r5roll(b, a, "yamaha-rtx")
	h2has(t, got, "tunnel select 1", "ipsec sa policy 101 1 esp 3des-cbc sha-hmac", "ipsec ike keepalive use 1 off", "ipsec ike pfs 1 on", "ipsec ike remote address 1 192.0.2.51")
	// One level, as before.
	a = r5ya("pp select 1\n pp always-on on\n ip pp mtu 1454\n pp enable 1")
	b = r5ya("pp select 1\n pp always-on off\n ip pp mtu 1400\n pp enable 1")
	r5eq(t, r5roll(a, b, "yamaha-rtx"), "pp select 1", "pp always-on on", "ip pp mtu 1454", "save")
}

// B-2: "ipsec ike retry" has no gateway number.
func TestReview1205YamahaIkeItems(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"ipsec ike retry 5 10", "ipsec ike retry 10 10", true},
		{"ipsec ike retry 5 10 1", "ipsec ike retry 10 10 1", true},
		{"ipsec ike duration ipsec-sa 1 28800", "ipsec ike duration ipsec-sa 1 3600", true},
		{"ipsec ike pre-shared-key 1 text lab-a", "ipsec ike pre-shared-key 2 text lab-a", false},
		{"ipsec ike keepalive use 1 on", "ipsec ike keepalive use 2 on", false},
		{"ipsec ike remote address 1 192.0.2.50", "ipsec ike remote address 1 192.0.2.51", true},
		{"ipsec ike local id 1 192.0.2.0/24", "ipsec ike local id 2 192.0.2.0/24", false},
	} {
		if got := yamahaSameEntry(c.a, c.b); got != c.same {
			t.Errorf("%q / %q: same %v", c.a, c.b, got)
		}
	}
	r5eq(t, r5roll(r5ya("ipsec ike retry 5 10"), r5ya("ipsec ike retry 10 10"), "yamaha-rtx"), "ipsec ike retry 5 10", "save")
}

// E-7: a hybrid port's untagged list only B has is undone without VLAN 1.
func TestReview1205ComwareHybridUndoKeepsVlan1(t *testing.T) {
	hybrid := func(lines ...string) string {
		return r5cw("interface GigabitEthernet1/0/1\n port link-type hybrid\n " + strings.Join(lines, "\n "))
	}
	a := hybrid("description lab")
	r5eq(t, r5roll(a, hybrid("description lab", "port hybrid vlan 1 10 untagged"), "comware"),
		"system-view", "interface GigabitEthernet1/0/1", "undo port hybrid vlan 10 untagged", "quit", "return")
	r5eq(t, r5roll(a, hybrid("description lab", "port hybrid untagged vlan 1 10 to 12"), "huawei-vrp"),
		"system-view", "interface GigabitEthernet1/0/1", "undo port hybrid untagged vlan 10 to 12", "quit", "return")
	// Without VLAN 1, and the tagged list: as before.
	r5eq(t, r5roll(a, hybrid("description lab", "port hybrid vlan 10 20 untagged"), "comware"),
		"system-view", "interface GigabitEthernet1/0/1", "undo port hybrid vlan 10 20 untagged", "quit", "return")
	r5eq(t, r5roll(a, hybrid("description lab", "port hybrid vlan 1 10 tagged"), "comware"),
		"system-view", "interface GigabitEthernet1/0/1", "undo port hybrid vlan 1 10 tagged", "quit", "return")
}
