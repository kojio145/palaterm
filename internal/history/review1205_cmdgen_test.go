package history

import (
	"strings"
	"testing"
	"time"
)

// Final review 2026-12-05: rows a VLAN list shares with another statement,
// VLAN lists put back by their difference, banner text read as a prompt,
// Yamaha entries with another destination / number. Lab values only.

func r5ios(body ...string) string {
	return "lab-sw1#show running-config\nBuilding configuration...\n!\nhostname lab-sw1\n!\n" + strings.Join(body, "\n") + "\n!\nend\nlab-sw1#\n"
}

func r5nx(body ...string) string {
	return "lab-sw1# show running-config\n\nversion 9.3(5)\nhostname lab-sw1\nfeature interface-vlan\n" + strings.Join(body, "\n") + "\n\nlab-sw1# \n"
}

func r5cw(body ...string) string {
	return "<lab-sw1>display current-configuration\n#\n version 7.1.070\n#\n sysname lab-sw1\n#\n" + strings.Join(body, "\n") + "\n#\nreturn\n<lab-sw1>\n"
}

func r5ya(body ...string) string {
	return "# show config\n# RTX1210 Rev.14.01.38\nip route default gateway 192.0.2.1\nip lan1 address 192.0.2.254/24\n" + strings.Join(body, "\n") + "\n# \n"
}

func r5trunk(lines ...string) string {
	return "interface GigabitEthernet0/1\n switchport mode trunk\n " + strings.Join(lines, "\n ") + "\n!\ninterface GigabitEthernet0/2\n switchport access vlan 10"
}

func r5roll(a, b, os string) []string { return cmdTexts(GenerateCommands(a, b, "rollback", os)) }

