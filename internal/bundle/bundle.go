// Package bundle writes and reads a "一式" (bundle) folder: the devices of one
// group — or of the whole inventory — together with the command sets and OS
// profiles those devices use, so a company's configuration can be handed to
// another PalaTerm in one piece and read back in one step.
//
// Layout of a bundle folder:
//
//	palaterm-bundle.json      manifest (this file is what the user picks on import);
//	                          also carries the groups' default credentials
//	devices.csv               csvio format, complete (passwords in clear text)
//	command-sets/<名前>.csv   "コマンド,リモート待機秒,シリアル待機秒" per line
//	os-profiles/<名前>.json   profile.Profile
//
// The manifest lists the exact files that belong to the bundle, so a folder
// that is exported into repeatedly never picks up stale files on import. The
// per-file formats are the ones the single-file importers accept, so a file
// taken out of a bundle still loads on its own.
//
// Nothing here touches the App lock or the Wails runtime: Select / Write /
// Read / Preview / Apply are pure so they can be tested without a window.
package bundle

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kojio145/palaterm/internal/csvio"
	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/profile"
)

// ManifestName is the file the user picks to import a bundle.
const ManifestName = "palaterm-bundle.json"

// Format identifies the manifest layout; bump when the layout changes.
const Format = "palaterm-bundle/1"

// FileRef names one command set or profile file inside the bundle. Name is
// the real name (a file name is sanitized and may not round-trip).
type FileRef struct {
	Name string `json:"name"`
	File string `json:"file"`
}

// Manifest is palaterm-bundle.json.
type Manifest struct {
	Format      string    `json:"format"`
	App         string    `json:"app"`
	ExportedAt  string    `json:"exportedAt"`
	Group       string    `json:"group"` // "" = whole inventory
	Devices     string    `json:"devices"`
	DeviceCount int       `json:"deviceCount"`
	CommandSets []FileRef `json:"commandSets"`
	OSProfiles  []FileRef `json:"osProfiles"`
	// Groups carries each exported group's default credentials (clear text,
	// like the CSV's passwords), so a device marked useGroupCreds still logs
	// in after the bundle is read elsewhere. Absent in bundles from before
	// group credentials existed.
	Groups []model.DeviceGroup `json:"groups,omitempty"`
	// DeviceCredsOmitted says the devices' own logins (username, password,
	// enable password, key passphrase) and the groups' default credentials
	// were left out on export (機器の認証情報を含めない): the receiving
	// PalaTerm keeps the credentials it has for a device the bundle updates.
	DeviceCredsOmitted bool `json:"deviceCredsOmitted,omitempty"`
	// AltRoutes carries the devices' 予備の経路, which devices.csv has no
	// columns for (jump host passwords in clear text, like the CSV's).
	// Absent in bundles from before v1.10.15.
	AltRoutes []DeviceRoutes `json:"altRoutes,omitempty"`
}

// DeviceRoutes is one device's 予備の経路 in the manifest, by the device's
// group and name (what a bundle matches a device by).
type DeviceRoutes struct {
	Group  string           `json:"group,omitempty"`
	Name   string           `json:"name"`
	Routes []model.AltRoute `json:"routes"`
}

// Contents is what a bundle carries, in memory.
type Contents struct {
	// Lang is the language devices.csv is written in ("ja": Japanese
	// headers and words; anything else: English). Not part of the bundle.
	Lang        string
	Manifest    Manifest
	Devices     []model.Device
	CommandSets []model.CommandSet
	Profiles    []profile.Profile
	// MissingColumns are device columns the CSV did not have (an older
	// file): those fields of an updated device reset to their defaults.
	MissingColumns []string
	// KeptColumns are csvio.KeptColumns the CSV did not have: an updated
	// device keeps its own values of those (review 2026-12-04 A-8).
	KeptColumns []string
}

// Select picks the devices of group (every device when group is ""), plus the
// command sets and OS profiles they reference. For the whole inventory every
// command set and profile is included, so an "all devices" bundle is a
// complete copy of the configuration (settings and host keys aside).
// noBastionCreds leaves the jump hosts' logins out (踏み台の認証情報を含めな
// い): those are each person's own key, filled in on the receiving PalaTerm
// from its 自分の踏み台認証.
func Select(inv *model.Inventory, group string, noBastionCreds bool) Contents {
	return SelectWith(inv, group, noBastionCreds, false)
}

// SelectWith is Select with noDeviceCreds too: the devices' own logins
// (username, password, enable password, key passphrase) and the groups'
// default credentials are left out (機器の認証情報を含めない — a list handed
// to a colleague, who fills them in on their side; an import leaves the
// credentials a device already has when the row's are empty), and the
// manifest says so (DeviceCredsOmitted).
func SelectWith(inv *model.Inventory, group string, noBastionCreds, noDeviceCreds bool) Contents {
	c := Contents{Manifest: Manifest{Group: group, DeviceCredsOmitted: noDeviceCreds}}
	if inv == nil {
		return c
	}
	all := group == ""
	useSet := map[string]bool{}
	useProf := map[string]bool{}
	for _, d := range inv.Devices {
		if !all && d.Group != group {
			continue
		}
		d.NormalizeBastions()
		if noBastionCreds {
			d.StripBastionCredentials()
		}
		if noDeviceCreds {
			d.Username, d.Password, d.EnablePassword, d.KeyPassphrase = "", "", "", ""
		}
		c.Devices = append(c.Devices, d)
		useSet[d.CommandSet] = true
		useProf[d.OSType] = true
	}
	for _, s := range inv.CommandSets {
		if all || useSet[s.Name] {
			c.CommandSets = append(c.CommandSets, s)
		}
	}
	for _, p := range inv.CustomProfiles {
		if all || useProf[p.Key] {
			c.Profiles = append(c.Profiles, p)
		}
	}
	for _, g := range inv.DeviceGroups {
		if all || g.Name == group {
			if noDeviceCreds {
				g = model.DeviceGroup{Name: g.Name}
			}
			c.Manifest.Groups = append(c.Manifest.Groups, model.DeviceGroup{
				Name: g.Name, Username: g.Username, Password: g.Password, EnablePassword: g.EnablePassword})
		}
	}
	return c
}

