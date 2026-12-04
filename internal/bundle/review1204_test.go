package bundle

// The fixes of the 2026-12-04 final review (part D).

import (
	"strings"
	"testing"

	"github.com/kojio145/palaterm/internal/model"
)

// A-7: in a hand-written file (a line without pauses), a command ending in
// ",number,number" is the command; files with pauses on every line read
// as they always did.
func TestReview1204CommandCommasKept(t *testing.T) {
	set, err := ParseCommandSet("terminal length 0, 1\r\nswitchport trunk allowed vlan 10,20,30\r\nshow clock\r\nshow ip int brief,2,3\r\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Command{{Text: "terminal length 0, 1", PauseSec: 1, SerialSec: 1}, {Text: "switchport trunk allowed vlan 10,20,30", PauseSec: 1, SerialSec: 1},
		{Text: "show clock", PauseSec: 1, SerialSec: 1}, {Text: "show ip int brief", PauseSec: 2, SerialSec: 3}}
	if len(set.Commands) != len(want) {
		t.Fatalf("commands = %+v", set.Commands)
	}
	for i, c := range set.Commands {
		if c != want[i] {
			t.Errorf("line %d = %+v, want %+v", i+1, c, want[i])
		}
	}
	// What PalaTerm writes: the same commands, read back exactly.
	src := model.CommandSet{Commands: []model.Command{
		{Text: "switchport trunk allowed vlan 10,20,30", PauseSec: 2, SerialSec: 3},
		{Text: "terminal length 0, 1", PauseSec: 0, SerialSec: 5},
	}}
	back, err := ParseCommandSet(FormatCommandSet(src))
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range back.Commands {
		s := src.Commands[i]
		if c.Text != s.Text || c.PauseSec != s.PauseSec || c.SerialSec != s.SerialSec {
			t.Errorf("round trip %d = %+v, want %+v", i+1, c, s)
		}
	}
	// A legacy .list (pauses on every line).
	old, err := ParseCommandSet("show run,5,5\nshow ver,1,2\n")
	if err != nil {
		t.Fatal(err)
	}
	if old.Commands[0].Text != "show run" || old.Commands[0].PauseSec != 5 || old.Commands[1].SerialSec != 2 {
		t.Errorf("legacy list = %+v", old.Commands)
	}
}

// B: a default= with a control character or a negative pause is dropped.
func TestReview1204DefaultChecked(t *testing.T) {
	for _, d := range []string{`{"wait":"a\u0007b","pauseSec":1,"serialSec":1}`, `{"wait":"#","pauseSec":-1,"serialSec":1}`, `{"wait":"#","pauseSec":1,"serialSec":-3}`} {
		set, err := ParseCommandSet("# palaterm: default=" + d + "\nshow clock,1,1\n")
		if err != nil {
			t.Fatal(err)
		}
		if set.Default != nil {
			t.Errorf("default %s kept: %+v", d, set.Default)
		}
	}
	set, _ := ParseCommandSet("# palaterm: default={\"wait\":\"#\",\"pauseSec\":2,\"serialSec\":3}\nshow clock,1,1\n")
	if set.Default == nil || set.Default.PauseSec != 2 {
		t.Errorf("good default dropped: %+v", set.Default)
	}
}

// B: 共有の上書き takes the bundle's 全行の待ち方 too.
func TestReview1204OverwriteSetDefault(t *testing.T) {
	inv := sampleInventory()
	inv.CommandSets[0].Default = &model.WaitDefault{PauseSec: 1, SerialSec: 1}
	c := Contents{CommandSets: []model.CommandSet{{Name: "backup", Commands: []model.Command{{Text: "show run", PauseSec: 1, SerialSec: 1}},
		Default: &model.WaitDefault{Wait: "#", PauseSec: 4, SerialSec: 4}}}}
	Apply(inv, c, Options{OverwriteShared: true})
	if d := inv.CommandSets[0].Default; d == nil || d.PauseSec != 4 {
		t.Errorf("default = %+v", d)
	}
}

