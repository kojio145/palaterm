package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
)

// Review 2026-12-05 (v1.10.12), devices: the table editor saves a new row
// order on its own, and refuses a password with a line break inside it.
// Lab values only (192.0.2.x, ops, lab).

func review1205Names(a *App) string {
	var names []string
	for _, d := range a.inv.Devices {
		names = append(names, d.Name)
	}
	return strings.Join(names, ",")
}

// Rows moved and nothing else changed: 保存 writes the order. (It wrote
// nothing: 「この並び順で確定」 promised an order that could not be saved.)
func TestReview1205GridSavesOrderAlone(t *testing.T) {
	a := gridApp(t)
	rows := gridRowsOf(t, a, "lab")
	moved := []model.GridRow{rows[2], rows[0], rows[1]}

	rep, err := a.ApplyGrid(GridApply{Scope: "lab", Rows: moved, Mode: "check", Moved: true})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Reordered || rep.Applied || rep.Changed != 0 || review1205Names(a) != "rt1,rt2,rt3,solo" {
		t.Fatalf("check: %+v, order %s", rep, review1205Names(a))
	}
	rep, err = a.ApplyGrid(GridApply{Scope: "lab", Rows: moved, Mode: "all", Moved: true})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Applied || !rep.Reordered || rep.Added+rep.Changed+rep.Deleted != 0 || len(rep.Saved) != 0 {
		t.Fatalf("save: %+v", rep)
	}
	// The device outside the table keeps its place.
	if got := review1205Names(a); got != "rt3,rt1,rt2,solo" {
		t.Fatalf("order = %s", got)
	}
	// Written to the vault, not only to memory.
	a.Lock()
	if err := a.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	if got := review1205Names(a); got != "rt3,rt1,rt2,solo" {
		t.Errorf("order after reopening = %s", got)
	}
}

