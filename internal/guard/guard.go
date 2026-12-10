// Package guard spots commands in a command set that change a device rather
// than read from it — entering configuration mode, writing or erasing
// configuration, rebooting — so the run tab can warn before a batch that is
// supposed to be a harmless "show" sweep quietly reconfigures ten routers.
//
// The patterns are deliberately broad and vendor-mixed (Cisco IOS / NX-OS /
// ASA / XR, Juniper, PAN-OS, FortiGate, Comware / VRP, Yamaha, NEC IX,
// ArubaOS-Switch, AlliedWare Plus, EOS, VyOS, Extreme, Linux shells): a
// false alarm costs one extra click, a miss costs a device. The vocabulary
// is kept as one string per vendor (or per theme) and joined into a rule per
// reason, like strict.go's notSettingWords, so a miss is added where it
// belongs and read in context.
package guard

import (
	"regexp"
	"strings"

	"github.com/kojio145/palaterm/internal/model"
)

// Hit is one flagged command.
type Hit struct {
	Index  int    `json:"index"`  // position in the command set (0-based)
	Text   string `json:"text"`   // the command as written
	Reason string `json:"reason"` // what kind of change it makes (Japanese, translated by the UI)
}

type rule struct {
	re     *regexp.Regexp
	reason string
}

// Reasons are the UI's keys; i18n.js maps them to English.
const (
	ReasonConfigMode = "設定モードに入る"
	ReasonWrite      = "設定を保存・上書きする"
	ReasonReload     = "再起動・停止する"
	ReasonErase      = "消去・初期化する"
	ReasonInterface  = "インターフェースや設定を変更する"
	ReasonCommit     = "設定を確定する"
)

