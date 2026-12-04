package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/schedule"
	"github.com/kojio145/palaterm/internal/vault"
)

// Review 2026-12-05 (v1.10.12): the pending host key file and the 予約 queue.
// Lab values only (192.0.2.x, ops, lab).

// review1205WritePins seals pins under password into a's pending file.
func review1205WritePins(t *testing.T, a *App, password string, pins map[string]string) {
	t.Helper()
	salt := []byte("fedcba9876543210")
	key, err := derivePinKey(password, salt)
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

// review1205ReadOnly saves a's vault as a newer PalaTerm would: the next
// unlock opens it read-only and every save fails.
func review1205ReadOnly(t *testing.T, a *App) {
	t.Helper()
	vault.StampVersion = model.InventoryVersion + 1
	err := a.persist()
	vault.StampVersion = model.InventoryVersion
	if err != nil {
		t.Fatal(err)
	}
}

// 1: in a vault that cannot save, clearing one host key taken in from the
// pending file removes the file; the other pins taken in, still not in the
// vault, are written back at an exit with the vault open — they used to be
// lost with it. The cleared key does not come back.
func TestReview1205TakenPinsSurviveExitAfterClear(t *testing.T) {
	defer func(n int) { pinScryptN = n }(pinScryptN)
	pinScryptN = 1 << 10
	a, _ := review1204cApp(t)
	a.mu.Lock()
	dev := a.inv.Devices[0]
	a.mu.Unlock()
	own := dev.OwnHostKeyName()
	const other, third = "192.0.2.51:22", "192.0.2.52:22"
	review1205ReadOnly(t, a)

	a.Lock()
	review1205WritePins(t, a, "master", map[string]string{own: "SHA256:labown", other: "SHA256:labother", third: "SHA256:labthird"})
	if err := a.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	if !a.readOnly || a.pinnedHostKey(other) != "SHA256:labother" {
		t.Fatalf("read-only unlock: ro=%v other=%q", a.readOnly, a.pinnedHostKey(other))
	}
	if err := a.ClearHostKeys(dev.ID); err == nil {
		t.Fatal("the clear saved in read-only")
	}
	a.savePendingPinsForExit(5 * time.Second) // quit, never locked
	data, err := os.ReadFile(a.pendingPinsPath())
	if err != nil {
		t.Fatalf("the pins not yet in the vault were not written at the exit: %v", err)
	}
	if strings.Contains(string(data), "192.0.2.5") || strings.Contains(string(data), "labother") {
		t.Error("the file holds an address or key in the clear")
	}
	pins, err := openPins("master", data)
	if err != nil {
		t.Fatalf("the file does not open with the vault's password: %v", err)
	}
	if _, ok := pins[own]; ok || len(pins) != 2 {
		t.Errorf("file = %v, want the two pins not cleared", pins)
	}
	if _, err := openPins("other", data); err == nil {
		t.Error("the file opens under another password")
	}

	// The next start.
	b := NewApp()
	b.vaultPath = a.vaultPath
	if err := b.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	if got := b.pinnedHostKey(own); got != "" {
		t.Errorf("the cleared key came back: %q", got)
	}
	if b.pinnedHostKey(other) != "SHA256:labother" || b.pinnedHostKey(third) != "SHA256:labthird" {
		t.Errorf("pins lost with the exit: other=%q third=%q", b.pinnedHostKey(other), b.pinnedHostKey(third))
	}

	// Once the vault can save, they are the vault's and the file goes.
	b.AllowOlderSave()
	if err := b.persist(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(b.pendingPinsPath()); !os.IsNotExist(err) {
		t.Errorf("the file stayed after the save: %v", err)
	}
	b.savePendingPinsForExit(5 * time.Second) // nothing unsaved: nothing written
	if _, err := os.Stat(b.pendingPinsPath()); !os.IsNotExist(err) {
		t.Errorf("an exit with nothing unsaved wrote the file: %v", err)
	}
	inv, err := vault.Load(b.vaultPath, "master")
	if err != nil {
		t.Fatal(err)
	}
	if inv.KnownHostKeys[other] != "SHA256:labother" || inv.KnownHostKeys[own] != "" {
		t.Errorf("vault: other=%q own=%q", inv.KnownHostKeys[other], inv.KnownHostKeys[own])
	}
}

// 1: the exit with the vault open never writes a pin the vault holds over
// the file's (the unlock merges only where the vault has no key), writes
// nothing when every taken pin was cleared, and nothing in a vault that
// saves (no pins wait unsaved there).
func TestReview1205ExitWriteKeepsVaultPins(t *testing.T) {
	defer func(n int) { pinScryptN = n }(pinScryptN)
	pinScryptN = 1 << 10
	a, _ := review1204cApp(t)
	a.mu.Lock()
	dev := a.inv.Devices[0]
	a.inv.KnownHostKeys = map[string]string{"192.0.2.61:22": "SHA256:labvault"}
	a.mu.Unlock()
	if err := a.persist(); err != nil {
		t.Fatal(err)
	}
	own := dev.OwnHostKeyName()

	// A vault that saves: the unlock takes the file in, saves, removes it.
	a.Lock()
	review1205WritePins(t, a, "master", map[string]string{"192.0.2.62:22": "SHA256:labnew"})
	if err := a.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	a.savePendingPinsForExit(5 * time.Second)
	if _, err := os.Stat(a.pendingPinsPath()); !os.IsNotExist(err) {
		t.Errorf("a vault that saved wrote the file at the exit: %v", err)
	}

	// Read-only: the file's pin for an address the vault holds is not the
	// one kept, at the unlock or after the exit's write.
	review1205ReadOnly(t, a)
	a.Lock()
	review1205WritePins(t, a, "master", map[string]string{"192.0.2.61:22": "SHA256:labreplaced", own: "SHA256:labown"})
	if err := a.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	a.savePendingPinsForExit(5 * time.Second)
	b := NewApp()
	b.vaultPath = a.vaultPath
	if err := b.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	if got := b.pinnedHostKey("192.0.2.61:22"); got != "SHA256:labvault" {
		t.Errorf("the vault's pin replaced: %q", got)
	}
	if got := b.pinnedHostKey(own); got != "SHA256:labown" {
		t.Errorf("first sight lost: %q", got)
	}

	// Every taken pin cleared: no file at the exit.
	b.mu.Lock()
	for addr := range b.pinFileTaken {
		delete(b.inv.KnownHostKeys, addr)
		b.forgetTakenPinLocked(addr)
	}
	b.mu.Unlock()
	b.savePendingPinsForExit(5 * time.Second)
	if _, err := os.Stat(b.pendingPinsPath()); !os.IsNotExist(err) {
		t.Errorf("an exit with every taken pin cleared wrote the file: %v", err)
	}
}

// 2 (kept as v1.10.11): a file that does not open with the vault's password
// is never taken in, and one lying there does not stop the next lock's own
// pins from being written and taken in.
func TestReview1205UnopenableFileDoesNotBlockWrite(t *testing.T) {
	defer func(n int) { pinScryptN = n }(pinScryptN)
	pinScryptN = 1 << 10
	for name, put := range map[string]func(t *testing.T, a *App){
		"another password": func(t *testing.T, a *App) {
			review1205WritePins(t, a, "older", map[string]string{"192.0.2.71:22": "SHA256:labolder"})
		},
		"damaged": func(t *testing.T, a *App) {
			if err := os.WriteFile(a.pendingPinsPath(), []byte("PLTRPIN1 not a sealed file at all, only bytes"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, _ := review1204cApp(t)
			a.Lock()
			a.mu.Lock()
			ready := a.pinReady
			a.mu.Unlock()
			if ready == nil {
				t.Fatal("no key derived")
			}
			<-ready
			put(t, a) // appears while locked (a copied data folder, a restored one)
			const addr, fp = "192.0.2.72:22", "SHA256:lablocked"
			a.pinHostKey(addr, fp)
			a.savePendingPinsForExit(5 * time.Second)
			b := NewApp()
			b.vaultPath = a.vaultPath
			if err := b.Unlock("master"); err != nil {
				t.Fatal(err)
			}
			if got := b.pinnedHostKey(addr); got != fp {
				t.Errorf("the locked round's pin = %q, want %q", got, fp)
			}
			if got := b.pinnedHostKey("192.0.2.71:22"); got != "" {
				t.Errorf("a file of another password was taken in: %q", got)
			}
			if _, err := os.Stat(b.pendingPinsPath()); !os.IsNotExist(err) {
				t.Errorf("the file stayed after the save: %v", err)
			}
		})
	}
}

// 3: a round that has started is no longer in the queue, so an edit of its
// schedule saved right after the start does not record it as not run; a
// firing still waiting its turn is dropped and recorded as before.
func TestReview1205EditAfterStartRecordsNoSkip(t *testing.T) {
	a, id := review1204cApp(t)
	due := time.Now().Add(-time.Second).Round(0)
	job := schedJob{sc: schedule.Schedule{ID: id, Name: "lab nightly"}, due: due}
	manual := schedJob{sc: job.sc, due: due, manual: true}
	other := schedJob{sc: schedule.Schedule{ID: "other"}, due: due}
	a.sched.mu.Lock()
	a.sched.queue = []schedJob{job, manual, other}
	a.sched.mu.Unlock()

	// What startScheduled does under a.mu once it has the batch slot.
	a.mu.Lock()
	a.schedClaimLocked(job, 1)
	a.mu.Unlock()
	a.sched.mu.Lock()
	q := append([]schedJob(nil), a.sched.queue...)
	runID := a.sched.runID
	a.sched.mu.Unlock()
	if runID != id || len(q) != 2 || !q[0].manual || q[1].sc.ID != "other" {
		t.Fatalf("after the start: runID=%q queue=%+v", runID, q)
	}

	edit := schedule.Schedule{ID: id, Name: "lab nightly", Enabled: true, Group: "lab", Slots: []schedule.Slot{{Kind: schedule.KindDaily, Time: "04:00:00"}}}
	if _, err := a.SaveSchedule(edit); err != nil {
		t.Fatal(err)
	}
	for _, e := range a.readSchedLog(0) {
		if e.ScheduleID == id && e.Message == schedEditedSkipMsg {
			t.Errorf("the round already running was recorded as not run: %+v", e)
		}
	}
	// The scheduler's pop after the start finds nothing of this round and
	// leaves the others.
	a.sched.mu.Lock()
	n := len(a.sched.queue)
	a.sched.mu.Unlock()
	if n != 2 {
		t.Errorf("queue after the edit: %d jobs, want 2 (今すぐ実行 and another schedule's)", n)
	}

	// The round ends; its next firing waits behind another batch and the
	// schedule is edited: dropped and recorded, as in v1.10.11.
	next := due.Add(time.Minute)
	a.sched.mu.Lock()
	a.sched.runID, a.sched.runName = "", ""
	a.sched.queue = []schedJob{{sc: job.sc, due: next}}
	a.sched.mu.Unlock()
	edit.Slots = []schedule.Slot{{Kind: schedule.KindDaily, Time: "05:00:00"}}
	if _, err := a.SaveSchedule(edit); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range a.readSchedLog(0) {
		if e.ScheduleID == id && e.Kind == "skipped" && e.Message == schedEditedSkipMsg && e.Due == next.Format(time.RFC3339) {
			found = true
		}
	}
	a.sched.mu.Lock()
	n = len(a.sched.queue)
	a.sched.mu.Unlock()
	if !found || n != 0 {
		t.Errorf("a waiting firing edited: recorded=%v, %d left in the queue", found, n)
	}
}

// 3: the exit's drop of the waiting firings does not record the round that
// has started either.
func TestReview1205ExitDropSparesStartedRound(t *testing.T) {
	a, id := review1204cApp(t)
	due := time.Now().Add(-time.Second).Round(0)
	job := schedJob{sc: schedule.Schedule{ID: id, Name: "lab nightly"}, due: due}
	a.sched.mu.Lock()
	a.sched.queue = []schedJob{job}
	a.sched.mu.Unlock()
	a.mu.Lock()
	a.schedClaimLocked(job, 1)
	a.mu.Unlock()
	a.schedDropQueue("lab: exit")
	for _, e := range a.readSchedLog(0) {
		if e.ScheduleID == id && e.Kind == "skipped" {
			t.Errorf("the round already running was recorded as skipped: %+v", e)
		}
	}
	a.sched.mu.Lock()
	a.sched.runID, a.sched.runName = "", ""
	a.sched.mu.Unlock()
}
