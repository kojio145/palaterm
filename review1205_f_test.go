package main

import (
	"encoding/json"
	"testing"

	"github.com/kojio145/palaterm/internal/model"
	runpkg "github.com/kojio145/palaterm/internal/runner"
)

// Review 2026-12-05 (run tab): a ▶ over rows that stayed on the table
// (状態: エラー, a box off, ▶ with another set and stage) is kept with those
// rows under it, each failed one with the batch it failed in — so ↻ after
// an unlock repeats that batch for the row, not the new one.
func TestKeptRunDoneKeepsEarlierBatchRows(t *testing.T) {
	req1 := RunRequest{Group: "lab-a", Names: []string{"lab-sw1", "lab-sw2", "lab-sw3", "lab-sw4"}, Stage: "before", CommandSet: "show-set"}
	batch1 := &RunDone{
		Results: []runpkg.DeviceResult{
			{Device: "lab-sw1", Success: true, LogPath: `C:\lab\logs\r1\lab-sw1.log`},
			{Device: "lab-sw2", Error: "login failed", LogPath: `C:\lab\logs\r1\lab-sw2.log`},
			{Device: "lab-sw3", Error: "login failed"},
			{Device: "lab-sw4", Canceled: true, Error: "canceled"},
		},
		RunDir:  `C:\lab\logs\r1`,
		Request: &req1,
	}

	// ▶ for lab-sw2 alone, with another set and stage; it fails again.
	req2 := RunRequest{Group: "lab-a", Names: []string{"lab-sw2"}, Stage: "after", CommandSet: "change-set", Keep: true}
	done2 := RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Error: "timeout"}}, RunDir: `C:\lab\logs\r2`, Request: &req2}
	kept := keptRunDone(batch1, done2, req2)
	if len(kept.Results) != 4 || kept.RunDir != `C:\lab\logs\r2` || kept.DryRun || kept.Request == nil ||
		kept.Request.CommandSet != "change-set" || kept.Request.Stage != "after" || kept.Request.Keep || kept.Request.Merge {
		t.Fatalf("after the narrowed ▶: %+v / %+v", kept, kept.Request)
	}
	byName := func(d *RunDone) map[string]runpkg.DeviceResult {
		m := map[string]runpkg.DeviceResult{}
		for _, r := range d.Results {
			if _, dup := m[r.Device]; dup {
				t.Errorf("%s is in the results twice", r.Device)
			}
			m[r.Device] = r
		}
		return m
	}
	rows := byName(kept)
	if !rows["lab-sw1"].Success || rows["lab-sw2"].Error != "timeout" || rows["lab-sw3"].Error != "login failed" || !rows["lab-sw4"].Canceled {
		t.Errorf("rows after the narrowed ▶: %+v", kept.Results)
	}
	for _, n := range []string{"lab-sw3", "lab-sw4"} {
		m := kept.Marks[n]
		if m.Req == nil || m.Req.CommandSet != "show-set" || m.Req.Stage != "before" || m.Dir != `C:\lab\logs\r1` || m.Seq != 1 || m.Dry || m.RealPending {
			t.Errorf("%s: not a row of batch 1: %+v / %+v", n, m, m.Req)
		}
	}
	if _, ok := kept.Marks["lab-sw1"]; ok {
		t.Error("a finished row got a mark")
	}
	if _, ok := kept.Marks["lab-sw2"]; ok {
		t.Error("the new batch's own row got a mark")
	}
	if batch1.Marks != nil || len(batch1.Results) != 4 || batch1.Request.CommandSet != "show-set" {
		t.Error("the previous results were changed in place")
	}
	// The page reads the marks as JSON (applyRunDone).
	raw, _ := json.Marshal(kept.Marks["lab-sw3"])
	var js map[string]any
	_ = json.Unmarshal(raw, &js)
	if r, _ := js["req"].(map[string]any); r == nil || r["commandSet"] != "show-set" || js["dir"] != `C:\lab\logs\r1` || js["seq"] != float64(1) {
		t.Errorf("mark as JSON: %s", raw)
	}

	// ↻ of the new batch's row: the earlier rows stay as they are.
	retry2 := RunRequest{Group: "lab-a", Names: []string{"lab-sw2"}, Stage: "after", CommandSet: "change-set", RetryDir: `C:\lab\logs\r2`, Merge: true}
	afterRetry2 := keptRunDone(kept, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Success: true}}, RunDir: `C:\lab\logs\r2`}, retry2)
	if afterRetry2.RunDir != `C:\lab\logs\r2` || afterRetry2.Request.CommandSet != "change-set" || !byName(afterRetry2)["lab-sw2"].Success {
		t.Errorf("after ↻ of the new batch: %+v", afterRetry2)
	}
	if m := afterRetry2.Marks["lab-sw3"]; m.Req == nil || m.Req.CommandSet != "show-set" || m.Seq != 1 {
		t.Errorf("lab-sw3 after ↻ of the new batch: %+v", m)
	}

	// A row's ⚡ of lab-sw3 (it passes): still a row of batch 1, commands owed.
	checkReq := RunRequest{Group: "lab-a", Names: []string{"lab-sw3"}, DryRun: true, Merge: true}
	afterCheck := keptRunDone(afterRetry2, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw3", Success: true}}, DryRun: true}, checkReq)
	if m := afterCheck.Marks["lab-sw3"]; !m.Dry || !m.RealPending || m.Req == nil || m.Req.CommandSet != "show-set" || m.Dir != `C:\lab\logs\r1` || m.Seq != 1 {
		t.Errorf("lab-sw3 after its ⚡: %+v", m)
	}

	// ↻ of batch 1's rows (lab-sw3 passes, lab-sw4 fails again), into a new
	// folder (the old one could not be appended to): the kept batch's
	// folder and request stay, lab-sw4 stays a row of batch 1 — in the
	// folder its next ↻ appends to.
	retry1 := RunRequest{Group: "lab-a", Names: []string{"lab-sw3", "lab-sw4"}, Stage: "before", CommandSet: "show-set", RetryDir: `C:\lab\logs\r1`, Merge: true}
	afterRetry1 := keptRunDone(afterCheck, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw3", Success: true}, {Device: "lab-sw4", Error: "timeout"}}, RunDir: `C:\lab\logs\r3`}, retry1)
	if afterRetry1.RunDir != `C:\lab\logs\r2` || afterRetry1.Request.CommandSet != "change-set" || afterRetry1.Request.Stage != "after" {
		t.Errorf("the kept batch after ↻ of batch 1's rows: dir %q, %+v", afterRetry1.RunDir, afterRetry1.Request)
	}
	if _, ok := afterRetry1.Marks["lab-sw3"]; ok {
		t.Errorf("lab-sw3 passed for real and kept a mark: %+v", afterRetry1.Marks["lab-sw3"])
	}
	if m := afterRetry1.Marks["lab-sw4"]; m.Req == nil || m.Req.CommandSet != "show-set" || m.Req.Stage != "before" || m.Dir != `C:\lab\logs\r3` || m.Seq != 1 || m.Dry || m.RealPending {
		t.Errorf("lab-sw4 after failing batch 1's ↻: %+v", m)
	}
	if r := byName(afterRetry1); !r["lab-sw3"].Success || r["lab-sw4"].Error != "timeout" || len(r) != 4 {
		t.Errorf("rows after ↻ of batch 1's rows: %+v", afterRetry1.Results)
	}

	// A third ▶ over the table (lab-sw2 failed in batch 2 and is left out):
	// lab-sw2 becomes a row of batch 2, numbered after batch 1's.
	failed2 := keptRunDone(batch1, done2, req2) // lab-sw2 failed in batch 2
	req3 := RunRequest{Group: "lab-a", Names: []string{"lab-sw3"}, Stage: "during", CommandSet: "other-set", Keep: true}
	third := keptRunDone(failed2, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw3", Success: true}}, RunDir: `C:\lab\logs\r4`, Request: &req3}, req3)
	if m := third.Marks["lab-sw2"]; m.Req == nil || m.Req.CommandSet != "change-set" || m.Dir != `C:\lab\logs\r2` || m.Seq != 2 {
		t.Errorf("lab-sw2 after a third ▶: %+v", m)
	}
	if m := third.Marks["lab-sw4"]; m.Req == nil || m.Req.CommandSet != "show-set" || m.Seq != 1 {
		t.Errorf("lab-sw4 after a third ▶: %+v", m)
	}
	if _, ok := third.Marks["lab-sw3"]; ok || third.Request.CommandSet != "other-set" || len(third.Results) != 4 {
		t.Errorf("after a third ▶: %+v", third)
	}
}

// What a ▶ over staying rows does not carry over (review 2026-12-05).
func TestKeptRunDoneKeepEdges(t *testing.T) {
	req1 := RunRequest{Group: "lab-a", Names: []string{"lab-sw1", "lab-sw2"}, CommandSet: "show-set"}
	batch1 := &RunDone{
		Results: []runpkg.DeviceResult{{Device: "lab-sw1", Error: "login failed"}, {Device: "lab-sw2", Error: "login failed"}},
		RunDir:  `C:\lab\logs\r1`, Request: &req1,
		// lab-sw1: failed, then passed its ⚡ (commands owed until a new batch).
		Marks: map[string]RunRowMark{"lab-sw1": {Dry: true, RealPending: true, KeptLog: `C:\lab\logs\r1\lab-sw1.log`}},
	}
	req2 := RunRequest{Group: "lab-a", Names: []string{"lab-sw2"}, CommandSet: "change-set", Keep: true}
	done2 := RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Success: true}}, RunDir: `C:\lab\logs\r2`, Request: &req2}

	// A row a ⚡ left owes the new batch nothing: its ⚡ result stays.
	got := keptRunDone(batch1, done2, req2)
	if m := got.Marks["lab-sw1"]; !m.Dry || m.RealPending || m.Req != nil || m.KeptLog == "" {
		t.Errorf("the ⚡ row under a new batch: %+v", m)
	}

	// Another group's batch, or one that stopped on an error: the batch alone.
	other := req2
	other.Group = "lab-b"
	if got := keptRunDone(batch1, RunDone{Results: done2.Results, RunDir: done2.RunDir, Request: &other}, other); len(got.Results) != 1 || got.Marks != nil {
		t.Errorf("another group's ▶ kept the rows: %+v", got)
	}
	broken := *batch1
	broken.Error = "internal"
	if got := keptRunDone(&broken, done2, req2); len(got.Results) != 1 || got.Marks != nil {
		t.Errorf("a ▶ over a batch that stopped on an error kept its rows: %+v", got)
	}

	// A check batch's rows under a real ▶: ⚡ rows (↻ checks them).
	dryReq := RunRequest{Group: "lab-a", Names: []string{"lab-sw1", "lab-sw2"}, DryRun: true}
	dryBatch := &RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw1", Error: "timeout"}, {Device: "lab-sw2", Error: "timeout"}}, DryRun: true, Request: &dryReq}
	got = keptRunDone(dryBatch, done2, req2)
	if m := got.Marks["lab-sw1"]; !m.Dry || m.RealPending || m.Req != nil || len(got.Results) != 2 || got.DryRun {
		t.Errorf("a check batch's row under a real ▶: %+v / %+v", m, got)
	}

	// A check (not a row's ⚡: no Merge) over a real batch: the check alone, as before.
	dryKeep := RunRequest{Group: "lab-a", Names: []string{"lab-sw2"}, DryRun: true, Keep: true}
	got = keptRunDone(batch1, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Success: true}}, DryRun: true, Request: &dryKeep}, dryKeep)
	if len(got.Results) != 1 || got.Marks != nil || !got.DryRun {
		t.Errorf("a check batch over a real one: %+v", got)
	}

	// A check batch over a check batch's staying rows: one check table.
	got = keptRunDone(dryBatch, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Success: true}}, DryRun: true, Request: &dryKeep}, dryKeep)
	if len(got.Results) != 2 || got.Marks != nil || !got.DryRun || got.Request.Keep {
		t.Errorf("a check batch over a check batch: %+v", got)
	}

	// A name the new batch has twice (review 2026-12-04 3rd B): no panic,
	// and the row once under it.
	twice := RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw9", Success: true}, {Device: "lab-sw9", Success: true}}, RunDir: `C:\lab\logs\r2`, Request: &req2}
	if got := keptRunDone(batch1, twice, req2); len(got.Results) != 4 {
		t.Errorf("a doubled name: %+v", got.Results)
	}
}

