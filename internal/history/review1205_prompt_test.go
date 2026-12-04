package history

import (
	"strings"
	"testing"
)

// Final review 2026-12-05 P-2: a line of a configuration listing that
// reads as Yamaha's prompt ("# lab device" in a banner) ended the listing,
// and everything after it was left out of the configuration-only
// comparison, the fingerprint, the counts and the generated commands.
// Lab values only.

func r5banner(text []string, vty, ntp string) string {
	return "lab-sw1#show running-config\nBuilding configuration...\n!\nhostname lab-sw1\n!\nbanner motd ^C\n" +
		strings.Join(text, "\n") + "\n^C\n!\nline vty 0 4\n transport input " + vty + "\n!\nntp server " + ntp + "\n!\nend\nlab-sw1#\n"
}

func TestReview1205BannerTextIsNoPrompt(t *testing.T) {
	for _, text := range [][]string{
		{"# lab device", "second line"},
		{"> lab device", "second line"},
		{"#  managed by ops", "> see the lab notes"},
		{"Notice> lab device only", "lab-sw9#show nothing"},
	} {
		a := r5banner(text, "ssh", "192.0.2.10")
		b := r5banner(text, "telnet ssh", "192.0.2.11")
		if s := Summarize(a, b, DiffOpts{IgnoreNoise: true}); !s.ConfigA || !s.ConfigB || s.Config.Changed != 2 {
			t.Errorf("%q: config counts %+v (A %v B %v)", text[0], s.Config, s.ConfigA, s.ConfigB)
		}
		if fa, fb := ConfigFingerprint(a), ConfigFingerprint(b); fa == "" || fa == fb {
			t.Errorf("%q: fingerprints %q %q", text[0], fa, fb)
		}
		r5eq(t, r5roll(a, b, "cisco-ios"),
			"configure terminal", "line vty 0 4", "transport input ssh", "exit",
			"no ntp server 192.0.2.11", "ntp server 192.0.2.10", "end")
		r5eq(t, r5roll(b, a, "cisco-ios"),
			"configure terminal", "line vty 0 4", "transport input telnet ssh", "exit",
			"no ntp server 192.0.2.10", "ntp server 192.0.2.11", "end")
		sec, kind := configSection(a)
		if kind != oneListing || !strings.Contains(strings.Join(sec, "\n"), "ntp server 192.0.2.10") {
			t.Errorf("%q: listing cut (kind %d):\n%s", text[0], kind, strings.Join(sec, "\n"))
		}
	}
	// The banner's own text still compares.
	a := r5banner([]string{"# lab device"}, "ssh", "192.0.2.10")
	b := r5banner([]string{"# lab device two"}, "ssh", "192.0.2.10")
	if s := Summarize(a, b, DiffOpts{IgnoreNoise: true}); !s.Config.Any() {
		t.Errorf("banner text change hidden: %+v", s.Config)
	}
}

// Outside a banner too: a listing typed at a named prompt does not end on
// a bare "# word" line.
func TestReview1205NamedListingKeepsHashLines(t *testing.T) {
	log := func(ntp string) string {
		return "<lab-sw1>display current-configuration\n#\n sysname lab-sw1\n#\n header shell %\n# lab device\n> ask ops\n%\n#\n ntp-service unicast-server " + ntp + "\n#\nreturn\n<lab-sw1>display clock\n12:00:00\n<lab-sw1>\n"
	}
	a, b := log("192.0.2.10"), log("192.0.2.11")
	sec, kind := configSection(a)
	got := strings.Join(sec, "\n")
	if kind != oneListing || !strings.Contains(got, "ntp-service unicast-server 192.0.2.10") || strings.Contains(got, "12:00:00") {
		t.Fatalf("listing (kind %d):\n%s", kind, got)
	}
	if ConfigFingerprint(a) == ConfigFingerprint(b) {
		t.Error("fingerprint blind to the line after the header")
	}
	h2has(t, r5roll(a, b, ""), "undo ntp-service unicast-server 192.0.2.11", "ntp-service unicast-server 192.0.2.10")
}

