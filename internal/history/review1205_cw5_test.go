package history

import (
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Final review 2026-12-05, third pass: the top level of a Comware 5 style
// listing (global lines one space in). A "#" line closes a block, so the
// global lines after the interfaces are not the last interface's; a
// block after a header (heading one space in, lines two) is one unit and
// its lines are never typed without its heading. The generated commands
// are run against a model of the device. Lab values only.

// cw5Dev is the model: global statements, and blocks (a public-key peer,
// an interface) with their lines.
type cw5Dev struct {
	globals map[string]bool
	blocks  map[string]map[string]bool
}

func (d cw5Dev) clone() cw5Dev {
	out := cw5Dev{globals: map[string]bool{}, blocks: map[string]map[string]bool{}}
	for g := range d.globals {
		out.globals[g] = true
	}
	for h, kids := range d.blocks {
		out.blocks[h] = map[string]bool{}
		for k := range kids {
			out.blocks[h][k] = true
		}
	}
	return out
}

var (
	cw5Globals = []string{"ssh server enable", "telnet server enable", "ip route-static 0.0.0.0 0.0.0.0 192.0.2.1", "ip route-static 0.0.0.0 0.0.0.0 192.0.2.9", "ip route-static 198.51.100.0 24 192.0.2.2", "snmp-agent", "snmp-agent sys-info version v3", "ntp-service unicast-server 192.0.2.10", "ntp-service unicast-server 192.0.2.11", "info-center loghost 192.0.2.60", "lldp enable", "dhcp enable", "ftp server enable"}
	cw5Peers   = []string{"public-key peer ops", "public-key peer lab", "public-key peer jump1"}
	cw5PeerKid = []string{"service-type ssh", "service-type telnet", "service-type ssh telnet", "authorization-attribute level 3"}
	cw5Ifaces  = []string{"interface GigabitEthernet1/0/1", "interface GigabitEthernet1/0/2"}
	cw5IfKid   = []string{"shutdown", "broadcast-suppression 10", "lldp compliance cdp", "port-isolate enable"}
	cw5Texts   = []string{"lab device", "ask ops before any change", "second line", "> see the lab notes", "# managed by ops", "interface notes"}
)

func cw5In(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// cw5Listing writes the device as Comware 5 lists it. header: the lines
// of a multi-line header (nil none). split: where the global lines are
// cut in two — the first part before the blocks, the rest after the
// interfaces. headAt: before which global line of the first part the
// header sits.
func cw5Listing(d cw5Dev, header []string, split, headAt int, seps func() bool) string {
	var b strings.Builder
	b.WriteString("<lab-sw1>display current-configuration\n#\n sysname lab-sw1\n#\n")
	var gl []string
	for _, g := range cw5Globals {
		if d.globals[g] {
			gl = append(gl, g)
		}
	}
	if split > len(gl) {
		split = len(gl)
	}
	writeHeader := func() {
		if header != nil {
			b.WriteString(" " + header[0] + "\n" + strings.Join(header[1:], "\n") + "\n")
			if seps() {
				b.WriteString("#\n")
			}
		}
	}
	for i, g := range gl[:split] {
		if i == headAt {
			writeHeader()
		}
		b.WriteString(" " + g + "\n")
		if seps() {
			b.WriteString("#\n")
		}
	}
	if headAt >= split {
		writeHeader()
	}
	for _, p := range cw5Peers {
		kids, ok := d.blocks[p]
		if !ok {
			continue
		}
		b.WriteString(" " + p + "\n")
		for _, k := range cw5PeerKid {
			if kids[k] {
				b.WriteString("  " + k + "\n")
			}
		}
		b.WriteString("#\n")
	}
	b.WriteString("vlan 1\n#\n")
	for _, p := range cw5Ifaces {
		b.WriteString(p + "\n port link-mode bridge\n")
		for _, k := range cw5IfKid {
			if d.blocks[p][k] {
				b.WriteString(" " + k + "\n")
			}
		}
		b.WriteString("#\n")
	}
	for _, g := range gl[split:] {
		b.WriteString(" " + g + "\n")
		if seps() {
			b.WriteString("#\n")
		}
	}
	b.WriteString("#\nreturn\n<lab-sw1>\n")
	return b.String()
}

// cw5Apply runs the generated lines on from. said: what the lines to
// check by hand name. bad: what went wrong ("" nothing).
func cw5Apply(g CmdGen, from cw5Dev) (dev cw5Dev, said map[string]bool, bad string) {
	dev, said = from.clone(), map[string]bool{}
	view := "" // "" the system view, else the block the session is in
	for _, l := range g.Lines {
		text := strings.Join(strings.Fields(l.Text), " ")
		if l.Note != "" {
			if m := manualLineRe.FindStringSubmatch(text); m != nil {
				said[strings.TrimSpace(m[1])] = true
			}
			continue
		}
		undo := strings.HasPrefix(text, "undo ")
		stmt := strings.TrimPrefix(text, "undo ")
		switch {
		case text == "system-view" || text == "return":
			view = ""
		case text == "quit":
			if view == "" {
				return dev, said, "quit in the system view (the session leaves it)"
			}
			view = ""
		case view == "" && !undo && (cw5In(cw5Peers, text) || cw5In(cw5Ifaces, text)):
			view = text
			if dev.blocks[text] == nil {
				dev.blocks[text] = map[string]bool{}
			}
		case view == "" && undo && cw5In(cw5Peers, stmt):
			if dev.blocks[stmt] == nil {
				return dev, said, fmt.Sprintf("%q: no such block", text)
			}
			delete(dev.blocks, stmt)
		case view == "" && cw5In(cw5Globals, stmt):
			if dev.globals[stmt] == !undo {
				return dev, said, fmt.Sprintf("%q changes nothing (a setting nobody changed)", text)
			}
			if undo {
				delete(dev.globals, stmt)
			} else {
				dev.globals[stmt] = true
			}
		case view != "" && (cw5In(cw5Peers, view) && cw5In(cw5PeerKid, stmt) || cw5In(cw5Ifaces, view) && cw5In(cw5IfKid, stmt)):
			if dev.blocks[view][stmt] == !undo {
				return dev, said, fmt.Sprintf("%q in %q changes nothing (a setting nobody changed)", text, view)
			}
			if undo {
				delete(dev.blocks[view], stmt)
			} else {
				dev.blocks[view][stmt] = true
			}
		case view == "":
			return dev, said, fmt.Sprintf("%q typed in the system view", text)
		default:
			return dev, said, fmt.Sprintf("%q typed inside %q", text, view)
		}
	}
	return dev, said, ""
}

// cw5Left: what the device still differs from the target in that no line
// to check by hand names ("" nothing).
func cw5Left(dev, to cw5Dev, said map[string]bool) string {
	var out []string
	for _, g := range cw5Globals {
		if dev.globals[g] != to.globals[g] && !said[g] {
			out = append(out, g)
		}
	}
	for _, h := range append(append([]string{}, cw5Peers...), cw5Ifaces...) {
		dk, in := dev.blocks[h]
		tk, want := to.blocks[h]
		if in != want {
			if !said[h] {
				out = append(out, h)
			}
			continue
		}
		for _, k := range append(append([]string{}, cw5PeerKid...), cw5IfKid...) {
			if dk[k] != tk[k] && !said[k] && !said[h] {
				out = append(out, h+" / "+k)
			}
		}
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

func cw5Check(a, b cw5Dev, la, lb string, notesOK bool) string {
	for _, dir := range []string{"rollback", "forward"} {
		from, to := b, a
		if dir == "forward" {
			from, to = a, b
		}
		g := GenerateCommands(la, lb, dir, "comware")
		dev, said, bad := cw5Apply(g, from)
		if bad == "" {
			if left := cw5Left(dev, to, said); left != "" {
				bad = "a change is lost: " + left
			}
		}
		if bad == "" && !notesOK && g.Manual != 0 {
			bad = "lines left to the hand although no header changed"
		}
		if bad != "" {
			return fmt.Sprintf("%s: %s\nA:\n%s\nB:\n%s\ngot:\n%s", dir, bad, la, lb, joinLines(g))
		}
	}
	return ""
}

func joinLines(g CmdGen) string {
	var out []string
	for _, l := range g.Lines {
		out = append(out, l.Text)
	}
	return strings.Join(out, "\n")
}

func cw5Peer(kids ...string) map[string]bool {
	out := map[string]bool{}
	for _, k := range kids {
		out[k] = true
	}
	return out
}

// A-1: blocks after a header that is the same on both sides.
func TestReview1205BlocksAfterHeader(t *testing.T) {
	motd := []string{"header motd %", "lab device", "%"}
	motd2 := []string{"header motd %", "lab device", "ask ops before any change", "%"}
	dev := func(ops, lab map[string]bool) cw5Dev {
		d := cw5Dev{globals: map[string]bool{"ssh server enable": true}, blocks: map[string]map[string]bool{"interface GigabitEthernet1/0/1": {}, "interface GigabitEthernet1/0/2": {}}}
		if ops != nil {
			d.blocks["public-key peer ops"] = ops
		}
		if lab != nil {
			d.blocks["public-key peer lab"] = lab
		}
		return d
	}
	always := func() bool { return true }
	for _, c := range []struct {
		name string
		a, b cw5Dev
	}{
		{"lines swapped", dev(cw5Peer("service-type ssh"), cw5Peer("service-type telnet")), dev(cw5Peer("service-type telnet"), cw5Peer("service-type ssh"))},
		{"line moved to the other block", dev(cw5Peer("service-type ssh"), cw5Peer()), dev(cw5Peer(), cw5Peer("service-type ssh"))},
		{"line changed, new block with the old line", dev(cw5Peer("service-type ssh"), nil), dev(cw5Peer("service-type ssh telnet"), cw5Peer("service-type ssh"))},
		{"line added", dev(cw5Peer("service-type ssh"), cw5Peer("service-type ssh")), dev(cw5Peer("service-type ssh", "authorization-attribute level 3"), cw5Peer("service-type ssh"))},
	} {
		// The header the same on both sides: commands, as without one.
		la, lb := cw5Listing(c.a, motd, 99, 0, always), cw5Listing(c.b, motd, 99, 0, always)
		if bad := cw5Check(c.a, c.b, la, lb, false); bad != "" {
			t.Errorf("%s: %s", c.name, bad)
		}
		for _, dir := range []string{"rollback", "forward"} {
			if g := GenerateCommands(la, lb, dir, "comware"); len(g.Lines) == 0 {
				t.Errorf("%s / %s: nothing generated", c.name, dir)
			}
		}
		// The header changed too: nothing lost, nothing typed outside
		// its heading (commands or lines to check by hand).
		la, lb = cw5Listing(c.a, motd, 99, 0, always), cw5Listing(c.b, motd2, 99, 0, always)
		if bad := cw5Check(c.a, c.b, la, lb, true); bad != "" {
			t.Errorf("%s, header changed: %s", c.name, bad)
		}
		g := GenerateCommands(la, lb, "rollback", "comware")
		if g.Manual < 2 {
			t.Errorf("%s, header changed: the block's change is not there:\n%s", c.name, joinLines(g))
		}
	}
	// The first case by its lines (as c013fff wrote it).
	a := dev(cw5Peer("service-type ssh"), cw5Peer("service-type telnet"))
	b := dev(cw5Peer("service-type telnet"), cw5Peer("service-type ssh"))
	r5eq(t, r5roll(cw5Listing(a, motd, 99, 0, always), cw5Listing(b, motd, 99, 0, always), "comware"),
		"system-view",
		"public-key peer ops", "undo service-type telnet", "service-type ssh", "quit",
		"public-key peer lab", "undo service-type ssh", "service-type telnet", "quit",
		"return")
}

// E-1: the global lines after the interfaces are typed in the system view.
func TestReview1205GlobalsAfterInterfaces(t *testing.T) {
	listing := func(route string, more ...string) string {
		return "<lab-sw1>display current-configuration\n#\n sysname lab-sw1\n#\nvlan 1\n#\ninterface GigabitEthernet1/0/1\n port link-mode bridge\n#\ninterface GigabitEthernet1/0/2\n port link-mode bridge\n shutdown\n#\n ip route-static 0.0.0.0 0.0.0.0 " + route + "\n#\n snmp-agent\n" + strings.Join(more, "\n") + "\n#\nreturn\n<lab-sw1>\n"
	}
	a, b := listing("192.0.2.1"), listing("192.0.2.9", " ftp server enable")
	r5eq(t, r5roll(a, b, "comware"), "system-view",
		"undo ip route-static 0.0.0.0 0.0.0.0 192.0.2.9", "ip route-static 0.0.0.0 0.0.0.0 192.0.2.1",
		"undo ftp server enable", "return")
	r5eq(t, r5roll(b, a, "comware"), "system-view",
		"undo ip route-static 0.0.0.0 0.0.0.0 192.0.2.1", "ip route-static 0.0.0.0 0.0.0.0 192.0.2.9",
		"ftp server enable", "return")
	// A line of the interface itself stays in the interface.
	b = strings.Replace(listing("192.0.2.9"), " shutdown\n", " shutdown\n broadcast-suppression 10\n", 1)
	r5eq(t, r5roll(a, b, "comware"), "system-view",
		"interface GigabitEthernet1/0/2", "undo broadcast-suppression 10", "quit",
		"undo ip route-static 0.0.0.0 0.0.0.0 192.0.2.9", "ip route-static 0.0.0.0 0.0.0.0 192.0.2.1", "return")
	// VRP's " #" inside a block is no end of it.
	vrp := func(peer string) string {
		return "<lab-sw1>display current-configuration\n#\nsysname lab-sw1\n#\nbgp 65001\n peer " + peer + " as-number 65002\n #\n ipv4-family unicast\n  peer " + peer + " enable\n#\nreturn\n<lab-sw1>\n"
	}
	got := r5roll(vrp("192.0.2.1"), vrp("192.0.2.9"), "huawei-vrp")
	if got[1] != "bgp 65001" {
		t.Fatalf("typed outside bgp:\n%s", strings.Join(got, "\n"))
	}
}

// E-5: a statement that enters a view, on its own, is followed by a quit.
func TestReview1205ComwareQuitAfterView(t *testing.T) {
	a := r5cw("vlan 1", "#", "vlan 200", "#", "interface Vlan-interface200", "#", " ntp-service unicast-server 192.0.2.10")
	b := r5cw("vlan 1", "#", " ntp-service unicast-server 192.0.2.10")
	got := r5roll(a, b, "comware")
	r5eq(t, got, "system-view", "vlan 200", "quit", "interface Vlan-interface200", "quit", "return")
}

// Random Comware 5 listings: globals before the blocks and after the
// interfaces, blocks with lines, with and without a header. Run on the
// model: nothing is typed outside its place, no unchanged setting is
// touched, and every change is a command or a line to check by hand.
// CW5SIM_N sets the number of pairs (20,000 were run for the review).
func TestReview1205Comware5Model(t *testing.T) {
	n := 1500
	if v, err := strconv.Atoi(os.Getenv("CW5SIM_N")); err == nil && v > 0 {
		n = v
	}
	rng := rand.New(rand.NewSource(1205))
	random := func() cw5Dev {
		d := cw5Dev{globals: map[string]bool{}, blocks: map[string]map[string]bool{}}
		for _, g := range cw5Globals {
			if rng.Intn(2) == 0 {
				d.globals[g] = true
			}
		}
		for _, p := range cw5Peers {
			if rng.Intn(2) == 0 {
				d.blocks[p] = map[string]bool{}
				for _, k := range cw5PeerKid {
					if rng.Intn(3) == 0 {
						d.blocks[p][k] = true
					}
				}
			}
		}
		for _, p := range cw5Ifaces {
			d.blocks[p] = map[string]bool{}
			for _, k := range cw5IfKid {
				if rng.Intn(3) == 0 {
					d.blocks[p][k] = true
				}
			}
		}
		return d
	}
	near := func(d cw5Dev) cw5Dev {
		out := d.clone()
		for k := 1 + rng.Intn(3); k > 0; k-- {
			switch rng.Intn(3) {
			case 0:
				g := cw5Globals[rng.Intn(len(cw5Globals))]
				if out.globals[g] {
					delete(out.globals, g)
				} else {
					out.globals[g] = true
				}
			case 1:
				p := cw5Peers[rng.Intn(len(cw5Peers))]
				kid := cw5PeerKid[rng.Intn(len(cw5PeerKid))]
				switch {
				case out.blocks[p] == nil:
					out.blocks[p] = map[string]bool{kid: true}
				case rng.Intn(4) == 0:
					delete(out.blocks, p)
				case out.blocks[p][kid]:
					delete(out.blocks[p], kid)
				default:
					out.blocks[p][kid] = true
				}
			default:
				p := cw5Ifaces[rng.Intn(len(cw5Ifaces))]
				kid := cw5IfKid[rng.Intn(len(cw5IfKid))]
				if out.blocks[p][kid] {
					delete(out.blocks[p], kid)
				} else {
					out.blocks[p][kid] = true
				}
			}
		}
		return out
	}
	header := func() []string {
		h := []string{"header motd %"}
		for _, x := range cw5Texts {
			if rng.Intn(3) == 0 {
				h = append(h, x)
			}
		}
		if len(h) == 1 {
			h = append(h, cw5Texts[rng.Intn(len(cw5Texts))])
		}
		return append(h, "%")
	}
	seps := func() bool { return rng.Intn(3) == 0 }
	bad := 0
	for i := 0; i < n; i++ {
		a := random()
		b := random()
		if rng.Intn(3) != 0 {
			b = near(a)
		}
		var ha, hb []string
		switch rng.Intn(5) {
		case 0: // no header
		case 1: // the same header
			ha = header()
			hb = ha
		case 2: // the header changed
			ha, hb = header(), header()
		case 3:
			hb = header()
		case 4:
			ha = header()
		}
		same := strings.Join(ha, "\n") == strings.Join(hb, "\n")
		splitA, splitB := rng.Intn(len(cw5Globals)+1), rng.Intn(len(cw5Globals)+1)
		atA, atB := rng.Intn(4), rng.Intn(4)
		if rng.Intn(2) == 0 {
			splitB, atB = splitA, atA
		}
		la, lb := cw5Listing(a, ha, splitA, atA, seps), cw5Listing(b, hb, splitB, atB, seps)
		if msg := cw5Check(a, b, la, lb, !same); msg != "" {
			bad++
			if bad <= 3 {
				t.Errorf("#%d %s", i, msg)
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d of %d pairs", bad, n)
	}
}
