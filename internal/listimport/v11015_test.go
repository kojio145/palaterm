package listimport

import (
	"strings"
	"testing"

	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/sheet"
)

func plainSheet(rows ...[]string) *sheet.Sheet {
	return &sheet.Sheet{Name: "list", Rows: append([][]string{{"name", "ip"}}, rows...)}
}

func plainRule() *model.ImportRule {
	return &model.ImportRule{
		Name: "plain", HeaderRow: 1, DataRow: 2,
		Fields: []model.ImportField{
			{Key: "name", Source: "column", Column: "name"},
			{Key: "host", Source: "column", Column: "ip"},
			{Key: "conn", Default: "ssh"},
			{Key: "osType", Default: "generic"},
		},
		Match: model.ImportMatch{IgnoreCase: true, Domain: true},
	}
}

// A row set to 新規 turns down the device it was offered by a loose match:
// that device is not handed to the next row by its address alone. Until
// v1.10.14 it was, and that row's 新規 passed it on to the one after.
func TestDeclinedLooseMatchIsNotPassedOn(t *testing.T) {
	inv := lab()
	inv.Devices = []model.Device{{ID: "x1", Name: "EDGE01.lab.example", Group: "拠点A", Host: "192.0.2.50", Conn: "ssh", OSType: "generic", Enabled: true}}
	s := plainSheet([]string{"edge01", "192.0.2.60"}, []string{"lab-new02", "192.0.2.50"})
	p := plan(t, inv, s, plainRule(), nil)
	if a, b := rowOf(p, 2), rowOf(p, 3); a.MatchBy != "norm" || a.Link != "x1" || b.Status != "add" {
		t.Fatalf("before: row2 %+v row3 %+v", a, b)
	}
	p = plan(t, inv, s, plainRule(), map[int]Decision{2: {Link: "new"}})
	a, b := rowOf(p, 2), rowOf(p, 3)
	if a.Status != "add" || a.Link != "new" {
		t.Errorf("row 2 as new: %+v", a)
	}
	if b.Status != "add" || b.Link != "new" || b.MatchBy != "" {
		t.Errorf("row 3 was offered the device row 2 turned down: %+v", b)
	}
	// Picked by hand it is still taken.
	p = plan(t, inv, s, plainRule(), map[int]Decision{2: {Link: "new"}, 3: {Link: "x1"}})
	if b := rowOf(p, 3); b.Link != "x1" || b.MatchBy != "pick" {
		t.Errorf("row 3 picked by hand: %+v", b)
	}
}

// An address that several rows of the file have proposes no device: which
// row would it be? (A placeholder address on every row matched one row,
// and each 新規 moved the proposal one row down.)
func TestSharedAddressProposesNoDevice(t *testing.T) {
	inv := lab()
	inv.Devices = []model.Device{{ID: "y1", Name: "lab-old01", Group: "拠点A", Host: "192.0.2.70", Conn: "ssh", OSType: "generic", Enabled: true}}
	s := plainSheet([]string{"lab-sw11", "192.0.2.70"}, []string{"lab-sw12", "192.0.2.70"}, []string{"lab-sw13", "192.0.2.70"})
	p := plan(t, inv, s, plainRule(), nil)
	for _, line := range []int{2, 3, 4} {
		if r := rowOf(p, line); r.Status != "add" || r.MatchBy != "" {
			t.Errorf("row %d: %+v", line, r)
		}
	}
	// One row with that address is still proposed the device.
	p = plan(t, inv, plainSheet([]string{"lab-sw11", "192.0.2.70"}), plainRule(), nil)
	if r := rowOf(p, 2); r.MatchBy != "ip" || r.Status != "ask" || r.Link != "y1" {
		t.Errorf("single row: %+v", r)
	}
}

// A row without an address is imported with a warning (v1.10.15): the
// address is filled in later, by hand or by the next import.
func TestRowWithoutAddressIsImportedWithAWarning(t *testing.T) {
	inv := lab()
	s := plainSheet([]string{"lab-sw21", ""})
	p := plan(t, inv, s, plainRule(), nil)
	r := rowOf(p, 2)
	if r.Status != "add" || len(r.Errors) != 0 || len(r.Warns) != 1 || !strings.Contains(r.Warns[0], "IPアドレスが空") {
		t.Fatalf("row: %+v", r)
	}
	if res := Apply(inv, p, "拠点A", nil); res.Added != 1 {
		t.Fatalf("apply: %+v", res)
	}
	d := dev(inv, "lab-sw21")
	if d == nil || d.Host != "" || !d.HostMissing() {
		t.Fatalf("device: %+v", d)
	}
	// The list with the address now: the same device, its address filled.
	p = plan(t, inv, plainSheet([]string{"lab-sw21", "192.0.2.81"}), plainRule(), nil)
	r = rowOf(p, 2)
	if r.Link != d.ID || len(r.Warns) != 0 {
		t.Fatalf("second import: %+v", r)
	}
	Apply(inv, p, "拠点A", nil)
	if d := dev(inv, "lab-sw21"); d.Host != "192.0.2.81" {
		t.Errorf("host after the second import = %q", d.Host)
	}
}

// An empty address cell does not blank the address a device already has:
// the row is refused, as it was before an empty address could be saved.
func TestEmptyCellDoesNotBlankAnExistingAddress(t *testing.T) {
	inv := lab()
	p := plan(t, inv, plainSheet([]string{"lab-sw31", "192.0.2.91"}), plainRule(), nil)
	Apply(inv, p, "拠点A", nil)
	p = plan(t, inv, plainSheet([]string{"lab-sw31", ""}), plainRule(), nil)
	r := rowOf(p, 2)
	if len(r.Errors) == 0 || !strings.Contains(strings.Join(r.Errors, " "), "空にできません") || len(r.Warns) != 0 {
		t.Fatalf("row: %+v", r)
	}
	Apply(inv, p, "拠点A", nil)
	if d := dev(inv, "lab-sw31"); d.Host != "192.0.2.91" {
		t.Errorf("host = %q, want kept", d.Host)
	}
}
