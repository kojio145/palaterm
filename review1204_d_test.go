package main

// The fixes of the 2026-12-04 final review, part D (vault, data).

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/profile"
)

// S-3: with the vault gone and its backup left, a new vault is not made
// over the backup; the backup is offered and restores without a vault.
func TestReview1204VaultBackupWithoutVault(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"lab-sw1", "lab-sw2"} {
		if err := a.SaveDevice(newDev(n, "lab", "192.0.2.1")); err != nil {
			t.Fatal(err)
		}
	}
	bak := a.vaultPath + ".bak"
	if _, err := os.Stat(bak); err != nil {
		t.Fatalf("no backup: %v", err)
	}
	if err := os.Remove(a.vaultPath); err != nil {
		t.Fatal(err)
	}

	x := NewApp()
	x.vaultPath = a.vaultPath
	if x.VaultExists() {
		t.Fatal("vault still there")
	}
	st := x.GetVaultBackups()
	if !st.Backup || st.BackupAt == "" {
		t.Fatalf("backup not reported: %+v", st)
	}
	if err := x.CreateVault("other"); !errors.Is(err, errVaultBackupsExist) {
		t.Fatalf("create over a backup = %v", err)
	}
	if _, err := os.Stat(bak); err != nil {
		t.Fatalf("the backup was deleted: %v", err)
	}
	// Unlock without the vault offers the backup (the lock screen's way in).
	if err := x.Unlock("master"); err == nil {
		t.Fatal("unlocked without a vault")
	}
	if x.GetUnlockInfo().BackupAt == "" {
		t.Error("Unlock without a vault did not offer the backup")
	}
	if _, err := x.RestoreVaultBackup("wrong"); err == nil {
		t.Error("restored with a wrong password")
	}
	kept, err := x.RestoreVaultBackup("master")
	if err != nil {
		t.Fatal(err)
	}
	if kept != "" {
		t.Errorf("no damaged file was there to keep, got %q", kept)
	}
	if x.locked() {
		t.Fatal("not unlocked after the restore")
	}
	if inv := x.GetInventory(); inv == nil || len(inv.Devices) == 0 {
		t.Fatalf("restored vault has no devices: %+v", inv)
	}
}

