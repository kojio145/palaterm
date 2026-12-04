package history

import (
	"strings"
	"testing"
)

// Final review 2026-12-04 (later): Comware / VRP trunk VLAN lists that wrap
// over several lines, and "vlan all". Lab values only.

func cwTrunk(lines ...string) string {
	var b strings.Builder
	b.WriteString("<lab-sw1>display current-configuration\n#\nsysname lab-sw1\n#\nntp-service unicast-server 192.0.2.10\n#\ninterface GigabitEthernet1/0/1\n port link-type trunk\n")
	for _, l := range lines {
		b.WriteString(" " + l + "\n")
	}
	b.WriteString("#\nreturn\n<lab-sw1>\n")
	return b.String()
}

// A VLAN that both sides have, on a different line of the wrapped list,
// is neither undone nor put back.
func TestReview1204dComwareTrunkWrapped(t *testing.T) {
	a := cwTrunk("port trunk permit vlan 1 10 20 30 40 50 60 70 80 90", "port trunk permit vlan 100")
	b := cwTrunk("port trunk permit vlan 1 10 15 20 30 40 50 60 70 80", "port trunk permit vlan 90 100")
	got := cmdTexts(GenerateCommands(a, b, "rollback", ""))
	h2has(t, got, "undo port trunk permit vlan 15")
	h2lacks(t, got, "vlan 90", "vlan 100", "undo port trunk permit vlan 1 ", "port trunk permit vlan 1 10")
	got = cmdTexts(GenerateCommands(b, a, "rollback", ""))
	h2has(t, got, "port trunk permit vlan 15")
	h2lacks(t, got, "undo port trunk permit vlan", "vlan 90", "vlan 100")
	// VRP, a line gone and a line added in the wrap, ranges in it.
	va := "port trunk allow-pass vlan 10 to 20 30 40"
	vb1, vb2 := "port trunk allow-pass vlan 10 to 15", "port trunk allow-pass vlan 16 to 20 30 50"
	got = cmdTexts(GenerateCommands(cwTrunk(va), cwTrunk(vb1, vb2), "rollback", ""))
	h2has(t, got, "undo port trunk allow-pass vlan 50", "port trunk allow-pass vlan 40")
	h2lacks(t, got, "vlan 16", "vlan 10 to", "vlan 30")
	if h2pos(t, got, "undo port trunk allow-pass vlan 50") > h2pos(t, got, "port trunk allow-pass vlan 40") {
		t.Fatalf("undo after permit:\n%s", strings.Join(got, "\n"))
	}
}

// "vlan all": to all is one line; from all, only the VLANs A lacks come off.
func TestReview1204dComwareTrunkAll(t *testing.T) {
	all := cwTrunk("port trunk permit vlan all")
	list := cwTrunk("port trunk permit vlan 1 10 20 to 30")
	got := cmdTexts(GenerateCommands(all, list, "rollback", ""))
	h2has(t, got, "port trunk permit vlan all")
	h2lacks(t, got, "undo ")
	got = cmdTexts(GenerateCommands(list, all, "rollback", ""))
	h2has(t, got, "undo port trunk permit vlan 2 to 9 11 to 19 31 to 4094")
	h2lacks(t, got, "undo port trunk permit vlan all", "port trunk permit vlan 1 10", "vlan 1 ", "vlan 10 ", "vlan 20")
	if g := GenerateCommands(all, all, "rollback", ""); len(cmdTexts(g)) != 0 && strings.Contains(strings.Join(cmdTexts(g), "\n"), "trunk") {
		t.Fatalf("no change, got:\n%s", strings.Join(cmdTexts(g), "\n"))
	}
}

// More than ten items go out ten per line (the CLI takes &<1-10>).
func TestReview1204dComwareTrunkTenPerLine(t *testing.T) {
	a := cwTrunk("port trunk permit vlan 1")
	b := cwTrunk("port trunk permit vlan 1 3 5 7 9 11 13 15 17 19", "port trunk permit vlan 21 23")
	got := cmdTexts(GenerateCommands(a, b, "rollback", ""))
	h2has(t, got, "undo port trunk permit vlan 3 5 7 9 11 13 15 17 19 21", "undo port trunk permit vlan 23")
}

// One unwrapped line: as before (review 2026-12-04 2nd A-7).
func TestReview1204dComwareTrunkOneLineSame(t *testing.T) {
	a := cwTrunk("port trunk permit vlan 10 20")
	b := cwTrunk("port trunk permit vlan 10 20 30 to 32")
	got := cmdTexts(GenerateCommands(a, b, "rollback", ""))
	h2has(t, got, "undo port trunk permit vlan 30 to 32")
	h2lacks(t, got, "port trunk permit vlan 10")
	// Only B has a list: line by line, as before.
	got = cmdTexts(GenerateCommands(cwTrunk(), cwTrunk("port trunk permit vlan 100"), "rollback", ""))
	h2has(t, got, "undo port trunk permit vlan 100")
}
