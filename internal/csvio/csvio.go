// Package csvio converts the device inventory to and from CSV, so devices can
// be bulk-edited in Excel/spreadsheets (as the legacy tool allowed).
//
// Written for the person filling it in: one value per column, never several
// packed into one cell. Each jump host is a run of its own columns —
// bastion1Host, bastion1Port, bastion1Username, … then bastion2… — written
// for every hop in use and at least the first, so a jump host can be added
// in Excel. The columns are ordered as one fills them in: the device, how to
// log in, then the jump hosts. A Japanese export (lang "ja") has Japanese
// headers (「機器名」「IPアドレス」「踏み台1_ホスト」…) and words for the
// fixed values (SSH / シリアル, パスワード / 公開鍵, はい / いいえ); import
// accepts either language for both.
//
// Older CSVs still import: the single "bastions" column of v1.6.4 and before
// ("method:host:port:user:pass:auth:keyfile | …"), its "bastionExtras" JSON
// column (v1.5.16 and before) and the per-hop extras columns of v1.5.17–
// v1.6.4. (v1.6.4 and before read only the packed column: a CSV written
// here loses its jump hosts there.) A file saved again as Shift_JIS (Excel's
// plain 「CSV（コンマ区切り）」) is read as such. Passwords are written in
// clear text — treat exported CSV as sensitive and delete it after re-import.
package csvio

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kojio145/palaterm/internal/model"
	"golang.org/x/text/encoding/japanese"
)

// col is one CSV column: its key (the English header) and its Japanese header.
type col struct{ key, ja string }

// deviceCols are the device's own columns, in the order they are filled in.
var deviceCols = []col{
	{"name", "機器名"}, {"group", "グループ"}, {"site", "拠点"}, {"role", "役割"},
	{"host", "IPアドレス"}, {"conn", "接続方式"}, {"port", "ポート"},
	{"serialPort", "シリアルポート"}, {"baud", "ボーレート"},
	{"osType", "OSタイプ"}, {"commandSet", "コマンドセット"}, {"enabled", "有効"},
	{"useGroupCreds", "グループ既定の認証情報を使う"},
	{"username", "ユーザー名"}, {"password", "パスワード"}, {"enablePassword", "enableパスワード"},
	{"authMethod", "認証方式"}, {"keyFile", "鍵ファイル"}, {"keyPassphrase", "鍵パスフレーズ"},
	{"legacyAlgos", "旧暗号を許可"}, {"encoding", "文字コード"}, {"useMyBastion", "自分の踏み台を使う"}, {"bastionMode", "踏み台の通り方"},
	{"cli", "CLIを使う"}, {"gui", "GUIを使う"}, {"guiScheme", "GUIの方式"}, {"guiPort", "GUIポート"},
	{"termColor", "端末の色"},
}

// hopFields are one jump host's columns (prefixed bastion<n> / 踏み台<n>_).
var hopFields = []col{
	{"Method", "接続方式"}, {"Host", "ホスト"}, {"Port", "ポート"},
	{"Username", "ユーザー名"}, {"Password", "パスワード"},
	{"AuthMethod", "認証方式"}, {"KeyFile", "鍵ファイル"}, {"KeyPassphrase", "鍵パスフレーズ"},
	{"LegacyAlgos", "旧暗号を許可"}, {"JumpCommand", "ジャンプコマンド"},
}

func hopKey(n int, f col) string { return "bastion" + strconv.Itoa(n) + f.key }
func hopJa(n int, f col) string  { return "踏み台" + strconv.Itoa(n) + "_" + f.ja }

// BOM is the UTF-8 byte order mark every exported CSV starts with: without
// it Excel on a Japanese Windows opens the file as Shift_JIS and every
// group name and site reads as mojibake. Import strips it again.
const BOM = "\ufeff"

// cellOut guards a value against spreadsheet formula injection: one that
// starts like a formula (= + - @, a tab or CR) — say a device name or site
// typed by someone else, opened later in Excel — gets a leading apostrophe,
// so Excel shows it as text instead of running it. A value that itself
// starts with an apostrophe gets one too, so cellIn can always strip exactly
// one and every value reads back as it was written.
func cellOut(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r'", rune(v[0])) {
		return "'" + v
	}
	return v
}

// cellIn undoes cellOut.
func cellIn(v string) string { return strings.TrimPrefix(v, "'") }

// Export renders devices as CSV text with English headers and values.
func Export(devices []model.Device) (string, error) { return ExportLang(devices, "en") }

