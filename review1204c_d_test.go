package main

// The data fixes of the second final review of 2026-12-04 (B).

import (
	"testing"

	"github.com/kojio145/palaterm/internal/model"
)

// A group renamed: the lists read for its devices follow the new name, so
// a run of them gives no 「別グループで読み込んだ」 note. A failed rename puts
// the list's group back with the rest.
func TestReview1204cFillGroupFollowsRename(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveDevice(newDev("lab-sw1", "lab", "192.0.2.21")); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.inv.CommandSets = append(a.inv.CommandSets,
		model.CommandSet{Name: "lab-set", Commands: []model.Command{{Text: "show {{vlan}}"}},
			Fill: &model.SetFill{File: "lab.csv", Group: "lab", Items: []string{"vlan"},
				Devices: []model.FillDevice{{Name: "lab-sw1", Rows: []map[string]string{{"vlan": "10"}}}}}},
		model.CommandSet{Name: "other-set", Commands: []model.Command{{Text: "show {{vlan}}"}},
			Fill: &model.SetFill{File: "other.csv", Group: "jump1", Items: []string{"vlan"}}})
	a.mu.Unlock()
	if err := a.persist(); err != nil {
		t.Fatal(err)
	}
	if err := a.RenameDeviceGroup("lab", "lab2"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	cs, other := *setNamed(a.inv, "lab-set"), setNamed(a.inv, "other-set").Fill.Group
	a.mu.Unlock()
	if cs.Fill.Group != "lab2" {
		t.Errorf("Fill.Group = %q after the rename", cs.Fill.Group)
	}
	if other != "jump1" {
		t.Errorf("another group's list changed: %q", other)
	}
	if fd := fillDeviceIn(&cs, "lab-sw1", "lab2"); len(fd.Notes) != 0 {
		t.Errorf("notes after the rename: %v", fd.Notes)
	}
	// A failed rename: the group and the list's group both stay.
	a.readOnly = true
	if err := a.RenameDeviceGroup("lab2", "lab3"); err == nil {
		t.Fatal("save did not fail")
	}
	a.mu.Lock()
	got := setNamed(a.inv, "lab-set").Fill.Group
	a.mu.Unlock()
	if got != "lab2" {
		t.Errorf("Fill.Group after a failed rename = %q", got)
	}
}

func checklistCount(a *App) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.inv.Checklists)
}

// Two changes whose saves both fail, the first failing while the second
// has begun: the second's failure puts back both (before: the first stayed
// in memory, never saved).
func TestReview1204cOverlappingFailuresRollBack(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	snap1 := a.snapshotLocked()
	a.inv.Checklists = append(a.inv.Checklists, model.Checklist{Name: "lab-first"})
	snap2 := a.snapshotLocked()
	a.inv.Checklists = append(a.inv.Checklists, model.Checklist{Name: "lab-second"})
	a.mu.Unlock()
	a.readOnly = true
	if a.persistOr(snap1, nil) == nil {
		t.Fatal("save did not fail")
	}
	if n := checklistCount(a); n != 2 {
		t.Fatalf("the change still saving was undone: %d checklists", n)
	}
	if a.persistOr(snap2, nil) == nil {
		t.Fatal("save did not fail")
	}
	if n := checklistCount(a); n != 0 {
		t.Errorf("after both failed: %d checklists, want 0 (as the vault has it)", n)
	}

	// The first fails, the second saves: both are in the vault and stay.
	a.readOnly = false
	a.mu.Lock()
	snap1 = a.snapshotLocked()
	a.inv.Checklists = append(a.inv.Checklists, model.Checklist{Name: "lab-first"})
	snap2 = a.snapshotLocked()
	a.inv.Checklists = append(a.inv.Checklists, model.Checklist{Name: "lab-second"})
	a.mu.Unlock()
	a.readOnly = true
	_ = a.persistOr(snap1, nil)
	a.readOnly = false
	if err := a.persistOr(snap2, nil); err != nil {
		t.Fatal(err)
	}
	if n := checklistCount(a); n != 2 {
		t.Errorf("after the second saved: %d checklists", n)
	}
	// A later failure puts back only its own change (the earlier ones are saved).
	a.readOnly = true
	if a.SaveChecklist(model.Checklist{Name: "lab-third"}) == nil {
		t.Fatal("save did not fail")
	}
	if n := checklistCount(a); n != 2 {
		t.Errorf("a later failure undid saved changes: %d checklists", n)
	}
}

// A change begun between the two failures and still saving: the second
// failure puts back only its own change (that change's save is still to
// come); once it ends failed too, the next failure puts back to the vault.
func TestReview1204cRollBackWaitsForChangeInFlight(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	s1 := a.snapshotLocked()
	a.inv.Checklists = append(a.inv.Checklists, model.Checklist{Name: "lab-1"})
	s2 := a.snapshotLocked()
	a.inv.Checklists = append(a.inv.Checklists, model.Checklist{Name: "lab-2"})
	s3 := a.snapshotLocked()
	a.inv.Checklists = append(a.inv.Checklists, model.Checklist{Name: "lab-3"})
	a.mu.Unlock()
	a.readOnly = true
	_ = a.persistOr(s1, nil) // a later one began: left for it
	_ = a.persistOr(s3, nil) // s2 still saving: only lab-3 goes
	if n := checklistCount(a); n != 2 {
		t.Fatalf("with a change still saving: %d checklists, want 2", n)
	}
	_ = a.persistOr(s2, nil) // the last to end: back to the vault
	if n := checklistCount(a); n != 0 {
		t.Errorf("after every save failed: %d checklists, want 0", n)
	}
}
