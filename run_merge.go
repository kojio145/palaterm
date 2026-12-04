package main

import runpkg "github.com/kojio145/palaterm/internal/runner"

// RunRowMark is what the run tab knew of a row beyond its result, kept with
// the last results so an unlock (or a language switch) draws the row as it
// was (review 2026-12-04 2nd B):
//   - Dry: the row's result came from a ⚡ (a check) while the batch was a
//     real one — ↻ checks it again instead of running commands on it.
//   - RealPending: a row of the real batch that failed (or was cut off) and
//     was then checked by ⚡ — ↻ still owes it the batch's commands.
//   - KeptLog: the row's log from before the check (a check writes none).
type RunRowMark struct {
	Dry         bool   `json:"dry,omitempty"`
	RealPending bool   `json:"realPending,omitempty"`
	KeptLog     string `json:"keptLog,omitempty"`
}

// keptRunDone is what GetRunStatus keeps of a batch that just ended (done,
// with its Request set): the batch itself — or, for a row's ⚡ or a ↻ of
// the unfinished rows (RunRequest.Merge) over the last batch of the same
// group, that batch with these rows' results over it. Locking after a ⚡
// used to bring back only the ⚡ row (the batch's table and ↻ were gone),
// and after a ↻ only the rows it re-ran.
//
// The merged copy keeps the batch's own request, dry flag and folder (a
// check writes none; a ↻ that fell back to a new folder gives its own),
// and marks the rows a check left (RunRowMark) as the page does in doRun.
func keptRunDone(prev *RunDone, done RunDone, req RunRequest) *RunDone {
	own := done
	if own.Request != nil {
		r := *own.Request
		r.Merge = false
		own.Request = &r
	}
	if !req.Merge || prev == nil || prev.Request == nil || prev.Error != "" || done.Error != "" ||
		prev.Request.Group != req.Group || prev.Request.Ungrouped != req.Ungrouped {
		return &own
	}
	at := make(map[string]int, len(prev.Results))
	results := make([]runpkg.DeviceResult, len(prev.Results))
	copy(results, prev.Results)
	for i, r := range results {
		at[r.Device] = i
	}
	// The last batch's own rows, looked up apart from at: a name this
	// batch has twice was appended to results by its first row, and
	// prev.Results[i] with that index ran past the end — a panic under
	// a.mu that left the whole app stuck (review 2026-12-04 3rd B).
	prevAt := make(map[string]int, len(prev.Results))
	for i, r := range prev.Results {
		prevAt[r.Device] = i
	}
	marks := make(map[string]RunRowMark, len(prev.Marks)+len(done.Results))
	for k, v := range prev.Marks {
		marks[k] = v
	}
	for _, r := range done.Results {
		i, had := at[r.Device]
		if done.DryRun && !prev.DryRun {
			// A check over a real batch (the page's doRun with rowCheck).
			pm := prev.Marks[r.Device]
			m := RunRowMark{Dry: true, RealPending: pm.RealPending, KeptLog: pm.KeptLog}
			if pi, inPrev := prevAt[r.Device]; inPrev {
				pr := prev.Results[pi]
				if !pm.Dry && !pr.Success {
					m.RealPending = true
				}
				if pr.LogPath != "" {
					m.KeptLog = pr.LogPath
				}
			}
			marks[r.Device] = m
		} else {
			// A real re-run starts the row clean; a check over a check
			// batch is what the batch is.
			delete(marks, r.Device)
		}
		if had {
			results[i] = r
		} else {
			at[r.Device] = len(results)
			results = append(results, r)
		}
	}
	reqCopy := *prev.Request
	merged := RunDone{Results: results, RunDir: prev.RunDir, DryRun: prev.DryRun, Request: &reqCopy}
	if done.RunDir != "" {
		merged.RunDir = done.RunDir
	}
	if len(marks) > 0 {
		merged.Marks = marks
	}
	return &merged
}