// ExportLang renders devices as CSV text; lang "ja" writes Japanese headers
// and words for the fixed values.
func ExportLang(devices []model.Device, lang string) (string, error) {
	ja := lang == "ja"
	var buf bytes.Buffer
	buf.WriteString(BOM)
	w := csv.NewWriter(&buf)
	hops := 1 // always room to add a jump host in Excel
	for i := range devices {
		d := devices[i]
		d.NormalizeBastions()
		hops = max(hops, len(d.Bastions))
	}
	var head []string
	for _, c := range deviceCols {
		head = append(head, pick(ja, c.ja, c.key))
	}
	for n := 1; n <= hops; n++ {
		for _, f := range hopFields {
			head = append(head, pick(ja, hopJa(n, f), hopKey(n, f)))
		}
	}
	if err := w.Write(head); err != nil {
		return "", err
	}
	for i := range devices {
		d := devices[i]
		d.NormalizeBastions()
		rec := []string{
			d.Name, d.Group, d.Site, d.Role,
			d.Host, connOut(string(d.Conn), ja), itoa(d.Port),
			d.SerialPort, itoa(d.Baud),
			d.OSType, d.CommandSet, boolOut(d.Enabled, ja),
			boolOut(d.UseGroupCreds, ja),
			d.Username, d.Password, d.EnablePassword,
			authOut(string(d.AuthMethod), ja), d.KeyFile, d.KeyPassphrase,
			boolOut(d.LegacyAlgos, ja), encOut(d.Encoding), boolOut(d.UseMyBastion, ja), modeOut(d.BastionMode, len(d.Bastions) > 0 || d.UseMyBastion, ja),
			boolOut(!d.CLIOff, ja), boolOut(d.GUIOn, ja), d.EffectiveGUIScheme(), itoa(d.GUIPort),
			termColorOut(d.TermColor, ja),
		}
		for n := 0; n < hops; n++ {
			if n < len(d.Bastions) {
				b := d.Bastions[n]
				rec = append(rec, connOut(string(b.Method), ja), b.Host, itoa(b.Port), b.Username, b.Password,
					authOut(string(b.AuthMethod), ja), b.KeyFile, b.KeyPassphrase, boolOut(b.LegacyAlgos, ja), b.JumpCommand)
			} else {
				rec = append(rec, make([]string, len(hopFields))...)
			}
		}
		for i := range rec {
			rec[i] = cellOut(rec[i])
		}
		if err := w.Write(rec); err != nil {
			return "", err
		}
	}
	w.Flush()
	return buf.String(), w.Error()
}

func pick(ja bool, a, b string) string {
	if ja {
		return a
	}
	return b
}

// Import parses CSV text (with header) into devices. Column order follows the
// header names (English or Japanese), so users may reorder or omit optional
// columns.
func Import(text string) ([]model.Device, error) {
	ds, _, err := ImportInfo(text)
	return ds, err
}

// ImportInfo is Import that also names the device columns the file does
// not have (by their English key): a file from an older PalaTerm leaves
// those at their defaults, and an import that replaces existing devices
// should say so.
func ImportInfo(text string) ([]model.Device, []string, error) {
	ds, missing, _, err := ImportKept(text)
	return ds, missing, err
}

// KeptColumns are the device columns whose absence keeps an existing
// device's value on a re-import (bundle.Apply), like 端末の色 and 文字コード:
// a column deleted in Excel used to turn 有効 back on, put the device on the
// generic OS type, drop its command set and jump hosts… "bastions" stands
// for every jump-host column (per hop, or the packed one of v1.6.4).
// (review 2026-12-04 A-8)
var KeptColumns = []string{"site", "role", "host", "conn", "port", "serialPort", "baud",
	"osType", "commandSet", "enabled", "useGroupCreds", "authMethod", "legacyAlgos",
	"bastionMode", "bastions"}

// ImportKept is ImportInfo that also names the KeptColumns the file does
// not have.
func ImportKept(text string) ([]model.Device, []string, []string, error) {
	ds, has, err := importWith(text)
	if err != nil {
		return nil, nil, nil, err
	}
	var missing, kept []string
	// termColor / encoding: an older file keeps the devices' values (bundle).
	for _, key := range []string{"useMyBastion", "cli", "gui", "guiScheme", "guiPort", "termColor", "encoding"} {
		if !has(key) {
			missing = append(missing, key)
		}
	}
	for _, key := range KeptColumns {
		if key == "bastions" {
			hops := has("bastions")
			for n := 1; n <= model.MaxBastions; n++ {
				for _, f := range hopFields {
					hops = hops || has(hopKey(n, f))
				}
			}
			if !hops {
				kept = append(kept, key)
			}
		} else if !has(key) {
			kept = append(kept, key)
		}
	}
	return ds, missing, kept, nil
}

