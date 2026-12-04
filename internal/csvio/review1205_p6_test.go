package csvio

import (
	"testing"

	"github.com/kojio145/palaterm/internal/model"
)

// Review 2026-12-05 P-6: the table and the CSV drop the line breaks at the
// end of a password cell; one inside it is Validate's to refuse, and the
// table marks the cell it was typed in.

func TestReview1205CellsDeviceTrimsSecretLineBreaks(t *testing.T) {
	c := map[string]string{
		"name": "lab-sw1", "host": "192.0.2.1", "conn": "telnet",
		"password": " pw one \r\n", "enablePassword": "en\n", "keyPassphrase": "ph\n",
		"bastion1Host": "jump1", "bastion1Username": "ops", "bastion1Password": "hop\n", "bastion1KeyPassphrase": "hp\r\n",
	}
	d, errs := CellsDevice(c)
	if len(errs) != 0 {
		t.Fatalf("errors = %v", errs)
	}
	if d.Password != " pw one " || d.EnablePassword != "en" || d.KeyPassphrase != "ph" || d.Bastions[0].Password != "hop" || d.Bastions[0].KeyPassphrase != "hp" {
		t.Errorf("device = %+v", d)
	}
	// Canonical cells (what an import compares with the stored device).
	if got := DeviceCells(d)["password"]; got != " pw one " {
		t.Errorf("cells password = %q", got)
	}
}

func TestReview1205ErrorColumnOfSecrets(t *testing.T) {
	for _, c := range []struct {
		col string
		set func(*model.Device)
	}{
		{"password", func(d *model.Device) { d.Password = "a\nb" }},
		{"enablePassword", func(d *model.Device) { d.EnablePassword = "a\nb" }},
		{"keyPassphrase", func(d *model.Device) { d.KeyPassphrase = "a\nb" }},
		{"bastion1Password", func(d *model.Device) {
			d.Bastions = []model.Bastion{{Host: "jump1", Method: model.BastionSSH, Username: "ops", Password: "a\nb"}}
		}},
		{"bastion1KeyPassphrase", func(d *model.Device) {
			d.Bastions = []model.Bastion{{Host: "jump1", Method: model.BastionSSH, Username: "ops", KeyPassphrase: "a\nb"}}
		}},
	} {
		d := model.Device{Name: "lab-sw1", Host: "192.0.2.1", Conn: model.ConnSSH, OSType: "generic"}
		c.set(&d)
		err := d.Validate()
		if err == nil {
			t.Errorf("%s: no error", c.col)
			continue
		}
		if got := ErrorColumn(err.Error()); got != c.col {
			t.Errorf("ErrorColumn(%q) = %s, want %s", err, got, c.col)
		}
	}
}

// The device CSV: a password cell ending in a line break (edited in Excel)
// comes in without it; an export read back is unchanged.
func TestReview1205ImportTrimsSecretLineBreaks(t *testing.T) {
	ds, err := Import("name,host,conn,password,enablePassword\r\nlab-sw1,192.0.2.1,telnet,\" pw one \n\",\"en\r\n\"\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].Password != " pw one " || ds[0].EnablePassword != "en" {
		t.Fatalf("devices = %+v", ds)
	}
}
