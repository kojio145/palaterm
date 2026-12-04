// Package history records what a batch did (a small JSON next to its logs)
// and reads those records back as the 実行履歴 list, so past runs can be
// browsed from the app instead of by rummaging through log_ folders, and two
// runs — a before and an after — can be laid side by side.
//
// Nothing here touches the App lock or the Wails runtime; the functions are
// pure file I/O so they can be tested on a temp folder.
package history

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/kojio145/palaterm/internal/logstore"
)

// SummaryName is the record written into each run folder.
const SummaryName = "palaterm-run.json"

// Format identifies the summary layout; bump when the layout changes.
const Format = "palaterm-run/1"

// DeviceSummary is one device's outcome in a run.
type DeviceSummary struct {
	Name       string  `json:"name"`
	Host       string  `json:"host"`
	Site       string  `json:"site,omitempty"`
	CommandSet string  `json:"commandSet,omitempty"`
	Success    bool    `json:"success"`
	Canceled   bool    `json:"canceled,omitempty"`
	Error      string  `json:"error,omitempty"`
	LogFile    string  `json:"logFile,omitempty"` // file name inside the run folder
	ElapsedSec float64 `json:"elapsedSec"`
	// Warnings: commands the device refused (see runner.DeviceResult).
	Warnings []string `json:"warnings,omitempty"`
	// StartedAt / EndedAt (RFC3339) are set for an interactive session: a
	// work folder holds one entry per session (the same device may appear
	// several times, oldest first), and EndedAt stays empty while the
	// window is open (or if it never closed cleanly).
	StartedAt string `json:"startedAt,omitempty"`
	EndedAt   string `json:"endedAt,omitempty"`
}

// Summary is palaterm-run.json: what one batch did.
type Summary struct {
	Format     string `json:"format"`
	App        string `json:"app"`
	StartedAt  string `json:"startedAt"`  // RFC3339
	FinishedAt string `json:"finishedAt"` // RFC3339
	Group      string `json:"group,omitempty"`
	Stage      string `json:"stage,omitempty"` // before / during / after
	DryRun     bool   `json:"dryRun,omitempty"`
	// Interactive marks a 対話接続 session (one device, operated by hand),
	// recorded in its own run folder like a batch so it shows in the history.
	Interactive bool `json:"interactive,omitempty"`
	// Schedule names the 予約 that started the batch ("" = started by hand).
	Schedule string `json:"schedule,omitempty"`
	// Rounds is how many runs of a 予約 the folder holds (each round adds
	// its logs to the same folder); 0 = a single run. Devices is then each
	// device's latest round, and FailedRounds counts the rounds in which a
	// device failed.
	Rounds       int `json:"rounds,omitempty"`
	FailedRounds int `json:"failedRounds,omitempty"`
	// Sessions counts the interactive sessions a work folder holds (one
	// device entry each, see AddSession); 0 for a batch.
	Sessions int `json:"sessions,omitempty"`
	// Retries counts the 失敗のみ再実行 batches merged into this folder
	// (see AddRetry).
	Retries int             `json:"retries,omitempty"`
	Devices []DeviceSummary `json:"devices"`
}

// Read returns dir's summary (false when it has none, or an unreadable one).
func Read(dir string) (Summary, bool) {
	var s Summary
	data, err := os.ReadFile(filepath.Join(dir, SummaryName))
	if err != nil || json.Unmarshal(data, &s) != nil {
		return Summary{}, false
	}
	return s, true
}

// AddRound folds the round cur into prev, the summary already in a 予約's
// folder: the first start stays, the count goes up, and each device's row
// becomes its latest one (a device not in this round keeps its last).
func AddRound(prev, cur Summary) Summary {
	out := cur
	out.StartedAt = prev.StartedAt
	if out.StartedAt == "" {
		out.StartedAt = cur.StartedAt
	}
	n := prev.Rounds
	if n == 0 {
		n = 1
	}
	out.Rounds = n + 1
	out.FailedRounds = prev.FailedRounds
	if prev.Rounds == 0 && hasFailure(prev.Devices) {
		out.FailedRounds = 1
	}
	if hasFailure(cur.Devices) {
		out.FailedRounds++
	}
	idx := map[string]int{}
	devs := append([]DeviceSummary{}, prev.Devices...)
	for i, d := range devs {
		idx[d.Name] = i
	}
	for _, d := range cur.Devices {
		if i, ok := idx[d.Name]; ok {
			devs[i] = d
		} else {
			idx[d.Name] = len(devs)
			devs = append(devs, d)
		}
	}
	out.Devices = devs
	return out
}

