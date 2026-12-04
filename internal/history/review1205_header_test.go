package history

import (
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Final review 2026-12-05, second pass: a Comware multi-line header that
// gains or loses a line re-parents the indented global lines after it in
// the comparison's tree; they came out as "put back, then undo" of
// settings nobody changed. Lab values only.

// r5cw5 is a Comware 5 style listing (global lines one space in). Each
// header is its lines as listed ("header motd %", text …, "%").
func r5cw5(ntp string, headers ...[]string) string {
	var b strings.Builder
	b.WriteString("<lab-sw1>display current-configuration\n#\n sysname lab-sw1\n#\n")
	for i, h := range headers {
		b.WriteString(" " + h[0] + "\n" + strings.Join(h[1:], "\n") + "\n")
		if i == 0 {
			b.WriteString("#\n ssh server enable\n")
		} else {
			b.WriteString("#\n lldp enable\n")
		}
	}
	if len(headers) == 0 {
		b.WriteString(" ssh server enable\n")
	}
	b.WriteString("#\n ip route-static 0.0.0.0 0 192.0.2.1\n ip route-static 198.51.100.0 24 192.0.2.2\n#\n snmp-agent\n ntp-service unicast-server " + ntp + "\n#\nvlan 1\n#\ninterface GigabitEthernet1/0/1\n port link-mode bridge\n#\nreturn\n<lab-sw1>\n")
	return b.String()
}

var (
	r5motd1  = []string{"header motd %", "lab device", "%"}
	r5motd2  = []string{"header motd %", "lab device", "ask ops before any change", "%"}
	r5motd3  = []string{"header motd %", "lab device two", "%"}
	r5login1 = []string{"header login %", "lab login", "%"}
)

// r5notes splits the generated lines into commands and lines to check by
// hand (with their reason).
func r5notes(g CmdGen) (cmds []string, notes []CmdLine) {
	for _, l := range g.Lines {
		switch {
		case l.Note != "":
			notes = append(notes, l)
		case !l.Context:
			cmds = append(cmds, strings.TrimSpace(l.Text))
		}
	}
	return cmds, notes
}

// Only a header changed: no command at all, one note for the header.
func TestReview1205HeaderChangeTouchesNothingElse(t *testing.T) {
	cases := []struct {
		name string
		a, b [][]string
	}{
		{"a line more", [][]string{r5motd1}, [][]string{r5motd2}},
		{"a line less", [][]string{r5motd2}, [][]string{r5motd1}},
		{"last line reworded", [][]string{r5motd1}, [][]string{r5motd3}},
		{"new header", nil, [][]string{r5motd1}},
		{"header gone", [][]string{r5motd2}, nil},
		{"second header added", [][]string{r5motd1}, [][]string{r5motd1, r5login1}},
		{"second header gone", [][]string{r5motd1, r5login1}, [][]string{r5motd1}},
		{"second header added, first grew", [][]string{r5motd1}, [][]string{r5motd2, r5login1}},
		{"both changed", [][]string{r5motd1, r5login1}, [][]string{r5motd2, {"header login %", "lab login", "two lines now", "%"}}},
	}
	for _, c := range cases {
		for _, os := range []string{"comware", ""} {
			for _, dir := range []string{"rollback", "forward"} {
				a, b := r5cw5("192.0.2.10", c.a...), r5cw5("192.0.2.10", c.b...)
				g := GenerateCommands(a, b, dir, os)
				cmds, notes := r5notes(g)
				// "lldp enable" comes and goes with the second header in
				// this listing: the one real change of those cases.
				var rest []string
				for _, cmd := range cmds {
					if cmd != "lldp enable" && cmd != "undo lldp enable" {
						rest = append(rest, cmd)
					}
				}
				if len(rest) != 0 {
					t.Errorf("%s / %q / %s: commands for unchanged settings:\n%s", c.name, os, dir, strings.Join(cmdTexts(g), "\n"))
				}
				headers := 0
				for _, n := range notes {
					if n.Note == whyHeader {
						headers++
					} else if !strings.Contains(n.Text, "lldp enable") {
						t.Errorf("%s / %q / %s: note for an unchanged setting: %s", c.name, os, dir, n.Text)
					}
				}
				want := 1
				if c.name == "both changed" || c.name == "second header added, first grew" {
					want = 2
				}
				if headers != want {
					t.Errorf("%s / %q / %s: %d header notes, want %d:\n%s", c.name, os, dir, headers, want, strings.Join(cmdTexts(g), "\n"))
				}
			}
		}
	}
}

// A setting that really changed next to a changed header is not lost: it
// comes out as a command or as a line to check by hand, both sides.
func TestReview1205HeaderChangeKeepsRealChanges(t *testing.T) {
	for _, c := range []struct {
		name string
		a, b [][]string
	}{
		{"a line more", [][]string{r5motd1}, [][]string{r5motd2}},
		{"last line reworded", [][]string{r5motd1}, [][]string{r5motd3}},
		{"new header", nil, [][]string{r5motd1}},
		{"header gone", [][]string{r5motd1}, nil},
		{"second header added", [][]string{r5motd1}, [][]string{r5motd1, r5login1}},
		{"second header gone", [][]string{r5motd1, r5login1}, [][]string{r5motd1}},
	} {
		for _, dir := range []string{"rollback", "forward"} {
			a, b := r5cw5("192.0.2.10", c.a...), r5cw5("192.0.2.11", c.b...)
			g := GenerateCommands(a, b, dir, "comware")
			all := strings.Join(cmdTexts(g), "\n")
			if !strings.Contains(all, "ntp-service unicast-server 192.0.2.10") || !strings.Contains(all, "ntp-service unicast-server 192.0.2.11") {
				t.Errorf("%s / %s: the NTP change is lost:\n%s", c.name, dir, all)
			}
			cmds, _ := r5notes(g)
			for _, cmd := range cmds {
				if strings.Contains(cmd, "ssh server") || strings.Contains(cmd, "route-static") || strings.Contains(cmd, "snmp-agent") {
					t.Errorf("%s / %s: command for an unchanged setting %q:\n%s", c.name, dir, cmd, all)
				}
			}
			// What is left to the hand says which way.
			old, cur := "192.0.2.10", "192.0.2.11"
			if dir == "forward" {
				old, cur = cur, old
			}
			for _, l := range g.Lines {
				if !strings.Contains(l.Text, "ntp-service") {
					continue
				}
				if l.Note == whyNearHeader && !strings.Contains(l.Text, old) || l.Note == whyNearDrop && !strings.Contains(l.Text, cur) {
					t.Errorf("%s / %s: wrong way round: %s", c.name, dir, l.Text)
				}
			}
		}
	}
}

// A header that did not change: the lines after it go the usual way.
func TestReview1205HeaderUnchangedUsualWay(t *testing.T) {
	a, b := r5cw5("192.0.2.10", r5motd2), r5cw5("192.0.2.11", r5motd2)
	g := GenerateCommands(a, b, "rollback", "comware")
	r5eq(t, cmdTexts(g), "system-view", "undo ntp-service unicast-server 192.0.2.11", "ntp-service unicast-server 192.0.2.10", "return")
	if g.Manual != 0 {
		t.Errorf("manual %d", g.Manual)
	}
	// And a listing with its global lines at the margin.
	flat := func(ntp string, motd []string) string {
		return "<lab-sw1>display current-configuration\n#\nsysname lab-sw1\n#\n" + strings.Join(motd, "\n") + "\n#\nssh server enable\n#\nntp-service unicast-server " + ntp + "\n#\nreturn\n<lab-sw1>\n"
	}
	g = GenerateCommands(flat("192.0.2.10", r5motd1), flat("192.0.2.11", r5motd2), "rollback", "comware")
	got := cmdTexts(g)
	h2has(t, got, "header motd %", "undo ntp-service unicast-server 192.0.2.11", "ntp-service unicast-server 192.0.2.10")
	h2lacks(t, got, "undo ssh server enable", "ssh server enable", "ask ops before any change", "undo ask ops before any change")
}

// Random listings around a header that changes: whatever the tree does,
// no command touches a setting both sides have, and no change is lost.
// HEADERSIM_N sets the number of pairs (20,000 were run for the review).
func TestReview1205HeaderRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(1205))
	globals := []string{"ssh server enable", "telnet server enable", "ip route-static 0.0.0.0 0 192.0.2.1", "ip route-static 198.51.100.0 24 192.0.2.2", "snmp-agent", "snmp-agent sys-info version v3", "ntp-service unicast-server 192.0.2.10", "ntp-service unicast-server 192.0.2.11", "info-center loghost 192.0.2.60", "lldp enable", "dhcp enable"}
	texts := []string{"lab device", "ask ops before any change", "second line", "> see the lab notes", "# managed by ops", "interface notes"}
	header := func(kind string) []string {
		h := []string{"header " + kind + " %"}
		for _, x := range texts {
			if rng.Intn(3) == 0 {
				h = append(h, x)
			}
		}
		if len(h) == 1 {
			h = append(h, texts[rng.Intn(len(texts))])
		}
		return append(h, "%")
	}
	// listing gives the log and the set of its global statements.
	listing := func() (string, map[string]bool) {
		var b strings.Builder
		set := map[string]bool{}
		b.WriteString("<lab-sw1>display current-configuration\n#\n sysname lab-sw1\n#\n")
		heads := [][]string{nil, nil}
		if rng.Intn(4) != 0 {
			heads[0] = header("motd")
		}
		if rng.Intn(3) == 0 {
			heads[1] = header("login")
		}
		at := []int{rng.Intn(len(globals) + 1), rng.Intn(len(globals) + 1)}
		for i := 0; i <= len(globals); i++ {
			for k, h := range heads {
				if h != nil && at[k] == i {
					b.WriteString(" " + h[0] + "\n" + strings.Join(h[1:], "\n") + "\n")
				}
			}
			if i < len(globals) && rng.Intn(2) == 0 {
				set[globals[i]] = true
				b.WriteString(" " + globals[i] + "\n")
				if rng.Intn(3) == 0 {
					b.WriteString("#\n")
				}
			}
		}
		b.WriteString("#\nvlan 1\n#\ninterface GigabitEthernet1/0/1\n port link-mode bridge\n#\nreturn\n<lab-sw1>\n")
		return b.String(), set
	}
	n := 2000
	if v, err := strconv.Atoi(os.Getenv("HEADERSIM_N")); err == nil && v > 0 {
		n = v
	}
	for i := 0; i < n; i++ {
		a, setA := listing()
		b, setB := listing()
		for _, dir := range []string{"rollback", "forward"} {
			from, to := setB, setA // the commands take the device from → to
			if dir == "forward" {
				from, to = setA, setB
			}
			g := GenerateCommands(a, b, dir, "comware")
			said := map[string]bool{}
			for _, l := range g.Lines {
				text := strings.TrimSpace(l.Text)
				if l.Note != "" {
					if m := manualLineRe.FindStringSubmatch(text); m != nil {
						said[m[1]] = true
					}
					continue
				}
				if l.Context {
					continue
				}
				stmt := strings.TrimPrefix(text, "undo ")
				said[stmt] = true
				switch {
				case strings.HasPrefix(text, "undo ") && globalsHas(globals, stmt) && to[stmt]:
					t.Fatalf("#%d %s: %q removes a setting the target has\nA:\n%s\nB:\n%s\ngot:\n%s", i, dir, text, a, b, strings.Join(cmdTexts(g), "\n"))
				case !strings.HasPrefix(text, "undo ") && globalsHas(globals, text) && from[text] && to[text]:
					t.Fatalf("#%d %s: %q re-enters a setting both have\nA:\n%s\nB:\n%s\ngot:\n%s", i, dir, text, a, b, strings.Join(cmdTexts(g), "\n"))
				case !strings.HasPrefix(text, "undo ") && globalsHas(globals, text) && !to[text]:
					t.Fatalf("#%d %s: %q enters a setting the target lacks\nA:\n%s\nB:\n%s\ngot:\n%s", i, dir, text, a, b, strings.Join(cmdTexts(g), "\n"))
				case !globalsHas(globals, stmt):
					t.Fatalf("#%d %s: %q is no setting of the listing (a header's text?)\nA:\n%s\nB:\n%s\ngot:\n%s", i, dir, text, a, b, strings.Join(cmdTexts(g), "\n"))
				}
			}
			for _, s := range globals {
				if from[s] != to[s] && !said[s] {
					t.Fatalf("#%d %s: the change of %q is lost\nA:\n%s\nB:\n%s\ngot:\n%s", i, dir, s, a, b, strings.Join(cmdTexts(g), "\n"))
				}
			}
		}
	}
}

func globalsHas(globals []string, s string) bool {
	for _, g := range globals {
		if g == s {
			return true
		}
	}
	return false
}
