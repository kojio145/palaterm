package guard

import "testing"

// Final review 2026-12-10 (A-2 and B): three ways round the warning, and
// the network devices' words that were missing. Lab values only.

func r10want(t *testing.T, cases map[string]string) {
	t.Helper()
	for cmd, want := range cases {
		hits := Check([]string{cmd})
		if len(hits) != 1 {
			t.Errorf("%q: want 1 hit, got %d", cmd, len(hits))
			continue
		}
		if hits[0].Reason != want {
			t.Errorf("%q: reason %q, want %q", cmd, hits[0].Reason, want)
		}
	}
}

// A-2: what a control key leaves behind, the prefixes of "configure", and
// "save" with an argument.
func TestReview1210A2(t *testing.T) {
	r10want(t, map[string]string{
		// After a control key: {ctrl+u} wipes the line typed so far.
		"show clock{ctrl+u}reload{enter}":   ReasonReload,
		"show clock{ctrl+u}reload":          ReasonReload,
		"show version{ctrl+c}conf t{enter}": ReasonConfigMode,
		"{ctrl+z}wr{enter}":                 ReasonWrite,
		"show users{esc}write erase{enter}": ReasonErase,
		// Lines flagged before keep their reason.
		"show clock{enter}reload{enter}": ReasonReload,
		"copy run{tab} sta{tab}{enter}":  ReasonWrite,
		"conf{tab} t{enter}":             ReasonConfigMode,
		// "configure" in any prefix from "conf".
		"confi t":            ReasonConfigMode,
		"configu terminal":   ReasonConfigMode,
		"configur t":         ReasonConfigMode,
		"configure t":        ReasonConfigMode,
		"confi":              ReasonConfigMode,
		"configur terminal":  ReasonConfigMode,
		"conf t":             ReasonConfigMode,
		"configure terminal": ReasonConfigMode,
		// "save" with an argument (Comware / VRP).
		"save force":          ReasonWrite,
		"save main":           ReasonWrite,
		"save backup":         ReasonWrite,
		"save flash:/lab.cfg": ReasonWrite,
		"save":                ReasonWrite,
		"save safely":         ReasonWrite,
	})
}

// The words added for network devices (the user's call: no new Linux
// words).
func TestReview1210NetworkWords(t *testing.T) {
	r10want(t, map[string]string{
		// Redirections without the blanks.
		"echo x >/etc/hosts":     ReasonWrite,
		"echo x 1>/tmp/lab.txt":  ReasonWrite,
		"echo x 1> /tmp/lab.txt": ReasonWrite,
		"cat a>>b":               ReasonWrite,
		"cat a >>b":              ReasonWrite,
		"echo x 2>/tmp/err.txt":  ReasonWrite,
		// FortiGate.
		"execute factoryreset2":     ReasonReload,
		"exe factoryreset2":         ReasonReload,
		"execute ha reset-uptime":   ReasonReload,
		"execute erase-disk SYSTEM": ReasonErase,
		"execute erase-disk":        ReasonErase,
		"execute disk format 1":     ReasonErase,
		// Junos.
		"file delete /var/tmp/lab.txt":                   ReasonErase,
		"file copy /var/tmp/a.conf /config/juniper.conf": ReasonWrite,
		"file rename /var/tmp/a.txt /var/tmp/b.txt":      ReasonWrite,
		// PAN-OS.
		"clear session all":                          ReasonInterface,
		"clear session all filter application ssh":   ReasonInterface,
		"debug software restart process mgmt-server": ReasonReload,
		// Clears that drop neighbours, tunnels, translations, lines.
		"clear bgp all *":                  ReasonInterface,
		"clear bgp ipv4 unicast 192.0.2.1": ReasonInterface,
		"clear crypto sa":                  ReasonInterface,
		"clear crypto session":             ReasonInterface,
		"clear ip eigrp neighbors":         ReasonInterface,
		"clear ip eigrp 100 neighbors":     ReasonInterface,
		"clear ip nat translation *":       ReasonInterface,
		"clear line 5":                     ReasonInterface,
		// IOS output written into the config.
		"show run | redirect nvram:startup-config":  ReasonWrite,
		"show run | append startup-config":          ReasonWrite,
		"show run | redirect system:running-config": ReasonWrite,
		// Yamaha.
		"ipv6 route default gateway pp 1": ReasonInterface,
		"telnetd service off":             ReasonInterface,
		"sshd service off":                ReasonInterface,
		"sshd service on":                 ReasonInterface,
		"login user ops lab-pass":         ReasonInterface,
		"snmp community read-only lab":    ReasonInterface,
		"snmp community read-write lab":   ReasonInterface,
		"snmpv2c community read-only lab": ReasonInterface,
		"disconnect pp 1":                 ReasonInterface,
		"disconnect 1":                    ReasonInterface,
		"ipsec sa delete all":             ReasonInterface,
		"ipsec sa delete 1":               ReasonInterface,
	})
}