// RunRequest.keep reaches the backend from the page's JSON.
func TestRunRequestKeepJSON(t *testing.T) {
	var req RunRequest
	if err := json.Unmarshal([]byte(`{"group":"lab-a","names":["lab-sw2"],"keep":true}`), &req); err != nil || !req.Keep || req.Merge {
		t.Fatalf("keep: %+v, %v", req, err)
	}
}

// Review 2026-12-05 (run tab): each kept row knows the device it ran on
// (RunDone.IDs), and a ⚡ or ↻ of a name that is another device now takes
// nothing over from the row that device's name had.
func TestKeptRunDoneRowIDs(t *testing.T) {
	req1 := RunRequest{Group: "lab-a", Names: []string{"lab-sw1", "lab-sw2", "lab-sw3"}, CommandSet: "change-set"}
	batch := &RunDone{
		Results: []runpkg.DeviceResult{
			{Device: "lab-sw1", Success: true},
			{Device: "lab-sw2", Error: "login failed", LogPath: `C:\lab\logs\r1\lab-sw2.log`},
			{Device: "lab-sw3", Error: "login failed"},
		},
		RunDir: `C:\lab\logs\r1`, Request: &req1,
		IDs: map[string]string{"lab-sw1": "id-a1", "lab-sw2": "id-a2", "lab-sw3": "id-a3"},
	}

	// lab-sw2 was renamed and another device (id-b2) has the name now: its
	// ⚡ fails. It owes nothing of the batch and has no log of it.
	checkReq := RunRequest{Group: "lab-a", Names: []string{"lab-sw2", "lab-sw3"}, DryRun: true, Merge: true}
	check := RunDone{
		Results: []runpkg.DeviceResult{{Device: "lab-sw2", Error: "timeout"}, {Device: "lab-sw3", Error: "timeout"}},
		DryRun:  true, Request: &checkReq,
		IDs: map[string]string{"lab-sw2": "id-b2", "lab-sw3": "id-a3"},
	}
	got := keptRunDone(batch, check, checkReq)
	if m := got.Marks["lab-sw2"]; !m.Dry || m.RealPending || m.KeptLog != "" || m.Req != nil {
		t.Errorf("another device under the row's name took the row's marks: %+v", m)
	}
	if m := got.Marks["lab-sw3"]; !m.Dry || !m.RealPending {
		t.Errorf("the same device's ⚡: %+v", m)
	}
	if got.IDs["lab-sw1"] != "id-a1" || got.IDs["lab-sw2"] != "id-b2" || got.IDs["lab-sw3"] != "id-a3" || len(got.Results) != 3 {
		t.Errorf("IDs after the ⚡: %+v / %+v", got.IDs, got.Results)
	}
	if batch.IDs["lab-sw2"] != "id-a2" {
		t.Error("the previous IDs were changed in place")
	}

	// A ▶ over the staying rows: they keep their devices, the new rows take theirs.
	req2 := RunRequest{Group: "lab-a", Names: []string{"lab-sw3"}, CommandSet: "show-set", Keep: true}
	done2 := RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw3", Success: true}}, RunDir: `C:\lab\logs\r2`, Request: &req2, IDs: map[string]string{"lab-sw3": "id-c3"}}
	over := keptRunDone(batch, done2, req2)
	if over.IDs["lab-sw1"] != "id-a1" || over.IDs["lab-sw2"] != "id-a2" || over.IDs["lab-sw3"] != "id-c3" || len(over.IDs) != 3 {
		t.Errorf("IDs after a ▶ over staying rows: %+v", over.IDs)
	}
	if m := over.Marks["lab-sw2"]; m.Req == nil || m.Req.CommandSet != "change-set" {
		t.Errorf("lab-sw2 under the new batch: %+v", m)
	}

	// A batch that knows no IDs (a device without one): the row is matched by name, as before.
	plain := keptRunDone(batch, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Success: true}}, DryRun: true, Request: &checkReq}, checkReq)
	if m := plain.Marks["lab-sw2"]; !m.Dry || !m.RealPending || m.KeptLog == "" {
		t.Errorf("a ⚡ without IDs: %+v", m)
	}
	if _, ok := plain.IDs["lab-sw2"]; ok {
		t.Errorf("a row run without an ID kept the old one: %+v", plain.IDs)
	}

	// The snapshot's names to IDs.
	ids := runRowIDs(&model.Inventory{Devices: []model.Device{{ID: "id-a1", Name: "lab-sw1"}, {Name: "lab-sw9"}}})
	if len(ids) != 1 || ids["lab-sw1"] != "id-a1" {
		t.Errorf("runRowIDs: %+v", ids)
	}
	if runRowIDs(&model.Inventory{}) != nil {
		t.Error("runRowIDs of no devices is not nil")
	}
}