func r5eq(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// D-1: a line of the trunk's VLAN list paired with another statement — the
// statement is not lost, either way round.
func TestReview1205ComwareTrunkPairedWithOther(t *testing.T) {
	listA := []string{"port trunk permit vlan 1 10 20 30 40 50 60 70 80 90", "port trunk permit vlan 100 110"}
	for _, other := range []string{"port trunk pvid vlan 20", "port link-aggregation group 1", "stp edged-port"} {
		a := cwTrunk(listA...)
		b := cwTrunk("port trunk permit vlan 1 10 20", other)
		r5eq(t, r5roll(a, b, ""),
			"system-view", "interface GigabitEthernet1/0/1",
			"undo "+other,
			"port trunk permit vlan 30 40 50 60 70 80 90 100 110",
			"quit", "return")
		r5eq(t, r5roll(b, a, ""),
			"system-view", "interface GigabitEthernet1/0/1",
			"undo port trunk permit vlan 30 40 50 60 70 80 90 100 110",
			other,
			"quit", "return")
	}
	// VRP's list, and a statement on each side of the pairs.
	a := cwTrunk("port trunk allow-pass vlan 10 20 30 40 50 60 70 80 90 100", "port trunk allow-pass vlan 110 120", "stp edged-port enable")
	b := cwTrunk("port trunk allow-pass vlan 10 20", "port trunk pvid vlan 20", "undo negotiation auto")
	got := r5roll(a, b, "huawei-vrp")
	h2has(t, got, "undo port trunk pvid vlan 20", "negotiation auto", "stp edged-port enable", "port trunk allow-pass vlan 30 40 50 60 70 80 90 100 110 120")
	got = r5roll(b, a, "huawei-vrp")
	h2has(t, got, "port trunk pvid vlan 20", "undo negotiation auto", "undo stp edged-port enable", "undo port trunk allow-pass vlan 30 40 50 60 70 80 90 100 110 120")
}

// Every changed statement under the interface comes out, whatever the
// comparison pairs the list's lines with.
func TestReview1205ComwareTrunkNoRowLost(t *testing.T) {
	others := []string{"port trunk pvid vlan 20", "port link-aggregation group 1", "stp edged-port", "description lab uplink", "broadcast-suppression 10", "undo jumboframe enable"}
	lists := [][]string{
		{"port trunk permit vlan 1 10 20"},
		{"port trunk permit vlan 1 10 20 30 40 50 60 70 80 90", "port trunk permit vlan 100 110"},
		{"port trunk permit vlan 1 10 20 30 40 50 60 70 80 90", "port trunk permit vlan 100 110 120 130 140 150 160 170 180 190", "port trunk permit vlan 200"},
	}
	for _, la := range lists {
		for _, lb := range lists {
			for n := 1; n <= len(others); n++ {
				a := cwTrunk(la...)
				b := cwTrunk(append(append([]string{}, lb...), others[:n]...)...)
				got := r5roll(a, b, "")
				back := r5roll(b, a, "")
				for _, o := range others[:n] {
					undo := strings.TrimSpace(undoToggle(o))
					if !h2in(got, undo) {
						t.Fatalf("%d/%d lines, %d others: %q missing:\n%s", len(la), len(lb), n, undo, strings.Join(got, "\n"))
					}
					if !h2in(back, o) {
						t.Fatalf("%d/%d lines, %d others (back): %q missing:\n%s", len(la), len(lb), n, o, strings.Join(back, "\n"))
					}
				}
			}
		}
	}
}

func h2in(got []string, want string) bool {
	for _, g := range got {
		if g == want {
			return true
		}
	}
	return false
}

// Cisco: a wrapped "allowed vlan add" line paired with another statement.
func TestReview1205CiscoAllowedPairedWithOther(t *testing.T) {
	a := r5ios(r5trunk("switchport trunk allowed vlan 1-100", "switchport trunk allowed vlan add 200-210"))
	b := r5ios(r5trunk("switchport trunk allowed vlan 1-100", "switchport trunk native vlan 99"))
	r5eq(t, r5roll(a, b, "cisco-ios"),
		"configure terminal", "interface GigabitEthernet0/1",
		"no switchport trunk native vlan 99",
		"switchport trunk allowed vlan add 200-210",
		"exit", "end")
	r5eq(t, r5roll(b, a, "cisco-ios"),
		"configure terminal", "interface GigabitEthernet0/1",
		"switchport trunk native vlan 99",
		"switchport trunk allowed vlan remove 200-210",
		"exit", "end")
	// none / all / except stay a look by hand, and the other statement
	// still comes out.
	a = r5ios(r5trunk("switchport trunk allowed vlan none", "switchport trunk allowed vlan add 200-210"))
	got := r5roll(a, b, "cisco-ios")
	h2has(t, got, "no switchport trunk native vlan 99", "switchport trunk allowed vlan none")
}

// P-1: the top-level VLAN list goes back by its difference.
func TestReview1205VlanListDifference(t *testing.T) {
	// NX-OS: the list and the named VLAN's block. VLAN 30 goes once.
	a := r5nx("vlan 1,10,20")
	b := r5nx("vlan 1,10,20,30", "vlan 30", "  name lab-c")
	r5eq(t, r5roll(a, b, "cisco-nxos"), "configure terminal", "no vlan 30", "end")
	r5eq(t, r5roll(b, a, "cisco-nxos"), "configure terminal", "vlan 30", "name lab-c", "exit", "end")
	// IOS: ranges.
	a, b = r5ios("vlan 10,20"), r5ios("vlan 10,20,40-41")
	r5eq(t, r5roll(a, b, "cisco-ios"), "configure terminal", "no vlan 40-41", "end")
	r5eq(t, r5roll(b, a, "cisco-ios"), "configure terminal", "vlan 40-41", "end")
	// Both ways at once: created before anything else, deleted after.
	a, b = r5ios("vlan 10,20,50", "!", "ntp server 192.0.2.10"), r5ios("vlan 10,20,40-41", "!", "ntp server 192.0.2.11")
	got := r5roll(a, b, "cisco-ios")
	h2has(t, got, "vlan 50", "no vlan 40-41")
	h2lacks(t, got, "vlan 10")
	if h2pos(t, got, "vlan 50") > h2pos(t, got, "no vlan 40-41") {
		t.Fatalf("created after the delete:\n%s", strings.Join(got, "\n"))
	}
	// VLAN 1 is never deleted.
	got = r5roll(r5nx("vlan 10,20"), r5nx("vlan 1,10,20,30"), "cisco-nxos")
	r5eq(t, got, "configure terminal", "no vlan 30", "end")
	// Nothing but the order of the list changed: nothing to do.
	if got := r5roll(r5ios("vlan 10,20-22"), r5ios("vlan 10,20,21,22"), "cisco-ios"); len(got) != 0 {
		t.Fatalf("same set:\n%s", strings.Join(got, "\n"))
	}
	// A list only one side has: line by line, as before.
	r5eq(t, r5roll(r5ios("vlan 10,20"), r5ios("ntp server 192.0.2.10"), "cisco-ios"),
		"configure terminal", "no ntp server 192.0.2.10", "vlan 10,20", "end")
}

// A named VLAN's block that only B has, of a VLAN A's list holds: the
// name goes, the VLAN stays.
func TestReview1205VlanInListKept(t *testing.T) {
	a := r5nx("vlan 1,10,20,30")
	b := r5nx("vlan 1,10,20,30", "vlan 30", "  name lab-c")
	r5eq(t, r5roll(a, b, "cisco-nxos"), "configure terminal", "vlan 30", "no name lab-c", "exit", "end")
	// IOS: naming VLAN 30 takes it out of the list and gives it a block.
	a = r5ios("vlan 20,30")
	b = r5ios("vlan 20", "!", "vlan 30", " name lab-c")
	got := r5roll(a, b, "cisco-ios")
	h2has(t, got, "no name lab-c")
	h2lacks(t, got, "no vlan 30", "no vlan 20", "no vlan 20,30")
	// A VLAN A does not have still goes.
	b = r5nx("vlan 1,10,20,30,40", "vlan 40", "  name lab-d")
	r5eq(t, r5roll(r5nx("vlan 1,10,20,30"), b, "cisco-nxos"), "configure terminal", "no vlan 40", "end")
	// The other way round: the name comes back, nothing is deleted.
	a = r5nx("vlan 1,10,20,30", "vlan 30", "  name lab-c")
	b = r5nx("vlan 1,10,20,30")
	r5eq(t, r5roll(a, b, "cisco-nxos"), "configure terminal", "vlan 30", "name lab-c", "exit", "end")
	a = r5ios("vlan 20", "!", "vlan 30", " name lab-c")
	b = r5ios("vlan 20,30")
	r5eq(t, r5roll(a, b, "cisco-ios"), "configure terminal", "vlan 30", "name lab-c", "exit", "end")
	r5eq(t, cmdTexts(GenerateCommands(b, a, "forward", "cisco-ios")), "configure terminal", "vlan 30", "name lab-c", "exit", "end")
	r5eq(t, r5roll(b, a, "cisco-ios"), "configure terminal", "vlan 30", "no name lab-c", "exit", "end")
}

// A trunk list only B has is undone without VLAN 1, which a trunk passes
// by default.
func TestReview1205ComwareTrunkUndoKeepsVlan1(t *testing.T) {
	a, b := cwTrunk("description lab"), cwTrunk("description lab", "port trunk permit vlan 1 202 700")
	r5eq(t, r5roll(a, b, "comware"), "system-view", "interface GigabitEthernet1/0/1", "undo port trunk permit vlan 202 700", "quit", "return")
	r5eq(t, r5roll(b, a, "comware"), "system-view", "interface GigabitEthernet1/0/1", "port trunk permit vlan 1 202 700", "quit", "return")
	b = cwTrunk("description lab", "port trunk allow-pass vlan 1 to 4 10")
	r5eq(t, r5roll(a, b, "huawei-vrp"), "system-view", "interface GigabitEthernet1/0/1", "undo port trunk allow-pass vlan 2 to 4 10", "quit", "return")
	b = cwTrunk("description lab", "port trunk permit vlan all")
	r5eq(t, r5roll(a, b, "comware"), "system-view", "interface GigabitEthernet1/0/1", "undo port trunk permit vlan 2 to 4094", "quit", "return")
	// Only VLAN 1 listed: nothing to undo.
	b = cwTrunk("description lab", "port trunk permit vlan 1")
	if got := r5roll(a, b, "comware"); len(got) != 0 {
		t.Fatalf("vlan 1 alone:\n%s", strings.Join(got, "\n"))
	}
	// A list without VLAN 1 is undone as listed, as before.
	b = cwTrunk("description lab", "port trunk permit vlan 100 to 110 200")
	r5eq(t, r5roll(a, b, "comware"), "system-view", "interface GigabitEthernet1/0/1", "undo port trunk permit vlan 100 to 110 200", "quit", "return")
	// A trunk that A had without VLAN 1 says so itself.
	a = cwTrunk("undo port trunk permit vlan 1", "port trunk permit vlan 10")
	b = cwTrunk("port trunk permit vlan 1 10 20")
	got := r5roll(a, b, "comware")
	h2has(t, got, "undo port trunk permit vlan 1 20")
}

// Yamaha: IPsec gateways, SA policies and schedules by their number.
func TestReview1205YamahaMoreEntries(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"ipsec ike pre-shared-key 1 text lab-a", "ipsec ike pre-shared-key 2 text lab-a", false},
		{"ipsec ike pre-shared-key 1 text lab-a", "ipsec ike pre-shared-key 1 text lab-b", true},
		{"ipsec ike keepalive use 1 on", "ipsec ike keepalive use 2 on", false},
		{"ipsec ike keepalive use 1 on", "ipsec ike keepalive use 1 off", true},
		{"ipsec ike remote address 1 192.0.2.9", "ipsec ike local address 1 192.0.2.9", false},
		{"ipsec sa policy 101 1 esp aes-cbc sha-hmac", "ipsec sa policy 102 1 esp aes-cbc sha-hmac", false},
		{"ipsec sa policy 101 1 esp aes-cbc sha-hmac", "ipsec sa policy 101 1 esp 3des-cbc sha-hmac", true},
		{"schedule at 1 */* 03:00 * ntpdate 192.0.2.10", "schedule at 2 */* 03:00 * ntpdate 192.0.2.10", false},
		{"schedule at 1 */* 03:00 * ntpdate 192.0.2.10", "schedule at 1 */* 04:00 * ntpdate 192.0.2.10", true},
	} {
		if got := yamahaSameEntry(c.a, c.b); got != c.same {
			t.Errorf("%q / %q: same %v", c.a, c.b, got)
		}
	}
	a := r5ya("ipsec sa policy 101 1 esp aes-cbc sha-hmac", "schedule at 1 */* 03:00 * ntpdate 192.0.2.10")
	b := r5ya("ipsec sa policy 102 1 esp aes-cbc sha-hmac", "schedule at 2 */* 03:00 * ntpdate 192.0.2.10")
	got := r5roll(a, b, "yamaha-rtx")
	h2has(t, got, "no ipsec sa policy 102 1 esp aes-cbc sha-hmac", "ipsec sa policy 101 1 esp aes-cbc sha-hmac", "no schedule at 2 */* 03:00 * ntpdate 192.0.2.10", "schedule at 1 */* 03:00 * ntpdate 192.0.2.10")
}

