package main

import (
	"os"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
	runpkg "github.com/kojio145/palaterm/internal/runner"
	"github.com/kojio145/palaterm/internal/vault"
)

// Third final review 2026-12-04, B of the Go side. Lab values only.

// 1: a binding that took a snapshot and then refused (or found nothing to
// change) without calling persistOr ends that change too: two failed saves
// overlapping it put back both changes, not only the later one (before: the
// refused change counted as still saving, and the first stayed in memory,
// never saved).
func TestReview1204dRefusedChangeEndsSnapshot(t *testing.T) {
	refusals := map[string]func(a *App) error{
		"SaveDevice name taken": func(a *App) error {
			return a.SaveDevice(model.Device{Name: "sw1", Group: "lab", Host: "192.0.2.2", Conn: model.ConnSSH, OSType: "cisco-ios", Username: "ops", Password: "pw"})
		},
		"command set conflict": func(a *App) error {
			res, err := a.importReadSet(model.CommandSet{Name: "lab-set", Commands: []model.Command{{Text: "show clock"}}})
			if err == nil && res.Conflict == "" {
				t.Errorf("no conflict: %+v", res)
			}
			return nil
		},
		"command set same": func(a *App) error {
			res, err := a.importReadSet(model.CommandSet{Name: "lab-set", Commands: []model.Command{{Text: "show version"}}})
			if err == nil && !res.Same {
				t.Errorf("not the same: %+v", res)
			}
			return nil
		},
	}
	for name, refuse := range refusals {
		t.Run(name, func(t *testing.T) {
			a, _ := review1204cApp(t)
			if _, err := a.importReadSet(model.CommandSet{Name: "lab-set", Commands: []model.Command{{Text: "show version"}}}); err != nil {
				t.Fatal(err)
			}
			base := checklistCount(a)
			a.mu.Lock()
			snap1 := a.snapshotLocked()
			a.inv.Checklists = append(a.inv.Checklists, model.Checklist{Name: "lab-first"})
			a.mu.Unlock()
			_ = refuse(a)
			a.mu.Lock()
			snap2 := a.snapshotLocked()
			a.inv.Checklists = append(a.inv.Checklists, model.Checklist{Name: "lab-second"})
			a.mu.Unlock()
			a.readOnly = true
			if a.persistOr(snap1, nil) == nil || a.persistOr(snap2, nil) == nil {
				t.Fatal("save did not fail")
			}
			a.readOnly = false
			if n := checklistCount(a); n != base {
				t.Errorf("after both failed: %d checklists, want %d (as the vault has it)", n, base)
			}
		})
	}
}

// 2a: pins taken in from the pending file by an unlock whose save fails (a
// vault opened read-only) — the file stays until a save succeeds, a key
// the user clears is not brought back by the next unlock, and a later
// lock's own pins do not replace them in the file.
func TestReview1204dTakenPinFile(t *testing.T) {
	defer func(n int) { pinScryptN = n }(pinScryptN)
	pinScryptN = 1 << 10
	a, _ := review1204cApp(t)
	a.mu.Lock()
	dev := a.inv.Devices[0]
	a.mu.Unlock()
	own := dev.OwnHostKeyName()
	const other, later = "192.0.2.41:22", "192.0.2.42:22"
	write := func(pins map[string]string) {
		t.Helper()
		salt := []byte("0123456789abcdef")
		key, err := derivePinKey("master", salt)
		if err != nil {
			t.Fatal(err)
		}
		data, err := sealPins(&pinSealKey{salt: salt, key: key}, pins)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(a.pendingPinsPath(), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exists := func() bool {
		_, err := os.Stat(a.pendingPinsPath())
		return err == nil
	}
	// The vault as a newer PalaTerm saved it: opens read-only, saves fail.
	vault.StampVersion = model.InventoryVersion + 1
	err := a.persist()
	vault.StampVersion = model.InventoryVersion
	if err != nil {
		t.Fatal(err)
	}

	// The clear of a taken key removes the file, though its save fails.
	a.Lock()
	write(map[string]string{own: "SHA256:labold", other: "SHA256:labother"})
	if err := a.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	if !a.readOnly || a.pinnedHostKey(own) != "SHA256:labold" || !exists() {
		t.Fatalf("read-only unlock: ro=%v pin=%q file=%v", a.readOnly, a.pinnedHostKey(own), exists())
	}
	if err := a.ClearHostKeys(dev.ID); err == nil {
		t.Fatal("the clear saved in read-only")
	}
	if exists() {
		t.Error("the file stayed after the key was cleared")
	}

	// A lock: the other taken pin (never saved) is written with the lock's own.
	a.Lock()
	a.mu.Lock()
	ready := a.pinReady
	a.mu.Unlock()
	if ready == nil {
		t.Fatal("no key derived")
	}
	<-ready
	a.pinHostKey(later, "SHA256:lablater")
	a.savePendingPinsForExit(5 * time.Second)
	b := NewApp()
	b.vaultPath = a.vaultPath
	if err := b.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	if got := b.pinnedHostKey(own); got != "" {
		t.Errorf("the cleared key came back: %q", got)
	}
	if b.pinnedHostKey(other) != "SHA256:labother" || b.pinnedHostKey(later) != "SHA256:lablater" {
		t.Errorf("pins lost over the lock: other=%q later=%q", b.pinnedHostKey(other), b.pinnedHostKey(later))
	}

	// A save that succeeds removes the file, and the vault holds the pins.
	if !exists() {
		t.Fatal("the file went while the vault could not save")
	}
	b.AllowOlderSave()
	if err := b.persist(); err != nil {
		t.Fatal(err)
	}
	if exists() {
		t.Error("the file stayed after a save")
	}
	inv, err := vault.Load(b.vaultPath, "master")
	if err != nil {
		t.Fatal(err)
	}
	if inv.KnownHostKeys[other] != "SHA256:labother" || inv.KnownHostKeys[later] != "SHA256:lablater" {
		t.Errorf("not saved: %v", inv.KnownHostKeys)
	}
	b.mu.Lock()
	taken := b.pinFileTaken
	b.mu.Unlock()
	if taken != nil {
		t.Errorf("still taken after the save: %v", taken)
	}
}

// 3: a ⚡ whose results name one device twice merges without a panic
// (prev.Results was indexed with the position the first row was appended
// at, past the end of the last batch).
func TestReview1204dKeptRunDoneDuplicateName(t *testing.T) {
	batchReq := RunRequest{Group: "lab", Names: []string{"lab-sw2"}}
	batch := &RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Error: "timeout"}}, Request: &batchReq}
	checkReq := RunRequest{Group: "lab", DryRun: true, Merge: true}
	check := RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw1", Success: true}, {Device: "lab-sw1", Error: "timeout"}, {Device: "lab-sw2", Success: true}, {Device: "lab-sw2", Success: true}}, DryRun: true, Request: &checkReq}
	var got *RunDone
	func() {
		defer func() {
			if p := recover(); p != nil {
				t.Fatalf("panic: %v", p)
			}
		}()
		got = keptRunDone(batch, check, checkReq)
	}()
	if len(got.Results) != 2 || got.Results[0].Device != "lab-sw2" || got.Results[1].Device != "lab-sw1" {
		t.Fatalf("results: %+v", got.Results)
	}
	if !got.Marks["lab-sw2"].RealPending {
		t.Error("the failed real row lost its RealPending mark")
	}
}