func hasFailure(devs []DeviceSummary) bool {
	for _, d := range devs {
		if !d.Success {
			return true
		}
	}
	return false
}

// Run is one row of the 実行履歴 list: a run folder plus its summary (or, for
// a folder from before summaries existed, what can be told from its files).
type Run struct {
	Dir         string `json:"dir"`  // absolute folder path
	Name        string `json:"name"` // folder name (log_…)
	StartedAt   string `json:"startedAt"`
	FinishedAt  string `json:"finishedAt,omitempty"`
	Group       string `json:"group,omitempty"`
	Stage       string `json:"stage,omitempty"`
	DryRun      bool   `json:"dryRun,omitempty"`
	Interactive bool   `json:"interactive,omitempty"`
	Schedule    string `json:"schedule,omitempty"`
	// Rounds / FailedRounds: see Summary (a 予約's folder).
	Rounds       int `json:"rounds,omitempty"`
	FailedRounds int `json:"failedRounds,omitempty"`
	// Sessions: interactive sessions in a work folder (0 for a batch);
	// Retries: 失敗のみ再実行 batches merged into the folder.
	Sessions int `json:"sessions,omitempty"`
	Retries  int `json:"retries,omitempty"`
	// DeviceCount is the number of distinct device names in Devices (a work
	// folder lists a device once per session).
	DeviceCount int  `json:"deviceCount"`
	HasSummary  bool `json:"hasSummary"`
	// External: a folder under the log root that PalaTerm did not write
	// (logs brought in from another job or another tool, dropped into
	// logs\ by hand). Listed so it can be compared like a run: its devices
	// are guessed from the file names, its stage from the folder name.
	External bool     `json:"external,omitempty"`
	OK       int      `json:"ok"`
	Failed   int      `json:"failed"`
	Canceled int      `json:"canceled"`
	Devices  []Device `json:"devices"`
}

// Device is one device row inside a Run.
type Device struct {
	Name    string `json:"name"`
	Host    string `json:"host,omitempty"`
	Site    string `json:"site,omitempty"`
	Status  string `json:"status"` // ok / error / canceled / unknown
	Error   string `json:"error,omitempty"`
	LogPath string `json:"logPath,omitempty"` // absolute, "" when the file is gone
	// Keys: what else the log's file name may be read as (a folder without
	// a summary: see fileKeys). The comparison pairs a name left over on
	// one side by them.
	Keys []string `json:"keys,omitempty"`
	// Warnings: commands the device refused during that run.
	Warnings []string `json:"warnings,omitempty"`
	// StartedAt / EndedAt: an interactive session's times (see
	// DeviceSummary); empty for a batch device.
	StartedAt string `json:"startedAt,omitempty"`
	EndedAt   string `json:"endedAt,omitempty"`
}

// Write stores s as dir/palaterm-run.json. The file is written beside its
// name and renamed into place: a 予約 rewrites it every round (AddRound),
// and a crash or power cut in the middle of an in-place write left a
// truncated file, so the next round found no summary and the folder's
// history started over.
func Write(dir string, s Summary) error {
	s.Format = Format
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	final := filepath.Join(dir, SummaryName)
	tmp := filepath.Join(dir, "."+SummaryName+".tmp")
	if err := os.WriteFile(tmp, append(data, '\r', '\n'), 0o600); err != nil {
		return err
	}
	// A reader (the history tab, another terminal process ending its
	// session) holding the old file for a moment makes the rename fail on
	// Windows with a sharing violation: a few short retries ride it out.
	var err2 error
	for i := 0; i < 8; i++ {
		if err2 = os.Rename(tmp, final); err2 == nil {
			return nil
		}
		time.Sleep(time.Duration(10*(i+1)) * time.Millisecond)
	}
	_ = os.Remove(tmp)
	return err2
}

