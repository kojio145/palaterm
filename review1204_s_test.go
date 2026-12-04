package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/kojio145/palaterm/internal/model"
	runpkg "github.com/kojio145/palaterm/internal/runner"
	"github.com/kojio145/palaterm/internal/schedule"
	"github.com/kojio145/palaterm/internal/session"
)

func review1204Key(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func review1204Inv() *model.Inventory {
	return &model.Inventory{
		DeviceGroups: []model.DeviceGroup{{Name: "lab", Username: "ops", Password: "labpw"}},
		Devices: []model.Device{
			{ID: "d1", Name: "sw1", Group: "lab", Host: "192.0.2.21", Conn: model.ConnSSH, UseGroupCreds: true, Enabled: true, CommandSet: "show"},
		},
		CommandSets: []model.CommandSet{{Name: "show", Commands: []model.Command{{Text: "show clock"}}}},
		Schedules: []schedule.Schedule{{ID: "s1", Name: "lab nightly", Enabled: true, Group: "lab",
			Slots: []schedule.Slot{{Kind: schedule.KindDaily, Time: "03:00:00"}}}},
	}
}

// A-4: a device first reached by a 予約 round while the vault is locked is
// pinned for the next locked round: a different key then stops the login
// (it used to look new to every locked round).
func TestReview1204A4LockedPinCarriesToNextRound(t *testing.T) {
	a := NewApp()
	a.schedInv = schedCopy(review1204Inv())
	a.inv = nil // locked
	req := schedRequest(a.schedInv.Schedules[0])
	addr := "192.0.2.21:22"

	round := func() ssh.HostKeyCallback {
		a.mu.Lock()
		snap, err := snapshotOf(a.schedInv, req)
		if err != nil {
			a.mu.Unlock()
			t.Fatal(err)
		}
		if a.inv == nil {
			schedAddPendingPins(snap, a.pendingPins)
		}
		a.mu.Unlock()
		// As execBatch checks a batch's keys.
		return session.VerifyHostKey(&runHostKeys{mem: newMemHostKeys(snap.KnownHostKeys), app: a})
	}
	k1, k2 := review1204Key(t), review1204Key(t)
	if err := round()(addr, nil, k1); err != nil {
		t.Fatalf("first sight refused: %v", err)
	}
	if a.pendingPins[addr] == "" {
		t.Fatal("the first round's key was not kept for the unlock")
	}
	var mm *session.HostKeyMismatchError
	if err := round()(addr, nil, k2); !errors.As(err, &mm) {
		t.Errorf("a different key in the next locked round: err = %v, want a host key mismatch", err)
	}
	if err := round()(addr, nil, k1); err != nil {
		t.Errorf("the same key refused: %v", err)
	}
}

// A-4: a key the vault (its locked copy) already holds stays the one
// checked; pendingPins only adds what the snapshot has no key for.
func TestReview1204A4PendingPinsDoNotReplace(t *testing.T) {
	snap := &model.Inventory{KnownHostKeys: map[string]string{"192.0.2.21:22": "vault"}}
	schedAddPendingPins(snap, map[string]string{"192.0.2.21:22": "pending", "192.0.2.22:22": "new"})
	if snap.KnownHostKeys["192.0.2.21:22"] != "vault" || snap.KnownHostKeys["192.0.2.22:22"] != "new" {
		t.Errorf("keys = %v", snap.KnownHostKeys)
	}
	empty := &model.Inventory{}
	schedAddPendingPins(empty, map[string]string{"192.0.2.23:22": "x"})
	if empty.KnownHostKeys["192.0.2.23:22"] != "x" {
		t.Errorf("nil map: %v", empty.KnownHostKeys)
	}
}

// A-5: a device of a round that logged in and sent nothing — its set gone,
// or none assigned — is noted; the others are not.
func TestReview1204A5LoginOnly(t *testing.T) {
	withSet := &model.Device{Name: "sw1", CommandSet: "show"}
	noSet := &model.Device{Name: "sw2"}
	gone := runpkg.DeviceResult{Device: "sw1", Success: true, Warnings: []string{"コマンドセット「show」が見つからないためログインのみ"}}
	if got := schedLoginOnly(gone, withSet); !strings.Contains(got, "ログインのみ") {
		t.Errorf("set gone: %q", got)
	}
	// No set assigned: a login-only round as before, no mark (no regression).
	if got := schedLoginOnly(runpkg.DeviceResult{Device: "sw2", Success: true}, noSet); got != "" {
		t.Errorf("no set: %q", got)
	}
	refused := runpkg.DeviceResult{Device: "sw1", Success: true, Warnings: []string{"show foo → % Invalid input"}}
	if got := schedLoginOnly(refused, withSet); got != "" {
		t.Errorf("a refused command is not a login only: %q", got)
	}
	if got := schedLoginOnly(runpkg.DeviceResult{Device: "sw2", Error: "timeout"}, noSet); got != "" {
		t.Errorf("a failure is a failure: %q", got)
	}
	if got := schedLoginOnly(runpkg.DeviceResult{Device: "sw1", Success: true}, withSet); got != "" {
		t.Errorf("ran its set: %q", got)
	}
}

// A-5: the newest round having devices that only logged in marks the
// schedule in the list.
func TestReview1204A5LastProblem(t *testing.T) {
	log := []SchedLogEntry{
		{ScheduleID: "s1", Kind: "run", OK: 1, LoginOnly: []string{"sw1"}},
		{ScheduleID: "s2", Kind: "run", OK: 1},
	}
	m := schedLastProblems(log)
	if m["s1"] == nil || len(m["s1"].LoginOnly) != 1 {
		t.Errorf("login only not marked: %v", m["s1"])
	}
	if m["s2"] != nil {
		t.Errorf("a clean round marked: %v", m["s2"])
	}
}

// B: a firing of a schedule waiting its turn when the schedule is edited
// is dropped and recorded as skipped; 今すぐ実行 and other schedules' stay.
func TestReview1204EditDropsQueuedFiring(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.inv.DeviceGroups = append(a.inv.DeviceGroups, model.DeviceGroup{Name: "lab"})
	a.inv.Devices = append(a.inv.Devices, model.Device{ID: "dsw1", Name: "sw1", Group: "lab", Host: "192.0.2.1", Conn: model.ConnSSH, OSType: "cisco-ios", Username: "ops", Enabled: true})
	a.mu.Unlock()
	sc := schedule.Schedule{Name: "lab nightly", Enabled: true, Group: "lab", Slots: []schedule.Slot{{Kind: schedule.KindDaily, Time: "03:00:00"}}}
	id, err := a.SaveSchedule(sc)
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().Add(-time.Minute).Round(0)
	a.sched.mu.Lock()
	a.sched.queue = []schedJob{
		{sc: schedule.Schedule{ID: id, Name: "lab nightly"}, due: due},
		{sc: schedule.Schedule{ID: id, Name: "lab nightly"}, due: due, manual: true},
		{sc: schedule.Schedule{ID: "other"}, due: due},
	}
	a.sched.mu.Unlock()
	sc.ID, sc.Slots = id, []schedule.Slot{{Kind: schedule.KindDaily, Time: "04:00:00"}}
	if _, err := a.SaveSchedule(sc); err != nil {
		t.Fatal(err)
	}
	a.sched.mu.Lock()
	q := append([]schedJob(nil), a.sched.queue...)
	a.sched.mu.Unlock()
	if len(q) != 2 || !q[0].manual || q[0].sc.ID != id || q[1].sc.ID != "other" {
		t.Errorf("queue after the edit = %+v", q)
	}
	found := false
	for _, e := range a.readSchedLog(0) {
		if e.ScheduleID == id && e.Kind == "skipped" && e.Message == schedEditedSkipMsg && e.Due == due.Format(time.RFC3339) {
			found = true
		}
	}
	if !found {
		t.Error("the dropped firing was not recorded")
	}
	a.resetSchedFiles()
}

// B: a round started while the vault is locked keeps the folder records of
// the schedules the locked copy does not hold (stopped ones); unlocked,
// deleted schedules' records are still dropped.
func TestReview1204LockedRunKeepsDirRecords(t *testing.T) {
	a := NewApp()
	root := t.TempDir()
	s := model.Settings{LogDir: root}
	stopped := filepath.Join(root, "stopped-dir")
	if err := os.MkdirAll(stopped, 0o755); err != nil {
		t.Fatal(err)
	}
	recs := map[string]schedDirRec{"stopped": {Dir: stopped, Group: "lab"}}
	if err := writeJSONAtomic(schedDirsPath(), recs); err != nil {
		t.Fatal(err)
	}
	defer a.resetSchedFiles()
	a.schedRunDir(schedule.Schedule{ID: "on", Group: "lab"}, s, nil) // locked: ids not known
	got := map[string]schedDirRec{}
	readJSONFile(schedDirsPath(), &got)
	if _, ok := got["stopped"]; !ok {
		t.Errorf("a stopped schedule's folder record was dropped while locked: %v", got)
	}
	a.schedRunDir(schedule.Schedule{ID: "on2", Group: "lab"}, s, []string{"on", "on2"}) // unlocked: "stopped" was deleted
	got = map[string]schedDirRec{}
	readJSONFile(schedDirsPath(), &got)
	if _, ok := got["stopped"]; ok {
		t.Errorf("a deleted schedule's record kept: %v", got)
	}
}

// B: put to sleep less than schedWakeLead before a firing, the PC is woken
// for the firing itself (a wake-up time in the past never wakes it).
func TestReview1204WakeAtNotInPast(t *testing.T) {
	now := time.Date(2026, 12, 4, 2, 59, 0, 0, time.UTC)
	next := time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC) // 60 s ahead
	if got := schedWakeAt(next, now); !got.Equal(next) {
		t.Errorf("60 s before: wake at %v, want the firing %v", got, next)
	}
	far := next.Add(time.Hour)
	if got := schedWakeAt(far, now); !got.Equal(far.Add(-schedWakeLead)) {
		t.Errorf("an hour before: wake at %v", got)
	}
	if got := schedWakeAt(time.Time{}, now); !got.IsZero() {
		t.Errorf("nothing scheduled: %v", got)
	}
}

// B: a last look carrying another zone's offset (written before a time zone
// change) does not move the first daily firing after it to the old zone's
// clock.
func TestReview1204PlanInNowZone(t *testing.T) {
	a := NewApp()
	old := time.FixedZone("OLD", 9*3600)
	now := time.Date(2026, 12, 4, 3, 0, 30, 0, time.UTC)
	from := time.Date(2026, 12, 4, 2, 59, 0, 0, time.UTC).In(old)
	a.sched.checked = map[string]time.Time{"s1": from}
	list := []schedule.Schedule{{ID: "s1", Name: "lab nightly", Enabled: true, Group: "lab",
		Slots: []schedule.Slot{{Kind: schedule.KindDaily, Time: "03:00:00"}}}}
	a.schedPlan(now, list, true)
	want := time.Date(2026, 12, 4, 3, 0, 0, 0, time.UTC)
	if len(a.sched.queue) != 1 || !a.sched.queue[0].due.Equal(want) {
		t.Errorf("queue = %+v, want the 03:00 firing of now's zone", a.sched.queue)
	}
}
