package history

import (
	"strings"
	"testing"
)

// Second final review 2026-12-04, B (history and comparison). Lab values
// only.

// B: storm-control broadcast and multicast are two settings: putting A's
// broadcast back must also take B's multicast away.
func TestReview1204cStormControlSubKey(t *testing.T) {
	a := "interface GigabitEthernet0/1\n storm-control broadcast level 1.00\n!\n"
	b := "interface GigabitEthernet0/1\n storm-control multicast level 1.00\n!\n"
	got := cmdTexts(GenerateCommands(wrapCisco(a), wrapCisco(b), "rollback", ""))
	h2has(t, got, "no storm-control multicast level 1.00", "storm-control broadcast level 1.00")
	// The same kind with another level is still an overwrite.
	b2 := "interface GigabitEthernet0/1\n storm-control broadcast level 5.00\n!\n"
	got = cmdTexts(GenerateCommands(wrapCisco(a), wrapCisco(b2), "rollback", ""))
	h2has(t, got, "storm-control broadcast level 1.00")
	h2lacks(t, got, "no storm-control")
	if !overwriteSetting("storm-control action shutdown", "storm-control action trap") {
		t.Error("storm-control action: one setting")
	}
	if overwriteSetting("header motd x", "header login y") {
		t.Error("header motd / login: two settings")
	}
	// The keys without a sub-key keep their old reading.
	for _, p := range [][2]string{{"logging trap informational", "logging trap debugging"}, {"spanning-tree portfast", "spanning-tree portfast trunk"}, {"switchport mode access", "switchport mode trunk"}} {
		if !overwriteSetting(p[0], p[1]) {
			t.Errorf("%q / %q: no longer an overwrite", p[0], p[1])
		}
	}
}

// B: "Using N out of M bytes" is a listing stamp, not a setting.
func TestReview1204cUsingBytesIsNoise(t *testing.T) {
	a := "sw-lab-01#show startup-config\nUsing 1234 out of 65536 bytes\n!\nhostname sw-lab-01\n!\ninterface Vlan10\n description lab\n!\nend\nsw-lab-01#\n"
	b := strings.Replace(a, "Using 1234 out of 65536 bytes", "Using 1290 out of 65536 bytes, uncompressed size = 3000 bytes", 1)
	r := DiffWith(a, b, optsAll)
	if r.Added+r.Removed+r.Changed != 0 {
		t.Fatalf("stamp counted as a change\n%s", kinds(r))
	}
	g := GenerateCommands(a, b, "rollback", "")
	for _, l := range cmdTexts(g) {
		if strings.Contains(strings.ToLower(l), "using") {
			t.Fatalf("stamp became a command: %q", l)
		}
	}
	if ConfigFingerprint(a) != ConfigFingerprint(b) {
		t.Fatal("fingerprint differs by the stamp")
	}
	// A real line that mentions bytes stays.
	if stripStamps(" description using 10 out of 20 bytes") == "" {
		t.Fatal("a description taken as the stamp")
	}
}

// B: an ACL entry the device lists with its sequence number is the typed
// entry; another number or another entry is not.
func TestReview1204cNumberedACL(t *testing.T) {
	work := lines(
		"sw1#configure terminal",
		"sw1(config)#ip access-list extended ACL-LAB",
		"sw1(config-ext-nacl)#permit tcp any host 192.0.2.10 eq 22",
		"sw1(config-ext-nacl)#deny ip any host 192.0.2.11",
		"sw1(config-ext-nacl)#end",
	)
	before := lines("sw1#show running-config", "hostname sw1", "ip access-list extended ACL-LAB", " 10 permit ip any host 192.0.2.1", "end")
	after := lines("sw1#show running-config", "hostname sw1", "ip access-list extended ACL-LAB", " 10 permit ip any host 192.0.2.1", " 20 permit tcp any host 192.0.2.10 eq 22", "end")
	got, _ := statuses(t, work, before, after)
	if s := got["ip access-list extended ACL-LAB > permit tcp any host 192.0.2.10 eq 22"]; !strings.HasPrefix(s, "reflected") {
		t.Errorf("numbered entry: %q (%v)", s, got)
	}
	if s := got["ip access-list extended ACL-LAB > deny ip any host 192.0.2.11"]; s != "missing" {
		t.Errorf("absent entry: %q", s)
	}
	// Typed with a number, listed without.
	work2 := strings.Replace(work, "#permit tcp", "#30 permit tcp", 1)
	after2 := strings.Replace(after, " 20 permit tcp", " permit tcp", 1)
	got, _ = statuses(t, work2, before, after2)
	if s := got["ip access-list extended ACL-LAB > 30 permit tcp any host 192.0.2.10 eq 22"]; !strings.HasPrefix(s, "reflected") {
		t.Errorf("typed number, listing without: %q (%v)", s, got)
	}
	// Both numbered, other numbers: another entry.
	sc := newScope()
	sc.add("20 permit tcp any host 192.0.2.10 eq 22")
	if m := sc.find(strings.Fields("30 permit tcp any host 192.0.2.10 eq 22"), whole); m != "" {
		t.Errorf("another number matched: %q", m)
	}
	// "no permit …" removes the numbered entry.
	if n := sc.countPrefix(strings.Fields("permit tcp any host 192.0.2.10")); n != 1 {
		t.Errorf("countPrefix %d", n)
	}
	// A number before a non-ACL word is not a sequence number.
	if d := dropSeq(strings.Fields("10 description x")); len(d) != 3 {
		t.Errorf("dropSeq %v", d)
	}
}

