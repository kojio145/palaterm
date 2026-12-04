package bundle

import (
	"testing"

	"github.com/kojio145/palaterm/internal/csvio"
	"github.com/kojio145/palaterm/internal/model"
)

// 2nd final review 2026-12-04 A-2: the pauses are read as v1.10.10 read
// them; only a line that could be either is reported, and the caller says
// how it goes.

// A hand-written file with lines without pauses: "terminal length 0,1,1"
// is "terminal length 0" with 1,1 again (the morning's fix sent it whole).
func TestReview1204bMixedFileKeepsPauses(t *testing.T) {
	set, amb, err := ParseCommandSetWith("show version\r\nterminal length 0,1,1\r\nshow vlan id 10,1,1\r\nping 192.0.2.1 repeat 5,1,1\r\nshow ip int brief,2,3\r\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(amb) != 0 {
		t.Errorf("ambiguous = %+v, want none", amb)
	}
	want := []model.Command{
		{Text: "show version", PauseSec: 1, SerialSec: 1},
		{Text: "terminal length 0", PauseSec: 1, SerialSec: 1},
		{Text: "show vlan id 10", PauseSec: 1, SerialSec: 1},
		{Text: "ping 192.0.2.1 repeat 5", PauseSec: 1, SerialSec: 1},
		{Text: "show ip int brief", PauseSec: 2, SerialSec: 3},
	}
	if len(set.Commands) != len(want) {
		t.Fatalf("commands = %+v", set.Commands)
	}
	for i, c := range set.Commands {
		if c != want[i] {
			t.Errorf("line %d = %+v, want %+v", i+1, c, want[i])
		}
	}
}

// A VLAN list in a hand-written file is reported, kept whole by default,
// and read as pauses only when the caller says so.
func TestReview1204bVlanListAsked(t *testing.T) {
	src := "show clock\r\ninterface GigabitEthernet0/1\r\nswitchport trunk allowed vlan 10,20,30\r\nswitchport trunk allowed vlan 10,20,30,40\r\n"
	set, amb, err := ParseCommandSetWith(src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(amb) != 2 || amb[0].Line != 3 || amb[1].Line != 4 {
		t.Fatalf("ambiguous = %+v", amb)
	}
	if amb[0].AsPause != "switchport trunk allowed vlan 10" || amb[0].PauseSec != 20 || amb[0].SerialSec != 30 ||
		amb[0].AsText != "switchport trunk allowed vlan 10,20,30" || amb[0].Default {
		t.Errorf("line 3 = %+v", amb[0])
	}
	if amb[1].AsPause != "switchport trunk allowed vlan 10,20" {
		t.Errorf("line 4 = %+v", amb[1])
	}
	if set.Commands[2].Text != "switchport trunk allowed vlan 10,20,30" || set.Commands[2].PauseSec != 1 ||
		set.Commands[3].Text != "switchport trunk allowed vlan 10,20,30,40" {
		t.Errorf("default reading = %+v", set.Commands)
	}
	// The caller chose pauses for line 3 only.
	set, _, err = ParseCommandSetWith(src, map[int]bool{3: true})
	if err != nil {
		t.Fatal(err)
	}
	if c := set.Commands[2]; c.Text != "switchport trunk allowed vlan 10" || c.PauseSec != 20 || c.SerialSec != 30 {
		t.Errorf("line 3 as pauses = %+v", c)
	}
	if set.Commands[3].Text != "switchport trunk allowed vlan 10,20,30,40" {
		t.Errorf("line 4 = %+v", set.Commands[3])
	}
	// ParseCommandSet (the bundle's path) takes the defaults.
	plain, err := ParseCommandSet(src)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Commands[2].Text != "switchport trunk allowed vlan 10,20,30" {
		t.Errorf("ParseCommandSet = %+v", plain.Commands[2])
	}
}

// What PalaTerm writes reads back exactly and asks nothing when every line
// has the same pauses; a line with other pauses is asked about, its default
// being the pauses (the round trip holds with the defaults).
func TestReview1204bRoundTrip(t *testing.T) {
	src := model.CommandSet{Commands: []model.Command{
		{Text: "terminal length 0", PauseSec: 1, SerialSec: 1},
		{Text: "switchport trunk allowed vlan 10,20,30", PauseSec: 1, SerialSec: 1},
		{Text: "show clock", PauseSec: 1, SerialSec: 1},
	}}
	_, amb, err := ParseCommandSetWith(FormatCommandSet(src), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(amb) != 0 {
		t.Errorf("own file asked about %+v", amb)
	}
	src.Commands = append(src.Commands, model.Command{Text: "ping 192.0.2.1 repeat 5", PauseSec: 10, SerialSec: 10},
		model.Command{Text: "terminal length 0, 1", PauseSec: 0, SerialSec: 5})
	text := FormatCommandSet(src)
	back, amb, err := ParseCommandSetWith(text, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(amb) != 2 || !amb[0].Default || !amb[1].Default {
		t.Errorf("ambiguous = %+v", amb)
	}
	for i, c := range back.Commands {
		s := src.Commands[i]
		if c.Text != s.Text || c.PauseSec != s.PauseSec || c.SerialSec != s.SerialSec {
			t.Errorf("round trip %d = %+v, want %+v", i+1, c, s)
		}
	}
	// A VLAN list typed into that file by hand: asked, default pauses
	// (the file is PalaTerm's), whole when the caller says so.
	text += "switchport trunk allowed vlan 10,20,30\r\n"
	_, amb, _ = ParseCommandSetWith(text, nil)
	if len(amb) != 3 || amb[2].AsText != "switchport trunk allowed vlan 10,20,30" {
		t.Fatalf("ambiguous = %+v", amb)
	}
	back, _, _ = ParseCommandSetWith(text, map[int]bool{amb[0].Line: true, amb[1].Line: true})
	if c := back.Commands[len(back.Commands)-1]; c.Text != "switchport trunk allowed vlan 10,20,30" || c.PauseSec != 1 {
		t.Errorf("hand line = %+v", c)
	}
}

// Not ambiguous: a command not ending in a number, an IP address, a line
// with the file's usual pauses, and a .list with pauses throughout.
func TestReview1204bNotAsked(t *testing.T) {
	for _, src := range []string{
		"show ip int brief,2,3\nshow clock\n",
		"ping 192.0.2.1,5,5\nshow clock\n",
		"show run,5,5\nshow ver,1,2\n",
		csvio.BOM + "show logging,3,3\nterminal length 0,3,3\nshow clock,3,3\n",
		"# palaterm: cmd=switchport trunk allowed vlan 10,20,30,1,1\nshow clock\n",
	} {
		if _, amb, err := ParseCommandSetWith(src, nil); err != nil || len(amb) != 0 {
			t.Errorf("%q: ambiguous %+v err %v", src, amb, err)
		}
	}
}