// S-3: damaged files alone stop the creation too; the explicit choice
// deletes them and creates.
func TestReview1204CreateDiscardingBackups(t *testing.T) {
	a := newTestApp(t)
	broken := a.vaultPath + ".broken-20261204-120000"
	if err := os.WriteFile(broken, []byte("PLTRMv1\nx"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.CreateVault("master"); !errors.Is(err, errVaultBackupsExist) {
		t.Fatalf("create beside a damaged copy = %v", err)
	}
	if _, err := os.Stat(broken); err != nil {
		t.Fatalf("damaged copy deleted: %v", err)
	}
	if err := a.CreateVaultDiscardingBackups("master"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(broken); !os.IsNotExist(err) {
		t.Errorf("damaged copy left after the chosen discard: %v", err)
	}
	if !a.VaultExists() || a.locked() {
		t.Error("vault not created and opened")
	}
	// Nothing beside it: CreateVault works as it always did.
	b := newTestApp(t)
	if err := b.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
}

func profileNamed(a *App, key string) (profile.Profile, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.inv.CustomProfiles {
		if p.Key == key {
			return p, true
		}
	}
	return profile.Profile{}, false
}

// A-6: a name another profile has is refused before anything changes, and
// a failed save puts the profile back.
func TestReview1204SaveProfileRefusedLeavesMemory(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"lab-os1", "lab-os2"} {
		if err := a.SaveProfile(profile.Profile{Name: n, Prompt: "#"}); err != nil {
			t.Fatal(err)
		}
	}
	var key string
	a.mu.Lock()
	for _, p := range a.inv.CustomProfiles {
		if p.Name == "lab-os1" {
			key = p.Key
		}
	}
	a.mu.Unlock()
	if key == "" {
		t.Fatal("no lab-os1")
	}
	if err := a.SaveProfile(profile.Profile{Key: key, Name: "lab-os2", Prompt: ">"}); err == nil {
		t.Fatal("a taken name was accepted")
	}
	if p, _ := profileNamed(a, key); p.Name != "lab-os1" || p.Prompt != "#" {
		t.Errorf("refused save changed memory: %+v", p)
	}
	a.readOnly = true // every save fails
	if err := a.SaveProfile(profile.Profile{Key: key, Name: "lab-os1", Prompt: ">"}); err == nil {
		t.Fatal("save did not fail")
	}
	if p, _ := profileNamed(a, key); p.Prompt != "#" {
		t.Errorf("failed save left the new version in memory: %+v", p)
	}
}

// B: the paths that called persist() directly put memory back on a failed
// save.
func TestReview1204DirectSavesRollBack(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveChecklist(model.Checklist{Name: "lab-check"}); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.inv.FillRules = append(a.inv.FillRules, model.FillRule{ID: "f1", Name: "lab-fill1"}, model.FillRule{ID: "f2", Name: "lab-fill2"})
	a.inv.ImportRules = append(a.inv.ImportRules, model.ImportRule{ID: "i1", Name: "lab-imp1"})
	a.inv.GridDrafts = map[string]model.GridDraft{"lab": {Saved: "2026-12-04T00:00:00Z"}}
	a.mu.Unlock()
	if err := a.persist(); err != nil {
		t.Fatal(err)
	}
	a.readOnly = true
	if a.SaveChecklist(model.Checklist{Name: "lab-check2"}) == nil ||
		a.RenameChecklist("lab-check", "lab-check3") == nil ||
		a.DeleteChecklist("lab-check") == nil ||
		a.DeleteFillRule("f1") == nil ||
		a.ReorderFillRules([]string{"f2", "f1"}) == nil ||
		a.DeleteImportRule("i1") == nil ||
		a.DiscardGridDraft("lab") == nil {
		t.Fatal("a save did not fail")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.inv.Checklists) != 1 || a.inv.Checklists[0].Name != "lab-check" {
		t.Errorf("checklists = %+v", a.inv.Checklists)
	}
	if len(a.inv.FillRules) != 2 || a.inv.FillRules[0].ID != "f1" {
		t.Errorf("fill rules = %+v", a.inv.FillRules)
	}
	if len(a.inv.ImportRules) != 1 {
		t.Errorf("import rules = %+v", a.inv.ImportRules)
	}
	if _, ok := a.inv.GridDrafts["lab"]; !ok {
		t.Error("the draft went with a failed save")
	}
}

// B: a failed save does not put back over a change begun after its
// snapshot (that change has a save of its own, which may succeed).
func TestReview1204PersistOrKeepsLaterChange(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	snap1 := a.snapshotLocked()
	a.inv.Checklists = append(a.inv.Checklists, model.Checklist{Name: "lab-first"})
	_ = a.snapshotLocked() // a second change, begun meanwhile
	a.inv.Checklists = append(a.inv.Checklists, model.Checklist{Name: "lab-second"})
	a.mu.Unlock()
	a.readOnly = true
	if err := a.persistOr(snap1, nil); err == nil {
		t.Fatal("save did not fail")
	}
	a.mu.Lock()
	n := len(a.inv.Checklists)
	a.mu.Unlock()
	if n != 2 {
		t.Errorf("the later change was undone too: %d checklists", n)
	}
	// Alone, a failed save puts back as before.
	a.mu.Lock()
	snap := a.snapshotLocked()
	a.inv.Checklists = nil
	a.mu.Unlock()
	if err := a.persistOr(snap, nil); err == nil {
		t.Fatal("save did not fail")
	}
	a.mu.Lock()
	n = len(a.inv.Checklists)
	a.mu.Unlock()
	if n != 2 {
		t.Errorf("not put back: %d checklists", n)
	}
}

// A-10: the list is of the group whose devices its names matched; a
// device of the same name in another group is warned of, not stopped.
func TestReview1204FillListOtherGroup(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []model.Device{newDev("lab-rt1", "lab-a", "192.0.2.1"), newDev("lab-rt2", "lab-a", "192.0.2.2"), newDev("lab-rt1", "lab-b", "192.0.2.11")} {
		if err := a.SaveDevice(d); err != nil {
			t.Fatal(err)
		}
	}
	f := &model.SetFill{File: "lab.csv", Items: []string{"NH"}, Devices: []model.FillDevice{
		{Name: "lab-rt1", Rows: []map[string]string{{"NH": "192.0.2.254"}}},
		{Name: "lab-rt2", Rows: []map[string]string{{"NH": "192.0.2.253"}}},
	}}
	a.mu.Lock()
	g := a.fillGroupLocked(f)
	a.mu.Unlock()
	if g != "lab-a" {
		t.Fatalf("group = %q, want lab-a", g)
	}
	f.Group = g
	cs := &model.CommandSet{Name: "lab-set", Commands: []model.Command{{Text: "ping {{NH}}"}}, Fill: f}
	if fd := fillDeviceIn(cs, "lab-rt1", "lab-a"); fd.Error != "" || len(fd.Notes) != 0 {
		t.Errorf("own group: %+v", fd)
	}
	fd := fillDeviceIn(cs, "lab-rt1", "lab-b")
	if fd.Error != "" || len(fd.Commands) != 1 || len(fd.Notes) != 1 || !strings.Contains(fd.Notes[0], "lab-a") {
		t.Errorf("other group: %+v", fd)
	}
	// A list read before (no group) runs as it always did.
	f.Group = ""
	if fd := fillDeviceIn(cs, "lab-rt1", "lab-b"); len(fd.Notes) != 0 {
		t.Errorf("old list warned: %+v", fd)
	}
	// As many names in each group: no group stands out.
	tie := &model.SetFill{Devices: []model.FillDevice{{Name: "lab-rt1"}}}
	a.mu.Lock()
	g = a.fillGroupLocked(tie)
	a.mu.Unlock()
	if g != "" {
		t.Errorf("tie gave %q", g)
	}
}

// B: 置き換える takes the file's 全行の待ち方 too, and a file that differs
// only there is not "the same".
func TestReview1204ImportSetDefault(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	cmds := []model.Command{{Text: "show clock", PauseSec: 1, SerialSec: 1}}
	a.mu.Lock()
	a.inv.CommandSets = append(a.inv.CommandSets, model.CommandSet{Name: "lab-set", Commands: cmds, Default: &model.WaitDefault{PauseSec: 1, SerialSec: 1}})
	file := model.CommandSet{Name: "lab-set", Commands: cmds, Default: &model.WaitDefault{Wait: "#", PauseSec: 3, SerialSec: 3}}
	res := a.importSetLocked(file, "")
	if res.Same || res.Conflict == "" {
		a.mu.Unlock()
		t.Fatalf("a different default read as the same: %+v", res)
	}
	a.importSetLocked(file, importReplace)
	got := setNamed(a.inv, "lab-set").Default
	a.mu.Unlock()
	if got == nil || got.PauseSec != 3 || got.Wait != "#" {
		t.Errorf("default after 置き換える = %+v", got)
	}
}

// B: a rule file does not carry the sample file's name.
func TestReview1204FillRuleExportNoSample(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.inv.FillRules = append(a.inv.FillRules, model.FillRule{ID: "f1", Name: "lab-review1204-fill", SampleName: "lab-sample.xlsx"})
	a.mu.Unlock()
	path, err := a.ExportFillRule("f1")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "lab-sample") {
		t.Errorf("sample name written: %s", data)
	}
	if filepath.Ext(path) != ".json" {
		t.Errorf("path = %s", path)
	}
}