// Review 2026-12-05 (run tab): a ↻ that repeats another request than the
// kept batch's, for rows the kept copy has no mark of (a batch that stopped
// on an internal error keeps nothing of the table): a row that fails again
// is kept as a row of the request it ran with, not of the kept batch.
func TestKeptRunDoneUnmarkedEarlierRerun(t *testing.T) {
	req3 := RunRequest{Group: "lab-a", Names: []string{"lab-sw3"}, Stage: "before", CommandSet: "show-set"}
	kept := &RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw3", Success: true}}, RunDir: `C:\lab\logs\r3`, Request: &req3}
	// ↻ of lab-sw2 and lab-sw4 with the batch they failed in (no set, no stage).
	retry := RunRequest{Group: "lab-a", Names: []string{"lab-sw2", "lab-sw4"}, RetryDir: `C:\lab\logs\r1`, Merge: true}
	got := keptRunDone(kept, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Canceled: true, Error: "canceled"}, {Device: "lab-sw4", Success: true}}, RunDir: `C:\lab\logs\r1`}, retry)
	if got.Request.CommandSet != "show-set" || got.Request.Stage != "before" || got.RunDir != `C:\lab\logs\r3` || len(got.Results) != 3 {
		t.Fatalf("the kept batch: %+v / %+v", got, got.Request)
	}
	m := got.Marks["lab-sw2"]
	if m.Req == nil || m.Req.CommandSet != "" || m.Req.Stage != "" || m.Req.Merge || m.Req.RetryDir != "" || m.Dir != `C:\lab\logs\r1` || m.Seq != 1 || m.Dry || m.RealPending {
		t.Errorf("lab-sw2 is not a row of the request it ran with: %+v / %+v", m, m.Req)
	}
	if _, ok := got.Marks["lab-sw4"]; ok {
		t.Error("a row that passed got a mark")
	}
	// Its next ↻ (the same request) is a ↻ of that earlier batch.
	again := keptRunDone(got, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Error: "timeout"}}, RunDir: `C:\lab\logs\r1`}, retry)
	if m := again.Marks["lab-sw2"]; m.Req == nil || m.Req.CommandSet != "" || m.Seq != 1 || again.RunDir != `C:\lab\logs\r3` {
		t.Errorf("after the next ↻: %+v, dir %q", m, again.RunDir)
	}
	// The kept batch's own ↻ is not one of those.
	own := RunRequest{Group: "lab-a", Names: []string{"lab-sw3"}, Stage: "before", CommandSet: "show-set", Merge: true}
	if got := keptRunDone(kept, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw3", Error: "timeout"}}, RunDir: `C:\lab\logs\r3`}, own); got.Marks != nil {
		t.Errorf("the kept batch's own ↻ left marks: %+v", got.Marks)
	}
	if !sameBatch(RunRequest{AdHoc: []model.Command{{Text: "show lab"}}}, RunRequest{AdHoc: []model.Command{{Text: "show lab"}}, Names: []string{"lab-sw1"}, Merge: true}) ||
		sameBatch(RunRequest{AdHoc: []model.Command{{Text: "show lab"}}}, RunRequest{AdHoc: []model.Command{{Text: "show lab2"}}}) ||
		sameBatch(RunRequest{Stage: "before"}, RunRequest{Stage: "after"}) || sameBatch(RunRequest{}, RunRequest{Direct: true}) {
		t.Error("sameBatch")
	}
}
