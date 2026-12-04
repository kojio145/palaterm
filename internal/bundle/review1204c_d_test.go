package bundle

// The data fixes of the second final review of 2026-12-04 (B).

import (
	"testing"

	"github.com/kojio145/palaterm/internal/model"
)

func labInv1204c(d model.Device) *model.Inventory {
	return &model.Inventory{
		DeviceGroups: []model.DeviceGroup{{Name: "lab", Username: "ops", Password: "grp-pw"}},
		Devices:      []model.Device{d},
	}
}

func applyCSV(t *testing.T, inv *model.Inventory, text string) Summary {
	t.Helper()
	c, err := ReadDevicesCSVText(text, "devices.csv")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := Apply(inv, c, Options{})
	if len(s.Invalid) != 0 {
		t.Fatalf("invalid: %v", s.Invalid)
	}
	return s
}

// A CSV without the useGroupCreds column keeps the device's グループ既定を使う;
// its blank credential cells then keep the device's own credentials, as
// any row's do — not wiped as a row saying useGroupCreds wipes them.
func TestReview1204cMissingGroupCredsKeepsOwn(t *testing.T) {
	inv := labInv1204c(model.Device{Name: "lab-sw1", Group: "lab", Host: "192.0.2.11", Conn: model.ConnSSH,
		UseGroupCreds: true, Username: "ops", Password: "own-pw", EnablePassword: "own-en", Enabled: true, OSType: "generic"})
	applyCSV(t, inv, "name,group,host,conn,username,password,enablePassword\nlab-sw1,lab,192.0.2.11,ssh,,,\n")
	got := inv.Devices[0]
	if !got.UseGroupCreds || got.Username != "ops" || got.Password != "own-pw" || got.EnablePassword != "own-en" {
		t.Errorf("own credentials after a CSV without useGroupCreds: %+v", got)
	}
	// The column there and saying true: blanked, as before.
	applyCSV(t, inv, "name,group,host,conn,useGroupCreds,username,password,enablePassword\nlab-sw1,lab,192.0.2.11,ssh,true,,,\n")
	got = inv.Devices[0]
	if !got.UseGroupCreds || got.Username != "" || got.Password != "" || got.EnablePassword != "" {
		t.Errorf("a row saying useGroupCreds kept own credentials: %+v", got)
	}
}

// A CSV without the port column that changes the method: a port that was
// the old method's default (or none) becomes the new one's default; a port
// chosen by hand stays; the same method keeps the port.
func TestReview1204cMissingPortFollowsMethod(t *testing.T) {
	cases := []struct {
		name     string
		from     model.ConnMethod
		port     int
		toCSV    string
		wantPort int
		wantEff  int
	}{
		{"ssh 22 -> telnet", model.ConnSSH, 22, "telnet", 0, 23},
		{"telnet 23 -> ssh", model.ConnTelnet, 23, "ssh", 0, 22},
		{"ssh none -> telnet", model.ConnSSH, 0, "telnet", 0, 23},
		{"ssh 2222 -> telnet keeps", model.ConnSSH, 2222, "telnet", 2222, 2222},
		{"ssh 22 same method keeps", model.ConnSSH, 22, "ssh", 22, 22},
	}
	for _, c := range cases {
		inv := labInv1204c(model.Device{Name: "lab-sw1", Group: "lab", Host: "192.0.2.11", Conn: c.from, Port: c.port,
			Username: "ops", Password: "pw", Enabled: true, OSType: "generic"})
		applyCSV(t, inv, "name,group,host,conn\nlab-sw1,lab,192.0.2.11,"+c.toCSV+"\n")
		got := inv.Devices[0]
		if got.Port != c.wantPort || got.EffectivePort() != c.wantEff {
			t.Errorf("%s: port %d (effective %d), want %d (%d)", c.name, got.Port, got.EffectivePort(), c.wantPort, c.wantEff)
		}
	}
	// Neither column: the device keeps both.
	inv := labInv1204c(model.Device{Name: "lab-sw1", Group: "lab", Host: "192.0.2.11", Conn: model.ConnTelnet, Port: 23,
		Username: "ops", Password: "pw", Enabled: true, OSType: "generic"})
	applyCSV(t, inv, "name,group,host\nlab-sw1,lab,192.0.2.11\n")
	if got := inv.Devices[0]; got.Conn != model.ConnTelnet || got.Port != 23 {
		t.Errorf("no conn/port columns: %s %d", got.Conn, got.Port)
	}
}
