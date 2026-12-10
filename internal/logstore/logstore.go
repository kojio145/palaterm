// Package logstore turns a device transcript into a log file on disk, using a
// configurable name template.
package logstore

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Fields are the per-device values available to the name template.
type Fields struct {
	Host  string // device name
	IP    string // host/IP
	OS    string // OS type key
	Group string // group (company)
	Site  string // site / location
	Role  string // role (core / edge / FW …)
	// Stage is the maintenance-window stage of the run ("before" / "during" /
	// "after", or empty). It fills {stage}; a template without that
	// placeholder gets "_<stage>" appended before the extension, so a stage
	// chosen in the run tab always shows up in the file name.
	Stage string
	// Tokens are the words Stage is written as (see StageTokens); the zero
	// value is the default before / work / after.
	Tokens StageTokens
}

// StageTokens are the words {stage} expands to for each run stage. The user
// can rename them in ログ設定 (pre / mid / post, 事前 / 作業 / 事後, …);
// an empty field falls back to its default, so the zero value names logs
// the way they have always been named.
type StageTokens struct {
	Before string `json:"before"`
	Work   string `json:"work"` // a batch marked 作業中, or an interactive session
	After  string `json:"after"`
	// Schedule is a 予約's word: its folder carries it where the stage goes,
	// and so do its log files when it has no stage of its own.
	Schedule string `json:"schedule"`
	// None is the word a run with no stage (作業タイミング: 指定なし) puts in
	// its log file names. Its folder carries no stage word at all.
	None string `json:"none"`
}

// DefaultStageTokens is the naming a new vault starts with.
var DefaultStageTokens = StageTokens{Before: "before", Work: StageWork, After: "after", Schedule: "reserve", None: "Current"}

// StageSchedule is the stage a 予約's folder (and its stage-less log files)
// is named for; it expands to StageTokens.Schedule.
const StageSchedule = "schedule"

// Filled returns t with every empty field replaced by its default.
func (t StageTokens) Filled() StageTokens {
	if strings.TrimSpace(t.Before) == "" {
		t.Before = DefaultStageTokens.Before
	}
	if strings.TrimSpace(t.Work) == "" {
		t.Work = DefaultStageTokens.Work
	}
	if strings.TrimSpace(t.After) == "" {
		t.After = DefaultStageTokens.After
	}
	if strings.TrimSpace(t.Schedule) == "" {
		t.Schedule = DefaultStageTokens.Schedule
	}
	if strings.TrimSpace(t.None) == "" {
		t.None = DefaultStageTokens.None
	}
	return StageTokens{Before: strings.TrimSpace(t.Before), Work: strings.TrimSpace(t.Work), After: strings.TrimSpace(t.After),
		Schedule: strings.TrimSpace(t.Schedule), None: strings.TrimSpace(t.None)}
}

// Token is what {stage} expands to: a plain capture with no stage takes the
// 指定なし word (default "Current"; "Config" before v1.7.2); before, during /
// work and after take the configured word.
func (t StageTokens) Token(stage string) string {
	t = t.Filled()
	switch stage {
	case "":
		return t.None
	case "before":
		return t.Before
	case "during", StageWork:
		return t.Work
	case "after":
		return t.After
	case StageSchedule:
		return t.Schedule
	}
	return stage
}

// Canonical maps the stage word found in a folder name back to the stage it
// stands for ("before" / "work" / "after"). Both the configured words and
// the defaults are recognised, so folders written before a rename still
// sort into the right stage in the history tab. Anything else is returned
// as it is.
func (t StageTokens) Canonical(tok string) string {
	t = t.Filled()
	switch strings.ToLower(tok) {
	case strings.ToLower(t.Before), "before":
		return "before"
	case strings.ToLower(t.Work), StageWork, "during":
		return StageWork
	case strings.ToLower(t.After), "after":
		return "after"
	case strings.ToLower(t.Schedule), "reserve", "予約":
		return StageSchedule
	}
	return tok
}