// Comware's "vlan 10 to 20" and VRP's "vlan batch".
func TestReview1205ComwareVlanListDifference(t *testing.T) {
	a, b := r5cw("vlan 1", "#", "vlan 10 to 20"), r5cw("vlan 1", "#", "vlan 10 to 25")
	r5eq(t, r5roll(a, b, ""), "system-view", "undo vlan 21 to 25", "return")
	r5eq(t, r5roll(b, a, ""), "system-view", "vlan 21 to 25", "return")
	// One VLAN: "vlan 20" enters the VLAN's view, a quit follows.
	a, b = r5cw("vlan 1", "#", "vlan 10 to 20"), r5cw("vlan 1", "#", "vlan 10 to 19")
	r5eq(t, r5roll(a, b, ""), "system-view", "vlan 20", "quit", "return")
	r5eq(t, r5roll(b, a, ""), "system-view", "undo vlan 20", "return")
	// Naming VLAN 15 splits the range: the VLAN stays, its name goes.
	a = r5cw("vlan 1", "#", "vlan 10 to 20")
	b = r5cw("vlan 1", "#", "vlan 10 to 14", "#", "vlan 15", " name lab-c", "#", "vlan 16 to 20")
	got := r5roll(a, b, "")
	h2has(t, got, "undo name lab-c")
	h2lacks(t, got, "undo vlan 15", "undo vlan 10 to 14", "undo vlan 16 to 20", "undo vlan 10 to 20")
	// One range a line (Comware 5 takes no more).
	a, b = r5cw("vlan 1", "#", "vlan 10 to 20"), r5cw("vlan 1", "#", "vlan 10 to 25", "#", "vlan 30 to 31")
	r5eq(t, r5roll(a, b, ""), "system-view", "undo vlan 21 to 25", "undo vlan 30 to 31", "return")
	// A VLAN's block that only B has is removed once.
	a, b = r5cw("vlan 1", "#", "vlan 10 to 20"), r5cw("vlan 1", "#", "vlan 10 to 20", "#", "vlan 30", " name lab-c")
	r5eq(t, r5roll(a, b, ""), "system-view", "undo vlan 30", "return")
	// VRP.
	a, b = r5cw("vlan batch 10 20 30"), r5cw("vlan batch 10 20 30 40 to 45")
	r5eq(t, r5roll(a, b, "huawei-vrp"), "system-view", "undo vlan batch 40 to 45", "return")
	r5eq(t, r5roll(b, a, "huawei-vrp"), "system-view", "vlan batch 40 to 45", "return")
	// VRP wraps the list; a VLAN on another line of the wrap is untouched.
	a = r5cw("vlan batch 10 20 30 40 50 60 70 80 90 100", "vlan batch 110")
	b = r5cw("vlan batch 10 15 20 30 40 50 60 70 80 90", "vlan batch 100 110")
	r5eq(t, r5roll(a, b, "huawei-vrp"), "system-view", "undo vlan batch 15", "return")
	// VRP: the description of a VLAN the batch line holds.
	a = r5cw("vlan batch 10 20 30")
	b = r5cw("vlan batch 10 20 30", "#", "vlan 20", " description lab-b")
	r5eq(t, r5roll(a, b, "huawei-vrp"), "system-view", "vlan 20", "undo description lab-b", "quit", "return")
}

