package listimport

import (
	"strings"
	"testing"

	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/sheet"
)

// Review 2026-12-05 P-6: a password cell with a line break. At its end (an
// Excel cell's) it is dropped; inside the password the row is refused, the
// field named and the value not shown.

func p6Sheet(pw1, pw2, pw3 string) *sheet.Sheet {
	return &sheet.Sheet{Name: "list", Rows: [][]string{
		{"name", "host", "user", "password"},
		{"lab-sw1", "192.0.2.1", "ops", pw1},
		{"lab-sw2", "192.0.2.2", "ops", pw2},
		{"lab-sw3", "192.0.2.3", "ops", pw3},
	}}
}

func p6Rule() *model.ImportRule {
	return &model.ImportRule{Name: "lab", HeaderRow: 1, DataRow: 2,
		Fields: []model.ImportField{
			{Key: "name", Source: "column", Column: "name"},
			{Key: "host", Source: "column", Column: "host"},
			{Key: "username", Source: "column", Column: "user"},
			{Key: "password", Source: "column", Column: "password"},
			{Key: "conn", Default: "telnet"},
			{Key: "osType", Default: "cisco-ios"},
		}}
}

func TestReview1205ImportPasswordLineBreaks(t *testing.T) {
	inv := lab()
	r := p6Rule()
	s := p6Sheet("pw-one\n", "pw-two\nreload", " pw three ")
	p := plan(t, inv, s, r, nil)
	if row := rowOf(p, 2); row.Status != "add" || len(row.Errors) != 0 {
		t.Errorf("row 2 (line break at the end) = %s %v", row.Status, row.Errors)
	}
	row := rowOf(p, 3)
	if row.Status != "err" || len(row.Errors) != 1 || !strings.HasPrefix(row.Errors[0], "パスワードに") || strings.Contains(row.Errors[0], "reload") || strings.Contains(row.Errors[0], "pw-two") {
		t.Errorf("row 3 (line break inside) = %s %v", row.Status, row.Errors)
	}
	res := Apply(inv, p, "拠点A", nil)
	if res.Added != 2 || len(res.Failed) != 1 || !strings.HasPrefix(res.Failed[0], "3: ") {
		t.Fatalf("result = %+v", res)
	}
	if d := dev(inv, "lab-sw1"); d == nil || d.Password != "pw-one" {
		t.Errorf("lab-sw1 = %+v", d)
	}
	if d := dev(inv, "lab-sw3"); d == nil || d.Password != " pw three " {
		t.Errorf("lab-sw3 = %+v", d)
	}
	if dev(inv, "lab-sw2") != nil {
		t.Error("lab-sw2 was imported with a line break in its password")
	}
	// The same file again: the cell with the line break at its end reads as
	// the stored password, not as a change.
	p = plan(t, inv, s, r, nil)
	if row := rowOf(p, 2); row.Status != "same" {
		t.Errorf("re-import row 2 = %s %+v", row.Status, row.Cells)
	}
}

// A vault that already holds such a password: the other devices import as
// before; only the row of that device is refused.
func TestReview1205ImportBesideAStoredBadPassword(t *testing.T) {
	inv := lab()
	r := p6Rule()
	Apply(inv, plan(t, inv, p6Sheet("pw-one", "pw-two", "pw-three"), r, nil), "拠点A", nil)
	if len(inv.Devices) != 3 {
		t.Fatalf("devices = %d", len(inv.Devices))
	}
	dev(inv, "lab-sw2").EnablePassword = "en\nconf t" // as stored by v1.10.11 or before
	s := p6Sheet("pw-one", "pw-two", "pw-three")
	s.Rows[1][1], s.Rows[2][1] = "192.0.2.11", "192.0.2.12"
	p := plan(t, inv, s, r, nil)
	if row := rowOf(p, 2); row.Status != "upd" {
		t.Errorf("row 2 = %s %v", row.Status, row.Errors)
	}
	if row := rowOf(p, 3); row.Status != "err" || !strings.HasPrefix(row.Errors[0], "enableパスワードに") {
		t.Errorf("row 3 = %s %v", row.Status, row.Errors)
	}
	res := Apply(inv, p, "拠点A", nil)
	if res.Updated != 1 || dev(inv, "lab-sw1").Host != "192.0.2.11" || dev(inv, "lab-sw2").Host != "192.0.2.2" {
		t.Errorf("result = %+v", res)
	}
}