// ValidateWord rejects a stage word that cannot be part of a folder or file
// name: too long, a character a file name cannot hold, "_" (the folder
// name's field separator), a trailing dot or a Windows reserved name. label
// names the word in the error (作業前, or 作業タイミング for a word typed in
// the run tab).
func ValidateWord(label, w string) error {
	if len([]rune(w)) > 32 {
		return fmt.Errorf("%sの付与文字列が長すぎます（32文字まで）: %q", label, w)
	}
	if sanitize(w) != w {
		return fmt.Errorf("%sの付与文字列にファイル名に使えない文字（空白や \\ / : * ? \" < > |）があります: %q", label, w)
	}
	if strings.ContainsFunc(w, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return fmt.Errorf("%sの付与文字列に制御文字が含まれています: %q", label, w)
	}
	if strings.HasSuffix(w, ".") {
		return fmt.Errorf("%sの付与文字列の末尾にドットは使えません: %q", label, w)
	}
	// "_" separates the fields of a folder name, and the stage is read
	// back as the last of them (parseDirName): "pre_work" would come back
	// as "work".
	if strings.Contains(w, "_") {
		return fmt.Errorf("%sの付与文字列にアンダースコア（_）は使えません（フォルダ名の区切りに使うため）: %q", label, w)
	}
	if reservedName(w) {
		return fmt.Errorf("%sの付与文字列 %q は Windows の予約名のため使えません", label, w)
	}
	return nil
}

// CustomStage resolves a stage word typed in the run tab (作業タイミング:
// 今回だけ入力) to the stage a batch runs as. A word that is one of the
// fixed stages' configured or default names is that stage ("pre" with
// Before="pre" runs as 作業前, so the history tab pairs it as usual); the
// 予約 and 指定なし words are refused (a folder would carry a word those
// stages never put there); any other word is the stage itself, written into
// the folder and file names as it is and shown as it is.
func (t StageTokens) CustomStage(word string) (string, error) {
	word = strings.TrimSpace(word)
	if word == "" {
		return "", fmt.Errorf("作業タイミングの語を入力してください")
	}
	if err := ValidateWord("作業タイミング", word); err != nil {
		return "", err
	}
	t = t.Filled()
	switch strings.ToLower(word) {
	case strings.ToLower(t.Before), "before":
		return "before", nil
	case strings.ToLower(t.Work), StageWork, "during":
		return "during", nil
	case strings.ToLower(t.After), "after":
		return "after", nil
	case strings.ToLower(t.Schedule), "reserve", StageSchedule:
		return "", fmt.Errorf("作業タイミングの語 %q は予約のログに付く語なので使えません", word)
	case strings.ToLower(t.None), "current", "config":
		return "", fmt.Errorf("作業タイミングの語 %q は「指定なし」のログに付く語なので使えません", word)
	}
	return word, nil
}

// Validate rejects words that cannot be part of a file name, that are the
// same for two stages, or that would be read as a different stage.
func (t StageTokens) Validate() error {
	t = t.Filled()
	words := []struct{ label, w string }{{"作業前", t.Before}, {"作業中", t.Work}, {"作業後", t.After}, {"予約", t.Schedule}, {"指定なし", t.None}}
	seen := map[string]string{}
	for _, x := range words {
		if err := ValidateWord(x.label, x.w); err != nil {
			return err
		}
		k := strings.ToLower(x.w)
		if prev, dup := seen[k]; dup {
			return fmt.Errorf("%sと%sの付与文字列が同じです: %q", prev, x.label, x.w)
		}
		seen[k] = x.label
	}
	// A word that is another stage's default would be read back as that
	// stage ("after" for 作業前 would list the run as 作業後).
	defaults := map[string]string{"before": "作業前", "work": "作業中", "during": "作業中", "after": "作業後", "reserve": "予約", "schedule": "予約", "config": "指定なし", "current": "指定なし"}
	for _, x := range words {
		if lbl, ok := defaults[strings.ToLower(x.w)]; ok && lbl != x.label {
			return fmt.Errorf("%sの付与文字列 %q は「%s」の既定語なので使えません", x.label, x.w, lbl)
		}
	}
	return nil
}

// DefaultTemplate is the log file name a new vault starts with; vaults still
// on one of the earlier defaults (OldDefaultTemplates) are moved to it on
// unlock, so a user who never touched the setting follows the current form
// while a template they edited stays theirs.
const DefaultTemplate = "{host}_{site}_{role}_{stage}_{date}_{time}.txt"

// OldDefaultTemplates are the defaults of earlier releases, oldest first:
// the original (host and a fixed "Config"), then the v1.5 one that added
// site and stage. Role joined in v1.5.8.
var OldDefaultTemplates = []string{
	"{host}_Config_{date}_{time}.txt",
	"{host}_{site}_{stage}_{date}_{time}.txt",
}

