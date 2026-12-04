package main

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/schedule"
	"github.com/kojio145/palaterm/internal/vault"
)

// Second final review 2026-12-04, B of 予約 (S). Lab values only.

// review1204cApp is an open vault with one lab device and one enabled daily
// schedule; it returns the schedule's ID.
func review1204cApp(t *testing.T) (*App, string) {
	t.Helper()
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.inv.DeviceGroups = append(a.inv.DeviceGroups, model.DeviceGroup{Name: "lab"})
	a.inv.Devices = append(a.inv.Devices, model.Device{ID: "dsw1", Name: "sw1", Group: "lab", Host: "192.0.2.1", Conn: model.ConnSSH, OSType: "cisco-ios", Username: "ops", Enabled: true})
	a.mu.Unlock()
	id, err := a.SaveSchedule(schedule.Schedule{Name: "lab nightly", Enabled: true, Group: "lab", Slots: []schedule.Slot{{Kind: schedule.KindDaily, Time: "03:00:00"}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.resetSchedFiles)
	return a, id
}

// 1: a firing the scheduler copied out of the queue just before an edit was
// saved (the vault write holds a.mu) does not start once the edit dropped
// it — it used to run, as edited, though recorded as skipped.
func TestReview1204cEditDuringStartDoesNotRun(t *testing.T) {
	a, id := review1204cApp(t)
	due := time.Now().Add(-time.Second).Round(0)
	a.sched.mu.Lock()
	a.sched.queue = []schedJob{{sc: schedule.Schedule{ID: id, Name: "lab nightly"}, due: due}}
	a.sched.mu.Unlock()

	// The edit's save holds a.mu; the scheduler takes the job and waits.
	a.mu.Lock()
	started := make(chan struct{})
	go func() {
		defer close(started)
		a.schedStartNext(time.Now())
	}()
	time.Sleep(150 * time.Millisecond) // schedStartNext has the job and waits for a.mu
	// What SaveSchedule does under a.mu after its write: the old rule's
	// waiting firing is dropped.
	a.sched.mu.Lock()
	a.sched.queue = nil
	a.sched.mu.Unlock()
	a.mu.Unlock()
	<-started

	a.mu.Lock()
	active := a.runActive
	a.mu.Unlock()
	a.sched.mu.Lock()
	runID := a.sched.runID
	a.sched.mu.Unlock()
	if active || runID != "" {
		a.cancelRun()
		a.waitSchedRuns(5 * time.Second)
		t.Fatalf("the dropped firing started (runActive=%v runID=%q)", active, runID)
	}
	for _, e := range a.readSchedLog(0) {
		if e.ScheduleID == id && e.Kind != "skipped" {
			t.Errorf("a line for the dropped firing: %+v", e)
		}
	}
}

// 1: startScheduled refuses a job no longer in the queue, even when its
// schedule is still there and enabled (edited); one in the queue still
// gets past that check.
func TestReview1204cStartNeedsQueuedJob(t *testing.T) {
	a, id := review1204cApp(t)
	job := schedJob{sc: schedule.Schedule{ID: id}, due: time.Now().Round(0)}
	if err := a.startScheduled(job); !errors.Is(err, errSchedGone) {
		t.Fatalf("not queued: got %v, want errSchedGone", err)
	}
	a.mu.Lock()
	a.runActive = true // another batch: a queued job waits its turn
	a.mu.Unlock()
	a.sched.mu.Lock()
	a.sched.queue = []schedJob{job}
	a.sched.mu.Unlock()
	if err := a.startScheduled(job); !errors.Is(err, errBatchBusy) {
		t.Errorf("queued: got %v, want errBatchBusy", err)
	}
	// A 今すぐ実行 of the same schedule is another job.
	if err := a.startScheduled(schedJob{sc: job.sc, due: job.due, manual: true}); !errors.Is(err, errSchedGone) {
		t.Errorf("manual not queued: got %v", err)
	}
	a.mu.Lock()
	a.runActive = false
	a.mu.Unlock()
}

// 2: a short repeat's devices that only logged in are told the first time,
// when they change, once per schedNoteQuiet and again after a round without
// them — not every round. A schedule that is not a repeat in progress tells
// them every round, as before.
func TestReview1204cLoginOnlyToldOnce(t *testing.T) {
	a := NewApp()
	now := time.Now()
	steps := []struct {
		devs []string
		at   time.Duration
		want bool
	}{
		{[]string{"sw1"}, 0, true},
		{[]string{"sw1"}, 10 * time.Second, false},
		{[]string{"sw1"}, 20 * time.Second, false},
		{[]string{"sw2", "sw1"}, 30 * time.Second, true},
		{[]string{"sw1", "sw2"}, 40 * time.Second, false},
		{[]string{"sw1", "sw2"}, 30*time.Second + schedNoteQuiet, true},
		{nil, 31*time.Second + schedNoteQuiet, false},
		{[]string{"sw1", "sw2"}, 32*time.Second + schedNoteQuiet, true},
	}
	for i, s := range steps {
		if got := a.schedTellLoginOnly("s1", s.devs, true, now.Add(s.at)); got != s.want {
			t.Errorf("step %d (%v): told=%v, want %v", i, s.devs, got, s.want)
		}
	}
	// Another schedule is its own.
	if !a.schedTellLoginOnly("s2", []string{"sw1"}, true, now) {
		t.Error("another schedule's first round not told")
	}
	// Not a repeat in progress (daily, once, a repeat's last round).
	for i := 0; i < 3; i++ {
		if !a.schedTellLoginOnly("s3", []string{"sw1"}, false, now.Add(time.Duration(i)*time.Second)) {
			t.Errorf("non-repeat round %d not told", i)
		}
	}
	a.resetSchedFiles()
	if a.sched.loginTold != nil {
		t.Error("reset kept the told lists")
	}
}

// 3: a host key pinned by a round while the vault is locked survives an exit
// before the unlock: sealed into a file next to the vault (no address in
// the clear), taken in by the next Unlock, saved and the file removed.
func TestReview1204cLockedPinSurvivesExit(t *testing.T) {
	defer func(n int) { pinScryptN = n }(pinScryptN)
	pinScryptN = 1 << 10
	a, _ := review1204cApp(t)
	a.Lock()
	a.mu.Lock()
	ready := a.pinReady
	a.mu.Unlock()
	if ready == nil {
		t.Fatal("locked with an enabled schedule: no key being derived")
	}
	<-ready
	const addr, fp = "192.0.2.21:22", "SHA256:labfingerprint1"
	a.pinHostKey(addr, fp)
	a.savePendingPinsForExit(5 * time.Second) // the exit
	data, err := os.ReadFile(a.pendingPinsPath())
	if err != nil {
		t.Fatalf("no pending pin file: %v", err)
	}
	if strings.Contains(string(data), "192.0.2.21") || strings.Contains(string(data), "labfingerprint1") {
		t.Error("the pending pin file holds the address or key in the clear")
	}

	// The next start: another process, same vault.
	b := NewApp()
	b.vaultPath = a.vaultPath
	if err := b.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	if got := b.pinnedHostKey(addr); got != fp {
		t.Errorf("after the unlock: pin = %q, want %q", got, fp)
	}
	if _, err := os.Stat(b.pendingPinsPath()); !os.IsNotExist(err) {
		t.Errorf("the file was not removed after the save: %v", err)
	}
	inv, err := vault.Load(b.vaultPath, "master")
	if err != nil {
		t.Fatal(err)
	}
	if inv.KnownHostKeys[addr] != fp {
		t.Error("the pin was not saved into the vault")
	}
}

// 3: the file never replaces a pin the vault holds, does not open under
// another password (removed, nothing merged), and goes with a reset.
func TestReview1204cPendingPinFileSafety(t *testing.T) {
	defer func(n int) { pinScryptN = n }(pinScryptN)
	pinScryptN = 1 << 10
	a, _ := review1204cApp(t)
	const addr = "192.0.2.22:22"
	a.mu.Lock()
	a.inv.KnownHostKeys = map[string]string{addr: "SHA256:labvault"}
	a.mu.Unlock()
	if err := a.persist(); err != nil {
		t.Fatal(err)
	}
	write := func(password string, pins map[string]string) {
		t.Helper()
		salt := []byte("0123456789abcdef")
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

	// Sealed under another password: not merged, and removed. The vault
	// opened, so the file can never open with this vault's password: left,
	// it only cost every unlock another scrypt (review 2026-12-04 3rd B;
	// it used to be left as it was).
	write("other", map[string]string{"192.0.2.23:22": "SHA256:labother"})
	a.Lock()
	if err := a.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	if a.pinnedHostKey("192.0.2.23:22") != "" {
		t.Error("a file of another password was merged")
	}
	if _, err := os.Stat(a.pendingPinsPath()); !os.IsNotExist(err) {
		t.Errorf("a file that did not open was kept: %v", err)
	}

	// Under this password: a first sight added, the vault's pin kept.
	write("master", map[string]string{addr: "SHA256:labreplaced", "192.0.2.24:22": "SHA256:labnew"})
	a.Lock()
	if err := a.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	if got := a.pinnedHostKey(addr); got != "SHA256:labvault" {
		t.Errorf("the vault's pin replaced: %q", got)
	}
	if got := a.pinnedHostKey("192.0.2.24:22"); got != "SHA256:labnew" {
		t.Errorf("first sight not added: %q", got)
	}

	// A tampered file does not open.
	write("master", map[string]string{"192.0.2.25:22": "SHA256:labx"})
	data, _ := os.ReadFile(a.pendingPinsPath())
	data[len(data)-1] ^= 1
	if _, err := openPins("master", data); err == nil {
		t.Error("a tampered file opened")
	}

	// Reset: the file goes with the vault.
	if err := a.ResetVault("master"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.pendingPinsPath()); !os.IsNotExist(err) {
		t.Errorf("reset kept the file: %v", err)
	}
}

// 3: with nothing that can pin while locked (no enabled schedule, no batch
// running), the Lock derives no key — as before, no extra work at a lock.
func TestReview1204cLockWithoutSchedulesDerivesNothing(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	a.Lock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pinReady != nil || a.pinKey != nil {
		t.Error("a key was derived with nothing to pin")
	}
}