// keepCredentials fills the credentials d leaves empty from cur, the
// device it replaces: a row written without them (cells blanked by hand,
// or a 共有用 export from v1.6.5 and earlier) must not wipe what this
// PalaTerm already has. A row that says useGroupCreds does not take the
// device's own username, password and enable password over: it logs in
// with the group's, and blanking them was the point of the row (a secret
// that stays behind, unused, is one more copy of it). A jump hop takes over
// only from the hop at the same position with the same host. Reports
// whether anything was taken over. groupKept: the file has no useGroupCreds
// column, so d's is the device's own (keepMissing), which says nothing about
// the row — its blank cells keep the device's credentials as any row's do
// (review 2026-12-04 2nd B).
func keepCredentials(d *model.Device, cur model.Device, groupKept bool) bool {
	kept := false
	fill := func(dst *string, src string) {
		if *dst == "" && src != "" {
			*dst, kept = src, true
		}
	}
	if !d.UseGroupCreds || groupKept {
		fill(&d.Username, cur.Username)
		fill(&d.Password, cur.Password)
		fill(&d.EnablePassword, cur.EnablePassword)
	}
	fill(&d.KeyFile, cur.KeyFile)
	fill(&d.KeyPassphrase, cur.KeyPassphrase)
	for j := range d.Bastions {
		if j >= len(cur.Bastions) || !strings.EqualFold(d.Bastions[j].Host, cur.Bastions[j].Host) {
			continue
		}
		b, cb := &d.Bastions[j], cur.Bastions[j]
		fill(&b.Username, cb.Username)
		fill(&b.Password, cb.Password)
		fill(&b.KeyFile, cb.KeyFile)
		fill(&b.KeyPassphrase, cb.KeyPassphrase)
	}
	// The other routes' jump hosts (予備の経路), the same way: the route at
	// the same position with the same address, hop by hop.
	for r := range d.AltRoutes {
		if r >= len(cur.AltRoutes) || !strings.EqualFold(d.AltRoutes[r].Host, cur.AltRoutes[r].Host) {
			continue
		}
		hops, chops := d.AltRoutes[r].Bastions, cur.AltRoutes[r].Bastions
		for j := range hops {
			if j >= len(chops) || !strings.EqualFold(hops[j].Host, chops[j].Host) {
				continue
			}
			fill(&hops[j].Username, chops[j].Username)
			fill(&hops[j].Password, chops[j].Password)
			fill(&hops[j].KeyFile, chops[j].KeyFile)
			fill(&hops[j].KeyPassphrase, chops[j].KeyPassphrase)
		}
	}
	return kept
}

// keepMissing gives d the values cur has in the columns the file lacks
// (keep, by csvio.KeptColumns key). Reports whether any was there to keep.
func keepMissing(d *model.Device, cur model.Device, keep map[string]bool) bool {
	if len(keep) == 0 {
		return false
	}
	for k := range keep {
		switch k {
		case "site":
			d.Site = cur.Site
		case "role":
			d.Role = cur.Role
		case "host":
			d.Host = cur.Host
		case "conn":
			d.Conn = cur.Conn
		case "port":
			d.Port = cur.Port
			// The file changes the method (its conn column is there): the
			// old method's default port (22 / 23, or none written) is not
			// the new one's — the new method takes its own default. A port
			// that is not the old method's default was chosen, and stays
			// (review 2026-12-04 2nd B).
			if !keep["conn"] && d.Conn != cur.Conn {
				old := model.Device{Conn: cur.Conn}
				if cur.Port == 0 || cur.Port == old.EffectivePort() {
					d.Port = 0
				}
			}
		case "serialPort":
			d.SerialPort = cur.SerialPort
		case "baud":
			d.Baud = cur.Baud
		case "osType":
			d.OSType = cur.OSType
		case "commandSet":
			d.CommandSet = cur.CommandSet
		case "enabled":
			d.Enabled = cur.Enabled
		case "useGroupCreds":
			d.UseGroupCreds = cur.UseGroupCreds
		case "authMethod":
			d.AuthMethod = cur.AuthMethod
		case "legacyAlgos":
			d.LegacyAlgos = cur.LegacyAlgos
		case "bastionMode":
			d.BastionMode = cur.BastionMode
		case "bastions":
			d.Bastions = append([]model.Bastion(nil), cur.Bastions...)
		}
	}
	return true
}

// movedTo describes how d's address differs from cur's ("192.0.2.10 →
// 192.0.2.66"), or "" when it is the same place: the host (case aside),
// the port, the connection method, and for serial the COM port.
func movedTo(d, cur model.Device) string {
	where := func(x model.Device) string {
		w := string(x.Conn) + " " + x.Host
		if x.Conn == model.ConnSerial {
			w = string(x.Conn) + " " + x.SerialPort
		} else if x.Port > 0 {
			w += fmt.Sprintf(":%d", x.Port)
		}
		return strings.TrimSpace(w)
	}
	if strings.EqualFold(d.Host, cur.Host) && d.EffectivePort() == cur.EffectivePort() && d.Conn == cur.Conn &&
		(d.Conn != model.ConnSerial || strings.EqualFold(d.SerialPort, cur.SerialPort)) &&
		strings.EqualFold(route(d), route(cur)) {
		return ""
	}
	return where(cur) + route(cur) + " → " + where(d) + route(d)
}

// route is the way to the device through jump hosts (" via mine > ssh
// jump1:22 (tunnel)"), "" when it is reached directly: a kept password
// would go through other jump hosts as well (review 2026-12-04 A-9).
func route(x model.Device) string {
	var hops []string
	if x.UseMyBastion {
		hops = append(hops, "mine")
	}
	for _, b := range x.ActiveBastions() {
		hops = append(hops, fmt.Sprintf("%s %s:%d", b.Method, b.Host, b.EffectivePort()))
	}
	if len(hops) == 0 {
		return ""
	}
	r := " via " + strings.Join(hops, " > ")
	if x.BastionMode == model.BastionViaTunnel {
		r += " (tunnel)"
	}
	return r
}