// IsOldDefaultTemplate reports whether tmpl is a default from an earlier
// release (and so safe to move to DefaultTemplate).
func IsOldDefaultTemplate(tmpl string) bool {
	for _, t := range OldDefaultTemplates {
		if tmpl == t {
			return true
		}
	}
	return false
}

// DefaultDirTemplate names the per-run folder:
// <date>_<time>[_<group>][_<stage>]. Placeholders: {date} {time} {hhmm}
// {group} {stage}; an empty group or stage is dropped with one neighbouring
// separator. The group joined (and the "log_" prefix left) in v1.5.12, at
// the user's request: folders sort by time and say whose run it was.
const DefaultDirTemplate = "{date}_{time}_{group}_{stage}"

// OldDefaultDirTemplates are the folder-name defaults of earlier releases.
// A vault still on one moves to DefaultDirTemplate on unlock.
var OldDefaultDirTemplates = []string{"log_{date}_{time}_{stage}"}

// IsOldDefaultDirTemplate reports whether tmpl is an earlier release's
// folder-name default (and so safe to move to DefaultDirTemplate).
func IsOldDefaultDirTemplate(tmpl string) bool {
	for _, t := range OldDefaultDirTemplates {
		if tmpl == t {
			return true
		}
	}
	return false
}

// StageWork is the stage recorded for an interactive (single-device) session:
// it is work being done by hand, so its logs read the same as a batch run
// taken 作業中.
const StageWork = "work"

// Placeholders supported in the name template:
//
//	{host}   device name
//	{ip}     device host/IP
//	{os}     OS type key
//	{group}  group (company)
//	{site}   site / location
//	{role}   role
//	{stage}  run stage (before / during / after)
//	{date}   yyyymmdd
//	{time}   hhmmss
//	{hhmm}   hhmm
func expandName(tmpl string, f Fields, now time.Time) string {
	if f.Stage != "" && !strings.Contains(tmpl, "{stage}") {
		ext := filepath.Ext(tmpl)
		tmpl = strings.TrimSuffix(tmpl, ext) + "_{stage}" + ext
	}
	vals := map[string]string{
		"{host}":  sanitize(f.Host),
		"{ip}":    sanitize(f.IP),
		"{os}":    sanitize(f.OS),
		"{group}": sanitize(f.Group),
		"{site}":  sanitize(f.Site),
		"{role}":  sanitize(f.Role),
		"{stage}": sanitize(f.Tokens.Token(f.Stage)),
		"{date}":  now.Format("20060102"),
		"{time}":  now.Format("150405"),
		"{hhmm}":  now.Format("1504"),
	}
	name := expand(dropEmpty(tmpl, vals), vals)
	ext := filepath.Ext(name)
	base := trimNameEnds(strings.TrimSuffix(name, ext), "_")
	name = base + ext
	if base == "" {
		name = sanitize(f.Host) + ".txt"
	}
	return name
}

// separators are the characters a template uses between placeholders; one of
// them goes away together with an empty placeholder.
const separators = "_-. "

// dropEmpty removes from tmpl every placeholder whose value is empty (a
// device with no site or role, a run with no stage), together with ONE
// adjacent separator — the one before it, or the one after it when the
// placeholder opens the name — so "{host}_{site}_{stage}_{date}" for a device
// without a site reads "r1_before_20261009", not "r1__before_20261009", and
// "{site}-{host}" reads "r1". Placeholders with values, and everything the
// user typed between them, are left exactly as written. Optional labels are
// never required for this: an empty one simply drops out of the name.
func dropEmpty(tmpl string, vals map[string]string) string {
	for ph, v := range vals {
		if v != "" {
			continue
		}
		for {
			i := strings.Index(tmpl, ph)
			if i < 0 {
				break
			}
			j := i + len(ph)
			switch {
			case i > 0 && strings.ContainsRune(separators, rune(tmpl[i-1])):
				tmpl = tmpl[:i-1] + tmpl[j:]
			case j < len(tmpl) && strings.ContainsRune(separators, rune(tmpl[j])):
				tmpl = tmpl[:i] + tmpl[j+1:]
			default:
				tmpl = tmpl[:i] + tmpl[j:]
			}
		}
	}
	return tmpl
}