// DHCP snooping's VLANs and an MST instance's, by their difference.
func TestReview1205SubVlanLists(t *testing.T) {
	a, b := r5ios("ip dhcp snooping vlan 10,20"), r5ios("ip dhcp snooping vlan 10,20,30")
	r5eq(t, r5roll(a, b, "cisco-ios"), "configure terminal", "no ip dhcp snooping vlan 30", "end")
	r5eq(t, r5roll(b, a, "cisco-ios"), "configure terminal", "ip dhcp snooping vlan 30", "end")
	mst := func(l string) string { return r5ios("spanning-tree mst configuration", " name lab", " "+l) }
	r5eq(t, r5roll(mst("instance 1 vlan 10,20"), mst("instance 1 vlan 10,20,30"), "cisco-ios"),
		"configure terminal", "spanning-tree mst configuration", "no instance 1 vlan 30", "exit", "end")
	// IOS writes a space after each comma.
	r5eq(t, r5roll(mst("instance 1 vlan 10, 20, 40-42"), mst("instance 1 vlan 10, 20"), "cisco-ios"),
		"configure terminal", "spanning-tree mst configuration", "instance 1 vlan 40-42", "exit", "end")
	// Another instance is another setting: as before.
	got := r5roll(mst("instance 1 vlan 10,20"), mst("instance 2 vlan 10,20"), "cisco-ios")
	h2has(t, got, "no instance 2 vlan 10,20", "instance 1 vlan 10,20")
}

