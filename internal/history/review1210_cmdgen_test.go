package history

import (
	"strings"
	"testing"
)

// Final review 2026-12-10: a Comware VLAN range only one side has came out
// with a "quit" after it (A-1), VRP's header in quotes over several lines
// came out as commands, and a header that did not change got a note when
// the comparison filed it under another parent on each side. Lab values
// only.

// r10cw is a Comware listing with a global line one space in after the
// "#" that follows extra (the arrangement of A-1).
func r10cw(extra ...string) string {
	body := []string{"vlan 1", "#", "vlan 10", "#"}
	body = append(body, extra...)
	body = append(body, " stp global enable", "#", "interface GigabitEthernet1/0/1", " port access vlan 10", "#")
	return r5cw(body...)
}

func r10both(t *testing.T, a, b, os string, fwd, roll []string) {
	t.Helper()
	r5eq(t, cmdTexts(GenerateCommands(a, b, "forward", os)), fwd...)
	r5eq(t, cmdTexts(GenerateCommands(a, b, "rollback", os)), roll...)
}

// A-1: a range only one side has is one line, with no "quit" after it.
func TestReview1210ComwareVlanRangeNoQuit(t *testing.T) {
	base := r10cw()
	r10both(t, base, r10cw("vlan 20 to 30", "#"), "",
		[]string{"system-view", "vlan 20 to 30", "return"},
		[]string{"system-view", "undo vlan 20 to 30", "return"})
	r10both(t, r10cw("vlan 20 to 30", "#"), base, "",
		[]string{"system-view", "undo vlan 20 to 30", "return"},
		[]string{"system-view", "vlan 20 to 30", "return"})
	// VRP's "vlan batch" (stays in the system view, as before).
	r10both(t, base, r10cw("vlan batch 20 30", "#"), "huawei-vrp",
		[]string{"system-view", "vlan batch 20 30", "return"},
		[]string{"system-view", "undo vlan batch 20 30", "return"})
	// A range on both sides that differs: by the difference, as before.
	r10both(t, r10cw("vlan 20 to 25", "#"), r10cw("vlan 20 to 30", "#"), "",
		[]string{"system-view", "vlan 26 to 30", "return"},
		[]string{"system-view", "undo vlan 26 to 30", "return"})
	// Two different ranges: the "undo" first, as in v1.10.13.
	r10both(t, r10cw("vlan 20 to 25", "#"), r10cw("vlan 40 to 50", "#"), "",
		[]string{"system-view", "undo vlan 20 to 25", "vlan 40 to 50", "return"},
		[]string{"system-view", "undo vlan 40 to 50", "vlan 20 to 25", "return"})
	// A range and one VLAN: the one VLAN keeps its "quit".
	r10both(t, r10cw("vlan 20 to 25", "#"), r10cw("vlan 13", "#"), "",
		[]string{"system-view", "undo vlan 20 to 25", "vlan 13", "quit", "return"},
		[]string{"system-view", "undo vlan 13", "vlan 20 to 25", "return"})
}

// What enters a view keeps its "quit": one VLAN, "ospf 1", an interface,
// and a heading the generator does not know (as before).
func TestReview1210ComwareViewsKeepQuit(t *testing.T) {
	base := r10cw()
	for _, head := range []string{"vlan 40", "ospf 1", "interface LoopBack0", "local-user ops class manage"} {
		r10both(t, base, r10cw(head, "#"), "",
			[]string{"system-view", head, "quit", "return"},
			[]string{"system-view", "undo " + head, "return"})
	}
}

// Cisco: the same arrangement goes as before.
func TestReview1210CiscoUnchanged(t *testing.T) {
	a := r5ios("vlan 10", " name lab-a", "!", "vlan 20-30", "!", "interface Loopback0", " ip address 192.0.2.1 255.255.255.255", "!", "ip route 0.0.0.0 0.0.0.0 192.0.2.254")
	b := r5ios("vlan 10", " name lab-a", "!", "ip route 0.0.0.0 0.0.0.0 192.0.2.254")
	r10both(t, a, b, "",
		[]string{"configure terminal", "no vlan 20-30", "no interface Loopback0", "end"},
		[]string{"configure terminal", "vlan 20-30", "interface Loopback0", "ip address 192.0.2.1 255.255.255.255", "exit", "end"})
}

