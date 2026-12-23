package model

import (
	"strings"
	"testing"
)

func routed() Device {
	return Device{Name: "lab-rt1", Host: "192.0.2.1", Port: 2222, Conn: ConnSSH, OSType: "generic", Username: "admin", Password: "pw",
		UseMyBastion: true,
		AltRoutes: []AltRoute{
			{Name: " LAN 側 ", Host: " 192.0.2.129 ", Bastions: []Bastion{{Method: BastionTelnet, Host: " 192.0.2.2 ", Username: "ops", Password: "bp"}}},
			{Host: "192.0.2.130", Conn: ConnTelnet, Port: 2323, UseMyBastion: true},
		}}
}

func TestViaRoute(t *testing.T) {
	d := routed()
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if r := d.AltRoutes[0]; r.Name != "LAN 側" || r.Host != "192.0.2.129" || r.Bastions[0].Host != "192.0.2.2" {
		t.Errorf("not saved as dialed: %+v", r)
	}
	v := d.ViaRoute(1)
	if v.Host != "192.0.2.129" || v.Conn != ConnSSH || v.Port != 0 || v.UseMyBastion || len(v.Bastions) != 1 || v.Via != "LAN 側" || v.AltRoutes != nil {
		t.Errorf("route 1: %+v", v)
	}
	if v.Name != d.Name || v.Username != d.Username || v.Password != d.Password {
		t.Error("route 1 lost the device's name or login")
	}
	v = d.ViaRoute(2)
	if v.Host != "192.0.2.130" || v.Conn != ConnTelnet || v.Port != 2323 || !v.UseMyBastion || len(v.Bastions) != 0 || v.Via != "予備の経路2" {
		t.Errorf("route 2: %+v", v)
	}
	for _, n := range []int{0, 3, -1} {
		if v := d.ViaRoute(n); v.Host != d.Host || v.Via != "" || len(v.AltRoutes) != 2 {
			t.Errorf("route %d is not the usual one: %+v", n, v)
		}
	}
	// The route's own slices are not the device's.
	v = d.ViaRoute(1)
	v.Bastions[0].Host = "changed"
	if d.AltRoutes[0].Bastions[0].Host != "192.0.2.2" {
		t.Error("ViaRoute shares the route's hops")
	}
	if w := d.WithoutBastions(); w.AltRoutes != nil {
		t.Error("WithoutBastions keeps the other routes")
	}
}

func TestValidateRoutes(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(*Device)
		want string
	}{
		{"no address", func(d *Device) { d.AltRoutes[0].Host = " " }, "予備の経路1: IPアドレスは必須です"},
		{"bad address", func(d *Device) { d.AltRoutes[1].Host = "192.0.2.1 x" }, "予備の経路2: "},
		{"bad method", func(d *Device) { d.AltRoutes[0].Conn = ConnSerial }, "予備の経路1: 接続方式が不正です"},
		{"bad hop", func(d *Device) { d.AltRoutes[0].Bastions[0].Host = "a b" }, "予備の経路1: 踏み台1段目のホスト形式が不正です"},
		{"serial device", func(d *Device) { d.Conn, d.UseMyBastion = ConnSerial, false }, "シリアル接続の機器には予備の経路を登録できません"},
		{"line break in the name", func(d *Device) { d.AltRoutes[0].Name = "a\nb" }, "予備の経路1: 名前に"},
	} {
		d := routed()
		c.edit(&d)
		if err := d.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A device with no address of its own may have one on another route.
	d := routed()
	d.Host = ""
	if err := d.Validate(); err != nil {
		t.Errorf("empty usual address: %v", err)
	}
	// 共有用: the other routes' hops lose their logins too.
	d = routed()
	d.StripBastionCredentials()
	if b := d.AltRoutes[0].Bastions[0]; b.Username != "" || b.Password != "" || b.Host == "" {
		t.Errorf("route hop after strip: %+v", b)
	}
}