// expand substitutes every placeholder in vals.
func expand(tmpl string, vals map[string]string) string {
	pairs := make([]string, 0, 2*len(vals))
	for ph, v := range vals {
		pairs = append(pairs, ph, v)
	}
	return strings.NewReplacer(pairs...).Replace(tmpl)
}

// CleanRoot is the log folder as typed, without the spaces and quotation
// marks around it: Explorer's 「パスのコピー」 gives "D:\logs" in quotes,
// and pasted as it is that names no folder Windows can create.
func CleanRoot(root string) string {
	for {
		s := strings.TrimSpace(root)
		s = strings.TrimPrefix(strings.TrimSuffix(s, `"`), `"`)
		s = strings.TrimPrefix(strings.TrimSuffix(s, `'`), `'`)
		if s == root {
			return s
		}
		root = s
	}
}

// CheckRoot makes sure logs can be written under root: the folder exists or
// can be created, and a file can be made in it. The settings refuse a log
// folder that fails here, rather than every later run failing on it.
func CheckRoot(root string) error {
	dir := ResolveRoot(root)
	// A name Windows cannot make is refused before trying, with the reason
	// in words: MkdirAll would answer in Windows' own English, or quietly
	// make another folder ("logs." becomes "logs").
	if why := RootNameProblem(root); why != "" {
		return fmt.Errorf("ログの保存先フォルダ「%s」を作れません: %s", printable(dir), why)
	}
	if why := RootPlaceProblem(dir); why != "" {
		return fmt.Errorf("ログの保存先フォルダ「%s」は使えません: %s", printable(dir), why)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("ログの保存先フォルダ「%s」を作れません: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, ".palaterm-check-*")
	if err != nil {
		return fmt.Errorf("ログの保存先フォルダ「%s」に書き込めません: %w", dir, err)
	}
	name := f.Name()
	f.Close()
	_ = os.Remove(name)
	return nil
}

// RootNameProblem says why Windows cannot make a folder of the log root as
// typed ("" when every part of it is a usable name): a character Windows
// refuses (< > : " | ? *, a colon after the drive), a control character,
// a reserved device name (CON, PRN, AUX, NUL, COM1–9, LPT1–9, with or
// without an extension), or a part ending in a space or a period. Both
// \ and / separate the parts; the drive or \\server\share in front is left
// as it is.
func RootNameProblem(root string) string {
	root = CleanRoot(root)
	rest := root
	// The drive (C:) or share (\\server\share) in front.
	if len(rest) >= 2 && rest[1] == ':' && (rest[0]|0x20) >= 'a' && (rest[0]|0x20) <= 'z' {
		rest = rest[2:]
		// "C:logs" and "C:" name a folder relative to that drive's current
		// directory, which this tool has no say over; ResolveRoot would join
		// it under the exe folder and Windows then refuses the path.
		if rest == "" {
			return fmt.Sprintf("ドライブ名だけでは指定できません（例: %s\\logs）", root[:2])
		}
		if rest[0] != '\\' && rest[0] != '/' {
			return fmt.Sprintf("「%s」はドライブ名の直後に \\ がありません（例: %s\\%s）", root, root[:2], rest)
		}
	} else if strings.HasPrefix(rest, `\\`) || strings.HasPrefix(rest, `//`) {
		parts := strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || r == '/' })
		if len(parts) < 2 {
			return "共有フォルダは \\\\サーバー名\\共有名 の形で指定してください"
		}
		rest = strings.Join(parts[2:], `\`)
	}
	for _, part := range strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || r == '/' }) {
		if part == "." || part == ".." {
			continue
		}
		if strings.ContainsFunc(part, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return "制御文字（改行・タブなど）が含まれています"
		}
		var bad []string
		for _, r := range part {
			if strings.ContainsRune(`<>:"|?*`, r) && !slices.Contains(bad, string(r)) {
				bad = append(bad, string(r))
			}
		}
		if len(bad) > 0 {
			return fmt.Sprintf("「%s」に Windows のフォルダ名に使えない文字 %s があります（< > : \" | ? * は使えません）", part, strings.Join(bad, " "))
		}
		if strings.HasSuffix(part, " ") || strings.HasSuffix(part, ".") {
			return fmt.Sprintf("「%s」のように末尾が空白やピリオドの名前は Windows では作れません", part)
		}
		stem, _, _ := strings.Cut(part, ".")
		if reservedName(strings.TrimRight(stem, " ")) {
			return fmt.Sprintf("「%s」は Windows の予約名（CON・PRN・AUX・NUL・COM1〜9・LPT1〜9）のため使えません", part)
		}
	}
	return ""
}

