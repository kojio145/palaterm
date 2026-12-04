package main

import (
	"testing"

	runpkg "github.com/kojio145/palaterm/internal/runner"
)

// Review 2026-12-04 2nd B (run tab): what an unlock puts back after a row's
// ⚡ or a ↻ is the whole batch with those rows over it, not those rows alone.
func TestKeptRunDoneMerge(t *testing.T) {
	batchReq := RunRequest{Group: "lab", Names: []string{"lab-sw1", "lab-sw2", "lab-sw3"}, Stage: "after", CommandSet: "show-all"}
	batch := &RunDone{
		Results: []runpkg.DeviceResult{
			{Device: "lab-sw1", Success: true, LogPath: `C:\lab\logs\r1\lab-sw1.log`},
			{Device: "lab-sw2", Error: "login failed", LogPath: `C:\lab\logs\r1\lab-sw2.log`},
			{Device: "lab-sw3", Canceled: true, Error: "canceled"},
		},
		RunDir:  `C:\lab\logs\r1`,
		Request: &batchReq,
	}

	// A row's ⚡ on the failed lab-sw2 (and on lab-sw4, not in the batch).
	checkReq := RunRequest{Group: "lab", Names: []string{"lab-sw2", "lab-sw4"}, DryRun: true, Merge: true}
	check := RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Success: true}, {Device: "lab-sw4", Error: "timeout"}}, DryRun: true, Request: &checkReq}
	got := keptRunDone(batch, check, checkReq)
	if len(got.Results) != 4 || got.DryRun || got.RunDir != batch.RunDir || got.Request == nil || got.Request.CommandSet != "show-all" || len(got.Request.Names) != 3 {
		t.Fatalf("after ⚡: %+v / %+v", got, got.Request)
	}
	if !got.Results[1].Success || got.Results[0].LogPath == "" || got.Results[3].Device != "lab-sw4" {
		t.Errorf("results after ⚡: %+v", got.Results)
	}
	if m := got.Marks["lab-sw2"]; !m.Dry || !m.RealPending || m.KeptLog != `C:\lab\logs\r1\lab-sw2.log` {
		t.Errorf("lab-sw2 mark: %+v", m)
	}
	if m := got.Marks["lab-sw4"]; !m.Dry || m.RealPending {
		t.Errorf("lab-sw4 mark: %+v", m)
	}
	if _, ok := got.Marks["lab-sw1"]; ok {
		t.Error("an untouched row got a mark")
	}
	// The batch the page holds was not changed.
	if batch.Results[1].Success || batch.Marks != nil {
		t.Error("the previous results were changed in place")
	}

	// A second ⚡ of lab-sw2 keeps what it still owes.
	again := keptRunDone(got, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Error: "timeout"}}, DryRun: true}, checkReq)
	if m := again.Marks["lab-sw2"]; !m.Dry || !m.RealPending || m.KeptLog != `C:\lab\logs\r1\lab-sw2.log` {
		t.Errorf("lab-sw2 mark after a 2nd ⚡: %+v", m)
	}

	// ↻: lab-sw2 and lab-sw3 re-run for real into the same folder.
	retryReq := RunRequest{Group: "lab", Names: []string{"lab-sw2", "lab-sw3"}, Stage: "after", CommandSet: "show-all", RetryDir: `C:\lab\logs\r1`, Merge: true}
	retry := RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Success: true, LogPath: `C:\lab\logs\r1\lab-sw2.log`}, {Device: "lab-sw3", Error: "timeout"}}, RunDir: `C:\lab\logs\r1`}
	after := keptRunDone(again, retry, retryReq)
	if len(after.Results) != 4 || !after.Results[0].Success || !after.Results[1].Success || after.Results[2].Canceled || after.Results[2].Error != "timeout" {
		t.Errorf("after ↻: %+v", after.Results)
	}
	if _, ok := after.Marks["lab-sw2"]; ok {
		t.Error("a real re-run kept the ⚡ mark")
	}
	if after.Request.RetryDir != "" || after.Request.Merge || len(after.Request.Names) != 3 {
		t.Errorf("request after ↻: %+v", after.Request)
	}
	// A ↻ that fell back to a new folder: 📂 opens that one.
	fb := keptRunDone(batch, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Success: true}}, RunDir: `C:\lab\logs\r2`}, retryReq)
	if fb.RunDir != `C:\lab\logs\r2` {
		t.Errorf("fallback folder: %q", fb.RunDir)
	}
}

func TestKeptRunDoneReplace(t *testing.T) {
	batchReq := RunRequest{Group: "lab", Names: []string{"lab-sw1"}}
	batch := &RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw1", Error: "x"}}, Request: &batchReq}
	// A new batch (no Merge) replaces.
	nReq := RunRequest{Group: "lab", Names: []string{"lab-sw2"}}
	if got := keptRunDone(batch, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw2", Success: true}}, Request: &nReq}, nReq); len(got.Results) != 1 || got.Results[0].Device != "lab-sw2" {
		t.Errorf("new batch: %+v", got.Results)
	}
	// Another group's ⚡ never lands on this group's results.
	oReq := RunRequest{Group: "lab2", Names: []string{"lab-sw1"}, DryRun: true, Merge: true}
	got := keptRunDone(batch, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw1", Success: true}}, DryRun: true, Request: &oReq}, oReq)
	if len(got.Results) != 1 || !got.Results[0].Success || got.Request.Group != "lab2" || got.Request.Merge {
		t.Errorf("other group: %+v / %+v", got.Results, got.Request)
	}
	// Ungrouped is its own group.
	uReq := RunRequest{Ungrouped: true, Merge: true, DryRun: true}
	if got := keptRunDone(&RunDone{Results: batch.Results, Request: &RunRequest{}}, RunDone{DryRun: true}, uReq); len(got.Results) != 0 {
		t.Errorf("ungrouped: %+v", got.Results)
	}
	// Nothing kept before (結果をクリア): the ⚡ alone.
	if got := keptRunDone(nil, RunDone{Results: []runpkg.DeviceResult{{Device: "lab-sw1"}}, DryRun: true, Request: &oReq}, oReq); len(got.Results) != 1 || !got.DryRun {
		t.Errorf("no previous: %+v", got)
	}
}