// FileNameSafe turns s into one plain file (or folder) name: the characters
// Windows forbids become "_", as do the names that would leave the folder
// ("..", ".") or that Windows reserves (CON, COM1…); a trailing dot or space
// (dropped by Windows, so "a." and "a" would collide) goes too.
func FileNameSafe(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			return '_'
		}
		if r < 0x20 {
			return '_'
		}
		return r
	}, s)
	s = strings.TrimRight(s, ". ")
	if s == "" {
		return "_"
	}
	stem := s
	if i := strings.IndexByte(s, '.'); i >= 0 {
		stem = s[:i]
	}
	if reservedFileName[strings.ToUpper(stem)] {
		return "_" + s
	}
	return s
}

// reservedFileName lists the device names Windows refuses as file names,
// with or without an extension.
var reservedFileName = func() map[string]bool {
	m := map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}
	for i := 1; i <= 9; i++ {
		m[fmt.Sprintf("COM%d", i)] = true
		m[fmt.Sprintf("LPT%d", i)] = true
	}
	return m
}()

// uniqueFile returns base+ext, or base_2+ext, … so two names that sanitize
// to the same file name do not overwrite each other inside one bundle.
func uniqueFile(taken map[string]bool, base, ext string) string {
	name := base + ext
	for i := 2; taken[strings.ToLower(name)]; i++ {
		name = base + "_" + strconv.Itoa(i) + ext
	}
	taken[strings.ToLower(name)] = true
	return name
}

// FormatCommandSet renders a command set in the one-line-per-command file
// format ("コマンド,リモート待機秒,シリアル待機秒", CRLF).
func FormatCommandSet(s model.CommandSet) string {
	var b strings.Builder
	b.WriteString(csvio.BOM)
	if s.PauseOff {
		b.WriteString(directive + "pause=off\r\n")
	}
	if s.Default != nil {
		if j, err := json.Marshal(s.Default); err == nil {
			fmt.Fprintf(&b, "%sdefault=%s\r\n", directive, j)
		}
	}
	for _, c := range s.Commands {
		if c.Wait != "" {
			fmt.Fprintf(&b, "%swait=%s\r\n", directive, c.Wait)
		}
		// A command starting with "#" would read back as a comment: it
		// goes in a cmd= directive instead (review 2026-11-23).
		lead := ""
		if strings.HasPrefix(strings.TrimSpace(c.Text), "#") {
			lead = directive + "cmd="
		}
		fmt.Fprintf(&b, "%s%s,%d,%d\r\n", lead, c.Text, c.PauseSec, c.SerialSec)
	}
	return b.String()
}

// directive starts the comment lines that carry what the "command,pause,
// pause" lines cannot: "pause=off" (待機秒を使わない) for the whole set, and
// "wait=<text>" (待つ文字列) for the command on the next line, "default=
// <json>" (全行の待ち方), and "cmd=<command>,<pause>,<pause>" for a command
// that itself starts with "#". Being
// comments, an older PalaTerm (and the legacy .list reader) skips them.
const directive = "# palaterm: "

// ParseCommandSet reads the command set file format. Blank lines and lines
// starting with "#" are skipped. The command itself may contain commas: only
// the last two fields are the pause seconds, and both are optional (default
// 1 second each), so the legacy Show_Command_Pattern .list files load as-is.
// The "# palaterm: " comment lines (see directive) set PauseOff and the next
// command's Wait. The returned set has no name; the caller gives it one.
// A line that could be either (AmbiguousLine) is read as its default says;
// ParseCommandSetWith lets the caller choose.
func ParseCommandSet(data string) (model.CommandSet, error) {
	set, _, err := ParseCommandSetWith(data, nil)
	return set, err
}

// parseBundleSet reads a command set file inside a bundle the way v1.10.10
// read it: the last two numbers of a line are always its pauses. A bundle
// is PalaTerm's own export, and its import has no screen to ask about an
// ambiguous line, so a pause pair must never be sent as part of a command
// (review 2026-12-04 3rd, data A-1: "…vlan 10,3,3" among a hand-added
// line or without the BOM was read as one command).
func parseBundleSet(data string) (model.CommandSet, error) {
	set, amb, err := ParseCommandSetWith(data, nil)
	if err != nil || len(amb) == 0 {
		return set, err
	}
	asPause := make(map[int]bool, len(amb))
	for _, a := range amb {
		asPause[a.Line] = true
	}
	set, _, err = ParseCommandSetWith(data, asPause)
	return set, err
}

// AmbiguousLine is a command line whose last two numbers may be its pauses
// or part of the command: "switchport trunk allowed vlan 10,20,30" is
// "…vlan 10" with waits of 20 and 30 seconds, or the VLAN list itself
// (review 2026-12-04 2nd A-2). Line is the file's line number (1-based).
type AmbiguousLine struct {
	Line      int    `json:"line"`
	AsPause   string `json:"asPause"`   // the command when the numbers are its pauses
	PauseSec  int    `json:"pauseSec"`  // those pauses
	SerialSec int    `json:"serialSec"` //
	AsText    string `json:"asText"`    // the command when they are part of it
	Default   bool   `json:"default"`   // true: read as pauses unless told otherwise
}

// reNumberEnd: a command ending in a number that a list could go on from
// ("…vlan 10", "…vlan 1-9", "…vlan 10,20"); "ping 192.0.2.1" is not one.
var reNumberEnd = regexp.MustCompile(`(^|[\s,\-])\d+$`)