// Every vocabulary below is an alternation of words as a command starts
// (matched case-insensitively, after the prefixes Check strips). A word is
// bounded by `(\s|$)` where a longer word must not match ("reload" is not
// "reloaded", "halt" is not "haltx"); a word followed by `\s` wants an
// argument.
const (
	// --- Entering a configuration mode (or a shell where anything goes) ---

	// Cisco / NEC "configure terminal", "conf t", NX-OS "configure", bare
	// "config" (IOS takes the prefix; FortiGate's global mode), Juniper
	// "configure" / "edit", Yamaha "administrator", NEC IX "svintr-config".
	// Any prefix of "configure" from "conf" ("confi t", "configu
	// terminal": review 2026-12-10 A-2).
	configModeCommon = `conf(i(g(u(re?)?)?)?)?(\s+t(erminal)?)?(\s|$)|config\s+\S|svintr-config(\s|$)|edit(\s|$)|administrator(\s|$)`
	// Comware / VRP "system-view" and its short form "sys" (bare).
	configModeComware = `system-view(\s|$)|sys(tem)?$`
	// A shell on the device: EOS "bash", Junos "start shell".
	configModeShell = `bash(\s|$)|start\s+shell(\s|$)`

	// --- Reboot / power / failover ---

	// The words themselves, Linux "shutdown" with any argument form (the
	// cancel, "shutdown -c", is a read: see reads), and IOS's bare
	// "shutdown" in any prefix from "shu" up ("sh" is show).
	reloadCommon = `(reload|reboot|restart|halt|poweroff)(\s|$)|shutdown\s|shu(t(d(o(w(n)?)?)?)?)?$`
	// IOS accepts any unambiguous prefix, and PalaTerm answers "[confirm]"
	// for it (Profile.Answers), so "rel" / "relo" would run unwarned.
	reloadCiscoShort = `rel(o(ad?)?)?(\s|$)`
	// IOS-XE / XR / NX-OS / ASA: modules, the standby, the HA peer.
	reloadCisco = `hw-module\s|admin\s+reload(\s|$)|redundancy\s+(force-switchover|reload)(\s|$)|system\s+switchover(\s|$)|failover\s+(active|reload-standby)(\s|$)`
	// Junos / PAN-OS "request …".
	reloadRequest = `request\s+(restart|shutdown)\s|request\s+system\s+(reboot|halt|power-off|private-data-reset)(\s|$)|request\s+(vmhost|chassis|high-availability)\s`
	// FortiGate "execute …" ("exe" and "exec" too).
	reloadFortiOS = `exe(c(ute)?)?\s+(reboot|shutdown|factoryreset2?|ha\s+failover|ha\s+reset-uptime|router\s+restart|disconnect-admin-session|wireless-controller\s+reset-wtp)(\s|$)`
	// Comware / VRP "schedule reboot", AlliedWare Plus "atmf reboot-rolling",
	// ArubaOS-Switch bare "boot", NetScreen bare "reset".
	// PAN-OS "debug software restart process …" (review 2026-12-10).
	reloadOthers = `debug\s+software\s+restart(\s|$)|schedule\s+reboot(\s|$)|atmf\s+reboot(-rolling)?(\s|$)|boot$|reset$`
	// Linux: init levels, systemctl's power verbs.
	reloadLinux = `init\s+[06](\s|$)|systemctl\s+(reboot|poweroff|halt|kexec|kill)(\s|$)|telinit\s+[06](\s|$)`

	// --- Erase / delete / format / factory reset ---

	// IOS and friends ("delete" bare is Junos: the whole hierarchy), the
	// IOS short forms, Yamaha "cold start", NEC "restart factory", "reset"
	// with an argument (Comware "reset saved-configuration"; the counters
	// and ARP forms are reads, see reads).
	eraseCommon     = `erase(\s|$)|format(\s|$)|delete(\s|$)|rm\s|rmdir\s|clear\s+(config|startup|running)|write\s+erase|cold\s+start|restart\s+factory|reset\s|default\s+(interface|config)(\s|$)|unconfigure(\s|$)`
	eraseCiscoShort = `(del(e(te?)?)?|era(se?)?|form(at?)?)\s|(wr(i(te?)?)?\s+er(a(se?)?)?|squeeze)(\s|$)`
	// Junos / PAN-OS / VyOS: zeroize, storage cleanup, the rescue config,
	// loading a config over the candidate (factory-default, override, …).
	// Junos "file delete" (review 2026-12-10).
	eraseRequest = `file\s+delete\s|request\s+system\s+(zeroize|storage\s+cleanup|configuration\s+rescue\s+delete)(\s|$)|load\s+(factory-default|override|replace|merge|config|/)`
	// Comware / VRP: restoring, choosing the startup config or image,
	// the boot loader, fixdisk.
	eraseComware = `restore\s|startup\s+(saved-configuration|system-software)(\s|$)|boot-loader\s|fixdisk(\s|$)`
	// FortiGate: "purge" (a whole table), log deletion, config reload.
	// "execute erase-disk" / "execute disk format" (review 2026-12-10).
	eraseFortiOS = `purge(\s|$)|exe(c(ute)?)?\s+(formatlogdisk(\s|$)|erase(\s|$)|erase-disk(\s|$)|disk\s+format(\s|$)|log\s+delete|cfg\s+reload(\s|$))`
	// Linux: disks, file systems, moving files, cron, accounts.
	eraseLinux = `dd\s|mkfs(\s|\.|$)|wipefs(\s|$)|shred\s|fdisk\s|parted(\s|$)|mv\s|truncate\s|crontab\s+-r(\s|$)|userdel\s`

	// --- Saving / overwriting configuration ---

	// "wr" / "write [memory]" in any prefix ("write terminal" only shows
	// the config), "write file", "save", "copy … startup-config" /
	// "running-config" (the full-form backup "copy running-config tftp:"
	// passes: a copy is a change only by its destination), ASA "write
	// standby", Yamaha "copy config", FortiGate backup / restore / cfg save.
	writeCommon = `wr(i(te?)?)?(\s+me(m(o(ry?)?)?)?)?$|(write\s+file|write\s+standby|save|copy\s+\S+\s+(startup|running)-config|copy\s+config)(\s|$)|exe(c(ute)?)?\s+(backup|restore|cfg\s+save)(\s|$)`
	// A copy INTO the startup / running config (any prefix: "copy run
	// sta") or onto device storage (overwriting a boot image).
	// Junos "file copy" / "file rename" (review 2026-12-10).
	writeCopy = `file\s+(copy|rename)\s|cop(y)?\s+\S+\s+(st(a(r(t)?)?)?|ru(n)?|nvram:|system:|(boot|sup-boot|usb)?flash\d*:|disk\d*:|slot\d*:|bootdisk:)|archive\s+(download-sw|upload-sw|tar\s+/x)`
	// Linux "tee FILE" as a command of its own: "… | sudo tee /etc/hosts"
	// (the "| tee" without sudo is reRedirect's).
	writeLinux = `tee\s`

	// --- Changing a setting (commands that betray intent even alone) ---

	// IOS-style config commands: no / interface / ip route / vlan / …,
	// install / upgrade, "default interface", "debug all", NX-OS
	// "feature", the service-disrupting clears (BGP, OSPF, ASA xlate).
	changeCisco = `no\s+\S|interface\s+\S|set\s+\S|unset\s+\S|ip\s+(route|address)\s|vlan\s+\d|hostname\s+\S|username\s+\S|enable\s+(secret|password)\s|router\s+\S|access-list\s|ip\s+access-list\s|crypto\s|line\s+(vty|con)|boot\s+system|license\s+\S|install\s|upgrade\s|request\s+system\s+software|request\s+platform\s+software\s+package\s+install|feature\s+\S|debug\s+all(\s|$)|clear\s+(ip\s+bgp|ip\s+ospf\s+process|xlate)(\s|$)|` +
		// More clears that drop neighbours, tunnels, translations or
		// sessions (PAN-OS "clear session all") — review 2026-12-10.
		`clear\s+(bgp|crypto\s+(sa|session)|ip\s+eigrp\s+(\d+\s+)?neighbors|ip\s+nat\s+translation|line|session\s+all)(\s|$)`
	// Comware / VRP: "undo …" (the "no"), sysname, static routes, "vlan
	// batch".
	changeComware = `undo\s+\S|sysname\s|ip\s+route-static\s|vlan\s+batch(\s|$)`
	// FortiGate update / install.
	changeFortiOS = `exe(c(ute)?)?\s+(update|install)(\s|$)`
	// Yamaha RTX has no configuration mode: every setting is a command of
	// its own. Addresses and filters of lan / pp / tunnel / wan, the pp
	// and tunnel selectors, NAT, DHCP, VLAN, passwords, firmware update.
	changeYamaha = `ip\s+(lan|pp|tunnel|wan)\d*\s|pp\s+(select|disable|enable)(\s|$)|tunnel\s+(select|enable|disable)(\s|$)|ip\s+filter\s|nat\s+descriptor\s|dhcp\s+(scope|service)(\s|$)|vlan\s+lan\d|login\s+password(\s|$)|administrator\s+password(\s|$)|http\s+revision-up(\s|$)|` +
		// IPv6 routes, the telnet / ssh servers, login users, SNMP
		// communities, cutting a peer or an SA (review 2026-12-10).
		`ipv6\s+route\s|(telnetd|sshd)\s+service\s|login\s+user\s|snmp(v1|v2c)?\s+community\s|disconnect\s+(pp|\d+)(\s|$)|ipsec\s+sa\s+delete(\s|$)`
	// AlliedWare Plus boot config, Extreme "disable port", VyOS images.
	changeOthers = `boot\s+config-file(\s|$)|disable\s+port(\s|$)|add\s+system\s+image(\s|$)`
	// Linux: services, interfaces and addresses, firewalls, processes,
	// packages, accounts, recursive permission changes, containers.
	changeLinux = `systemctl\s+(stop|restart|disable|mask|isolate)(\s|$)|service\s+\S+\s+(stop|restart)(\s|$)|ifdown\s|ip\s+link\s+set\s+\S+\s+down(\s|$)|ip\s+addr(ess)?\s+(flush|del|add)(\s|$)|iptables(\s|$)|nft\s|ufw\s+(disable|reset|enable)(\s|$)|firewall-cmd\s|kill(all)?\s|pkill\s|(apt|apt-get|yum|dnf|pip3?)\s+(remove|purge|install|upgrade|autoremove)(\s|$)|passwd(\s|$)|chmod\s+-R(\s|$)|chown\s+-R(\s|$)|docker\s+(rm|rmi|system\s+prune)(\s|$)`

	// --- Commit (Juniper / NX-OS checkpoint / rollback) ---
	commitCommon = `commit(\s|$)|checkpoint\s|rollback\s`
)