// RootPlaceProblem says why a resolved log root (see ResolveRoot) must not
// be the log folder, "" when it may: the root of a drive, the exe's own
// folder, or the data\ and export\ folders under it (or anything inside
// them). Everything under the log root is opened, compared and listed as a
// log, so a root that wide would reach the vault and the exports (review
// 2026-11-01, A-12).
func RootPlaceProblem(dir string) string {
	dir = filepath.Clean(dir)
	if filepath.Dir(dir) == dir && !strings.HasPrefix(dir, `\\`) {
		return "ドライブ直下は指定できません。ログ専用のフォルダを指定してください（例: " + dir + "logs）"
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	exeDir := filepath.Clean(filepath.Dir(exe))
	if strings.EqualFold(dir, exeDir) {
		return "PalaTerm.exe のあるフォルダそのものは指定できません。ログ専用のフォルダ（例: logs）を指定してください"
	}
	for _, sub := range []string{"data", "export"} {
		if sameOrUnder(dir, filepath.Join(exeDir, sub)) {
			return "PalaTerm.exe の data・export フォルダの中は指定できません。ログ専用のフォルダ（例: logs）を指定してください"
		}
	}
	return ""
}

// sameOrUnder: dir is base or a folder inside it (case-insensitive, as
// Windows paths are).
func sameOrUnder(dir, base string) bool {
	d, b := strings.ToLower(filepath.Clean(dir)), strings.ToLower(filepath.Clean(base))
	return d == b || strings.HasPrefix(d, b+string(filepath.Separator))
}

// printable shows a path in a message with its control characters as □
// (a line break would split the message).
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '□'
		}
		return r
	}, s)
}

// ResolveRoot makes a relative log root absolute against the executable's
// folder (the tool is portable, so "logs" means "<exe dir>\logs" — never the
// process working directory, which depends on how the exe was launched).
func ResolveRoot(root string) string {
	root = CleanRoot(root)
	if root == "" {
		root = "logs"
	}
	if filepath.IsAbs(root) {
		return root
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), root)
	}
	return root
}

// Write saves transcript under dir using the template, returning the full path.
// The run's timestamp is passed in so all logs in one batch share a folder time.
// An existing file is never overwritten: a 予約 puts every round into one
// folder, and a template without {time} names the same file each round, so
// the later one gets "_2", "_3", … before the extension.
func Write(dir, tmpl string, f Fields, transcript string, now time.Time) (string, error) {
	path, fh, err := create(dir, tmpl, f, now)
	if err != nil {
		return "", err
	}
	_, err = fh.WriteString(transcript)
	if cerr := fh.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	return path, nil
}

// Claim creates the empty file Write would have written and returns its
// path: a batch device's log is named when its connection starts and then
// filled as the output arrives (see Stream), so the name — "_2" and all —
// has to be taken before the first byte. The caller removes the file if
// nothing ever goes into it.
func Claim(dir, tmpl string, f Fields, now time.Time) (string, error) {
	path, fh, err := create(dir, tmpl, f, now)
	if err != nil {
		return "", err
	}
	if err := fh.Close(); err != nil {
		return "", err
	}
	return path, nil
}

// ClaimPath is Claim for a path already built (the terminal window's log,
// named into the group's work folder): the empty file at path, or at the
// first free path_2, path_3, … (before the extension), created with
// O_EXCL so two windows opened at once never share one file — UniquePath
// only looked, and both took the same free name (review 2026-12-10). The
// caller removes the file if nothing ever goes into it.
func ClaimPath(path string) (string, error) {
	path, fh, err := createAt(path)
	if err != nil {
		return "", err
	}
	if err := fh.Close(); err != nil {
		return "", err
	}
	return path, nil
}

// create makes a new file under the template's name, never an existing one.
func create(dir, tmpl string, f Fields, now time.Time) (string, *os.File, error) {
	return createAt(Path(dir, tmpl, f, now))
}

