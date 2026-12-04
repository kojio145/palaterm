package model

import (
	"strings"
	"testing"
)

// Review 2026-12-05 P-6: a password with a line break inside it was saved
// as it was (a pasted or imported cell), and typed to a Telnet, serial or
// jump-host login its second line went to the device as a line of its own.

func p6Device() Device {
	return Device{Name: "lab-sw1", Host: "192.0.2.1", Conn: ConnTelnet, OSType: "cisco-ios", Enabled: true}
}

func TestReview1205SecretsRefuseControlCharacters(t *testing.T) {
	for _, c := range []struct {
		label string
		set   func(*Device)
	}{
		{"パスワードに", func(d *Device) { d.Password = "pw-one\nreload" }},
		{"パスワードに", func(d *Device) { d.Password = "pw-one\rreload" }},
		{"パスワードに", func(d *Device) { d.Password = "pw\tone" }},
		{"パスワードに", func(d *Device) { d.Password = "pw\x1bone" }},
		{"enableパスワードに", func(d *Device) { d.EnablePassword = "en-one\nconf t" }},
		{"鍵パスフレーズに", func(d *Device) { d.KeyPassphrase = "phrase\nsecond" }},
		{"踏み台1段目のパスワードに", func(d *Device) {
			d.Bastions = []Bastion{{Host: "jump1", Method: BastionSSH, Username: "ops", Password: "hop\npw"}}
		}},
		{"踏み台2段目の鍵パスフレーズに", func(d *Device) {
			d.Bastions = []Bastion{{Host: "jump1", Method: BastionSSH, Username: "ops"},
				{Host: "srv1", Method: BastionSSH, Username: "ops", KeyPassphrase: "hop\nphrase"}}
		}},
	} {
		d := p6Device()
		c.set(&d)
		err := d.Validate()
		if err == nil || !strings.HasPrefix(err.Error(), c.label) || !strings.Contains(err.Error(), SecretTextMsg) {
			t.Errorf("%s: err = %v", c.label, err)
			continue
		}
		// The message never shows the secret.
		for _, part := range []string{"pw-one", "reload", "en-one", "conf t", "phrase", "hop"} {
			if strings.Contains(err.Error(), part) {
				t.Errorf("%s: the message shows the value: %v", c.label, err)
			}
		}
	}
}

// The line breaks an Excel cell leaves at the end are dropped; blanks around
// a password are part of it and stay.
func TestReview1205SecretsTrailingLineBreakDropped(t *testing.T) {
	d := p6Device()
	d.Password, d.EnablePassword, d.KeyPassphrase = " pw one \r\n", "en-one\n\n", "phrase\n"
	d.Bastions = []Bastion{{Host: "jump1", Method: BastionSSH, Username: "ops", Password: " hop pw \n", KeyPassphrase: "hp\r\n"}}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if d.Password != " pw one " || d.EnablePassword != "en-one" || d.KeyPassphrase != "phrase" {
		t.Errorf("device secrets = %q %q %q", d.Password, d.EnablePassword, d.KeyPassphrase)
	}
	if b := d.Bastions[0]; b.Password != " hop pw " || b.KeyPassphrase != "hp" {
		t.Errorf("hop secrets = %q %q", b.Password, b.KeyPassphrase)
	}
}

func TestReview1205MyBastionAndGroupSecrets(t *testing.T) {
	chain := []Bastion{{Host: "jump1", Method: BastionSSH, Username: "ops", Password: "pw\n"}}
	if err := ValidateMyBastions(chain); err != nil || chain[0].Password != "pw" {
		t.Errorf("trailing line break: err %v, password %q", err, chain[0].Password)
	}
	chain[0].Password = "pw\nsecond"
	if err := ValidateMyBastions(chain); err == nil || !strings.HasPrefix(err.Error(), "自分の踏み台1段目のパスワードに") || strings.Contains(err.Error(), "second") {
		t.Errorf("err = %v", err)
	}
	g := DeviceGroup{Name: "lab", Username: "ops", Password: " pw \n", EnablePassword: "en\r\n"}
	if err := g.ValidateCreds(); err != nil || g.Password != " pw " || g.EnablePassword != "en" {
		t.Errorf("group: err %v, %q %q", err, g.Password, g.EnablePassword)
	}
	g.EnablePassword = "en\nconf t"
	if err := g.ValidateCreds(); err == nil || !strings.Contains(err.Error(), "enableパスワードに") || strings.Contains(err.Error(), "conf") {
		t.Errorf("group err = %v", err)
	}
}