// A-9: a row that keeps the device's password and takes it through other
// jump hosts is warned of like a new address.
func TestReview1204CredsNewJumpHost(t *testing.T) {
	inv := sampleInventory()
	row := inv.Devices[0] // a-rt1, direct, with a password
	row.Username, row.Password = "", ""
	row.Bastions = []model.Bastion{{Host: "192.0.2.99", Method: model.BastionSSH, Username: "ops"}}
	s, _ := Apply(inv, Contents{Devices: []model.Device{row}}, Options{})
	if len(s.CredsKept) != 1 || len(s.CredsNewHost) != 1 || !strings.Contains(s.CredsNewHost[0], "192.0.2.99") {
		t.Errorf("kept=%v newHost=%v", s.CredsKept, s.CredsNewHost)
	}
	// Same address, same jump hosts: no warning.
	inv = sampleInventory()
	row = inv.Devices[1] // a-fw1 behind 192.0.2.9
	row.Username, row.Password = "", ""
	inv.Devices[1].Password = "pw"
	s, _ = Apply(inv, Contents{Devices: []model.Device{row}}, Options{})
	if len(s.CredsNewHost) != 0 {
		t.Errorf("same route warned: %v", s.CredsNewHost)
	}
	// Only the own jump host turned on.
	inv = sampleInventory()
	row = inv.Devices[0]
	row.Username, row.Password = "", ""
	row.UseMyBastion = true
	s, _ = Apply(inv, Contents{Devices: []model.Device{row}}, Options{})
	if len(s.CredsNewHost) != 1 {
		t.Errorf("own jump host not warned: %v", s.CredsNewHost)
	}
}

// A-8: columns a CSV does not have keep an existing device's values (有効
// off stays off); a column that is there but empty still clears.
func TestReview1204MissingColumnsKeep(t *testing.T) {
	inv := sampleInventory()
	d := &inv.Devices[1] // a-fw1: own OS type, set, jump host
	d.Enabled, d.Site, d.Role, d.UseGroupCreds, d.LegacyAlgos = false, "lab-site", "core", true, true
	d.BastionMode = model.BastionViaTunnel
	c, err := ReadDevicesCSVText("name,group,host,conn\na-fw1,A社,192.0.2.2,ssh\n", "devices.csv")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.MissingColumns) != 7 {
		t.Errorf("missing (reset) columns changed: %v", c.MissingColumns)
	}
	s, _ := Apply(inv, c, Options{})
	if len(s.Invalid) != 0 {
		t.Fatalf("invalid: %v", s.Invalid)
	}
	got := inv.Devices[1]
	if got.Enabled || got.Site != "lab-site" || got.Role != "core" || !got.UseGroupCreds || !got.LegacyAlgos ||
		got.OSType != "custom:MyOS" || got.CommandSet != "fw-check" || got.BastionMode != model.BastionViaTunnel ||
		len(got.Bastions) != 1 || got.Bastions[0].Host != "192.0.2.9" {
		t.Errorf("device after a CSV without those columns: %+v", got)
	}
	if len(s.MissingColumnsKept) == 0 || s.MissingColumnsKeptN != 1 {
		t.Errorf("kept columns not reported: %v / %d", s.MissingColumnsKept, s.MissingColumnsKeptN)
	}
	// The columns there, empty: cleared as before.
	c, _ = ReadDevicesCSVText("name,group,host,conn,site,commandSet,enabled\na-fw1,A社,192.0.2.2,ssh,,,\n", "devices.csv")
	Apply(inv, c, Options{})
	got = inv.Devices[1]
	if got.Site != "" || got.CommandSet != "" || !got.Enabled {
		t.Errorf("empty columns did not clear: site=%q set=%q enabled=%v", got.Site, got.CommandSet, got.Enabled)
	}
	// A new device takes the defaults as before.
	c, _ = ReadDevicesCSVText("name,group,host,conn\nlab-new1,A社,192.0.2.50,ssh\n", "devices.csv")
	Apply(inv, c, Options{})
	for _, x := range inv.Devices {
		if x.Name == "lab-new1" && (!x.Enabled || x.OSType != "generic") {
			t.Errorf("new device: %+v", x)
		}
	}
}