// ParseCommandSetWith is ParseCommandSet reporting the ambiguous lines.
// pauseLines, when not nil, says how each ambiguous line is read (true:
// the numbers are its pauses; a line missing from it is read as part of
// the command). With nil each takes its Default.
//
// The rule is v1.10.10's: the last two whole numbers are the pauses. A line
// is ambiguous only when that leaves a command ending in a number and its
// pauses differ from the ones the file's other lines use (the common pair:
// what PalaTerm writes is that pair on every line, so its own files never
// ask; "terminal length 0,1,1" among 1,1 lines does not either). Default:
// pauses in a file PalaTerm wrote (BOM, every line with pauses — the
// round trip), part of the command in one written by hand (nothing a
// device is sent is cut off).
func ParseCommandSetWith(data string, pauseLines map[int]bool) (model.CommandSet, []AmbiguousLine, error) {
	var set model.CommandSet
	var cmds []model.Command
	type cmdLine struct {
		line, wait string
		no         int
		explicit   bool // a cmd= line: its last two numbers are its pauses
	}
	var lines []cmdLine
	wait := ""
	bom := strings.HasPrefix(data, csvio.BOM)
	data = strings.TrimPrefix(data, csvio.BOM)
	for i, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		isCmd := false
		if d, ok := strings.CutPrefix(line, strings.TrimSpace(directive)); ok {
			d = strings.TrimSpace(d)
			switch {
			case d == "pause=off":
				set.PauseOff = true
			case strings.HasPrefix(d, "wait="):
				wait = strings.TrimSpace(strings.TrimPrefix(d, "wait="))
			case strings.HasPrefix(d, "default="):
				// Checked like the editor's own: a control character in
				// its wait text or a negative pause drops it (the
				// editor's standard then) (review 2026-12-04 B).
				var w model.WaitDefault
				if json.Unmarshal([]byte(strings.TrimPrefix(d, "default=")), &w) == nil &&
					model.CheckCommandText(w.Wait) == nil && w.PauseSec >= 0 && w.SerialSec >= 0 {
					set.Default = &w
				}
			case strings.HasPrefix(d, "cmd="):
				line = strings.TrimPrefix(d, "cmd=")
				isCmd = true
			}
			if !strings.HasPrefix(d, "cmd=") {
				continue
			}
		} else if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, cmdLine{line, wait, i + 1, isCmd})
		wait = ""
	}
	// The common pair: the pauses most of the unambiguous lines have (a
	// line without them has 1,1). Ties go to 1,1, then to the first seen.
	type pair struct{ a, b int }
	count := map[pair]int{}
	var order []pair
	allPaused := true
	for _, l := range lines {
		t, n1, n2, ok := splitPauses(l.line)
		if !ok {
			allPaused = false
			n1, n2 = 1, 1
		} else if reNumberEnd.MatchString(t) {
			continue
		}
		p := pair{n1, n2}
		if count[p] == 0 {
			order = append(order, p)
		}
		count[p]++
	}
	common := pair{1, 1}
	for _, p := range order {
		if count[p] > count[common] {
			common = p
		}
	}
	byDefault := bom && allPaused
	var amb []AmbiguousLine
	for _, l := range lines {
		text, p1, p2 := l.line, 1, 1
		if t, n1, n2, ok := splitPauses(l.line); ok {
			asPause := true
			if !l.explicit && reNumberEnd.MatchString(t) && (pair{n1, n2}) != common {
				amb = append(amb, AmbiguousLine{Line: l.no, AsPause: t, PauseSec: n1, SerialSec: n2, AsText: l.line, Default: byDefault})
				asPause = byDefault
				if pauseLines != nil {
					asPause = pauseLines[l.no]
				}
			}
			if asPause {
				text, p1, p2 = t, n1, n2
			}
		}
		if text == "" {
			continue
		}
		cmds = append(cmds, model.Command{Text: text, PauseSec: p1, SerialSec: p2, Wait: l.wait})
	}
	if len(cmds) == 0 {
		return set, amb, fmt.Errorf("有効なコマンド行がありません")
	}
	if err := model.CheckCommands(cmds); err != nil {
		return set, amb, err
	}
	set.Commands = cmds
	return set, amb, nil
}

// splitPauses splits "command,pause,pause" (the command may hold commas);
// ok is false when the last two fields are not both whole numbers.
func splitPauses(line string) (text string, p1, p2 int, ok bool) {
	parts := strings.Split(line, ",")
	if len(parts) < 3 {
		return line, 1, 1, false
	}
	n1, e1 := strconv.Atoi(strings.TrimSpace(parts[len(parts)-2]))
	n2, e2 := strconv.Atoi(strings.TrimSpace(parts[len(parts)-1]))
	if e1 != nil || e2 != nil {
		return line, 1, 1, false
	}
	return strings.TrimSpace(strings.Join(parts[:len(parts)-2], ",")), n1, n2, true
}

// WriteProfileJSON writes one profile to dir as <名前>.json and returns the
// file name used.
func WriteProfileJSON(dir string, p profile.Profile) (string, error) {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	name := FileNameSafe(p.Name) + ".json"
	return name, os.WriteFile(filepath.Join(dir, name), append(data, '\r', '\n'), 0o600)
}

// ParseProfileJSON reads one exported profile, applying the same checks the
// editor does. A missing key becomes "custom:<名前>".
func ParseProfileJSON(data []byte) (profile.Profile, error) {
	var p profile.Profile
	if err := json.Unmarshal(data, &p); err != nil {
		return p, fmt.Errorf("JSONの形式が不正です: %w", err)
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return p, fmt.Errorf("プロファイル名（name）がありません")
	}
	if strings.TrimSpace(p.Prompt) == "" {
		return p, fmt.Errorf("「showコマンド完了の目印」（prompt）がありません")
	}
	if err := model.CheckProfileSends(p); err != nil {
		return p, err
	}
	if p.Key == "" {
		p.Key = "custom:" + p.Name
	}
	return p, nil
}

