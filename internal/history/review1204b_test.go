package history

import (
	"strings"
	"testing"
)

// Second final review 2026-12-04, A-4 … A-7 (comparison and generated
// commands). Lab values only.

// A-4: a FortiGate certificate or CA named by reference is an ordinary
// setting; the key material itself is still left out.
func TestReview1204bCertNameShows(t *testing.T) {
	a := "config vpn ipsec phase1-interface\n    edit \"lab-vpn\"\n        set certificate \"lab-cert-old\"\n    next\nend\nconfig user peer\n    edit \"lab-peer\"\n        set ca \"Lab_CA_1\"\n    next\nend\n"
	b := strings.NewReplacer("lab-cert-old", "lab-cert-new", "Lab_CA_1", "Lab_CA_2").Replace(a)
	r := DiffWith(a, b, optsAll)
	if r.Changed != 2 || r.SecretLines != 0 {
		t.Fatalf("changed %d secret %d\n%s", r.Changed, r.SecretLines, kinds(r))
	}
	if ConfigFingerprint("lab-fw # show full-configuration\n"+a+"lab-fw # \n") == ConfigFingerprint("lab-fw # show full-configuration\n"+b+"lab-fw # \n") {
		t.Fatal("fingerprint unchanged by a certificate name")
	}
	for _, l := range []string{
		`        set certificate "-----BEGIN CERTIFICATE-----"`,
		`        set certificate "MIIBsamplesamplesampleMIIBsamplesamplesampleMIIB"`,
		`        set public-key "lab-key"`,
		`        set ssh-key "ssh-rsa lab"`,
		`        set private-key "lab"`,
	} {
		if m := secretMask([]string{l}, true); !m[0] {
			t.Errorf("not hidden: %s", l)
		}
	}
	// A multi-line PEM is still hidden to its end.
	pem := []string{`        set certificate "-----BEGIN CERTIFICATE-----`, `MIIBsample`, `-----END CERTIFICATE-----"`, `    next`}
	if m := secretMask(pem, true); !m[0] || !m[1] || !m[2] || m[3] {
		t.Fatalf("pem mask %v", m)
	}
}

// A-5: a device of unknown kind gets the list as comments only — no line
// a command set or the run tab would type.
func TestReview1204bGenericAllComments(t *testing.T) {
	g := GenerateCommands("alpha one\nbeta two\n", "alpha one\nbeta three\ngamma four\n", "rollback", "")
	if g.Family != "generic" || g.Manual != 3 {
		t.Fatalf("family %s manual %d", g.Family, g.Manual)
	}
	for _, l := range g.Lines {
		if s := strings.TrimSpace(l.Text); !strings.HasPrefix(s, "!") && !strings.HasPrefix(s, "#") {
			t.Errorf("a bare line: %q", l.Text)
		}
	}
	// ip route alone (NX-OS lists no "!") is not Yamaha.
	if f, _ := detectFamily([]string{"ip route 192.0.2.0/24 192.0.2.1", "ip route 198.51.100.0/24 192.0.2.1", "ip route 203.0.113.0/24 192.0.2.1", "feature bgp"}, ""); f == "yamaha" {
		t.Fatal("ip route alone read as Yamaha")
	}
	if f, _ := detectFamily([]string{"ip route default gateway 192.0.2.1", "ip route 198.51.100.0/24 gateway 192.0.2.1", "ip route 203.0.113.0/24 gateway 192.0.2.1", "ip lan1 address 192.0.2.2/24"}, ""); f != "yamaha" {
		t.Fatalf("Yamaha with ip lan1 → %s", f)
	}
}

// A-6: a neighbor's remote-as put back with "no neighbor … remote-as"
// lists the neighbor's other lines to put back by hand.
func TestReview1204bNeighborReentry(t *testing.T) {
	a := "router bgp 65001\n neighbor 192.0.2.2 remote-as 65002\n neighbor 192.0.2.2 update-source Loopback0\n neighbor 192.0.2.3 remote-as 65004\n address-family ipv4 unicast\n  neighbor 192.0.2.2 route-map LAB-IN in\n  neighbor 192.0.2.3 activate\n exit-address-family\n!\n"
	b := strings.Replace(a, "remote-as 65002", "remote-as 65003", 1)
	g := GenerateCommands(wrapCisco(a), wrapCisco(b), "rollback", "")
	got := joinCmds(g)
	for _, want := range []string{"no neighbor 192.0.2.2 remote-as 65003", "neighbor 192.0.2.2 remote-as 65002", "neighbor 192.0.2.2 update-source Loopback0", "address-family ipv4 unicast / neighbor 192.0.2.2 route-map LAB-IN in"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "192.0.2.3") {
		t.Errorf("another neighbor listed:\n%s", got)
	}
	notes := 0
	for _, l := range g.Lines {
		if l.Note != "" && strings.Contains(l.Text, "192.0.2.2") {
			notes++
		}
	}
	if notes != 2 {
		t.Fatalf("%d notes\n%s", notes, got)
	}
}

// A-7: Comware / VRP trunk VLANs go back by their difference.
func TestReview1204bComwareTrunkVlans(t *testing.T) {
	cw := "<lab-sw1>display current-configuration\n#\nsysname lab-sw1\n#\nntp-service unicast-server 192.0.2.10\n#\ninterface GigabitEthernet1/0/1\n port link-type trunk\n port trunk permit vlan 10 20\n#\nreturn\n<lab-sw1>\n"
	cw2 := strings.Replace(cw, "permit vlan 10 20\n", "permit vlan 10 20 30 to 32\n", 1)
	g := GenerateCommands(cw, cw2, "rollback", "")
	got := cmdTexts(g)
	h2has(t, got, "undo port trunk permit vlan 30 to 32")
	h2lacks(t, got, "undo port trunk permit vlan 10", "port trunk permit vlan 10 20")
	g = GenerateCommands(cw2, cw, "rollback", "")
	h2has(t, cmdTexts(g), "port trunk permit vlan 30 to 32")
	h2lacks(t, cmdTexts(g), "undo port trunk permit vlan")
	// VRP's allow-pass, both ways at once.
	vrp := strings.NewReplacer("permit vlan 10 20", "allow-pass vlan 10 20").Replace(cw)
	vrp2 := strings.NewReplacer("permit vlan 10 20", "allow-pass vlan 20 40").Replace(cw)
	g = GenerateCommands(vrp, vrp2, "rollback", "")
	h2has(t, cmdTexts(g), "undo port trunk allow-pass vlan 40", "port trunk allow-pass vlan 10")
}
