package guard

import "testing"

// review 2026-12-04 B: a shell line that strings commands together, or
// names the program by its path, hid the change behind a harmless first
// word.
func TestReview1204ShellLinesFlagged(t *testing.T) {
	for in, want := range map[string]string{
		"cd /tmp && rm -rf work":           ReasonErase,
		"ls; reboot":                       ReasonReload,
		"ls ;reboot":                       ReasonReload,
		"/sbin/reboot":                     ReasonReload,
		"sudo /usr/sbin/shutdown -r now":   ReasonReload,
		"uptime | xargs reboot":            ReasonReload,
		"uptime | xargs -n 1 reboot":       ReasonReload,
		"nohup reboot &":                   ReasonReload,
		"env LANG=C /sbin/poweroff":        ReasonReload,
		"time systemctl restart nginx":     ReasonInterface,
		"exec /sbin/halt":                  ReasonReload,
		"false || systemctl reboot":        ReasonReload,
		"echo y | sudo -S reboot":          ReasonReload,
		"ls -l | grep x; /usr/bin/rm -f y": ReasonErase,
		"/system/reboot":                   ReasonReload,
	} {
		hits := Check([]string{in})
		if len(hits) != 1 || hits[0].Reason != want {
			t.Errorf("%q: hits %+v, want %q", in, hits, want)
		}
	}
}

// The network devices' read pipes, and shell reads strung together, stay
// unflagged: a filter after "|" is not a command, whatever words it holds.
func TestReview1204ReadPipesStaySafe(t *testing.T) {
	safe := []string{
		"show run | include x", "show running-config | include reload|reboot",
		"show log | begin y", "show log | begin reboot", "display cur | include z",
		"display current-configuration | include sysname|undo",
		"show run | section interface", "show run | i hostname|interface",
		"show interfaces | no-more", "show configuration | display set",
		"show configuration | save /var/tmp/a.txt", "show run | format x",
		"show log | match reboot", "show system interface | grep -i edit",
		"get system status | grep config", "show run | exclude shutdown",
		"show run | include ^username", "show tech | redirect flash:t.txt",
		"journalctl -b | grep -i reboot", "ps aux | grep kill", "dmesg | tail",
		"ls -l; df -h", "date; uptime", "cat /etc/hosts && hostname", "free -m && df -h",
		"uptime; who; last reboot", "ip a; ip r", "id || true",
		"/interface print", "/ip/address/print", "/system resource print",
		"exec interface dhcpclient-renew port1", "exec router clear bgp all",
		"execute ping 192.0.2.1", "exec ping 192.0.2.1", "show system | display xml",
	}
	if hits := Check(safe); len(hits) != 0 {
		t.Errorf("safe commands flagged: %+v", hits)
	}
}