// VersionRunOf says whether run r may hold versions of the device of group
// (group "" = the ungrouped devices), for 機器ごとの版. A run of the group is
// its; a run of another group is not. A run with no group — a run of the
// ungrouped devices, one from before runs recorded their group, a folder
// dropped in by hand — stayed in every group's list; but when an ungrouped
// device of the same name exists (twin), PalaTerm's own runs with no group
// are that device's, not this one's (review 2026-12-04 2nd B). A dropped
// folder (External) cannot be told apart and stays.
func VersionRunOf(r Run, group string, twin bool) bool {
	switch {
	case r.Group == group:
		return true
	case r.Group != "":
		return false
	}
	return r.External || !twin
}

// List returns the runs under root (an absolute log folder), newest first.
// A run is any sub-folder named log_<yyyymmdd_hhmmss>[_<stage>].
//
// tok are the stage words in use (see logstore.StageTokens): a folder
// without a summary is sorted into its stage by the word in its name.
func List(root string, tok logstore.StageTokens) ([]Run, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var runs []Run
	seen := map[string]bool{}
	// one lists dir as a run: from its summary or its app-style name, or —
	// for any other folder holding log files — as an external folder named
	// label (the folder name, or parent/child one level down).
	one := func(dir, label string, e os.DirEntry, external bool) {
		seen[dir] = true
		var dirMod time.Time
		if info, err := e.Info(); err == nil {
			dirMod = info.ModTime()
		}
		key := cacheKey{dirMod: dirMod, tok: tok}
		if sum, err := os.Stat(filepath.Join(dir, SummaryName)); err == nil {
			key.sumMod, key.sumSize = sum.ModTime(), sum.Size()
		}
		if r, ok := cached(dir, key); ok {
			runs = append(runs, r)
			return
		}
		var r Run
		if external {
			r = readExternal(dir, label, tok)
		} else {
			r = readRun(dir, tok)
		}
		if r.StartedAt == "" && !dirMod.IsZero() {
			r.StartedAt = dirMod.Format(time.RFC3339)
		}
		store(dir, key, r)
		runs = append(runs, r)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		// A run folder is one that carries a summary — whatever the folder-
		// name template made of its name — or, for a folder without one (a
		// run from before summaries, an interactive window that crashed),
		// one whose name starts the way the app's templates do: the old
		// "log_" prefix, or the date and time the current default opens with.
		_, serr := os.Stat(filepath.Join(dir, SummaryName))
		_, _, appName := parseDirName(e.Name())
		if serr == nil || appName {
			one(dir, e.Name(), e, false)
			continue
		}
		// Anything else directly under the log root is a folder the user put
		// there: the logs of an earlier job, taken by hand or by another
		// tool. With log files in it, it is listed as is. Only the root's own
		// children count: an archive folder of old runs inside logs\ must
		// not spill its hundreds of sub-folders into the list.
		if hasLogFiles(dir) {
			one(dir, e.Name(), e, true)
		}
	}
	forget(root, seen)
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].StartedAt != runs[j].StartedAt {
			return runs[i].StartedAt > runs[j].StartedAt
		}
		return runs[i].Name > runs[j].Name
	})
	return runs, nil
}

// The 実行履歴 tab re-reads the log folder every time it opens, and a log
// folder of thousands of runs (a 予約 every few seconds, before v1.6.6 one
// folder per round) took a second or more. A folder's row is kept while
// the folder and its summary are unchanged: a file added to or removed from
// it changes the folder's time, a rewritten summary its own time or size.
type cacheKey struct {
	dirMod, sumMod time.Time
	sumSize        int64
	tok            logstore.StageTokens
}

type cacheEnt struct {
	key cacheKey
	run Run
}

var (
	cacheMu  sync.Mutex
	runCache = map[string]cacheEnt{}
)

func cached(dir string, k cacheKey) (Run, bool) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	e, ok := runCache[dir]
	if !ok || e.key != k {
		return Run{}, false
	}
	return copyRun(e.run), true
}

func store(dir string, k cacheKey, r Run) {
	cacheMu.Lock()
	runCache[dir] = cacheEnt{key: k, run: copyRun(r)}
	cacheMu.Unlock()
}

// copyRun copies the slices a caller could change.
func copyRun(r Run) Run {
	r.Devices = append([]Device{}, r.Devices...)
	return r
}