// B: after "ssh" from the device to another one, the lines typed there are
// not the device's; back at the device's prompt they are again. A jump host
// before the device is the way in, and nothing changes there.
func TestReview1204cMovedToAnotherDevice(t *testing.T) {
	work := lines(
		"ops@jump1:~$ ssh ops@192.0.2.10",
		"sw1#configure terminal",
		"sw1(config)#interface Vlan10",
		"sw1(config-if)#description lab-a",
		"sw1(config-if)#end",
		"sw1#ssh -l ops 192.0.2.20",
		"Password:",
		"sw2#configure terminal",
		"sw2(config)#interface Vlan20",
		"sw2(config-if)#description lab-b",
		"sw2(config-if)#end",
		"sw2#exit",
		"[Connection to 192.0.2.20 closed by foreign host]",
		"sw1#configure terminal",
		"sw1(config)#ntp server 192.0.2.123",
		"sw1(config)#end",
		"sw1#",
	)
	before := lines("sw1#show running-config", "hostname sw1", "interface Vlan10", " description old", "end")
	after := lines("sw1#show running-config", "hostname sw1", "interface Vlan10", " description lab-a", "ntp server 192.0.2.123", "end")
	got, r := statuses(t, work, before, after)
	expect(t, got, map[string]string{
		" > interface Vlan10":                  "already",
		"interface Vlan10 > description lab-a": "reflected",
		" > ntp server 192.0.2.123":            "reflected",
	})
	for k := range got {
		if strings.Contains(k, "lab-b") || strings.Contains(k, "Vlan20") {
			t.Errorf("another device's line judged here: %q", k)
		}
	}
	if r.Missing != 0 {
		t.Errorf("missing %d: %v", r.Missing, got)
	}
	// Without the names (no listing names the device) nothing is left out.
	cmds, _, _ := extractTypedAll([]string{work}, nil)
	n := 0
	for _, c := range cmds {
		if strings.Contains(c.line, "lab-b") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("without names: %d", n)
	}
	// An ASA's "ssh <net> <mask> inside" at a config prompt is a setting.
	asa := lines("fw1# configure terminal", "fw1(config)# ssh 192.0.2.0 255.255.255.0 inside", "fw1(config)# end", "fw1#")
	cmds, _, _ = extractTypedNamed([]string{asa}, nil, []string{"fw1"})
	if len(cmds) != 1 {
		t.Errorf("ASA ssh setting: %+v", cmds)
	}
	for p, want := range map[string]string{"R1(config-if)#": "r1", "FG-LAB (port1) #": "fg-lab", "<lab-sw1>": "lab-sw1", "[lab-sw1-GigabitEthernet1/0/1]": "lab-sw1-gigabitethernet1", "ops@srv1>": "srv1", "*A:lab-sw1>config#": "lab-sw1", "#": "", "!sw1(config)#": "sw1"} {
		if got := promptHost(p); got != want {
			t.Errorf("promptHost(%q) = %q, want %q", p, got, want)
		}
	}
	if !isDeviceHost("lab-sw1-gigabitethernet1", []string{"lab-sw1"}) || isDeviceHost("sw2", []string{"sw1"}) {
		t.Error("isDeviceHost")
	}
}

// B: 機器ごとの版 of a grouped device leaves out PalaTerm's runs with no
// group when an ungrouped device of the same name exists.
func TestReview1204cVersionRunOf(t *testing.T) {
	cases := []struct {
		r     Run
		group string
		twin  bool
		want  bool
	}{
		{Run{Group: "lab"}, "lab", false, true},
		{Run{Group: "other"}, "lab", false, false},
		{Run{}, "lab", false, true},              // no ungrouped twin: as before
		{Run{}, "lab", true, false},              // the twin's run
		{Run{External: true}, "lab", true, true}, // a dropped folder stays
		{Run{}, "", false, true},                 // the ungrouped device's own
		{Run{Group: "lab"}, "", false, false},    // a group's run is not the ungrouped one's
	}
	for i, c := range cases {
		if got := VersionRunOf(c.r, c.group, c.twin); got != c.want {
			t.Errorf("case %d: %v", i, got)
		}
	}
}