// Without moved rows an unchanged table writes nothing, whatever order its
// rows are sent in: a table left open does not put its order over one set
// elsewhere. And moved rows already in the stored order are nothing to save.
func TestReview1205GridOrderNotSavedUnasked(t *testing.T) {
	a := gridApp(t)
	rows := gridRowsOf(t, a, "lab")
	stale := []model.GridRow{rows[2], rows[0], rows[1]}
	rep, err := a.ApplyGrid(GridApply{Scope: "lab", Rows: stale, Mode: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Applied || rep.Reordered || review1205Names(a) != "rt1,rt2,rt3,solo" {
		t.Errorf("not moved: %+v, order %s", rep, review1205Names(a))
	}
	rep, err = a.ApplyGrid(GridApply{Scope: "lab", Rows: rows, Mode: "all", Moved: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Applied || rep.Reordered {
		t.Errorf("moved back to the stored order: %+v", rep)
	}
}

// A new order saved while a device was edited elsewhere: the order is
// written, the other change stays (the rows are not dirty, so nothing of
// theirs is written), and a device added elsewhere keeps its place.
func TestReview1205GridOrderKeepsChangesMadeElsewhere(t *testing.T) {
	a := gridApp(t)
	rows := gridRowsOf(t, a, "lab")
	d := *devNamed(a, "rt2")
	d.Host = "192.0.2.22"
	if err := a.SaveDevice(d); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveDevice(model.Device{Name: "rt4", Group: "lab", Host: "192.0.2.4", Conn: model.ConnSSH, OSType: "cisco-ios", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	rep, err := a.ApplyGrid(GridApply{Scope: "lab", Rows: []model.GridRow{rows[1], rows[0], rows[2]}, Mode: "all", Moved: true})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Applied || len(rep.Conflicts) != 0 {
		t.Fatalf("report %+v", rep)
	}
	if got := review1205Names(a); got != "rt2,rt1,rt3,solo,rt4" {
		t.Errorf("order = %s", got)
	}
	if devNamed(a, "rt2").Host != "192.0.2.22" {
		t.Errorf("the change made elsewhere was lost: %+v", devNamed(a, "rt2"))
	}
}

// A draft of nothing but a new order is kept (a lock or a restart does not
// lose it), without counting as changed rows.
func TestReview1205GridDraftKeepsOrder(t *testing.T) {
	a := gridApp(t)
	rows := gridRowsOf(t, a, "lab")
	if err := a.SaveGridDraft("lab", model.GridDraft{Rows: []model.GridRow{rows[1], rows[0], rows[2]}, Moved: true}); err != nil {
		t.Fatal(err)
	}
	d, err := a.GetGridDraft("lab")
	if err != nil || d == nil || !d.Moved || len(d.Rows) != 3 || d.Rows[0].ID != rows[1].ID {
		t.Fatalf("draft = %+v, %v", d, err)
	}
	if n := a.GridDraftCounts()["lab"]; n != 0 {
		t.Errorf("draft rows = %d", n)
	}
	// … and named for the badge, which has no rows to count for it.
	if got := a.GridDraftOrders(); len(got) != 1 || got[0] != "lab" {
		t.Errorf("order-only drafts = %v", got)
	}
	// The stored order becomes the draft's (set elsewhere): nothing is left
	// to save, the draft goes and the badge with it.
	if err := a.ReorderDevices([]string{rows[1].ID, rows[0].ID, rows[2].ID}); err != nil {
		t.Fatal(err)
	}
	if got := a.GridDraftOrders(); len(got) != 0 {
		t.Errorf("order-only drafts after the same order was stored = %v", got)
	}
	if d, _ := a.GetGridDraft("lab"); d != nil {
		t.Errorf("draft with nothing to save kept: %+v", d)
	}
	// With a changed row it is an ordinary draft: counted, not listed.
	changed := []model.GridRow{rows[1], rows[0], rows[2]}
	changed[0].Cells = copyCells(changed[0].Cells)
	changed[0].Cells["host"] = "192.0.2.22"
	if err := a.SaveGridDraft("lab", model.GridDraft{Rows: changed, Moved: true}); err != nil {
		t.Fatal(err)
	}
	if n, o := a.GridDraftCounts()["lab"], a.GridDraftOrders(); n != 1 || len(o) != 0 {
		t.Errorf("draft rows = %d, order-only drafts = %v", n, o)
	}
	// Not moved and nothing changed: no draft, as before.
	if err := a.SaveGridDraft("lab", model.GridDraft{Rows: rows}); err != nil {
		t.Fatal(err)
	}
	if d, _ := a.GetGridDraft("lab"); d != nil {
		t.Errorf("draft kept: %+v", d)
	}
}

// P-6: a password pasted with a line break. At its end it is dropped; inside
// it the row is refused, the mark on the password cell and the value not in
// the message.
func TestReview1205GridPasswordLineBreaks(t *testing.T) {
	a := gridApp(t)
	rows := gridRowsOf(t, a, "lab")
	rows[0].Cells["password"] = " pw one \r\n"
	rows[1].Cells["enablePassword"] = "en-two\nreload"
	rep, err := a.ApplyGrid(GridApply{Scope: "lab", Rows: rows, Mode: "valid"})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Applied || devNamed(a, "rt1").Password != " pw one " {
		t.Fatalf("report %+v, rt1 password %q", rep, devNamed(a, "rt1").Password)
	}
	if got := rep.Saved[rows[0].UID].Cells["password"]; got != " pw one " {
		t.Errorf("saved row password = %q", got)
	}
	e := rep.Errors[rows[1].UID]
	if len(e) != 1 || e[0].Col != "enablePassword" || !strings.Contains(e[0].Msg, model.SecretTextMsg) || strings.Contains(e[0].Msg, "reload") || strings.Contains(e[0].Msg, "en-two") {
		t.Errorf("errors = %+v", e)
	}
	if devNamed(a, "rt2").EnablePassword != "" {
		t.Errorf("rt2 saved: %q", devNamed(a, "rt2").EnablePassword)
	}
}

// A vault that already holds such a password (saved by v1.10.11 or
// before) opens, its other devices save, and only saving that device again
// is refused.
func TestReview1205StoredBadPasswordOnlyStopsItsOwnSave(t *testing.T) {
	a := gridApp(t)
	a.mu.Lock()
	devNamed(a, "rt2").Password = "old\nvalue"
	err := a.saveVaultLocked(a.password)
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	a.Lock()
	if err := a.Unlock("master"); err != nil {
		t.Fatalf("the vault no longer opens: %v", err)
	}
	if devNamed(a, "rt2").Password != "old\nvalue" {
		t.Fatalf("stored password changed on reading: %q", devNamed(a, "rt2").Password)
	}
	// Another device, by the editor and by the table.
	d := *devNamed(a, "rt1")
	d.Host = "192.0.2.11"
	if err := a.SaveDevice(d); err != nil {
		t.Fatalf("another device does not save: %v", err)
	}
	rows := gridRowsOf(t, a, "lab")
	rows[2].Cells["host"] = "192.0.2.33"
	rep, err := a.ApplyGrid(GridApply{Scope: "lab", Rows: rows, Mode: "all"})
	if err != nil || !rep.Applied || len(rep.Errors) != 0 {
		t.Fatalf("table save beside it: %+v, %v", rep, err)
	}
	// The device itself.
	bad := *devNamed(a, "rt2")
	bad.Host = "192.0.2.22"
	if err := a.SaveDevice(bad); err == nil || !strings.HasPrefix(err.Error(), "パスワードに") || strings.Contains(err.Error(), "value") {
		t.Errorf("saving the device itself: %v", err)
	}
}

func review1205ListApp(t *testing.T, csv string) (*App, ListImportReq) {
	t.Helper()
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "site-a.csv")
	if err := os.WriteFile(path, []byte(csv), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := a.SaveImportRule(model.ImportRule{Name: "lab list", HeaderRow: 1, Fields: []model.ImportField{
		{Key: "name", Source: "column", Column: "name"},
		{Key: "host", Source: "column", Column: "host"},
		{Key: "username", Source: "column", Column: "user"},
		{Key: "password", Source: "column", Column: "password"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	a.listPath = path // what PickListFile's dialog would have chosen
	return a, ListImportReq{Path: path, RuleID: id, Group: "site-a", NewGroup: true}
}

// P-5 through the import screen's calls: a memo cell that begins with a
// quote and is not closed (`"core" switch`) no longer takes the rows below
// into itself — every device keeps its own user name and password — and the
// preview carries the warning the screen shows.
func TestReview1205ListImportUnclosedQuote(t *testing.T) {
	csv := "name,host,user,memo,password\r\n" +
		"lab-sw1,192.0.2.1,ops1,\"core\" switch,pw-one\r\n" +
		"lab-sw2,192.0.2.2,ops2,edge,pw-two\r\n" +
		"lab-sw3,192.0.2.3,ops3,\"quoted\",pw-three\r\n"
	a, req := review1205ListApp(t, csv)
	pv, err := a.PreviewListImport(req)
	if err != nil {
		t.Fatal(err)
	}
	warned := false
	for _, w := range pv.Warnings {
		warned = warned || strings.Contains(w, "引用符の閉じていないセルがあり、行ごとに読みました（2 行目）")
	}
	if !warned {
		t.Errorf("warnings = %q", pv.Warnings)
	}
	req.Stamp = pv.Stamp
	res, err := a.ApplyListImport(req)
	if err != nil || res.Added != 3 {
		t.Fatalf("import: %+v %v", res, err)
	}
	for name, want := range map[string][3]string{
		"lab-sw1": {"192.0.2.1", "ops1", "pw-one"},
		"lab-sw2": {"192.0.2.2", "ops2", "pw-two"},
		"lab-sw3": {"192.0.2.3", "ops3", "pw-three"},
	} {
		d := devNamed(a, name)
		if d == nil || d.Host != want[0] || d.Username != want[1] || d.Password != want[2] {
			t.Errorf("%s = %+v", name, d)
		}
	}
}

// P-4: what the import screen's question is built from. Another site's
// list read into the group imported last: the rows of the same-named
// devices are updates whose host cell takes the file's value over a stored
// one. (The question itself is the page's: views6.js liHostChanges.)
func TestReview1205ListImportHostChangeCells(t *testing.T) {
	a, req := review1205ListApp(t, "name,host,user,password\nlab-sw1,192.0.2.1,ops,pw-a1\nlab-sw2,192.0.2.2,ops,pw-a2\n")
	pv, err := a.PreviewListImport(req)
	if err != nil {
		t.Fatal(err)
	}
	req.Stamp = pv.Stamp
	if _, err := a.ApplyListImport(req); err != nil {
		t.Fatal(err)
	}
	// Site B's list, same names, chosen with the group left as it was.
	later := time.Now().Add(2 * time.Second)
	if err := os.WriteFile(req.Path, []byte("name,host,user,password\nlab-sw1,192.0.2.101,ops,pw-b1\nlab-sw2,192.0.2.2,ops,pw-a2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(req.Path, later, later)
	req.NewGroup, req.Stamp = false, ""
	pv, err = a.PreviewListImport(req)
	if err != nil {
		t.Fatal(err)
	}
	moved := 0
	for _, r := range pv.Plan.Rows {
		for _, c := range r.Cells {
			if c.Key == "host" && c.Choice == "file" && c.Cur != "" && c.State != "same" {
				moved++
				if r.Status != "upd" || r.Name != "lab-sw1" || c.Cur != "192.0.2.1" || c.File != "192.0.2.101" {
					t.Errorf("row %+v cell %+v", r, c)
				}
			}
		}
	}
	if moved != 1 {
		t.Errorf("rows moving their host = %d", moved)
	}
}
