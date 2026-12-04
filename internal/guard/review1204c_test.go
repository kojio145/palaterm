package guard

import "testing"

// review 2026-12-04 final2 B (接続): commands another program runs were not
// read — the program xargs runs with no argument written, "sudo tee",
// the string of "sh -c", what "ssh host …" runs on the far end.
func TestReview1204cInnerCommandsFlagged(t *testing.T) {
	for in, want := range map[string]string{
		"ls | xargs rm":                                                    ReasonErase,
		"ls /tmp/x | xargs -0 rm":                                          ReasonErase,
		"find /tmp -name '*.log' | xargs shred":                            ReasonErase,
		"pgrep x | xargs kill":                                             ReasonInterface,
		"echo 192.0.2.5 lab | sudo tee -a /etc/hosts":                      ReasonWrite,
		"sudo tee /etc/resolv.conf":                                        ReasonWrite,
		"tee /etc/motd":                                                    ReasonWrite,
		"sh -c 'reboot'":                                                   ReasonReload,
		"sh -c reboot":                                                     ReasonReload,
		"/bin/sh -c 'ls; reboot'":                                          ReasonReload,
		"sudo sh -c \"cd /var && rm -rf lab\"":                             ReasonErase,
		"dash -ec 'systemctl restart sshd'":                                ReasonInterface,
		"ssh ops@192.0.2.10 reboot":                                        ReasonReload,
		"ssh 192.0.2.10 'sudo reboot'":                                     ReasonReload,
		"ssh -p 2222 -l ops 192.0.2.10 halt":                               ReasonReload,
		"ssh -t jump1 'ls; sudo poweroff'":                                 ReasonReload,
		"ssh jump1 ssh 192.0.2.10 reboot":                                  ReasonReload,
		"uptime; ssh ops@192.0.2.10 rm -rf /tmp":                           ReasonErase,
		"ssh -o StrictHostKeyChecking=no lab \"echo x | sudo tee /etc/x\"": ReasonWrite,
	} {
		hits := Check([]string{in})
		if len(hits) != 1 || hits[0].Reason != want {
			t.Errorf("%q: hits %+v, want %q", in, hits, want)
		}
	}
}

// What stays unflagged: network ssh / show lines, read pipes, shell reads
// run by sh -c or on the far end of ssh, quoted text holding the words.
func TestReview1204cNoNewFalseAlarms(t *testing.T) {
	safe := []string{
		// network devices' ssh: options and keywords, no command
		"ssh -l ops 192.0.2.10", "ssh -l ops -p 2222 192.0.2.10", "ssh ops@192.0.2.10",
		"ssh -v 2 -l ops 192.0.2.10", "ssh -vrf mgmt -l ops 192.0.2.10",
		"ssh 192.0.2.10 routing-instance mgmt", "ssh 192.0.2.10 interface ge-0/0/0",
		"ssh 192.0.2.10 source-address 192.0.2.1", "ssh 192.0.2.10 user ops",
		"ssh ops@192.0.2.10 vrf management", "ssh 192.0.2.10 source-interface Loopback0",
		"ssh 192.0.2.10 inet", "ssh -l ops 192.0.2.10 22",
		// show lines that name ssh
		"show ssh", "show ip ssh", "show ssh sessions", "show ssh server", "display ssh server status",
		"show run | include ssh", "show run | i ssh|reboot", "show logging | include sh -c",
		"show users", "show sessions", "show history", "show clock", "show running-config",
		"display current-configuration | include sh", "show configuration | display set",
		"terminal length 0", "set cli screen-length 0", "screen-length 0 temporary",
		// shell reads, through sh -c / ssh / xargs / tee to nowhere
		"sh -c 'uptime; df -h'", "sh -c ls", "/bin/sh -c \"cat /etc/hosts\"",
		"ssh ops@192.0.2.10 uptime", "ssh 192.0.2.10 'df -h; free -m'", "ssh jump1 cat /etc/hosts",
		"ls | xargs echo", "ls | xargs -n 1 wc -l", "find /var/log -name '*.log' | xargs ls -l",
		"cat /etc/hosts | xargs", "echo x | sudo cat",
		"sudo -i", "sudo su", "do sh run", "run show interfaces terse",
		// quoted words alone
		"echo 'sh -c reboot'", "grep -r 'ssh host reboot' /var/log", "show log | match \"sh -c\"",
		"show run | include \"ssh 192.0.2.10 reboot\"",
	}
	if hits := Check(safe); len(hits) != 0 {
		t.Errorf("safe commands flagged: %+v", hits)
	}
}

func TestReview1204cInnerCommand(t *testing.T) {
	for in, want := range map[string]string{
		"sh -c 'ls; reboot'":             "ls; reboot",
		"sh -c reboot now":               "reboot",
		"ssh -p 22 ops@192.0.2.10 'a b'": "a b",
		"ssh 192.0.2.10 df -h":           "df -h",
	} {
		got, ok := innerCommand(in)
		if !ok || got != want {
			t.Errorf("%q: innerCommand = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"ssh 192.0.2.10", "ssh -l ops 192.0.2.10", "show ssh", "sh run", "bash"} {
		if got, ok := innerCommand(in); ok {
			t.Errorf("%q: innerCommand = %q, want none", in, got)
		}
	}
}