// The prompts that do end a listing still do.
func TestReview1205PromptsStillEndListings(t *testing.T) {
	listing := func(log string) string {
		sec, kind := configSection(log)
		if kind != oneListing {
			t.Fatalf("kind %d:\n%s", kind, log)
		}
		return strings.Join(sec, "\n")
	}
	// Yamaha: "# command" / "> command" end the listing of "# show config".
	ya := "# show config\n# RTX1210 Rev.14.01.38\nip route default gateway 192.0.2.1\nip filter 100 pass * * tcp * 22\n# show environment\nRTX1210 lab\n# \n"
	if got := listing(ya); !strings.Contains(got, "ip filter 100") || strings.Contains(got, "RTX1210 lab") {
		t.Errorf("yamaha:\n%s", got)
	}
	ya = "> show config\n# RTX1210 Rev.14.01.38\nip route default gateway 192.0.2.1\n> administrator\nPassword:\n# show log\nlab log\n# \n"
	if got := listing(ya); !strings.Contains(got, "ip route default") || strings.Contains(got, "Password") || strings.Contains(got, "lab log") {
		t.Errorf("yamaha >:\n%s", got)
	}
	// A banner that never closes does not swallow the next command's output.
	ios := "lab-sw1#show running-config\nhostname lab-sw1\nbanner motd ^C\n# lab device\n!\nntp server 192.0.2.10\nend\nlab-sw1#show ip route\nS 198.51.100.0/24 via 192.0.2.1\nlab-sw1#\n"
	if got := listing(ios); !strings.Contains(got, "ntp server 192.0.2.10") || strings.Contains(got, "198.51.100.0") {
		t.Errorf("unclosed banner:\n%s", got)
	}
	// The unsaved mark and the mode in the prompt are the same device.
	ios = "lab-sw1#show running-config\nhostname lab-sw1\nbanner motd ^C\nlab device\n!\nend\n!lab-sw1(config)#do show clock\n12:00:00\nlab-sw1#\n"
	if got := listing(ios); strings.Contains(got, "12:00:00") {
		t.Errorf("unclosed banner, config prompt:\n%s", got)
	}
	// A shell on the way: its bare "# command" lines are prompts outside
	// the listing, and the listing ends on the device's own prompt.
	jump := "# ssh ops@jump1\nlab-sw1#show running-config\nhostname lab-sw1\nntp server 192.0.2.10\nlab-sw1#exit\n# ls\nnotes\n# \n"
	if got := listing(jump); got != "hostname lab-sw1\nntp server 192.0.2.10" {
		t.Errorf("jump:\n%s", got)
	}
	linux := "root@srv1:~# cat /etc/hostname\nsrv1\nroot@srv1:~# show running-config\nhostname srv1\nroot@srv1:~# uptime\n up 1 day\n"
	if got := listing(linux); got != "hostname srv1" {
		t.Errorf("linux:\n%s", got)
	}
}

// A configuration saved to a file (no prompt at all) with such a banner is
// still a whole file.
func TestReview1205SavedFileWithBanner(t *testing.T) {
	file := func(ntp string) string {
		return "!\nhostname lab-sw1\n!\nbanner motd ^C\n# lab device\n> ask ops\n^C\n!\nntp server " + ntp + "\n!\nend\n"
	}
	if _, kind := configSection(file("192.0.2.10")); kind != wholeFile {
		t.Fatalf("kind %d", kind)
	}
	if fa, fb := ConfigFingerprint(file("192.0.2.10")), ConfigFingerprint(file("192.0.2.11")); fa == "" || fa == fb {
		t.Errorf("fingerprints %q %q", fa, fb)
	}
	h2has(t, r5roll(file("192.0.2.10"), file("192.0.2.11"), "cisco-ios"), "no ntp server 192.0.2.11", "ntp server 192.0.2.10")
}
