package main

import (
	"reflect"

	"github.com/kojio145/palaterm/internal/model"
	runpkg "github.com/kojio145/palaterm/internal/runner"
)

// runRowIDs is the device ID behind each name of a batch's snapshot
// (RunRequest.IDs / RunDone.IDs); a device without an ID is left out (its
// row is matched by name, as before).
func runRowIDs(snap *model.Inventory) map[string]string {
	ids := make(map[string]string, len(snap.Devices))
	for _, d := range snap.Devices {
		if d.ID != "" {
			ids[d.Name] = d.ID
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return ids
}

// sameBatch: two requests send the same commands at the same stage by the
// same route — a ↻ of the batch a is.
func sameBatch(a, b RunRequest) bool {
	if a.Stage != b.Stage || a.CommandSet != b.CommandSet || a.Direct != b.Direct || len(a.AdHoc) != len(b.AdHoc) {
		return false
	}
	for i := range a.AdHoc {
		if !reflect.DeepEqual(a.AdHoc[i], b.AdHoc[i]) {
			return false
		}
	}
	return true
}

// mergedRowIDs is under's IDs with the rows of over (its results) on top:
// a row takes the ID of the batch that ran it last (none when that batch
// knew none).
func mergedRowIDs(under map[string]string, over RunDone) map[string]string {
	ids := make(map[string]string, len(under)+len(over.Results))
	for k, v := range under {
		ids[k] = v
	}
	for _, r := range over.Results {
		if id := over.IDs[r.Device]; id != "" {
			ids[r.Device] = id
		} else {
			delete(ids, r.Device)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return ids
}

// RunRowMark is what the run tab knew of a row beyond its result, kept with
// the last results so an unlock (or a language switch) draws the row as it
// was (review 2026-12-04 2nd B):
//   - Dry: the row's result came from a ⚡ (a check) while the batch was a
//     real one — ↻ checks it again instead of running commands on it.
//   - RealPending: a row of the real batch that failed (or was cut off) and
//     was then checked by ⚡ — ↻ still owes it the batch's commands.
//   - KeptLog: the row's log from before the check (a check writes none).
//   - Req / Dir / Seq: the row failed (or was cut off) in an earlier real
//     batch than the kept one, and a later ▶ left it on the table
//     (RunRequest.Keep): that batch's request and folder, and its number
//     among the earlier ones (the newest has the highest). ↻ repeats that
//     batch for the row, never the kept one (review 2026-12-05: the row got
//     the new batch's commands).
type RunRowMark struct {
	Dry         bool        `json:"dry,omitempty"`
	RealPending bool        `json:"realPending,omitempty"`
	KeptLog     string      `json:"keptLog,omitempty"`
	Req         *RunRequest `json:"req,omitempty"`
	Dir         string      `json:"dir,omitempty"`
	Seq         int         `json:"seq,omitempty"`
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
//
// A ▶ over rows that stayed on the table (RunRequest.Keep) is kept the
// other way round (keptOver): this batch, with the last batch's other rows
// under it.
func keptRunDone(prev *RunDone, done RunDone, req RunRequest) *RunDone {
	own := done
	if own.Request != nil {
		r := *own.Request
		r.Merge = false
		r.Keep = false
		own.Request = &r
	}
	if (!req.Merge && !req.Keep) || prev == nil || prev.Request == nil || prev.Error != "" || done.Error != "" ||
		prev.Request.Group != req.Group || prev.Request.Ungrouped != req.Ungrouped {
		return &own
	}
	if !req.Merge {
		return keptOver(prev, own)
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
	// A name that is another device now than in the last batch (both IDs
	// known and different): its row there is not this device's.
	otherDevice := func(name string) bool {
		a, b := prev.IDs[name], done.IDs[name]
		return a != "" && b != "" && a != b
	}
	// A ↻ of rows of an earlier batch (their marks name it): the kept
	// batch's folder stays its own, and a row that failed again stays a
	// row of that earlier batch.
	olderSeq, older := 0, false
	if !done.DryRun {
		for _, r := range done.Results {
			if pm := prev.Marks[r.Device]; pm.Req != nil && !otherDevice(r.Device) {
				olderSeq, older = pm.Seq, true
				break
			}
		}
	}
	// A ↻ that is not the kept batch's and whose rows carry no mark (the
	// kept copy lost them: a batch that stopped on an internal error
	// keeps nothing): the rows that fail stay rows of this request — the
	// one they ran with — never of the kept batch (review 2026-12-05).
	var foreign *RunRequest
	if !done.DryRun && !older && !sameBatch(*prev.Request, req) {
		fr := req
		fr.Merge, fr.Keep, fr.RetryDir, fr.IDs = false, false, "", nil
		foreign, older = &fr, true
		for _, m := range prev.Marks {
			if m.Seq > olderSeq {
				olderSeq = m.Seq
			}
		}
		olderSeq++
	}
	for _, r := range done.Results {
		i, had := at[r.Device]
		pm := prev.Marks[r.Device]
		pi, inPrev := prevAt[r.Device]
		if otherDevice(r.Device) {
			// The row of that name was another device's: this one owes
			// nothing of it and has no log of it.
			pm, inPrev = RunRowMark{}, false
		}
		if done.DryRun && !prev.DryRun {
			// A check over a real batch (the page's doRun with rowCheck).
			m := RunRowMark{Dry: true, RealPending: pm.RealPending, KeptLog: pm.KeptLog}
			if inPrev {
				pr := prev.Results[pi]
				if !pm.Dry && !pr.Success {
					m.RealPending = true
				}
				if pr.LogPath != "" {
					m.KeptLog = pr.LogPath
				}
			}
			// Still owed the commands of its own earlier batch.
			if m.RealPending && pm.Req != nil {
				m.Req, m.Dir, m.Seq = pm.Req, pm.Dir, pm.Seq
			}
			marks[r.Device] = m
		} else if foreign != nil && !r.Success {
			marks[r.Device] = RunRowMark{Req: foreign, Dir: done.RunDir, Seq: olderSeq}
		} else if older && pm.Req != nil && !r.Success {
			marks[r.Device] = RunRowMark{Req: pm.Req, Dir: pm.Dir, Seq: pm.Seq}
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
	merged := RunDone{Results: results, RunDir: prev.RunDir, DryRun: prev.DryRun, Request: &reqCopy, IDs: mergedRowIDs(prev.IDs, done)}
	if done.RunDir != "" {
		if !older {
			merged.RunDir = done.RunDir
		} else {
			// The earlier batch's folder (or the new one its re-run fell
			// back to): where that batch's rows go next time.
			for k, m := range marks {
				if m.Req != nil && m.Seq == olderSeq {
					m.Dir = done.RunDir
					marks[k] = m
				}
			}
		}
	}
	if len(marks) > 0 {
		merged.Marks = marks
	}
	return &merged
}

// keptOver is keptRunDone for a ▶ over rows that stayed on the table
// (RunRequest.Keep; own: the batch that ended, its request without the
// flags): the batch as it is, with the last batch's other rows under it,
// marked as the page marks them when the batch starts (runBatchOver in
// views2.js):
//   - a row a ⚡ left keeps its ⚡ result and owes the new batch nothing;
//   - a row of a check batch under a real one is a ⚡ row (↻ checks it);
//   - a row that failed in the real batch before becomes a row of that
//     batch (Req / Dir / Seq) unless it already is one of an earlier one.
//
// A check over a real batch is not kept this way (the page starts it as a
// row's ⚡, RunRequest.Merge): the batch alone, as before.
func keptOver(prev *RunDone, own RunDone) *RunDone {
	if own.DryRun && !prev.DryRun {
		return &own
	}
	in := make(map[string]bool, len(own.Results))
	for _, r := range own.Results {
		in[r.Device] = true
	}
	seq := 0
	for _, m := range prev.Marks {
		if m.Seq > seq {
			seq = m.Seq
		}
	}
	seq++
	results := make([]runpkg.DeviceResult, 0, len(prev.Results)+len(own.Results))
	marks := make(map[string]RunRowMark, len(prev.Marks))
	seen := make(map[string]bool, len(prev.Results))
	for _, pr := range prev.Results {
		if in[pr.Device] || seen[pr.Device] {
			continue
		}
		seen[pr.Device] = true
		results = append(results, pr)
		m, marked := prev.Marks[pr.Device]
		switch {
		case m.RealPending:
			m.RealPending, m.Req, m.Dir, m.Seq = false, nil, "", 0
		case own.DryRun:
			// A check batch over a check batch: nothing to tell apart.
		case prev.DryRun:
			m.Dry, marked = true, true
		case !m.Dry && !pr.Success && m.Req == nil:
			r := *prev.Request
			m.Req, m.Dir, m.Seq, marked = &r, prev.RunDir, seq, true
		}
		if marked {
			marks[pr.Device] = m
		}
	}
	results = append(results, own.Results...)
	out := own
	out.Results = results
	// The rows under the batch keep the device they ran on.
	under := make(map[string]string, len(prev.IDs))
	for k, v := range prev.IDs {
		if seen[k] {
			under[k] = v
		}
	}
	out.IDs = mergedRowIDs(under, own)
	out.Marks = nil
	if len(marks) > 0 {
		out.Marks = marks
	}
	return &out
}