// startsWith is a rule's regexp: the command starts with one of the words.
func startsWith(groups ...string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)^(?:` + strings.Join(groups, "|") + `)`)
}

var rules = []rule{
	{startsWith(configModeCommon, configModeComware, configModeShell), ReasonConfigMode},
	{startsWith(reloadCommon, reloadCiscoShort, reloadCisco, reloadRequest, reloadFortiOS, reloadOthers, reloadLinux), ReasonReload},
	{startsWith(eraseCommon, eraseCiscoShort, eraseRequest, eraseComware, eraseFortiOS, eraseLinux), ReasonErase},
	{startsWith(writeCommon, writeCopy, writeLinux), ReasonWrite},
	{startsWith(changeCisco, changeComware, changeFortiOS, changeYamaha, changeOthers, changeLinux), ReasonInterface},
	{startsWith(commitCommon), ReasonCommit},
}

// reRedirect is a shell writing its output into a file, anywhere on the
// line: "… > /etc/hosts", "… >> file", "… | tee file". (A redirection to
// /dev/null is dropped first, see reDevNull.)
var reRedirect = regexp.MustCompile(`\s>{1,2}\s|\|\s*tee\s`)

// reDevNull is output thrown away, which writes nothing.
var reDevNull = regexp.MustCompile(`\s[12]?>{1,2}\s*/dev/null`)

// reDevNullAny is reDevNull without the blank in front ("ls>/dev/null"),
// for tightRedirect.
var reDevNullAny = regexp.MustCompile(`[12]?>{1,2}\s*/dev/null`)

// reCiscoRedirect is IOS's output filter that writes the output into a
// file ("| redirect", "| append"; "| tee" is reRedirect's) — only into the
// startup or running config or the NVRAM / system file systems: a copy of
// "show tech" onto flash stays a read (review 2026-12-10), and so does a
// backup whose file name only mentions the config ("redirect
// tftp://…/lab-sw1-running-config.txt": the destination's start decides).
var reCiscoRedirect = regexp.MustCompile(`(?i)\|\s*(redirect|append)\s+((nvram|system):|(startup|running)-config(\s|$))`)

// tightRedirect is a redirection written without the blanks reRedirect
// wants (review 2026-12-10): "echo x >/etc/hosts", "echo x 1>f", "cat
// a>>b". Only before the first "|" (what follows is a device's output
// filter: "show ip bgp | include *>") and outside quotes ("awk '$1>5'").
// A single ">" right after a word is left alone: that is a prompt
// ("lab-sw1>show version"), not a redirection. "2>&1" writes nothing.
func tightRedirect(text string) bool {
	t := reDevNullAny.ReplaceAllString(text, "")
	var quote byte
	for i := 0; i < len(t); i++ {
		b := t[i]
		switch {
		case quote != 0:
			if b == quote {
				quote = 0
			}
			continue
		case b == '\'' || b == '"':
			quote = b
			continue
		case b == '|':
			return false
		case b != '>' || (i > 0 && t[i-1] == '>'):
			continue
		}
		n := 1
		if i+1 < len(t) && t[i+1] == '>' {
			n = 2
		}
		rest := strings.TrimLeft(t[i+n:], " \t")
		if rest == "" || strings.ContainsRune("&|;<>=", rune(rest[0])) {
			continue
		}
		before := i - 1
		if before >= 0 && (t[before] == '1' || t[before] == '2') && (before == 0 || t[before-1] == ' ' || t[before-1] == '\t') {
			before-- // a descriptor ("1>f")
		}
		switch {
		case before < 0:
		case t[before] == ' ' || t[before] == '\t':
			return true
		case n == 2 && !strings.ContainsRune("-=<", rune(t[before])):
			return true
		}
	}
	return false
}

// reads are commands the rules would flag but that only read or only
// change the session: Comware / VRP / VyOS "reset counters" / "reset arp" /
// "reset logbuffer" / "reset ip bgp" (exec-level, not the saved config),
// the pager-off lines a set may spell out ("set cli screen-length 0",
// "set terminal length 0", "set console page 0", "set terminal pager
// disable", Aruba "no page"), Linux "ip route show" and its kin, "reload
// cancel", "shutdown -c" (the cancel), Junos "file copy" to a URL (a
// backup sent away, as IOS's "copy running-config tftp:"; review
// 2026-12-10). A pager-off line must never warn:
// it is the line every set is told to start with.
var reads = regexp.MustCompile(`(?i)^(?:reset\s+(counters|arp|logbuffer|ip\s+bgp)(\s|$)|set\s+(cli|terminal)\s|set\s+console\s+page(\s|$)|no\s+page$|ip\s+route\s+(show|list|get)(\s|$)|reload\s+cancel$|shutdown\s+-c(\s|$)|file\s+copy\s+\S+\s+\S*://)`)

// rePrefix is what only changes who runs the command, not what it does:
// "do " (IOS: an exec command from config mode), Junos / VyOS "run ",
// Linux "sudo" / "doas" with their options ("sudo -i", "sudo -S", "sudo -u
// root"), "su -c". Stripped repeatedly ("sudo su -c …").
var rePrefix = regexp.MustCompile(`(?i)^(?:do|run|(?:sudo|doas)(?:\s+-\S+(?:\s+[^-\s]\S*)?)*|su\s+-c)\s+`)

// Check returns the commands that look like they change the device, in
// command-set order. Commands are matched on their trimmed text; a leading
// "do " / "sudo " / "run " (see rePrefix) is stripped first so "do show
// run" stays harmless and "do reload" does not.
//
// A line with key tokens ("show clock{enter}reload{enter}") is as many
// commands as it has {enter}s: each piece is checked on its own, so a
// change hidden after the first Enter is flagged like a line of its own
// (review 2026-11-07 B-A1). The pieces are the text between the tokens
// (model.KeySegments), control keys left out.
func Check(cmds []string) []Hit {
	var hits []Hit
	for i, raw := range cmds {
		text := strings.TrimSpace(raw)
		if text == "" {
			continue
		}
		for _, piece := range pieces(text) {
			if reason := checkOne(piece); reason != "" {
				hits = append(hits, Hit{Index: i, Text: text, Reason: reason})
				break
			}
		}
	}
	return hits
}

// pieces is what a command line types as separate commands: the line
// itself, or — with key tokens — the text before each {enter} (and after
// the last), control characters removed. Then the same text cut at each
// control key too ({ctrl+u} wipes the line typed so far, {ctrl+c} /
// {ctrl+z} leave it): "show clock{ctrl+u}reload{enter}" types "reload"
// (review 2026-12-10 A-2). {tab} completes a word, so it cuts nothing.
// The first list is checked first, so a line flagged before keeps its
// reason.
//
// Two keys leave a piece that is not what the device reads, so the line is
// read a third time, as typed with them — added to the pieces above, none
// taken away (review 2026-12-10, sixth):
//
//   - {esc} followed by "[A" is the up arrow, not the text "[A": the rest
//     of such a sequence ("[", digits or ";" if any, then a letter or "~")
//     is dropped from the piece it starts ("show clock{esc}[Areload");
//   - {ctrl+h} (backspace) erases the character before it and the typing
//     goes on: "relx{ctrl+h}oad" types "reload".
func pieces(text string) []string {
	segs, ok := model.KeySegments(text)
	if !ok {
		return []string{text}
	}
	return append(cutPieces(segs), editedPieces(segs)...)
}

// editedPieces is the text cut at every control key (as the second list
// of cutPieces), with the rest of an escape sequence left out and a backspace
// erasing the character before it. nil for a line with neither key.
func editedPieces(segs []model.KeySeg) []string {
	var out []string
	var cur []rune
	found := false
	flush := func() {
		if p := strings.TrimSpace(string(cur)); p != "" {
			out = append(out, p)
		}
		cur = cur[:0]
	}
	for _, sg := range segs {
		if sg.Kind != model.KeySegText {
			flush()
			continue
		}
		rs := []rune(sg.Text)
		for i := 0; i < len(rs); i++ {
			r := rs[i]
			switch {
			case r == 0x08 || r == 0x7f:
				found = true
				if len(cur) > 0 {
					cur = cur[:len(cur)-1]
				}
			case r == 0x1b:
				flush()
				if j := i + 1; j < len(rs) && rs[j] == '[' {
					j++
					for j < len(rs) && (rs[j] >= '0' && rs[j] <= '9' || rs[j] == ';') {
						j++
					}
					if j < len(rs) && (rs[j] >= 'A' && rs[j] <= 'Z' || rs[j] >= 'a' && rs[j] <= 'z' || rs[j] == '~') {
						found = true
						i = j
					}
				}
			case r >= 0x20:
				cur = append(cur, r)
			case r != '\t':
				flush()
			}
		}
	}
	flush()
	if !found {
		return nil
	}
	return out
}

// cutPieces is the two lists pieces describes first: the text before each
// {enter}, then the same text cut at each control key too.
func cutPieces(segs []model.KeySeg) []string {
	var out []string
	for _, cut := range []bool{false, true} {
		var cur strings.Builder
		flush := func() {
			if p := strings.TrimSpace(cur.String()); p != "" {
				out = append(out, p)
			}
			cur.Reset()
		}
		for _, sg := range segs {
			switch sg.Kind {
			case model.KeySegText:
				for _, r := range sg.Text {
					switch {
					case r >= 0x20 && r != 0x7f:
						cur.WriteRune(r)
					case cut && r != '\t':
						flush()
					}
				}
			default: // Enter or a break: the line typed so far is a command
				flush()
			}
		}
		flush()
	}
	return out
}

// checkOne is the reason one command (no key tokens) changes the device,
// or "".
//
// The line is read whole first, as always. A shell line that strings
// commands together ("cd /tmp && rm -rf work", "ls; reboot") or names the
// program by its path ("/sbin/reboot", "sudo /usr/sbin/shutdown -r now",
// "nohup reboot &") hid the change behind a harmless first word: each
// command of it is then read on its own too (review 2026-12-04 B).
//
// A command another one runs is read as well: the string of "sh -c '…'"
// and what "ssh host …" runs on the far end (innerCommand), and the program
// "xargs" runs with no argument written ("ls | xargs rm": xargs supplies
// them) — review 2026-12-04 final2 B.
func checkOne(text string) string {
	return checkDepth(text, 0)
}

// maxInner bounds the commands read inside commands ("ssh h sh -c '…'").
const maxInner = 3

func checkDepth(text string, depth int) string {
	if reason := checkProbe(strip(text)); reason != "" {
		return reason
	}
	for _, c := range shellCommands(text) {
		probe, wrapped := unwrap(c.text)
		// The right of a "|" is a filter ("show run | include reload|reboot",
		// "display cur | include z"): read only when it runs a command of its
		// own ("| xargs reboot", "| sudo …").
		if c.piped && !wrapped {
			continue
		}
		if reason := checkProbe(probe); reason != "" {
			return reason
		}
		// A program alone after a wrapper ("xargs rm"): its arguments come
		// from elsewhere, and the rules that want one ("rm\s") must see it.
		if wrapped && !strings.ContainsAny(probe, " \t") {
			if reason := checkProbe(probe + " "); reason != "" {
				return reason
			}
		}
	}
	if depth >= maxInner {
		return ""
	}
	// Split again, minding quotes: the string "sh -c" or "ssh" takes is
	// quoted as one, separators and all ("sh -c 'ls; reboot'").
	for _, c := range quotedCommands(text) {
		probe, wrapped := unwrap(c.text)
		if c.piped && !wrapped {
			continue
		}
		if inner, ok := innerCommand(probe); ok {
			if reason := checkDepth(inner, depth+1); reason != "" {
				return reason
			}
		}
	}
	return ""
}

// quotedCommands is shellCommands with separators inside quotes ('…' or
// "…") left alone. An unclosed quote runs to the end of the line.
func quotedCommands(text string) []shellCmd {
	var out []shellCmd
	var quote byte
	start, piped := 0, false
	add := func(end int) {
		if p := strings.TrimSpace(text[start:end]); p != "" {
			out = append(out, shellCmd{p, piped})
		}
	}
	for i := 0; i < len(text); i++ {
		b := text[i]
		switch {
		case quote != 0:
			if b == quote {
				quote = 0
			}
		case b == '\'' || b == '"':
			quote = b
		case b == ';':
			add(i)
			start, piped = i+1, false
		case (b == '&' || b == '|') && i+1 < len(text) && text[i+1] == b:
			add(i)
			start, piped = i+2, false
			i++
		case b == '|':
			add(i)
			start, piped = i+1, true
		}
	}
	add(len(text))
	return out
}

// reShellC is a shell given its command as a string: "sh -c …", "/bin/sh
// -c", "dash -ec …" (bash alone is config mode already, see configModeShell).
var reShellC = regexp.MustCompile(`(?i)^(?:ba|da|z|k|a)?sh\s+(?:-[a-z]+\s+)*?-[a-z]*c[a-z]*\s+(\S.*)$`)

// sshArgOpts are the OpenSSH options that take a value ("-p 22", "-l ops").
const sshArgOpts = "BbcDEeFIiJLlmOopQRSWw"

// sshKeywords open what network OSes take after "ssh host" (Junos
// "interface", "routing-instance", "source-address"; NX-OS / IOS-XR "vrf";
// "source-interface"): options of their ssh, not a command to run there.
var sshKeywords = map[string]bool{
	"bypass-routing": true, "inet": true, "inet6": true, "interface": true,
	"routing-instance": true, "source-address": true, "user": true,
	"logical-system": true, "vrf": true, "source-interface": true, "port": true,
	// IOS-XR "ssh host username ops", "cipher", "source-ip" (review
	// 2026-12-04 3rd B-1).
	"username": true, "cipher": true, "source-ip": true,
}

// "source" after "ssh host" is two things: a network OS's option naming
// where the connection leaves from ("source Loopback0", "source 192.0.2.1",
// "source interface ge-0/0/0.0"), or the shell's command run on the far
// end ("ssh jump1 source ./x.sh"), which is checked like any other. It is
// the option only when what follows is an address or an interface name
// (review 2026-12-05: as a keyword outright it hid the shell's).
var (
	reSourceAddr = regexp.MustCompile(`^(?:\d{1,3}(?:\.\d{1,3}){3}|[0-9A-Fa-f]*:[0-9A-Fa-f:.]*)$`)
	// Loopback0, GigabitEthernet0/0/0, ge-0/0/0.0, MgmtEth0/RP0/CPU0/0.
	reSourceIface = regexp.MustCompile(`^[A-Za-z][A-Za-z-]*\d+(?:[/.:][A-Za-z]*\d+)*$`)
	// "Loopback 0": the kind and the number as two words.
	reIfaceKind = regexp.MustCompile(`^[A-Za-z][A-Za-z-]*$`)
	reIfaceNum  = regexp.MustCompile(`^\d+(?:[/.:]\d+)*$`)
)

// sshSourceOption reports that "source" at f[i] is the ssh's own option
// (see reSourceAddr).
func sshSourceOption(f []string, i int) bool {
	if i+1 >= len(f) {
		return true // nothing follows: no command either way
	}
	next := f[i+1]
	switch {
	case sshKeywords[strings.ToLower(next)]: // "source interface …", "source vrf …"
		return true
	case reSourceAddr.MatchString(next), reSourceIface.MatchString(next):
		return true
	case i+2 < len(f) && reIfaceKind.MatchString(next) && reIfaceNum.MatchString(f[i+2]):
		return true
	}
	return false
}

// innerCommand is the command line probe has run by another program: the
// string of "sh -c" (its first argument) and what "ssh [options] host"
// runs on the far end. ok is false when probe runs no such command.
func innerCommand(probe string) (string, bool) {
	if m := reShellC.FindStringSubmatch(probe); m != nil {
		return firstArg(m[1]), true
	}
	f := strings.Fields(probe)
	if len(f) < 3 || !strings.EqualFold(f[0], "ssh") {
		return "", false
	}
	i := 1
	for i < len(f) && strings.HasPrefix(f[i], "-") && len(f[i]) > 1 {
		opt := f[i]
		i++
		if len(opt) == 2 && strings.ContainsRune(sshArgOpts, rune(opt[1])) {
			i++ // "-p 22": the value follows
		}
	}
	i++ // the host
	if i >= len(f) || sshKeywords[strings.ToLower(f[i])] {
		return "", false
	}
	if strings.EqualFold(f[i], "source") && sshSourceOption(f, i) {
		return "", false
	}
	// The rest of the line from that word on, quotes as written.
	rest := probe
	for k := 0; k < i; k++ {
		rest = strings.TrimSpace(rest)
		rest = rest[len(f[k]):]
	}
	rest = strings.TrimSpace(rest)
	if rest[0] == '\'' || rest[0] == '"' {
		return firstArg(rest), true
	}
	return rest, true
}

// firstArg is the shell word s starts with: the text inside its quotes, or
// up to the first blank.
func firstArg(s string) string {
	if s == "" {
		return ""
	}
	if q := s[0]; q == '\'' || q == '"' {
		if j := strings.IndexByte(s[1:], q); j >= 0 {
			return s[1 : 1+j]
		}
		return s[1:]
	}
	if j := strings.IndexAny(s, " \t"); j >= 0 {
		return s[:j]
	}
	return s
}

// shellCmd is one command of a shell line: piped when it reads the output
// of the one before ("|").
type shellCmd struct {
	text  string
	piped bool
}

// reShellSep is what ends one command of a shell line and starts another.
var reShellSep = regexp.MustCompile(`;|&&|\|\||\|`)

// shellCommands splits a line on ";", "&&", "||" and "|" (quotes are not
// read: a separator inside them gives a false alarm, never a miss).
func shellCommands(text string) []shellCmd {
	var out []shellCmd
	start, piped := 0, false
	for _, loc := range append(reShellSep.FindAllStringIndex(text, -1), []int{len(text), len(text)}) {
		if p := strings.TrimSpace(text[start:loc[0]]); p != "" {
			out = append(out, shellCmd{p, piped})
		}
		piped = loc[1]-loc[0] == 1 && loc[0] < len(text) && text[loc[0]] == '|'
		start = loc[1]
	}
	return out
}

// fortiExec is what FortiGate's "exec" (execute) takes that would read as
// a change of its own once "exec" were dropped: there "exec" is not the
// shell's.
var fortiExec = regexp.MustCompile(`(?i)^exec\s+(interface|router|clear)(\s|$)`)

// unwrap strips what only starts the program — the run-as prefixes (strip),
// "nohup", "env" (its options and NAME=value), "time", "exec", "xargs" (its
// options) — and the directory of a program named by path ("/sbin/reboot"
// is "reboot"; "/interface" alone is a RouterOS menu, left as is). wrapped
// says something was stripped.
func unwrap(text string) (string, bool) {
	wrapped := false
	for {
		before := text
		if s := strip(text); s != text {
			text = s
		}
		f := strings.Fields(text)
		if len(f) == 0 {
			return text, wrapped
		}
		skip := 0
		switch strings.ToLower(f[0]) {
		case "nohup", "time":
			skip = 1
		case "exec":
			if !fortiExec.MatchString(text) {
				skip = 1
			}
		case "env":
			skip = 1
			for skip < len(f) && (strings.HasPrefix(f[skip], "-") || strings.Contains(f[skip], "=")) {
				skip++
			}
		case "xargs":
			skip = 1
			for skip < len(f) && strings.HasPrefix(f[skip], "-") {
				switch f[skip] {
				case "-I", "-i", "-n", "-L", "-l", "-P", "-s", "-d", "-E", "-a":
					skip++
				}
				skip++
			}
		}
		if skip > 0 && skip < len(f) {
			text = strings.Join(f[skip:], " ")
		} else if i := strings.LastIndex(f[0], "/"); i > 0 && i < len(f[0])-1 {
			f[0] = f[0][i+1:]
			text = strings.Join(f, " ")
		}
		if text == before {
			return text, wrapped
		}
		wrapped = true
	}
}

// checkProbe is the reason a command, its run-as prefixes stripped,
// changes the device, or "".
func checkProbe(probe string) string {
	if reads.MatchString(probe) {
		return ""
	}
	for _, r := range rules {
		if r.re.MatchString(probe) {
			return r.reason
		}
	}
	if reRedirect.MatchString(reDevNull.ReplaceAllString(probe, "")) {
		return ReasonWrite
	}
	if tightRedirect(probe) || reCiscoRedirect.MatchString(probe) {
		return ReasonWrite
	}
	return ""
}

// strip removes the run-as prefixes (rePrefix) and the quotes "su -c"
// takes its command in.
func strip(text string) string {
	for {
		loc := rePrefix.FindStringIndex(text)
		if loc == nil || loc[1] >= len(text) {
			return text
		}
		text = strings.TrimSpace(text[loc[1]:])
		text = strings.TrimLeft(text, `"'`)
	}
}