func importWith(text string) ([]model.Device, func(string) bool, error) {
	if !utf8.ValidString(text) {
		// Saved again by Excel as 「CSV（コンマ区切り）」: Shift_JIS, and
		// every Japanese header and value would otherwise be unreadable.
		dec, err := japanese.ShiftJIS.NewDecoder().String(text)
		if err != nil || strings.ContainsRune(dec, utf8.RuneError) {
			return nil, nil, fmt.Errorf("文字コードを読み取れません。Excel では「CSV UTF-8（コンマ区切り）」で保存してください")
		}
		text = dec
	}
	text = strings.TrimPrefix(text, BOM)
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord = -1 // tolerate ragged rows
	rows, err := r.ReadAll()
	if err != nil {
		return nil, nil, err
	}
	if len(rows) == 0 {
		return nil, nil, fmt.Errorf("empty CSV")
	}
	// Header → column index, keyed by the lower-case English key: a Japanese
	// header is mapped to its key first.
	// Matched ignoring case in both languages (「ENABLEパスワード」).
	alias := map[string]string{}
	for _, c := range deviceCols {
		alias[strings.ToLower(c.ja)] = strings.ToLower(c.key)
	}
	for n := 1; n <= model.MaxBastions; n++ {
		for _, f := range hopFields {
			alias[strings.ToLower(hopJa(n, f))] = strings.ToLower(hopKey(n, f))
		}
	}
	// A device column twice (an English and a Japanese export merged in
	// Excel: "password" and 「パスワード」) is refused rather than the
	// right-hand one silently winning — empty, it imported a device without
	// its password. Columns PalaTerm does not read may repeat.
	known := map[string]bool{"bastions": true, "bastionextras": true}
	for _, c := range deviceCols {
		known[strings.ToLower(c.key)] = true
	}
	for n := 1; n <= model.MaxBastions; n++ {
		for _, f := range hopFields {
			known[strings.ToLower(hopKey(n, f))] = true
		}
	}
	idx := map[string]int{}
	for i, name := range rows[0] {
		h := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(name, BOM)))
		if k, ok := alias[h]; ok {
			h = k
		}
		if j, dup := idx[h]; dup && known[h] {
			return nil, nil, fmt.Errorf("1 行目（見出し）に「%s」の列が 2 つあります（%d 列目と %d 列目）", strings.TrimSpace(name), j+1, i+1)
		}
		idx[h] = i
	}
	if _, ok := idx["name"]; !ok {
		return nil, nil, fmt.Errorf("1 行目（見出し）に「機器名」（name）の列がありません")
	}
	has := func(key string) bool { _, ok := idx[strings.ToLower(key)]; return ok }
	get := func(row []string, key string) string {
		if i, ok := idx[strings.ToLower(key)]; ok && i < len(row) {
			return strings.TrimSpace(cellIn(row[i]))
		}
		return ""
	}
	// secret is get without trimming: a password may begin or end with a
	// space, and must read back as it was written.
	// Line breaks at its end (an Excel cell's) are dropped: sent at login
	// they would be a second Enter (model.TrimSecret).
	secret := func(row []string, key string) string {
		if i, ok := idx[strings.ToLower(key)]; ok && i < len(row) {
			return model.TrimSecret(cellIn(row[i]))
		}
		return ""
	}
	// The one-column-per-field jump hosts are there when any hop's host
	// column is (bastion1Host deleted in Excel leaves bastion2Host read).
	perHop := false
	for n := 1; n <= model.MaxBastions; n++ {
		perHop = perHop || has(hopKey(n, hopFields[1]))
	}

	var out []model.Device
	for _, row := range rows[1:] {
		name := get(row, "name")
		if name == "" {
			continue // skip blank lines
		}
		d := model.Device{
			Name:           name,
			Group:          get(row, "group"),
			Site:           get(row, "site"),
			Role:           get(row, "role"),
			Host:           get(row, "host"),
			Conn:           model.ConnMethod(orDefault(connIn(get(row, "conn")), "ssh")),
			Port:           atoi(get(row, "port")),
			SerialPort:     get(row, "serialPort"),
			Baud:           atoi(get(row, "baud")),
			OSType:         orDefault(get(row, "osType"), "generic"),
			CommandSet:     get(row, "commandSet"),
			AuthMethod:     model.AuthMethod(orDefault(authIn(get(row, "authMethod")), "password")),
			KeyFile:        get(row, "keyFile"),
			KeyPassphrase:  secret(row, "keyPassphrase"),
			Username:       get(row, "username"),
			Password:       secret(row, "password"),
			EnablePassword: secret(row, "enablePassword"),
			LegacyAlgos:    parseBool(get(row, "legacyAlgos"), false),
			Encoding:       encIn(get(row, "encoding")),
			Enabled:        parseBool(get(row, "enabled"), true),
			UseGroupCreds:  parseBool(get(row, "useGroupCreds"), false),
			BastionMode:    modeIn(get(row, "bastionMode")),
			UseMyBastion:   parseBool(get(row, "useMyBastion"), false),
			GUIPort:        atoi(get(row, "guiPort")),
			CLIOff:         !parseBool(get(row, "cli"), true),
			GUIOn:          parseBool(get(row, "gui"), false),
			GUIScheme:      schemeIn(get(row, "guiScheme")),
			TermColor:      termColorIn(get(row, "termColor")),
		}
		if perHop {
			// One column per jump-host field. A hop is there when its host is.
			for n := 1; n <= model.MaxBastions; n++ {
				hv := func(f int) string { return get(row, hopKey(n, hopFields[f])) }
				hs := func(f int) string { return secret(row, hopKey(n, hopFields[f])) }
				if hv(1) == "" {
					continue
				}
				d.Bastions = append(d.Bastions, model.Bastion{
					Method:        model.BastionMethod(orDefault(connIn(hv(0)), "ssh")),
					Host:          hv(1),
					Port:          atoi(hv(2)),
					Username:      hv(3),
					Password:      hs(4),
					AuthMethod:    model.AuthMethod(orDefault(authIn(hv(5)), "password")),
					KeyFile:       hv(6),
					KeyPassphrase: hs(7),
					LegacyAlgos:   parseBool(hv(8), false),
					JumpCommand:   hv(9),
				})
			}
		}
		if len(d.Bastions) == 0 && get(row, "bastions") != "" {
			// v1.6.4 and before: the packed "bastions" column, its extras in
			// the JSON column (≤ v1.5.16) or per-hop extras columns.
			d.Bastions = decodeBastions(get(row, "bastions"))
			applyBastionExtras(d.Bastions, get(row, "bastionExtras"))
			for n := range d.Bastions {
				p := "bastion" + strconv.Itoa(n+1)
				b := &d.Bastions[n]
				if has(p + "KeyPassphrase") {
					b.KeyPassphrase = get(row, p+"KeyPassphrase")
				}
				if has(p + "LegacyAlgos") {
					b.LegacyAlgos = parseBool(get(row, p+"LegacyAlgos"), false)
				}
				if has(p + "JumpCommand") {
					b.JumpCommand = get(row, p+"JumpCommand")
				}
			}
		}
		out = append(out, d)
	}
	return out, has, nil
}