// P-3: Yamaha — another destination or number is another entry.
func TestReview1205YamahaOtherEntry(t *testing.T) {
	a := r5ya("ip route 198.51.100.0/24 gateway 192.0.2.2", "ip filter 200 pass * * * * *")
	b := r5ya("ip route 203.0.113.0/24 gateway 192.0.2.9", "ip filter 300 reject * * * * *")
	r5eq(t, r5roll(a, b, "yamaha-rtx"),
		"no ip filter 300 reject * * * * *", "ip filter 200 pass * * * * *",
		"no ip route 203.0.113.0/24 gateway 192.0.2.9", "ip route 198.51.100.0/24 gateway 192.0.2.2", "save")
	r5eq(t, r5roll(b, a, "yamaha-rtx"),
		"no ip filter 200 pass * * * * *", "ip filter 300 reject * * * * *",
		"no ip route 198.51.100.0/24 gateway 192.0.2.2", "ip route 203.0.113.0/24 gateway 192.0.2.9", "save")
	// The same destination / number: A's line replaces B's, as before.
	a = r5ya("ip route 198.51.100.0/24 gateway 192.0.2.2", "ip filter 200 pass * * * * *", "nat descriptor type 1 masquerade", "ip filter dynamic 10 * * ftp")
	b = r5ya("ip route 198.51.100.0/24 gateway 192.0.2.9", "ip filter 200 reject * * * * *", "nat descriptor type 1 nat", "ip filter dynamic 10 * * www")
	got := r5roll(a, b, "yamaha-rtx")
	h2has(t, got, "ip route 198.51.100.0/24 gateway 192.0.2.2", "ip filter 200 pass * * * * *", "nat descriptor type 1 masquerade", "ip filter dynamic 10 * * ftp")
	for _, g := range got {
		if strings.HasPrefix(g, "no ") {
			t.Fatalf("same entry removed first:\n%s", strings.Join(got, "\n"))
		}
	}
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"ip route default gateway 192.0.2.1", "ip route default gateway 192.0.2.9", true},
		{"ip route default gateway 192.0.2.1", "ip route 198.51.100.0/24 gateway 192.0.2.1", false},
		{"ipv6 route default gateway pp 1", "ipv6 route 2001:db8::/32 gateway pp 1", false},
		{"ip filter dynamic 10 * * ftp", "ip filter dynamic 11 * * ftp", false},
		{"ip filter 10 pass * * * * *", "ip filter dynamic 10 * * ftp", false},
		{"ip filter source-route on", "ip filter source-route off", true},
		{"nat descriptor type 1 masquerade", "nat descriptor type 2 masquerade", false},
		{"nat descriptor address outer 1 192.0.2.1", "nat descriptor address outer 1 192.0.2.2", true},
		{"nat descriptor address outer 1 192.0.2.1", "nat descriptor address inner 1 192.0.2.1", false},
		{"nat descriptor masquerade static 1 1 192.0.2.10 tcp 22", "nat descriptor masquerade static 1 2 192.0.2.10 tcp 22", false},
		{"nat descriptor masquerade static 1 1 192.0.2.10 tcp 22", "nat descriptor masquerade static 1 1 192.0.2.11 tcp 22", true},
		{"dhcp scope 1 192.0.2.2-192.0.2.100/24", "dhcp scope 2 192.0.2.2-192.0.2.100/24", false},
		{"dhcp scope bind 1 192.0.2.50 ethernet 00:00:5e:00:53:01", "dhcp scope bind 1 192.0.2.51 ethernet 00:00:5e:00:53:01", false},
		{"dns server 192.0.2.53", "dns server 192.0.2.54", true},
		{"ip lan1 address 192.0.2.1/24", "ip lan1 address 192.0.2.2/24", true},
		{"pp always-on on", "pp always-on off", true},
	} {
		if got := yamahaSameEntry(c.a, c.b); got != c.same {
			t.Errorf("%q / %q: same %v", c.a, c.b, got)
		}
	}
}