func r10vrp(ntp string, header ...string) string {
	body := "<lab-sw1>display current-configuration\n#\nsysname lab-sw1\n#\n"
	if len(header) > 0 {
		body += strings.Join(header, "\n") + "\n#\n"
	}
	return body + "stp enable\n#\nntp-service unicast-server " + ntp + "\n#\nreturn\n<lab-sw1>\n"
}

var (
	r10login1 = []string{`header login information "lab device`, `authorized ops only`, `ask lab"`}
	r10login2 = []string{`header login information "lab device`, `authorized ops only`, `ask lab team"`}
)

// B: VRP's header in quotes over several lines is a line to check by
// hand, never its text as commands; the rest goes the usual way.
func TestReview1210VrpQuotedHeader(t *testing.T) {
	cases := []struct{ a, b string }{
		{r10vrp("192.0.2.10", r10login1...), r10vrp("192.0.2.10", r10login2...)},
		{r10vrp("192.0.2.10"), r10vrp("192.0.2.10", r10login1...)},
		{r10vrp("192.0.2.10", r10login1...), r10vrp("192.0.2.10")},
	}
	for i, c := range cases {
		for _, dir := range []string{"forward", "rollback"} {
			g := GenerateCommands(c.a, c.b, dir, "huawei-vrp")
			cmds, notes := r5notes(g)
			if len(cmds) != 0 || len(notes) != 1 || notes[0].Note != whyHeader || !strings.Contains(notes[0].Text, `header login information "lab device`) {
				t.Fatalf("case %d %s: notes %+v", i, dir, notes)
			}
		}
	}
	// With another change: that one as usual.
	g := GenerateCommands(r10vrp("192.0.2.10", r10login1...), r10vrp("192.0.2.11", r10login2...), "rollback", "huawei-vrp")
	cmds, notes := r5notes(g)
	r5eq(t, cmds, "undo ntp-service unicast-server 192.0.2.11", "ntp-service unicast-server 192.0.2.10")
	if len(notes) != 1 {
		t.Fatalf("notes %+v", notes)
	}
	// Unchanged: no note.
	g = GenerateCommands(r10vrp("192.0.2.10", r10login1...), r10vrp("192.0.2.11", r10login1...), "rollback", "huawei-vrp")
	cmds, notes = r5notes(g)
	r5eq(t, cmds, "undo ntp-service unicast-server 192.0.2.11", "ntp-service unicast-server 192.0.2.10")
	if len(notes) != 0 {
		t.Fatalf("notes %+v", notes)
	}
	// On one line: a plain statement, as before.
	r10both(t, r10vrp("192.0.2.10", `header login information "lab"`), r10vrp("192.0.2.10", `header login information "lab two"`), "huawei-vrp",
		[]string{"system-view", `header login information "lab two"`, "return"},
		[]string{"system-view", `header login information "lab"`, "return"})
}

// B: a header with the same text on both sides, which the comparison
// filed under a different parent on each side, gets no note.
func TestReview1210UnchangedHeaderNoNote(t *testing.T) {
	cw := func(extra ...string) string {
		body := append([]string{"vlan 1", "#", "vlan 10", "#"}, extra...)
		body = append(body, " header motd %", "lab device", "%", "#", " stp global enable", "#", "interface GigabitEthernet1/0/1", " port access vlan 10", "#")
		return r5cw(body...)
	}
	for _, c := range []struct {
		extra     []string
		fwd, roll []string
	}{
		{[]string{"vlan 20 to 30", "#"}, []string{"system-view", "vlan 20 to 30", "return"}, []string{"system-view", "undo vlan 20 to 30", "return"}},
		{[]string{"vlan 40", "#"}, []string{"system-view", "vlan 40", "quit", "return"}, []string{"system-view", "undo vlan 40", "return"}},
		{[]string{"ospf 1", "#"}, []string{"system-view", "ospf 1", "quit", "return"}, []string{"system-view", "undo ospf 1", "return"}},
	} {
		for _, dir := range []string{"forward", "rollback"} {
			g := GenerateCommands(cw(), cw(c.extra...), dir, "comware")
			_, notes := r5notes(g)
			want := c.fwd
			if dir == "rollback" {
				want = c.roll
			}
			r5eq(t, cmdTexts(g), want...)
			if len(notes) != 0 || g.Manual != 0 {
				t.Fatalf("%v %s: notes %+v manual %d", c.extra, dir, notes, g.Manual)
			}
		}
	}
	// A header that did change still gets its note.
	g := GenerateCommands(cw(), strings.Replace(cw("vlan 20 to 30", "#"), "lab device", "lab device two", 1), "rollback", "comware")
	_, notes := r5notes(g)
	if len(notes) != 1 || notes[0].Note != whyHeader {
		t.Fatalf("notes %+v", notes)
	}
}