// No new false alarm on the reads: show / display / ping / traceroute,
// the output filters with ">" in them, prompts, quotes, tokens that only
// read.
func TestReview1210ReadsStaySafe(t *testing.T) {
	safe := []string{
		// show / display / get of what the new words change
		"show bgp summary", "show ip bgp summary", "show crypto session", "show crypto ipsec sa",
		"show ip nat translations", "show ip eigrp neighbors", "show line", "show users",
		"show session all", "show session all filter application ssh", "show ipv6 route",
		"show snmp community", "show sshd public key", "show status pp 1", "show ipsec sa",
		"show config", "display current-configuration", "display saved-configuration",
		"display ip routing-table", "get system ha status", "execute disk list",
		"diagnose sys ha status", "file list /var/tmp", "file show /var/log/messages",
		"show log | match file", "show system storage", "show configuration | display set",
		// ping / traceroute
		"ping 192.0.2.1", "ping 192.0.2.1 repeat 5 size 1500", "ping6 2001:db8::1",
		"traceroute 192.0.2.1", "tracert 192.0.2.1", "execute ping 192.0.2.1",
		"execute traceroute 192.0.2.1", "ping -c 3 192.0.2.1",
		// ">" in a device's output filter, or as a prompt
		"show ip bgp | include *>", "show ip bgp | i *>i", "show route | match >",
		"show bgp ipv4 unicast | include >", "show route | match \"> to\"",
		"show log | include ->", "show run | i =>", "display bgp routing-table | include >",
		"show interfaces | include (up|down)", "show ip bgp | include >|r>",
		"lab-sw1>show version", "ops@jump1> show version", "lab-sw1>",
		// shell lines that write nothing
		"ls >/dev/null", "ls 2>/dev/null", "ls>/dev/null", "ls 2>&1", "ls 2>&1 | head",
		"awk '$1>5' /tmp/lab.txt", "grep 'a>b' /tmp/lab.txt", "grep \"->\" /tmp/lab.txt",
		"echo $((1>0))",
		// a copy of "show tech" onto flash stays as it was
		"show tech | redirect flash:t.txt", "show tech | append flash:t.txt",
		// tokens that only read
		"sh{tab}run{enter}", "show users{ctrl+c}", "ping 192.0.2.1{ctrl+^}x",
		"show version{enter}{ctrl+c}show clock{enter}", "show int{tab} status{enter}",
		"{ctrl+u}show clock{enter}",
		// look-alikes of "configure" / "save"
		"show configuration", "show conflicts", "saved", "show save",
		"display current-configuration | include save",
	}
	for _, s := range safe {
		if hits := Check([]string{s}); len(hits) != 0 {
			t.Errorf("safe command flagged: %q %+v", s, hits)
		}
	}
}

// Diff review 2026-12-10: a backup sent away is no change — the redirect
// is judged by the destination's start, Junos "file copy" to a URL reads.
func TestReview1210BackupsStayReads(t *testing.T) {
	for _, c := range []string{
		"show running-config | redirect tftp://192.0.2.10/lab-sw1-running-config.txt",
		"show running-config | redirect flash:running-config.bak",
		"show startup-config | redirect bootflash:lab-startup-config.txt",
		"file copy /config/juniper.conf.gz scp://ops@192.0.2.10/lab/",
		"file copy /config/juniper.conf.gz ftp://192.0.2.10/lab/",
	} {
		if h := Check([]string{c}); len(h) != 0 {
			t.Errorf("%q flagged: %v", c, h)
		}
	}
	for _, c := range []string{
		"show running-config | redirect nvram:startup-config",
		"show tech | redirect startup-config",
		"show run | append system:running-config",
		"file copy scp://ops@192.0.2.10/lab/juniper.conf /config/juniper.conf",
		"file copy /var/tmp/a.conf /config/juniper.conf",
		"file rename /var/tmp/a /var/tmp/b",
	} {
		if h := Check([]string{c}); len(h) == 0 {
			t.Errorf("%q not flagged", c)
		}
	}
}