// schemeIn reads a GUI scheme: http, or https (also for anything else).
func schemeIn(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "http":
		return "http"
	}
	return "" // https (the default) and anything else

}

// termColorIn reads 端末の色 by key or Japanese name; anything else is
// kept as typed so Validate names it rather than the import dropping it.
func termColorIn(v string) string {
	if c, ok := model.ParseTermColor(v); ok {
		return c
	}
	return strings.TrimSpace(v)
}

func termColorOut(v string, ja bool) string {
	if ja {
		return model.TermColorJa(v)
	}
	return v
}

// ---- the fixed values, in the words of the export's language ----

func connOut(v string, ja bool) string {
	if !ja {
		return v
	}
	switch v {
	case "ssh":
		return "SSH"
	case "telnet":
		return "Telnet"
	case "serial":
		return "シリアル"
	}
	return v
}

func connIn(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "ssh":
		return "ssh"
	case "telnet":
		return "telnet"
	case "serial", "シリアル":
		return "serial"
	}
	return strings.TrimSpace(v)
}

// modeOut writes how the jump hosts are passed through, for a device that
// has any ("shell" / "tunnel"; コマンド入力 / SSHトンネル).
func modeOut(v model.BastionMode, hops, ja bool) string {
	if !hops {
		return ""
	}
	if v == model.BastionViaTunnel {
		return pick(ja, "SSHトンネル", "tunnel")
	}
	return pick(ja, "コマンド入力", "shell")
}