// forget drops the cached rows of root's folders that are gone (seen holds
// the folders this listing found).
func forget(root string, seen map[string]bool) {
	root = filepath.Clean(root)
	cacheMu.Lock()
	defer cacheMu.Unlock()
	for dir := range runCache {
		under := filepath.Dir(dir) == root || filepath.Dir(filepath.Dir(dir)) == root
		if under && !seen[dir] {
			delete(runCache, dir)
		}
	}
}

// hasLogFiles reports whether dir holds at least one log-looking file.
func hasLogFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && isLogFile(e.Name()) {
			return true
		}
	}
	return false
}

// isLogFile: the file kinds a captured console log comes as. Screenshots,
// spreadsheets and the like in a job folder are not devices.
func isLogFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".txt", ".log", ".text", ".out", ".cap", ".cfg", ".conf", ".config", "":
		return !strings.HasPrefix(name, ".") && name != SummaryName
	}
	return false
}

// readExternal builds a Run from a folder PalaTerm did not write: one device
// per log file, named by the file name with the stage words, dates and
// times taken out (sw01_before_20260901.txt → sw01), so the same device's
// before and after files pair up; the stage from the folder's name; the
// time from the newest file.
func readExternal(dir, label string, tok logstore.StageTokens) Run {
	r := Run{Dir: dir, Name: label, External: true, Devices: []Device{}, Stage: stageFromName(label, tok)}
	entries, _ := os.ReadDir(dir)
	var newest time.Time
	// wide: the name with every number next to a date read as a part of it
	// (see dateFieldsWide) → the names it stands for in this folder.
	wide := map[string]map[string]bool{}
	var wides []string
	for _, e := range entries {
		if e.IsDir() || !isLogFile(e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		name := externalDeviceKey(e.Name(), tok)
		w := deviceKey(e.Name(), tok, dateFieldsWide)
		if wide[w] == nil {
			wide[w] = map[string]bool{}
		}
		wide[w][name] = true
		wides = append(wides, w)
		r.Devices = append(r.Devices, Device{Name: name, Status: "unknown", LogPath: filepath.Join(dir, e.Name()), Keys: fileKeys(name)})
	}
	// A number before a date that is the device's when several devices of
	// the folder differ by it (lab-sw-01_20261101, lab-sw-02_20261101) may
	// be a part of the date, or the number of the take, when it sets no two
	// devices apart (sw01_01_0900 here, sw01_02_1100 in the other folder):
	// the name without it goes along, for the comparison to pair them by.
	for i := range r.Devices {
		if w, name := wides[i], r.Devices[i].Name; w != name && len(wide[w]) == 1 {
			r.Devices[i].Keys = append(r.Devices[i].Keys, w)
		}
	}
	if !newest.IsZero() {
		r.StartedAt = newest.Format(time.RFC3339)
	}
	r.DeviceCount = distinctNames(r.Devices)
	return r
}

// fileKeys is what else a name read from a file name may stand for: the
// name without the number its file was numbered with (01_lab-sw01,
// 2 lab-sw02; an address, 192.0.2.1, has none). Files numbered in the
// order they were taken carry other numbers once one device is missing on
// one side, and no name paired from there on.
func fileKeys(name string) []string {
	n := 0
	for n < len(name) && name[n] >= '0' && name[n] <= '9' {
		n++
	}
	if n == 0 || n > 3 {
		return nil
	}
	seps := "_- " + string(rune(0x3000))
	rest := strings.TrimLeft(name[n:], seps)
	if len(rest) == len(name[n:]) {
		return nil
	}
	rest = strings.Trim(rest, seps+".")
	if !strings.ContainsFunc(rest, unicode.IsLetter) {
		return nil
	}
	return []string{rest}
}

// runFileKey is externalDeviceKey for a file this app named: the _2 a
// second log of the same second carries after the time (logstore: create,
// UniquePath) is not a part of the name — two logs of one device stay one
// device. Only after a date or a time: lab_sw_2 is a device.
func runFileKey(file string, tok logstore.StageTokens) string {
	key := externalDeviceKey(file, tok)
	base := strings.TrimSuffix(file, filepath.Ext(file))
	i := strings.LastIndex(base, "_")
	if i <= 0 || len(key) <= len(base)-i || !strings.HasSuffix(key, base[i:]) {
		return key
	}
	if n := base[i+1:]; n == "" || len(n) > 4 || strings.Trim(n, "0123456789") != "" {
		return key
	}
	var fields []string
	for _, seg := range nameSegments(base[:i]) {
		if seg.field != "" {
			fields = append(fields, seg.field)
		}
	}
	if st := dateFields(fields); len(st) == 0 || !st[len(st)-1] {
		return key
	}
	return strings.TrimSuffix(key, base[i:])
}

// distinctNames counts the device names in devs once each.
func distinctNames(devs []Device) int {
	seen := map[string]bool{}
	for _, d := range devs {
		seen[d.Name] = true
	}
	return len(seen)
}

// stageWords are the words a folder or file name carries for a stage, in
// any tool's habit, plus the user's own (tok).
func stageWords(tok logstore.StageTokens) map[string]string {
	tok = tok.Filled()
	w := map[string]string{
		"before": "before", "pre": "before", "作業前": "before", "事前": "before", "変更前": "before", "実施前": "before", "前": "before",
		"after": "after", "post": "after", "作業後": "after", "事後": "after", "変更後": "after", "実施後": "after", "後": "after",
		"during": "during", "work": "during", "作業中": "during", "実施中": "during", "変更中": "during", "中": "during",
	}
	w[strings.ToLower(tok.Before)] = "before"
	w[strings.ToLower(tok.After)] = "after"
	w[strings.ToLower(tok.Work)] = "during"
	return w
}

// cjkStageWords are the Japanese stage words of two characters or more (a
// lone 中 sits inside many words), longest first and then by text: a fixed
// order, so a field is read the same way on every call — ranging over the
// map gave "事前事後比較" a different stage each time.
func cjkStageWords(words map[string]string) []string {
	var cjk []string
	for w := range words {
		if isCJK(w) && len([]rune(w)) >= 2 {
			cjk = append(cjk, w)
		}
	}
	sort.Slice(cjk, func(i, j int) bool {
		return len(cjk[i]) > len(cjk[j]) || (len(cjk[i]) == len(cjk[j]) && cjk[i] < cjk[j])
	})
	return cjk
}

// stageFromName reads the stage out of a folder name ("作業前", "前",
// "sw_before_2026", "post-change"): "" when none or more than one is named,
// also inside one field ("事前事後比較").
func stageFromName(name string, tok logstore.StageTokens) string {
	words := stageWords(tok)
	cjk := cjkStageWords(words)
	found := ""
	for _, f := range nameFields(name) {
		st, ok := words[strings.ToLower(f)]
		if !ok {
			// Japanese stage words are not separated from the rest: "作業前ログ".
			rest := f
			for _, w := range cjk {
				if strings.Contains(f, w) {
					if ok && st != words[w] {
						return "" // two stages in one field: not a stage folder
					}
					st, ok = words[w], true
					rest = strings.Replace(rest, w, "", 1)
				}
			}
			// What is left may name another stage in one character:
			// "作業前後比較" is a comparison, not a before folder.
			if ok {
				for w, s := range words {
					if s != st && len([]rune(w)) == 1 && isCJK(w) && strings.Contains(rest, w) {
						return ""
					}
				}
			}
		}
		if !ok {
			continue
		}
		if found != "" && found != st {
			return "" // "before_after_diff": not a stage folder
		}
		found = st
	}
	return found
}

// externalDeviceKey is the device a log file belongs to: the name without
// its extension, less the fields that are stage words or dates / times. The
// separators of what is left stay as they were (lab-sw01(HQ)_before_0901 →
// lab-sw01(HQ)), so the name reads as in the file. An IPv4 address stays
// whole (192.0.2.1_20260713_1150 → 192.0.2.1), and a Japanese stage word
// joined to the rest of a field is taken out of it (sw01_作業後ログ_… and
// sw01作業前 → sw01), so the before and after files of one device pair up.
func externalDeviceKey(file string, tok logstore.StageTokens) string {
	return deviceKey(file, tok, dateFields)
}

// deviceKey is externalDeviceKey with the fields that dates marks as dates
// or times.
func deviceKey(file string, tok logstore.StageTokens, dates func([]string) []bool) string {
	base := strings.TrimSuffix(file, filepath.Ext(file))
	words := stageWords(tok)
	cjk := cjkStageWords(words)
	protected := ipv4RE.ReplaceAllStringFunc(base, func(ip string) string { return strings.ReplaceAll(ip, ".", string(ipDot)) })
	var out strings.Builder
	kept := 0
	// closers keeps the ) and ] of a dropped separator run while one is open.
	closers := func(sep string) {
		for _, r := range sep {
			if (r == ')' || r == ']') && strings.Count(out.String(), string(map[rune]rune{')': '(', ']': '['}[r])) > strings.Count(out.String(), string(r)) {
				out.WriteRune(r)
			}
		}
	}
	segs := nameSegments(protected)
	fields := make([]string, len(segs))
	for i, seg := range segs {
		fields[i] = strings.ReplaceAll(seg.field, string(ipDot), ".")
	}
	stamp := dates(fields)
	for i, seg := range segs {
		f := fields[i]
		drop := false
		if _, ok := words[strings.ToLower(f)]; ok || stamp[i] {
			drop = true
		} else if isCJK(f) {
			cut := f
			for _, w := range cjk {
				cut = strings.ReplaceAll(cut, w, "")
			}
			if cut != f {
				if cut == "" || logSuffix[strings.ToLower(cut)] {
					drop = true
				} else {
					f = cut
				}
			}
		}
		if drop || f == "" {
			closers(seg.sep)
			continue
		}
		if kept > 0 || strings.ContainsAny(seg.sep, "([") {
			out.WriteString(seg.sep)
		}
		out.WriteString(f)
		kept++
	}
	key := strings.Trim(out.String(), "_-. 　")
	if kept == 0 || key == "" {
		return base
	}
	return key
}

// nameSegment is one field of a name with the separator run before it (a
// trailing run is a segment with no field).
type nameSegment struct{ sep, field string }

func nameSegments(s string) []nameSegment {
	var segs []nameSegment
	var sep, field strings.Builder
	flush := func() {
		segs = append(segs, nameSegment{sep.String(), field.String()})
		sep.Reset()
		field.Reset()
	}
	for _, r := range s {
		if isNameSep(r) {
			if field.Len() > 0 {
				flush()
			}
			sep.WriteRune(r)
		} else {
			field.WriteRune(r)
		}
	}
	if sep.Len() > 0 || field.Len() > 0 {
		flush()
	}
	return segs
}

// ipv4RE finds an IPv4 address in a file name; ipDot stands in for its dots
// while the name is split on separators (a dot is one).
var ipv4RE = regexp.MustCompile(`(^|[^0-9.])((?:\d{1,3}\.){3}\d{1,3})($|[^0-9.])`)

const ipDot = ''

// logSuffix: what is left of a field once its stage word is out that only
// says "log" (作業後ログ → ログ).
var logSuffix = map[string]bool{"ログ": true, "のログ": true, "log": true, "logs": true, "結果": true, "取得": true, "取得ログ": true}

// nameFields splits a file or folder name on the separators tools use.
func nameFields(s string) []string {
	return strings.FieldsFunc(s, isNameSep)
}

func isNameSep(r rune) bool {
	return r == '_' || r == '-' || r == ' ' || r == '.' || r == '\\' || r == '/' || r == '(' || r == ')' || r == '[' || r == ']' || r == '　'
}

// dateFields marks the fields of a name that are a date or a time. A
// field of two or three digits alone ("01", "10") is a date or time part
// only where one is written in parts — after a date or time (the "09" and
// "01" of an already split 2026-09-01, the "14" and "30" of
// 20260901_14_30), or two of them before a year or a time (09-01-2026,
// 11_01_0900) — and a device's number otherwise: lab-sw-01 and lab-sw-02
// both came out as "lab-sw" and were one device (review 2026-11-01, A-4),
// and so did lab-sw-01_20261101 and lab-sw-02_20261101, the number taken
// for a part of the date that follows it (2026-11-16: a folder of such
// files was one device, and only its last log was compared).
func dateFields(fields []string) []bool {
	stamp := make([]bool, len(fields))
	for i, f := range fields {
		stamp[i] = isDateOrTime(f) && !shortNumber(f)
	}
	whole := make([]bool, len(fields))
	for i := range fields {
		whole[i] = stamp[i] && wholeDate(fields, i)
	}
	for i := 1; i < len(fields); i++ {
		if !stamp[i] && shortNumber(fields[i]) && stamp[i-1] {
			stamp[i] = true
		}
	}
	// Before a date that is whole in itself nothing is a part of it; one
	// short number before a year or a time is the device's (lab-sw-02_1101).
	for i := range fields {
		if !stamp[i] || shortNumber(fields[i]) || whole[i] {
			continue
		}
		if i >= 2 && !stamp[i-1] && !stamp[i-2] && shortNumber(fields[i-1]) && shortNumber(fields[i-2]) {
			stamp[i-1], stamp[i-2] = true, true
		}
	}
	return stamp
}

// dateFieldsWide is dateFields as it was until v1.9.37: every number of two
// or three digits next to a date or a time, on either side, is a part of
// it. What a name reads as this way is kept as another reading of it
// (readExternal).
func dateFieldsWide(fields []string) []bool {
	stamp := make([]bool, len(fields))
	for i, f := range fields {
		stamp[i] = isDateOrTime(f) && !shortNumber(f)
	}
	for changed := true; changed; {
		changed = false
		for i, f := range fields {
			if stamp[i] || !shortNumber(f) {
				continue
			}
			if (i > 0 && stamp[i-1]) || (i+1 < len(fields) && stamp[i+1]) {
				stamp[i], changed = true, true
			}
		}
	}
	return stamp
}

// wholeDate: fields[i] is a date needing no part before it — eight digits
// or more (20261101, 20261101090000, 2026年11月01日), or a year followed by
// its month and day (2026-11-01).
func wholeDate(fields []string, i int) bool {
	f := fields[i]
	digits := 0
	for _, r := range f {
		if r >= '0' && r <= '9' {
			digits++
		}
	}
	if digits >= 8 {
		return true
	}
	if len(f) != 4 || digits != 4 || (f[:2] != "19" && f[:2] != "20") || i+2 >= len(fields) {
		return false
	}
	in := func(s string, lo, hi int) bool {
		if len(s) != 2 || !shortNumber(s) {
			return false
		}
		n := int(s[0]-'0')*10 + int(s[1]-'0')
		return n >= lo && n <= hi
	}
	return in(fields[i+1], 1, 12) && in(fields[i+2], 1, 31)
}

// shortNumber: two or three digits and nothing else.
func shortNumber(f string) bool {
	if len(f) < 2 || len(f) > 3 {
		return false
	}
	for _, r := range f {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// isDateOrTime: a field that is only digits (with h / m / s / colons at
// most): 20260901, 143000, 1430, the "09" and "01" of an already split
// 2026-09-01, 14h30. Device names carry letters, so a bare number is never
// one. Two digits at least: a date or time part never has fewer, while
// short device names do ("s1", "m1" dropped out as timestamps, and their
// before and after files no longer paired). (A file named by digits alone
// keeps its name: see externalDeviceKey; a short number counts only next
// to a longer one: see dateFields.)
func isDateOrTime(f string) bool {
	digits := 0
	for _, r := range f {
		if r >= '0' && r <= '9' {
			digits++
		} else if r != 'h' && r != 'm' && r != 's' && r != ':' && r != 'T' && !strings.ContainsRune("年月日時分秒", r) {
			return false
		}
	}
	return digits >= 2 && digits <= 14 && digits >= len([]rune(f))-6 && (digits >= len([]rune(f))-3 || strings.ContainsAny(f, "年月日時分秒"))
}

func isCJK(s string) bool {
	for _, r := range s {
		if r > 0x2E7F {
			return true
		}
	}
	return false
}

// readRun builds a Run from one folder: the summary when present, otherwise
// the folder's log files with their status unknown.
func readRun(dir string, tok logstore.StageTokens) Run {
	r := Run{Dir: dir, Name: filepath.Base(dir), Devices: []Device{}}
	// Folder name gives the start time and stage even without a summary.
	if ts, stage, ok := parseDirName(r.Name); ok {
		r.StartedAt = ts.Format(time.RFC3339)
		r.Stage = tok.Canonical(stage)
	}
	if data, err := os.ReadFile(filepath.Join(dir, SummaryName)); err == nil {
		var s Summary
		if json.Unmarshal(data, &s) == nil {
			r.HasSummary = true
			if s.StartedAt != "" {
				r.StartedAt = s.StartedAt
			}
			r.FinishedAt = s.FinishedAt
			r.Group, r.Stage, r.DryRun, r.Interactive, r.Schedule = s.Group, s.Stage, s.DryRun, s.Interactive, s.Schedule
			r.Rounds, r.FailedRounds = s.Rounds, s.FailedRounds
			r.Sessions, r.Retries = s.Sessions, s.Retries
			for _, d := range s.Devices {
				dv := Device{Name: d.Name, Host: d.Host, Site: d.Site, Error: d.Error, Warnings: d.Warnings, StartedAt: d.StartedAt, EndedAt: d.EndedAt}
				switch {
				case d.Success:
					dv.Status = "ok"
					r.OK++
				case d.Canceled:
					dv.Status = "canceled"
					r.Canceled++
				default:
					dv.Status = "error"
					r.Failed++
				}
				// LogFile is a file name inside the run folder and nothing
				// else: a summary dropped in from outside with "..\..\x" in
				// it must not point the history at a file beyond the log root
				// (review 2026-11-01, J-3).
				if d.LogFile != "" && filepath.Base(d.LogFile) == d.LogFile && d.LogFile != "." && d.LogFile != ".." {
					p := filepath.Join(dir, d.LogFile)
					if _, err := os.Stat(p); err == nil {
						dv.LogPath = p
					}
				}
				r.Devices = append(r.Devices, dv)
			}
			r.DeviceCount = distinctNames(r.Devices)
			return r
		}
	}
	// No summary (a run from before this feature): list the log files. The
	// device name is the file name up to the first "_" — the default template
	// starts with {host}_ — which is a guess, so the status stays unknown.
	// (A device named with "_" loses its tail here; reading the name the way
	// an external folder's is read would add the site and role instead and
	// no longer pair with the runs that have a summary, so the guess stays.)
	//
	// Files of several devices that the guess gives one name (lab_sw01 and
	// lab_sw02 → "lab"; a template that opens with the date) are named the
	// way an external folder's are instead: they were one device, and only
	// its last log was compared. Files the guess keeps apart, or several
	// logs of one device, keep the guess; what the file name reads as goes
	// along (Keys), for the folder of the same run that holds one device.
	entries, _ := os.ReadDir(dir)
	type guessed struct{ guess, key, path string }
	var files []guessed
	keysOf := map[string]map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || e.Name() == SummaryName {
			continue
		}
		name := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		if i := strings.Index(name, "_"); i > 0 {
			name = name[:i]
		}
		key := runFileKey(e.Name(), tok)
		files = append(files, guessed{name, key, filepath.Join(dir, e.Name())})
		if keysOf[name] == nil {
			keysOf[name] = map[string]bool{}
		}
		keysOf[name][key] = true
	}
	for _, f := range files {
		d := Device{Name: f.guess, Status: "unknown", LogPath: f.path}
		if len(keysOf[f.guess]) > 1 {
			d.Name = f.key
		} else if f.key != f.guess {
			d.Keys = []string{f.key}
		}
		r.Devices = append(r.Devices, d)
	}
	r.DeviceCount = distinctNames(r.Devices)
	return r
}

// parseDirName reads [log_]<yyyymmdd_hhmmss>[_<group>][_<stage>]: the old
// default (log_ prefix, stage only) and the current one (no prefix, group
// then stage). The stage is the last "_" field after the time — a group
// name may itself contain "_", but the stage word cannot (see
// StageTokens.Validate), so the last field is the only safe reading.
func parseDirName(name string) (time.Time, string, bool) {
	rest := strings.TrimPrefix(name, "log_")
	if len(rest) < 15 {
		return time.Time{}, "", false
	}
	ts, err := time.ParseInLocation("20060102_150405", rest[:15], time.Local)
	if err != nil {
		return time.Time{}, "", false
	}
	tail := strings.TrimPrefix(rest[15:], "_")
	stage := tail
	if i := strings.LastIndex(tail, "_"); i >= 0 {
		stage = tail[i+1:]
	}
	return ts, stage, true
}