// Comware: the text of a multi-line header is never a command.
func TestReview1205ComwareHeaderText(t *testing.T) {
	a := r5cw("header motd %", "lab device", "undo shutdown here", "%", "#", "ntp-service unicast-server 192.0.2.10")
	b := r5cw("header motd %", "lab device two", "sysname oops", "%", "#", "ntp-service unicast-server 192.0.2.11")
	for _, g := range []CmdGen{GenerateCommands(a, b, "rollback", ""), GenerateCommands(b, a, "rollback", "")} {
		got := cmdTexts(g)
		r5eq(t, got[:2], "system-view", "header motd %")
		h2lacks(t, got, "sysname oops", "undo sysname oops", "undo shutdown here", "shutdown here", "lab device", "undo lab device", "lab device two", "undo lab device two")
		if g.Manual != 1 || g.Lines[1].Note == "" || !strings.HasPrefix(g.Lines[1].Text, "# 手で確認（") {
			t.Fatalf("header not a note: %+v", g.Lines[1])
		}
		h2has(t, got, "ntp-service unicast-server 192.0.2.10", "ntp-service unicast-server 192.0.2.11")
	}
	// A one-line header is a setting, as before.
	a, b = r5cw("header motd %lab one%"), r5cw("header motd %lab two%")
	r5eq(t, r5roll(a, b, ""), "system-view", "header motd %lab one%", "return")
	// No closing line in the listing: not read as a header (as before).
	a, b = r5cw("header motd %", "#", "ntp-service unicast-server 192.0.2.10"), r5cw("header motd %", "#", "ntp-service unicast-server 192.0.2.11")
	got := r5roll(a, b, "")
	h2has(t, got, "undo ntp-service unicast-server 192.0.2.11", "ntp-service unicast-server 192.0.2.10")
}

