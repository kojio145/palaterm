package main

import (
	"testing"

	"github.com/kojio145/palaterm/internal/model"
)

// The table editor (v1.10.15): a new row is saved without an address, and
// an emptied cell does not blank the address a device has.
func TestGridEmptyAddress(t *testing.T) {
	a := gridApp(t)
	rows := gridRowsOf(t, a, "lab")
	rows[0].Cells["host"] = ""
	cells := map[string]string{}
	for k, v := range rows[1].Cells {
		cells[k] = v
	}
	cells["name"], cells["host"] = "lab-new1", ""
	rows = append(rows, model.GridRow{UID: "n1", Cells: cells})
	rep, err := a.ApplyGrid(GridApply{Scope: "lab", Rows: rows, Mode: "valid"})
	if err != nil {
		t.Fatal(err)
	}
	if e := rep.Errors[rows[0].UID]; len(e) != 1 || e[0].Col != "host" || e[0].Msg != model.HostBlankedMsg {
		t.Errorf("blanked address: %+v", e)
	}
	if d := devNamed(a, "rt1"); d == nil || d.Host != "192.0.2.1" {
		t.Errorf("rt1 = %+v, want its address kept", d)
	}
	if e := rep.Errors["n1"]; len(e) != 0 {
		t.Errorf("new row without an address: %+v", e)
	}
	if d := devNamed(a, "lab-new1"); d == nil || d.Host != "" || !d.HostMissing() {
		t.Errorf("new device = %+v, want saved without an address", d)
	}
}

// 予備の経路 are not a column of the table: a row saved from it keeps the
// ones the device has.
func TestGridKeepsOtherRoutes(t *testing.T) {
	a := gridApp(t)
	a.mu.Lock()
	for i := range a.inv.Devices {
		if a.inv.Devices[i].Name == "rt1" {
			a.inv.Devices[i].AltRoutes = []model.AltRoute{{Name: "LAN 側", Host: "192.0.2.129",
				Bastions: []model.Bastion{{Method: model.BastionTelnet, Host: "192.0.2.2", Username: "ops", Password: "bp"}}}}
		}
	}
	a.mu.Unlock()
	rows := gridRowsOf(t, a, "lab")
	for i := range rows {
		if rows[i].Cells["name"] == "rt1" {
			rows[i].Cells["site"] = "lab-site"
		}
	}
	rep, err := a.ApplyGrid(GridApply{Scope: "lab", Rows: rows, Mode: "valid"})
	if err != nil || len(rep.Errors) != 0 {
		t.Fatalf("%v %+v", err, rep.Errors)
	}
	d := devNamed(a, "rt1")
	if d == nil || d.Site != "lab-site" {
		t.Fatalf("rt1 = %+v, want the site saved", d)
	}
	if len(d.AltRoutes) != 1 || d.AltRoutes[0].Host != "192.0.2.129" || len(d.AltRoutes[0].Bastions) != 1 || d.AltRoutes[0].Bastions[0].Password != "bp" {
		t.Errorf("other routes after a save from the table: %+v", d.AltRoutes)
	}
}

// A jump host of a 予備の経路 has its own pinned key: forgotten by route
// and hop, the usual route's stay.
func TestClearRouteHopHostKeys(t *testing.T) {
	a := gridApp(t)
	a.mu.Lock()
	var id string
	var usual, other []string
	for i := range a.inv.Devices {
		d := &a.inv.Devices[i]
		if d.Name != "rt1" {
			continue
		}
		id = d.ID
		d.Bastions = []model.Bastion{{Method: model.BastionSSH, Host: "192.0.2.50", Username: "ops"}}
		d.AltRoutes = []model.AltRoute{{Host: "192.0.2.129", Bastions: []model.Bastion{{Method: model.BastionSSH, Host: "192.0.2.60", Username: "ops"}}}}
		u, o := a.inv.ResolveCredentials(*d), a.inv.ResolveCredentials(d.ViaRoute(1))
		usual, other = u.HostKeyNames(), o.HostKeyNames()
	}
	if a.inv.KnownHostKeys == nil {
		a.inv.KnownHostKeys = map[string]string{}
	}
	for _, n := range append(append([]string{}, usual...), other...) {
		a.inv.KnownHostKeys[n] = "ssh-ed25519 AAAA"
	}
	a.mu.Unlock()
	if len(usual) != 2 || len(other) != 2 || usual[0] == other[0] {
		t.Fatalf("names: %v %v", usual, other)
	}
	if err := a.ClearRouteHopHostKeys(id, 1, 0); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.inv.KnownHostKeys[other[0]]; ok {
		t.Error("the route's jump host key is still pinned")
	}
	for _, n := range []string{usual[0], usual[1], other[1]} {
		if _, ok := a.inv.KnownHostKeys[n]; !ok {
			t.Errorf("%s was forgotten too", n)
		}
	}
	a.mu.Unlock()
	err := a.ClearRouteHopHostKeys(id, 2, 0)
	a.mu.Lock()
	if err == nil {
		t.Error("a route the device does not have was accepted")
	}
}