// Write writes c into dir (created if needed) and returns the manifest path.
// Files from an earlier export into the same folder are overwritten when
// they have the same name and otherwise left alone — the manifest decides
// what belongs to the bundle.
func Write(dir string, c Contents, app string) (string, error) {
	setDir := filepath.Join(dir, "command-sets")
	profDir := filepath.Join(dir, "os-profiles")
	// Everything in a bundle is as private as devices.csv: a command set
	// may carry a clear-text "enable secret …" line (0o600, folders 0o700;
	// no effect on Windows, kept for every other OS the code runs on).
	for _, d := range []string{dir, setDir, profDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return "", err
		}
	}
	m := Manifest{
		Format:      Format,
		App:         app,
		ExportedAt:  time.Now().Format(time.RFC3339),
		Group:       c.Manifest.Group,
		Devices:     "devices.csv",
		DeviceCount: len(c.Devices),
		CommandSets: []FileRef{},
		OSProfiles:  []FileRef{},
		Groups:      c.Manifest.Groups,
		// The receiver's read-in keeps its own credentials where these are
		// empty; the manifest says they were left out on purpose.
		DeviceCredsOmitted: c.Manifest.DeviceCredsOmitted,
	}
	for _, d := range c.Devices {
		if len(d.AltRoutes) > 0 {
			m.AltRoutes = append(m.AltRoutes, DeviceRoutes{Group: d.Group, Name: d.Name, Routes: d.AltRoutes})
		}
	}
	text, err := csvio.ExportLang(c.Devices, c.Lang)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, m.Devices), []byte(text), 0o600); err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, s := range c.CommandSets {
		name := uniqueFile(taken, FileNameSafe(s.Name), ".csv")
		if err := os.WriteFile(filepath.Join(setDir, name), []byte(FormatCommandSet(s)), 0o600); err != nil {
			return "", err
		}
		m.CommandSets = append(m.CommandSets, FileRef{Name: s.Name, File: "command-sets/" + name})
	}
	taken = map[string]bool{}
	for _, p := range c.Profiles {
		data, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return "", err
		}
		name := uniqueFile(taken, FileNameSafe(p.Name), ".json")
		if err := os.WriteFile(filepath.Join(profDir, name), append(data, '\r', '\n'), 0o600); err != nil {
			return "", err
		}
		m.OSProfiles = append(m.OSProfiles, FileRef{Name: p.Name, File: "os-profiles/" + name})
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	// The manifest carries the groups' default credentials in clear text:
	// as private as devices.csv.
	mp := filepath.Join(dir, ManifestName)
	return mp, os.WriteFile(mp, append(data, '\r', '\n'), 0o600)
}

// File size caps: a manifest or profile JSON is a few KB, a command set a
// few hundred lines, a device CSV at most some thousands of rows. Checked
// with Stat before reading, and the read is limited anyway (a file that
// grows meanwhile).
const (
	maxJSONFile = 4 << 20
	maxCSVFile  = 64 << 20
)

// readLimited reads a file of at most limit bytes.
func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tooLarge := fmt.Errorf("ファイルが大きすぎます（上限 %d MB）", limit>>20)
	if st, err := f.Stat(); err == nil && st.Size() > limit {
		return nil, tooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, tooLarge
	}
	return data, nil
}

// Read loads a bundle from its manifest path. Every file the manifest names
// must be present and valid; a bundle is read whole or not at all.
func Read(manifestPath string) (Contents, error) {
	var c Contents
	data, err := readLimited(manifestPath, maxJSONFile)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c.Manifest); err != nil {
		return c, fmt.Errorf("目録（%s）の形式が不正です: %w", ManifestName, err)
	}
	if !strings.HasPrefix(c.Manifest.Format, "palaterm-bundle/") {
		return c, fmt.Errorf("PalaTerm の一式ではありません（format=%q）", c.Manifest.Format)
	}
	dir := filepath.Dir(manifestPath)
	in := func(rel string) (string, error) {
		// Manifest paths are relative and forward-slashed; refuse anything
		// that escapes the bundle folder.
		clean := filepath.Clean(filepath.FromSlash(rel))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("目録のパスが不正です: %s", rel)
		}
		return filepath.Join(dir, clean), nil
	}
	if c.Manifest.Devices != "" {
		p, err := in(c.Manifest.Devices)
		if err != nil {
			return c, err
		}
		text, err := readLimited(p, maxCSVFile)
		if err != nil {
			return c, fmt.Errorf("機器CSVが読めません: %w", err)
		}
		if c.Devices, c.MissingColumns, c.KeptColumns, err = csvio.ImportKept(string(text)); err != nil {
			return c, fmt.Errorf("機器CSV: %w", err)
		}
		// 予備の経路 travel in the manifest: back onto the first row with
		// that group and name.
		for _, r := range c.Manifest.AltRoutes {
			for i := range c.Devices {
				if d := &c.Devices[i]; d.Group == r.Group && d.Name == r.Name {
					if len(d.AltRoutes) == 0 {
						d.AltRoutes = r.Routes
					}
					break
				}
			}
		}
	}
	for _, ref := range c.Manifest.CommandSets {
		p, err := in(ref.File)
		if err != nil {
			return c, err
		}
		text, err := readLimited(p, maxCSVFile)
		if err != nil {
			return c, fmt.Errorf("コマンドセット「%s」が読めません: %w", ref.Name, err)
		}
		set, err := parseBundleSet(string(text))
		if err != nil {
			return c, fmt.Errorf("コマンドセット「%s」: %w", ref.Name, err)
		}
		name := strings.TrimSpace(ref.Name)
		if name == "" {
			name = strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		}
		set.Name = name
		c.CommandSets = append(c.CommandSets, set)
	}
	for _, ref := range c.Manifest.OSProfiles {
		p, err := in(ref.File)
		if err != nil {
			return c, err
		}
		data, err := readLimited(p, maxJSONFile)
		if err != nil {
			return c, fmt.Errorf("OSプロファイル「%s」が読めません: %w", ref.Name, err)
		}
		prof, err := ParseProfileJSON(data)
		if err != nil {
			return c, fmt.Errorf("OSプロファイル「%s」: %w", ref.Name, err)
		}
		c.Profiles = append(c.Profiles, prof)
	}
	return c, nil
}

// ReadDevicesCSV loads a bare devices CSV as a bundle with only devices, so
// the one import path handles both.
func ReadDevicesCSV(path string) (Contents, error) {
	data, err := readLimited(path, maxCSVFile)
	if err != nil {
		return Contents{}, err
	}
	return ReadDevicesCSVText(string(data), filepath.Base(path))
}