// "vlan all" on many ports does not take seconds.
func TestReview1205ComwareTrunkAllFast(t *testing.T) {
	var sa, sb strings.Builder
	sa.WriteString("<lab-sw1>display current-configuration\n#\nsysname lab-sw1\n#\nntp-service unicast-server 192.0.2.10\n#\n")
	sb.WriteString(sa.String())
	for i := 1; i <= 3000; i++ {
		head := "interface GigabitEthernet" + itoa(1+i/48) + "/0/" + itoa(1+i%48) + "\n port link-type trunk\n"
		sa.WriteString(head + " port trunk permit vlan all\n#\n")
		sb.WriteString(head + " port trunk permit vlan 1 10 20 to 30\n#\n")
	}
	sa.WriteString("return\n<lab-sw1>\n")
	sb.WriteString("return\n<lab-sw1>\n")
	start := time.Now()
	g := GenerateCommands(sa.String(), sb.String(), "rollback", "")
	back := GenerateCommands(sb.String(), sa.String(), "rollback", "")
	took := time.Since(start)
	n, m := 0, 0
	for _, l := range g.Lines {
		if strings.TrimSpace(l.Text) == "port trunk permit vlan all" {
			n++
		}
	}
	for _, l := range back.Lines {
		if strings.TrimSpace(l.Text) == "undo port trunk permit vlan 2 to 9 11 to 19 31 to 4094" {
			m++
		}
	}
	if n == 0 || n != m {
		t.Fatalf("lines: %d / %d", n, m)
	}
	if took > 3*time.Second {
		t.Errorf("3000 ports took %v", took)
	}
}