// createAt makes a new file at path, or path_2, path_3, …, never an
// existing one.
func createAt(path string) (string, *os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", nil, err
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for i := 2; ; i++ {
		fh, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			return path, fh, nil
		}
		if !os.IsExist(err) || i > 9999 {
			return "", nil, err
		}
		path = fmt.Sprintf("%s_%d%s", base, i, ext)
	}
}

// Path returns the file Write would create, without writing it — for a
// transcript that is rewritten in place while it grows (the interactive
// window's autosave) the name must be fixed once, at connect time.
func Path(dir, tmpl string, f Fields, now time.Time) string {
	return filepath.Join(ResolveRoot(dir), expandName(tmpl, f, now))
}

// UniquePath returns path when no file is there yet, otherwise the first
// of path_2, path_3, … (before the extension) that is free. For a log that
// is opened on its first byte (Stream) in a folder shared by several
// sessions: a second session of the same device must not append to the
// first one's file when the name template has no {time}.
func UniquePath(path string) string {
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	p := path
	for i := 2; i < 10000; i++ {
		if _, err := os.Stat(p); err != nil {
			return p
		}
		p = fmt.Sprintf("%s_%d%s", base, i, ext)
	}
	return p
}

// RunDir builds the per-run output folder from tmpl (DefaultDirTemplate when
// empty) and makes it unique: a template without {time} can name the same
// folder twice in a day, and the second run then gets "_2", "_3", … rather
// than mixing its logs and overwriting the first run's summary.
func RunDir(root, tmpl, group, stage string, tok StageTokens, now time.Time) string {
	base := runDirBase(root, tmpl, group, stage, tok, now)
	dir := base
	// Only a folder that is there moves on to the next number. Any other
	// answer (a name Windows refuses, a share that is gone) ends the search:
	// waiting for "not exist" from a path that can never exist looped
	// forever, and the batch hung before its first device with no way to
	// stop it. Whoever creates the folder then reports the real error.
	for i := 2; i < 10000; i++ {
		if _, err := os.Stat(dir); err != nil {
			return dir
		}
		dir = fmt.Sprintf("%s_%d", base, i)
	}
	return dir
}

// runDirBase is the run folder's path before any "_2" is added.
func runDirBase(root, tmpl, group, stage string, tok StageTokens, now time.Time) string {
	if strings.TrimSpace(tmpl) == "" {
		tmpl = DefaultDirTemplate
	}
	stageTok := ""
	if stage != "" {
		stageTok = tok.Token(stage)
	}
	vals := map[string]string{
		"{group}": sanitize(group),
		"{stage}": sanitize(stageTok),
		"{date}":  now.Format("20060102"),
		"{time}":  now.Format("150405"),
		"{hhmm}":  now.Format("1504"),
	}
	// An empty {group} / {stage} drops out with one neighbouring separator
	// (see dropEmpty), so "{date}_{time}_{group}_{stage}" with neither is
	// "20261009_123456".
	name := trimNameEnds(expand(dropEmpty(tmpl, vals), vals), "_. ")
	if name == "" {
		name = now.Format("20060102_150405")
	}
	return filepath.Join(ResolveRoot(root), name)
}

// ClaimRunDir is RunDir that also creates the folder, atomically: two
// terminal windows to devices of one group opened in the same second both
// found the name free and shared the folder, the second summary replacing
// the first in 実行履歴. os.Mkdir fails for whichever comes second, which
// then takes the next number. Falls back to RunDir's answer if the folder
// cannot be created at all (the log write reports that error).
func ClaimRunDir(root, tmpl, group, stage string, tok StageTokens, now time.Time) string {
	base := runDirBase(root, tmpl, group, stage, tok, now)
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		return base
	}
	dir := base
	for i := 2; i < 1000; i++ {
		err := os.Mkdir(dir, 0o755)
		if err == nil {
			return dir
		}
		if !os.IsExist(err) {
			return dir
		}
		dir = fmt.Sprintf("%s_%d", base, i)
	}
	return dir
}

// reservedName reports whether w (with or without an extension) is a name
// Windows refuses as a file or folder: CON, PRN, AUX, NUL, COM1–9, LPT1–9.
func reservedName(w string) bool {
	base := strings.ToUpper(w)
	if i := strings.Index(base, "."); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
		return true
	}
	return false
}