// ReadDevicesCSVText is ReadDevicesCSV over the file's text; name is the
// file's name for the manifest.
func ReadDevicesCSVText(text, name string) (Contents, error) {
	var c Contents
	var err error
	c.Devices, c.MissingColumns, c.KeptColumns, err = csvio.ImportKept(text)
	if err != nil {
		return c, err
	}
	c.Manifest = Manifest{Devices: name, DeviceCount: len(c.Devices)}
	return c, nil
}

// Options steer Apply.
type Options struct {
	// TargetGroup, when set, puts every imported device into that group
	// instead of the group named in the file.
	TargetGroup string
	// OverwriteShared replaces existing command sets and OS profiles of the
	// same name with the bundle's copies. Off by default: a company bundle
	// should not silently rewrite the profiles other groups depend on.
	OverwriteShared bool
}

// Summary says what Apply did (or, from Preview, would do).
type Summary struct {
	Devices        int      `json:"devices"`
	DevicesNew     int      `json:"devicesNew"`
	DevicesUpdated int      `json:"devicesUpdated"`
	Sets           int      `json:"sets"`
	SetsNew        int      `json:"setsNew"`
	SetsUpdated    int      `json:"setsUpdated"`
	SetsSkipped    int      `json:"setsSkipped"`
	Profiles       int      `json:"profiles"`
	ProfilesNew    int      `json:"profilesNew"`
	ProfilesUpd    int      `json:"profilesUpdated"`
	ProfilesSkip   int      `json:"profilesSkipped"`
	GroupsCreated  []string `json:"groupsCreated"`
	// Missing lists command sets / profiles the imported devices name that
	// exist neither in the bundle nor in the inventory (the device still
	// imports; it runs with the generic profile / no command set).
	MissingSets     []string `json:"missingSets"`
	MissingProfiles []string `json:"missingProfiles"`
	// MissingColumns: device columns the file lacks (older PalaTerm), and
	// how many existing devices the import resets them on.
	MissingColumns      []string `json:"missingColumns"`
	MissingColumnsReset int      `json:"missingColumnsReset"`
	// MissingColumnsKept: the file's missing columns (csvio.KeptColumns)
	// whose values the updated devices keep instead (review 2026-12-04 A-8);
	// MissingColumnsKeptN counts those devices.
	MissingColumnsKept  []string `json:"missingColumnsKept"`
	MissingColumnsKeptN int      `json:"missingColumnsKeptN"`
	// Rows left out: Invalid failed the device checks ("name: reason" — a
	// bad address, a username with shell syntax behind a jump host, a key
	// on a network share); Duplicate repeat a group + name already earlier
	// in the file (the first one is imported). Both used to go in silently,
	// a later duplicate overwriting the earlier row.
	Invalid   []string `json:"invalid"`
	Duplicate []string `json:"duplicate"`
	// JumpCommands lists imported rows whose jump host carries a hand-written
	// jump command ("name: command"). That text is typed into the jump host's
	// shell as it is, so the import screen shows it for a look first.
	JumpCommands []string `json:"jumpCommands"`
	// SecretCommands lists the bundle's command-set lines that type a
	// password into a command ("set: command"): shown on the import screen
	// like jump commands, since such a line sends a credential wherever
	// its author pointed it.
	SecretCommands []string `json:"secretCommands"`
	// CredsKept lists existing devices whose row left some credentials
	// empty and that therefore kept their own (see keepCredentials).
	CredsKept []string `json:"credsKept"`
	// CredsNewHost lists those of CredsKept — and, from v1.10.16, devices
	// that log in with their group's kept credentials — whose row also
	// points the device somewhere else (host, port, connection method,
	// serial port, jump hosts, a 予備の経路): the kept password would go
	// to the new address, so the import screen shows it as a warning
	// ("name: old → new", review 2026-11-23).
	CredsNewHost []string `json:"credsNewHost"`
	// SecretSteps lists the bundle's profile steps that send {password} or
	// {enable} to something other than a password prompt ("profile: ログイン
	// 手順 2: 「sername:」 → {password}", see model.SecretSteps): shown on
	// the import screen like SecretCommands.
	SecretSteps []string `json:"secretSteps"`
	// ChangeSteps lists the bundle's profile steps that type a line
	// guard.Check reads as a change ("profile: ログイン手順 3: write memory
	// （設定の保存）", see ChangeSteps): those go out on every run without
	// the change confirmation, so the import screen shows them first.
	ChangeSteps []string `json:"changeSteps"`
	// GroupNoCreds lists imported devices that log in with their group's
	// default credentials (useGroupCreds) while that group has none here
	// (a group this import created without them, or an existing one left
	// alone): the device keeps logging in with its own fields until the
	// group's are entered.
	GroupNoCreds []string `json:"groupNoCreds"`
}

// Preview reports what Apply would do without changing inv.
func Preview(inv *model.Inventory, c Contents, opt Options) Summary {
	// A deep copy: Apply also edits maps (the GUI certificate pins), which
	// a shallow copy would share with the real inventory.
	s, _ := Apply(inv.Clone(), c, opt)
	return s
}