// A-1 (second pass): one VLAN goes as in v1.10.13 — its line marked as
// context, with its "quit" — and a range keeps the mark, without "quit".
func TestReview1210ComwareVlanContextAsBefore(t *testing.T) {
	base := r10cw()
	for _, c := range []struct {
		head string
		want []string
	}{
		{"vlan 13", []string{"system-view", "vlan 13", "quit", "return"}},
		{"vlan 20 to 30", []string{"system-view", "vlan 20 to 30", "return"}},
	} {
		g := GenerateCommands(r10cw(c.head, "#"), base, "rollback", "")
		r5eq(t, cmdTexts(g), c.want...)
		for i, l := range g.Lines {
			if !l.Context {
				t.Fatalf("%s: line %d %q not marked as context", c.head, i, l.Text)
			}
		}
	}
}

// B-2: a row that pairs the lines of two different multi-line headers
// names both of them.
func TestReview1210TwoHeadersBothNamed(t *testing.T) {
	shell := []string{`header shell information "lab shell`, `ops only`, `ask lab"`}
	cw := func(name string) string {
		return r5cw("vlan 1", "#", " header "+name+" %", "lab device", "ops only", "%", "#", " stp global enable")
	}
	for _, c := range []struct {
		a, b, os string
		names    []string
	}{
		{r10vrp("192.0.2.10", r10login1...), r10vrp("192.0.2.10", shell...), "huawei-vrp", []string{`header login information "lab device`, `header shell information "lab shell`}},
		{cw("motd"), cw("login"), "comware", []string{"header motd %", "header login %"}},
	} {
		for _, dir := range []string{"forward", "rollback"} {
			g := GenerateCommands(c.a, c.b, dir, c.os)
			cmds, notes := r5notes(g)
			if len(cmds) != 0 || len(notes) != 2 || g.Manual != 2 {
				t.Fatalf("%s %s: cmds %v notes %+v manual %d", c.os, dir, cmds, notes, g.Manual)
			}
			all := notes[0].Text + "\n" + notes[1].Text
			for _, n := range c.names {
				if !strings.Contains(all, n) || notes[0].Note != whyHeader || notes[1].Note != whyHeader {
					t.Fatalf("%s %s: %q not named: %+v", c.os, dir, n, notes)
				}
			}
		}
	}
}

// B-3: a Comware header whose closing line alone changed ("b%" reads as a
// prompt, so the comparison has no row for it) is a header to check by
// hand, as when another of its lines changed; the same closing line is no
// change.
func TestReview1210HeaderClosingLineChanged(t *testing.T) {
	cw := func(end, ntp string) string {
		return r5cw("vlan 1", "#", " header login %", "lab a", end, "#", " ntp-service unicast-server "+ntp, "#")
	}
	for _, c := range []struct{ a, b string }{{"b%", "c%"}, {"%", "b%"}, {"lab b%", "lab c%"}} {
		for _, dir := range []string{"forward", "rollback"} {
			g := GenerateCommands(cw(c.a, "192.0.2.10"), cw(c.b, "192.0.2.10"), dir, "comware")
			cmds, notes := r5notes(g)
			if len(cmds) != 0 || len(notes) != 1 || notes[0].Note != whyHeader || !strings.Contains(notes[0].Text, "header login %") || g.Manual != 1 {
				t.Fatalf("%v %s: cmds %v notes %+v manual %d", c, dir, cmds, notes, g.Manual)
			}
		}
	}
	g := GenerateCommands(cw("b%", "192.0.2.10"), cw("b%", "192.0.2.11"), "rollback", "comware")
	cmds, notes := r5notes(g)
	r5eq(t, cmds, "undo ntp-service unicast-server 192.0.2.11", "ntp-service unicast-server 192.0.2.10")
	if len(notes) != 0 {
		t.Fatalf("notes %+v", notes)
	}
}
