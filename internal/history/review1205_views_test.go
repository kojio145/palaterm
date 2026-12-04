package history

import (
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Final review 2026-12-05, fourth pass: a "quit" only after a line that is
// sure to enter a view; a line the comparison filed under a heading of the
// other side goes to the system view; Comware / VRP close an inner block
// with "quit" too. The output is read with the depth of the view the
// session is in. Lab values only.

// The headings (they enter a view) with lines of theirs, and global lines
// that start with the same word and enter none.
var (
	vwHeads = [][]string{
		{"stp region-configuration", "region-name lab", "instance 1 vlan 10", "active region-configuration"},
		{"ip vpn-instance lab", "route-distinguisher 65001:1"},
		{"radius scheme lab", "primary authentication 192.0.2.20", "key authentication simple lab"},
		{"dhcp server ip-pool lab", "gateway-list 192.0.2.1", "dns-list 192.0.2.53"},
		{"role name lab", "rule 1 permit read feature"},
		{"user-interface vty 0 4", "authentication-mode scheme", "protocol inbound ssh"},
		{"interface LoopBack0", "ip address 192.0.2.100 255.255.255.255"},
		{"vlan 40", "name lab-d"},
		{"public-key peer ops", "service-type ssh"},
		{"bgp 65001", "peer 198.51.100.2 as-number 65002", "router-id 192.0.2.100"},
		{"ospf 1", "area 0.0.0.0", " network 192.0.2.0 0.0.0.0", " network 198.51.100.0 0.0.0.0"},
	}
	vwGlobals = []string{"stp enable", "stp bpdu-protection", "stp tc-protection", "ip http enable", "ip https enable", "ip ttl-expires enable", "ip unreachables enable", "ip redirects enable", "radius nas-ip 192.0.2.9", "radius session-control enable", "dhcp server forbidden-ip 192.0.2.1", "dhcp enable", "role default-role enable", "user-interface maximum-vty 15", "lldp enable", "ip route-static 203.0.113.4 255.255.255.255 192.0.2.251", "ip route-static 0.0.0.0 0.0.0.0 192.0.2.1"}
)

// vwListing: the picked globals and headings in a random order, a "#"
// after each heading's block. kind "cw5": the global lines one space in.
func vwListing(kind string, rng *rand.Rand) string {
	var parts []string
	ind := ""
	if kind == "cw5" {
		ind = " "
	}
	for _, g := range vwGlobals {
		if rng.Intn(3) == 0 {
			s := ind + g + "\n"
			if kind != "cw5" || rng.Intn(3) == 0 {
				s += "#\n"
			}
			parts = append(parts, s)
		}
	}
	for _, h := range vwHeads {
		switch rng.Intn(4) {
		case 0: // the heading with its lines (some of them)
			s := h[0] + "\n"
			for i, k := range h[1:] {
				// (ospf's area always with a network: an area on its own
				// is a view entered inside a block, which is not followed
				// by a quit of its own — as before, see the report.)
				if i == 0 || (i == 1 && h[0] == "ospf 1") || rng.Intn(3) != 0 {
					s += " " + k + "\n"
				}
			}
			parts = append(parts, s+"#\n")
		case 1: // the heading alone
			if h[0] != "ospf 1" {
				parts = append(parts, h[0]+"\n#\n")
			}
		}
	}
	rng.Shuffle(len(parts), func(i, j int) { parts[i], parts[j] = parts[j], parts[i] })
	return "<lab-sw1>display current-configuration\n#\n" + ind + "sysname lab-sw1\n#\n" + strings.Join(parts, "") + "return\n<lab-sw1>\n"
}

// vwDepth reads the generated lines with the depth of the view: 0 the
// system view. "" when nothing is wrong.
func vwDepth(g CmdGen) string {
	depth := 0
	inside := "" // the heading of the view at depth 1
	for _, l := range g.Lines {
		if l.Note != "" {
			continue
		}
		text := strings.Join(strings.Fields(l.Text), " ")
		stmt := strings.TrimPrefix(text, "undo ")
		head, global, kid := false, cw5In(vwGlobals, stmt), false
		for _, h := range vwHeads {
			if stmt == h[0] {
				head = true
			}
			for _, k := range h[1:] {
				if stmt == strings.TrimSpace(k) && h[0] == inside {
					kid = true
				}
			}
		}
		switch {
		case text == "system-view":
			depth = 0
		case text == "return":
			return ""
		case text == "exit":
			return "exit: Comware / VRP have none"
		case text == "quit":
			if depth == 0 {
				return "quit in the system view (the session drops to the user view)"
			}
			depth--
		case head && text != stmt, global: // "undo <heading>" is a line of the system view too
			if depth != 0 {
				return fmt.Sprintf("%q typed inside %q", text, inside)
			}
		case head:
			if depth != 0 {
				return fmt.Sprintf("%q typed inside %q", text, inside)
			}
			depth, inside = 1, stmt
		case stmt == "area 0.0.0.0" && inside == "ospf 1" && depth == 1 && text == stmt:
			depth = 2
		case kid:
			if depth == 0 {
				return fmt.Sprintf("%q typed in the system view", text)
			}
		default:
			return fmt.Sprintf("%q: not a line of the listings", text)
		}
	}
	return ""
}

// Random listings of each form, both ways: no quit in the system view, no
// global line inside a view, no line of a view outside it. VIEWSIM_N sets
// the number of pairs per form (20,000 were run for the review).
func TestReview1205ViewDepth(t *testing.T) {
	n := 1500
	if v, err := strconv.Atoi(os.Getenv("VIEWSIM_N")); err == nil && v > 0 {
		n = v
	}
	for _, form := range [][2]string{{"cw5", "comware"}, {"cw7", "comware"}, {"vrp", "huawei-vrp"}} {
		rng := rand.New(rand.NewSource(1205))
		bad := 0
		for i := 0; i < n; i++ {
			a, b := vwListing(form[0], rng), vwListing(form[0], rng)
			for _, dir := range []string{"rollback", "forward"} {
				g := GenerateCommands(a, b, dir, form[1])
				if msg := vwDepth(g); msg != "" {
					bad++
					if bad <= 2 {
						t.Errorf("#%d %s %s: %s\nA:\n%s\nB:\n%s\ngot:\n%s", i, form[0], dir, msg, a, b, joinLines(g))
					}
				}
			}
		}
		if bad > 0 {
			t.Errorf("%s: %d outputs of %d pairs", form[0], bad, n)
		}
	}
}

// Global lines that start like a heading of the listing get no quit; a
// heading on its own does.
func TestReview1205QuitOnlyAfterViews(t *testing.T) {
	vrp := func(lines ...string) string {
		return "<lab-sw1>display current-configuration\n#\nsysname lab-sw1\n#\nstp region-configuration\n region-name lab\n#\nip vpn-instance lab\n route-distinguisher 65001:1\n#\nradius scheme lab\n primary authentication 192.0.2.20\n#\ndhcp server ip-pool lab\n gateway-list 192.0.2.1\n#\nrole name lab\n rule 1 permit read feature\n#\nuser-interface vty 0 4\n authentication-mode scheme\n#\n" + strings.Join(lines, "\n#\n") + "\n#\nreturn\n<lab-sw1>\n"
	}
	plain := []string{"stp enable", "stp disable", "stp bpdu-protection", "stp tc-protection", "ip http enable", "ip https enable", "ip ttl-expires enable", "ip unreachables enable", "ip redirects enable", "radius nas-ip 192.0.2.9", "radius session-control enable", "dhcp server forbidden-ip 192.0.2.1", "dhcp enable", "role default-role enable", "user-interface maximum-vty 15"}
	for _, os := range []string{"huawei-vrp", "comware"} {
		got := r5roll(vrp(plain...), vrp(), os)
		r5eq(t, got, append(append([]string{"system-view"}, plain...), "return")...)
	}
	// The review's case.
	r5eq(t, r5roll(vrp("stp bpdu-protection", "dhcp enable"), vrp(), "huawei-vrp"), "system-view", "stp bpdu-protection", "dhcp enable", "return")
	for _, view := range []string{"vlan 40", "interface LoopBack0", "line vty 64 70", "public-key peer ops", "user-interface vty 5 9"} {
		r5eq(t, r5roll(vrp(view, "lldp enable"), vrp(), "comware"), "system-view", view, "quit", "lldp enable", "return")
	}
}

// A line the comparison filed under a heading only the other side has (or
// under one that comes after it) is typed in the system view.
func TestReview1205LineUnderOtherSidesHeading(t *testing.T) {
	a := "<lab-sw1>display current-configuration\n#\n sysname lab-sw1\n#\n ip route-static 203.0.113.4 255.255.255.255 192.0.2.251\n#\nbgp 65001\n peer 198.51.100.2 as-number 65002\n#\ninterface Vlan-interface10\n ip address 192.0.2.1 255.255.255.0\n#\nreturn\n<lab-sw1>\n"
	b := "<lab-sw1>display current-configuration\n#\n sysname lab-sw1\n#\n lldp enable\n#\ninterface Vlan-interface10\n ip address 192.0.2.1 255.255.255.0\n#\nreturn\n<lab-sw1>\n"
	for _, dir := range []string{"rollback", "forward"} {
		g := GenerateCommands(a, b, dir, "comware")
		depth, in := 0, map[string]int{}
		for _, l := range g.Lines {
			text := strings.TrimSpace(l.Text)
			switch text {
			case "bgp 65001":
				depth = 1
			case "quit":
				depth = 0
			}
			in[text] = depth
		}
		for _, global := range []string{"undo lldp enable", "lldp enable", "ip route-static 203.0.113.4 255.255.255.255 192.0.2.251", "undo ip route-static 203.0.113.4 255.255.255.255 192.0.2.251", "undo bgp 65001"} {
			if d, ok := in[global]; ok && d != 0 {
				t.Errorf("%s: %q typed inside bgp:\n%s", dir, global, joinLines(g))
			}
		}
		if d, ok := in["peer 198.51.100.2 as-number 65002"]; ok && d != 1 {
			t.Errorf("%s: the peer line outside bgp:\n%s", dir, joinLines(g))
		}
		all := strings.Join(cmdTexts(g), "\n")
		if !strings.Contains(all, "lldp enable") || !strings.Contains(all, "ip route-static 203.0.113.4") || !strings.Contains(all, "bgp 65001") {
			t.Errorf("%s: a change is missing:\n%s", dir, all)
		}
	}
	r5eq(t, r5roll(a, b, "comware"), "system-view", "bgp 65001", "peer 198.51.100.2 as-number 65002", "quit",
		"undo lldp enable", "ip route-static 203.0.113.4 255.255.255.255 192.0.2.251", "return")
}

// Comware / VRP: an inner block is closed with quit, Cisco's with exit.
func TestReview1205InnerBlockQuit(t *testing.T) {
	a := r5cw("ospf 1", " area 0.0.0.0", "  network 192.0.2.0 0.0.0.0")
	b := r5cw("lldp enable")
	got := r5roll(a, b, "comware")
	h2has(t, got, "ospf 1", "area 0.0.0.0", "network 192.0.2.0 0.0.0.0")
	h2lacks(t, got, "exit")
	n := 0
	for _, x := range got {
		if x == "quit" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("%d quit, want 2:\n%s", n, strings.Join(got, "\n"))
	}
	ca := r5ios("router bgp 65001", " address-family ipv4 vrf lab", "  neighbor 192.0.2.9 remote-as 65002", " exit-address-family")
	h2has(t, r5roll(ca, r5ios("ip routing"), "cisco-ios"), "exit-address-family", "exit")
}