// trimNameEnds is strings.Trim(name, cutset) that gives back the "_"
// sanitize put after a reserved name when the trim took it off again: a
// template of the device or group name alone ("{host}.log", "{group}") for a
// device or group "CON" made "CON.log" / "CON" — the console, not a file
// (review 2026-12-10). Only the first and the last part of the path are
// touched (the trim reaches no other), and only one the trim made reserved:
// a name typed reserved into the template itself is left for
// CheckTemplates to refuse, as before. "_" goes before the part's first dot
// ("CON_", "CON_.x").
func trimNameEnds(name, cutset string) string {
	out := strings.Trim(name, cutset)
	if out == name {
		return out
	}
	isSep := func(r rune) bool { return r == '/' || r == '\\' }
	fix := func(part string) string {
		if j := strings.Index(part, "."); j >= 0 {
			return part[:j] + "_" + part[j:]
		}
		return part + "_"
	}
	// The last part.
	ol, nl := strings.LastIndexFunc(out, isSep)+1, strings.LastIndexFunc(name, isSep)+1
	if p := out[ol:]; p != "" && reservedName(p) && !reservedName(name[nl:]) {
		out = out[:ol] + fix(p)
	}
	// The first part, when it is another.
	if of := strings.IndexFunc(out, isSep); of >= 0 {
		nf := strings.IndexFunc(name, isSep)
		if p := out[:of]; p != "" && nf >= 0 && reservedName(p) && !reservedName(name[:nf]) {
			out = fix(p) + out[of:]
		}
	}
	return out
}

// sanitize makes a device's value usable in a file or folder name: the
// characters Windows refuses become "_", and a name Windows reserves (a
// device called "CON" or "COM1") gets one appended — "CON_" is a file,
// "CON" is the console (review 2026-11-07 F-C-7).
func sanitize(s string) string {
	repl := func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', ' ':
			return '_'
		}
		return r
	}
	out := strings.Map(repl, s)
	// A value made only of dots ("." / "..") would name the folder itself
	// or its parent: a group or site ".." in a nested template wrote the
	// log outside the log folder (review 2026-11-23).
	if out != "" && strings.Trim(out, ".") == "" {
		out = strings.Repeat("_", len(out))
	}
	if reservedName(out) {
		out += "_"
	}
	return out
}

// CheckTemplates refuses a log file name template or a run folder template
// that cannot make a usable name: expanded with sample values, each part
// of the path must be a name Windows accepts (no control characters or
// the characters it refuses, no reserved name, no "." / ".."). Checked when
// the settings are saved, not found out by every run (review 2026-11-07
// B-B6). An empty template is the default and passes.
func CheckTemplates(fileTmpl, dirTmpl string) error {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	if t := strings.TrimSpace(fileTmpl); t != "" {
		// With a stage and without: a template with no {stage} gets
		// "_<stage>" appended for a staged run, and a run with none keeps
		// the name as it is.
		for _, stage := range []string{"before", ""} {
			f := Fields{Host: "lab-sw1", IP: "192.0.2.1", OS: "generic", Group: "lab", Site: "site", Role: "role", Stage: stage, Tokens: DefaultStageTokens}
			if err := checkNameParts(expandName(t, f, now)); err != nil {
				return fmt.Errorf("ログファイル名の書式%w", err)
			}
		}
	}
	if t := strings.TrimSpace(dirTmpl); t != "" {
		vals := map[string]string{
			"{group}": "lab", "{stage}": "before",
			"{date}": now.Format("20060102"), "{time}": now.Format("150405"), "{hhmm}": now.Format("1504"),
		}
		if err := checkNameParts(strings.Trim(expand(dropEmpty(t, vals), vals), "_. ")); err != nil {
			return fmt.Errorf("ログフォルダ名の書式%w", err)
		}
	}
	return nil
}

// checkNameParts checks every path part of an expanded template name.
func checkNameParts(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("が空の名前になります（{host} や {date} などを入れてください）")
	}
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == "." || part == ".." {
			return fmt.Errorf("に「%s」は使えません", part)
		}
		for _, r := range part {
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("に制御文字（改行・タブなど）が含まれています")
			}
			if strings.ContainsRune(`:*?"<>|`, r) {
				return fmt.Errorf("に Windows のファイル名に使えない文字（%c）が含まれています", r)
			}
		}
		if reservedName(part) {
			return fmt.Errorf("の「%s」は Windows の予約名のため使えません", part)
		}
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return fmt.Errorf("の「%s」は末尾のドットや空白のため使えません", part)
		}
	}
	return nil
}