func modeIn(v string) model.BastionMode {
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(v), " ", "")) {
	case "", "shell", "コマンド入力":
		return model.BastionViaShell
	case "tunnel", "sshtunnel", "sshトンネル", "トンネル":
		return model.BastionViaTunnel
	}
	return model.BastionMode(strings.TrimSpace(v)) // Validate names it
}

// encOut writes the device's character set: empty for UTF-8 (the default,
// so a file from before the column looks the same), "Shift_JIS" otherwise.
func encOut(v string) string {
	if v == model.EncodingSJIS {
		return "Shift_JIS"
	}
	return ""
}

// encIn reads a character set cell in any of its spellings; a value that
// is none of them is kept as typed so Validate can name it.
func encIn(v string) string {
	if e, ok := model.NormalizeEncoding(v); ok {
		return e
	}
	return strings.TrimSpace(v)
}

func authOut(v string, ja bool) string {
	if !ja {
		return v
	}
	switch v {
	case "password", "":
		return "パスワード"
	case "publickey":
		return "公開鍵"
	}
	return v
}

func authIn(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "password", "パスワード":
		return "password"
	case "publickey", "公開鍵", "鍵":
		return "publickey"
	}
	return strings.TrimSpace(v)
}

func boolOut(b, ja bool) string {
	switch {
	case ja && b:
		return "はい"
	case ja:
		return "いいえ"
	case b:
		return "true"
	}
	return "false"
}

// ---- the packed "bastions" column of v1.6.4 and before (import only) ----

func decodeBastions(s string) []model.Bastion {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var out []model.Bastion
	for _, hop := range strings.Split(s, "|") {
		// keyfile is the last field, so SplitN lets a Windows path's own
		// colons ("C:\Users\...") survive the round trip.
		f := strings.SplitN(hop, ":", 7)
		g := func(i int) string {
			if i < len(f) {
				return strings.TrimSpace(f[i])
			}
			return ""
		}
		b := model.Bastion{
			Method:     model.BastionMethod(g(0)),
			Host:       g(1),
			Port:       atoi(g(2)),
			Username:   g(3),
			Password:   g(4),
			AuthMethod: model.AuthMethod(g(5)),
			KeyFile:    g(6),
		}
		if b.Host != "" && b.Method != model.BastionNone {
			out = append(out, b)
		}
		if len(out) >= model.MaxBastions {
			break
		}
	}
	return out
}

// bastionExtra is the per-hop part the packed column could not carry, as
// the JSON "bastionExtras" column of v1.5.16 and before wrote it.
type bastionExtra struct {
	KeyPassphrase string `json:"keyPassphrase,omitempty"`
	LegacyAlgos   bool   `json:"legacyAlgos,omitempty"`
	JumpCommand   string `json:"jumpCommand,omitempty"`
}

// applyBastionExtras merges the old JSON "bastionExtras" column into the
// decoded hops by position. A malformed or absent column leaves them as is.
func applyBastionExtras(bs []model.Bastion, s string) {
	s = strings.TrimSpace(s)
	if s == "" || len(bs) == 0 {
		return
	}
	var extras []bastionExtra
	if err := json.Unmarshal([]byte(s), &extras); err != nil {
		return
	}
	for i := range bs {
		if i >= len(extras) {
			break
		}
		bs[i].KeyPassphrase = extras[i].KeyPassphrase
		bs[i].LegacyAlgos = extras[i].LegacyAlgos
		bs[i].JumpCommand = extras[i].JumpCommand
	}
}

func itoa(i int) string {
	if i == 0 {
		return ""
	}
	return strconv.Itoa(i)
}

// atoi reads a numeric cell: empty is 0 (the field's default); text that is
// no number ("2,222", "２２２２") is model.BadNumber, which Validate names,
// rather than 0 and the default port dialed in silence.
func atoi(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return model.BadNumber
	}
	return n
}

// parseBool reads a yes/no cell. The check marks a list kept by hand uses
// (✓ ✔ レ 済 〇) count as yes, a lone x (or ✗) as no (review 2026-11-07
// D-C7); anything else is def.
func parseBool(s string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "y", "on", "はい", "○", "◯", "〇", "有効", "✓", "✔", "レ", "済":
		return true
	case "false", "0", "no", "n", "off", "いいえ", "×", "無効", "x", "✗", "✘":
		return false
	}
	return def
}
func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