// Apply merges c into inv. Devices match by group + name (a name only has to
// be unique within its group) and are replaced whole (a CSV row is a complete
// device), keeping the existing device's internal ID — except credentials
// the row leaves empty, which keep the existing device's (keepCredentials:
// a 共有用 export carries none). Command sets match by name; profiles by key,
// or failing that by name — in which case the existing key is kept and the
// imported devices are re-pointed at it, so nothing ends up orphaned. Existing
// shared items are left alone unless opt.OverwriteShared. Returns the summary
// and the profiles that were added or replaced (for the runtime registry).
func Apply(inv *model.Inventory, c Contents, opt Options) (Summary, []profile.Profile) {
	var s Summary
	var changed []profile.Profile
	s.GroupsCreated = []string{}
	s.MissingSets = []string{}
	s.MissingProfiles = []string{}
	s.Invalid = []string{}
	s.Duplicate = []string{}
	s.JumpCommands = []string{}
	s.SecretCommands = []string{}
	s.CredsKept = []string{}
	s.CredsNewHost = []string{}
	s.SecretSteps = []string{}
	s.ChangeSteps = []string{}
	s.GroupNoCreds = []string{}
	// A file without 端末の色 (older than v1.8.0) leaves the devices'
	// colours as they are rather than clearing them: a display preference,
	// not worth a warning. The other missing columns go back to defaults.
	// Likewise 文字コード (older than v1.9.34): a device set to Shift_JIS
	// went back to UTF-8 without a word (review 2026-11-23).
	keepTint, keepEnc := false, false
	for _, k := range c.MissingColumns {
		if k == "termColor" {
			keepTint = true
		} else if k == "encoding" {
			keepEnc = true
		} else {
			s.MissingColumns = append(s.MissingColumns, k)
		}
	}
	if s.MissingColumns == nil {
		s.MissingColumns = []string{}
	}
	keepCol := map[string]bool{}
	for _, k := range c.KeptColumns {
		keepCol[k] = true
	}
	s.MissingColumnsKept = append([]string{}, c.KeptColumns...)

	// Profiles first: they may rename keys the devices use.
	keyMap := map[string]string{}
	profByKey := map[string]int{}
	profByName := map[string]int{}
	for i, p := range inv.CustomProfiles {
		profByKey[p.Key] = i
		profByName[strings.ToLower(p.Name)] = i
	}
	for _, p := range c.Profiles {
		s.Profiles++
		for _, line := range model.SecretSteps(p) {
			s.SecretSteps = append(s.SecretSteps, p.Name+": "+line)
		}
		for _, line := range ChangeSteps(p) {
			s.ChangeSteps = append(s.ChangeSteps, p.Name+": "+line)
		}
		i, keyHit := profByKey[p.Key]
		// The same key under another name is the same profile only when it
		// still is: the same steps, renamed. A profile keeps its key when
		// renamed, so "custom:X_copy" can be the user's "Y" here and the
		// bundle's "X_copy" there — then the bundle's goes by its name (to a
		// profile of that name, else added under a fresh key for its
		// devices), and is never written over "Y".
		if keyHit && !strings.EqualFold(inv.CustomProfiles[i].Name, p.Name) && !profile.SameExceptName(inv.CustomProfiles[i], p) {
			keyHit = false
			if _, nameHit := profByName[strings.ToLower(p.Name)]; !nameHit {
				old := p.Key
				p.Key = profile.FreeKey(p.Name, func(k string) bool { _, ok := profByKey[k]; return ok })
				keyMap[old] = p.Key
			}
		}
		if keyHit {
			if opt.OverwriteShared {
				inv.CustomProfiles[i] = p
				changed = append(changed, p)
				s.ProfilesUpd++
			} else {
				s.ProfilesSkip++
			}
			continue
		}
		if i, ok := profByName[strings.ToLower(p.Name)]; ok {
			existing := inv.CustomProfiles[i].Key
			keyMap[p.Key] = existing
			if opt.OverwriteShared {
				p.Key = existing
				inv.CustomProfiles[i] = p
				changed = append(changed, p)
				s.ProfilesUpd++
			} else {
				s.ProfilesSkip++
			}
			continue
		}
		profByKey[p.Key] = len(inv.CustomProfiles)
		profByName[strings.ToLower(p.Name)] = len(inv.CustomProfiles)
		inv.CustomProfiles = append(inv.CustomProfiles, p)
		changed = append(changed, p)
		s.ProfilesNew++
	}

	setByName := map[string]int{}
	for i, cs := range inv.CommandSets {
		setByName[cs.Name] = i
	}
	for _, cs := range c.CommandSets {
		s.Sets++
		for _, line := range cs.SecretCommands() {
			s.SecretCommands = append(s.SecretCommands, cs.Name+": "+line)
		}
		if i, ok := setByName[cs.Name]; ok {
			if opt.OverwriteShared {
				// Default (全行の待ち方) too: it was left as it was (review 2026-12-04 B).
				inv.CommandSets[i].Commands, inv.CommandSets[i].PauseOff, inv.CommandSets[i].Default = cs.Commands, cs.PauseOff, cs.Default
				s.SetsUpdated++
			} else {
				s.SetsSkipped++
			}
			continue
		}
		setByName[cs.Name] = len(inv.CommandSets)
		inv.CommandSets = append(inv.CommandSets, cs)
		s.SetsNew++
	}

	groups := map[string]bool{}
	groupIdx := map[string]int{}
	for i, g := range inv.DeviceGroups {
		groups[g.Name] = true
		groupIdx[g.Name] = i
	}
	// Group default credentials travel in the manifest. With TargetGroup the
	// devices land in one group; its credentials come from the bundle only
	// when the bundle was a single-group export (anything else would be a
	// guess). An existing group keeps its own credentials unless
	// OverwriteShared, the same rule as for sets and profiles; a group that
	// does not exist yet is created with the bundle's.
	bundleGroups := map[string]model.DeviceGroup{}
	for _, g := range c.Manifest.Groups {
		bundleGroups[g.Name] = g
	}
	credsFor := func(name string) (model.DeviceGroup, bool) {
		if opt.TargetGroup != "" {
			if len(c.Manifest.Groups) == 1 && c.Manifest.Group != "" {
				g := c.Manifest.Groups[0]
				g.Name = name
				return g, true
			}
			return model.DeviceGroup{Name: name}, false
		}
		g, ok := bundleGroups[name]
		return g, ok
	}
	ensureGroup := func(name string) {
		if name == "" {
			return
		}
		g, has := credsFor(name)
		if !groups[name] {
			groupIdx[name] = len(inv.DeviceGroups)
			inv.DeviceGroups = append(inv.DeviceGroups, model.DeviceGroup{
				Name: name, Username: g.Username, Password: g.Password, EnablePassword: g.EnablePassword,
				Created: model.NowCreated()})
			groups[name] = true
			s.GroupsCreated = append(s.GroupsCreated, name)
			return
		}
		if has && opt.OverwriteShared && g.HasCreds() {
			cur := &inv.DeviceGroups[groupIdx[name]]
			cur.Username, cur.Password, cur.EnablePassword = g.Username, g.Password, g.EnablePassword
		}
	}
	devKey := func(d model.Device) string { return d.Group + "\x00" + d.Name }
	devByKey := map[string]int{}
	for i, d := range inv.Devices {
		devByKey[devKey(d)] = i
	}
	missingSet := map[string]bool{}
	missingProf := map[string]bool{}
	inFile := map[string]bool{}
	for _, d := range c.Devices {
		if opt.TargetGroup != "" {
			d.Group = opt.TargetGroup
		}
		label := d.Name
		if d.Group != "" {
			label = d.Group + " / " + d.Name
		}
		// Credentials the row leaves empty stay as the existing device has
		// them (checked before Validate, which looks at the username).
		credsKept, osKept := false, false
		var kept model.Device
		fileRoutes := d.AltRoutes // the file's own (not ones kept below)
		if i, ok := devByKey[devKey(d)]; ok && !inFile[devKey(d)] {
			osKept = keepCol["osType"]
			kept = inv.Devices[i]
			// A file without 予備の経路 (a CSV has no column for them, a
			// bundle from before v1.10.15) leaves the device's as they are.
			if len(d.AltRoutes) == 0 {
				d.AltRoutes = kept.AltRoutes
			}
			// Columns the file does not have keep the device's values
			// (review 2026-12-04 A-8), before the checks below see them.
			if keepMissing(&d, kept, keepCol) {
				s.MissingColumnsKeptN++
			}
			credsKept = keepCredentials(&d, kept, keepCol["useGroupCreds"])
		}
		if err := inv.ValidateIn(&d); err != nil {
			s.Invalid = append(s.Invalid, label+": "+err.Error())
			continue
		}
		// An empty cell does not blank the address the device has.
		if strings.TrimSpace(kept.Host) != "" && d.HostMissing() {
			s.Invalid = append(s.Invalid, label+": "+model.HostBlankedMsg)
			continue
		}
		if inFile[devKey(d)] {
			s.Duplicate = append(s.Duplicate, label)
			continue
		}
		inFile[devKey(d)] = true
		for _, b := range d.ActiveBastions() {
			if strings.TrimSpace(b.JumpCommand) != "" {
				s.JumpCommands = append(s.JumpCommands, label+": "+b.JumpCommand)
			}
		}
		// The file's 予備の経路 too: typed on a hop when the usual route is down.
		for n, r := range fileRoutes {
			for _, b := range r.Bastions {
				if strings.TrimSpace(b.JumpCommand) != "" {
					s.JumpCommands = append(s.JumpCommands, fmt.Sprintf("%s（予備の経路%d）: %s", label, n+1, b.JumpCommand))
				}
			}
		}
		s.Devices++ // rows actually imported (skipped ones are listed apart)
		if credsKept {
			s.CredsKept = append(s.CredsKept, label)
		}
		// A device that logs in with its group's defaults sends this
		// PalaTerm's group password where the row points, too (the group
		// keeps its own unless the bundle's overwrite them).
		groupKept := !credsKept && strings.TrimSpace(kept.Name) != "" && d.UseGroupCreds && !d.CLIOff &&
			groups[d.Group] && inv.Group(d.Group).HasCreds()
		if groupKept && opt.OverwriteShared {
			if g, has := credsFor(d.Group); has && g.HasCreds() {
				groupKept = false
			}
		}
		if credsKept || groupKept {
			if newHost := movedTo(d, kept); newHost != "" {
				s.CredsNewHost = append(s.CredsNewHost, label+": "+newHost)
			}
			// A 予備の経路 the file brings is another place the kept
			// password goes to, once the usual route is down.
			for n := range fileRoutes {
				var was model.Device
				if n < len(kept.AltRoutes) {
					was = kept.ViaRoute(n + 1)
				}
				if newHost := movedTo(d.ViaRoute(n+1), was); newHost != "" {
					s.CredsNewHost = append(s.CredsNewHost, fmt.Sprintf("%s（予備の経路%d）: %s", label, n+1, strings.TrimSpace(newHost)))
				}
			}
		}
		// A kept OS type is this inventory's key already, not the file's.
		if k, ok := keyMap[d.OSType]; ok && !osKept {
			d.OSType = k
		}
		ensureGroup(d.Group)
		if d.UseGroupCreds && !d.CLIOff && !inv.Group(d.Group).HasCreds() {
			s.GroupNoCreds = append(s.GroupNoCreds, label)
		}
		if d.CommandSet != "" {
			if _, ok := setByName[d.CommandSet]; !ok && !missingSet[d.CommandSet] {
				missingSet[d.CommandSet] = true
				s.MissingSets = append(s.MissingSets, d.CommandSet)
			}
		}
		if d.OSType != "" {
			if _, ok := profByKey[d.OSType]; !ok && !missingProf[d.OSType] {
				missingProf[d.OSType] = true
				s.MissingProfiles = append(s.MissingProfiles, d.OSType)
			}
		}
		if i, ok := devByKey[devKey(d)]; ok {
			d.ID = inv.Devices[i].ID
			if keepTint {
				d.TermColor = inv.Devices[i].TermColor
			}
			if keepEnc {
				d.Encoding = inv.Devices[i].Encoding
			}
			if len(s.MissingColumns) > 0 {
				s.MissingColumnsReset++
			}
			// A GUI pin names the address: a device moved to another one
			// starts over there (trust on first use), the old pin goes.
			if old := inv.Devices[i]; old.GUICertKey() != d.GUICertKey() {
				delete(inv.KnownGUICerts, old.GUICertKey())
			}
			inv.Devices[i] = d
			s.DevicesUpdated++
		} else {
			d.ID = ""
			devByKey[devKey(d)] = len(inv.Devices)
			inv.Devices = append(inv.Devices, d)
			s.DevicesNew++
		}
	}
	inv.EnsureDeviceIDs()
	return s, changed
}
