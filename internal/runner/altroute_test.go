package runner

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
)

func deadAddr(t *testing.T) (host string, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h, p, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close()
	fmt.Sscanf(p, "%d", &port)
	return h, port
}

func splitAddr(addr string) (host string, port int) {
	h, p, _ := net.SplitHostPort(addr)
	fmt.Sscanf(p, "%d", &port)
	return h, port
}

func routeInventory(t *testing.T) *model.Inventory {
	t.Helper()
	inv := &model.Inventory{Settings: model.DefaultSettings()}
	inv.Settings.LogDir = t.TempDir()
	inv.Settings.ConnectTimeout = 4
	inv.Settings.CommandTimeout = 6
	inv.CommandSets = []model.CommandSet{{Name: "chk", Commands: []model.Command{{Text: "show version"}}}}
	return inv
}

// The usual route is down (nothing listens at the address): the device is
// reached by its other route, through a jump host, and its row and its log
// say so.
func TestBatchGoesOnToTheOtherRoute(t *testing.T) {
	bAddr, bStop := fakeBastion(t)
	defer bStop()
	bHost, bPortS, _ := net.SplitHostPort(bAddr)
	var bPort int
	fmt.Sscanf(bPortS, "%d", &bPort)
	lan, lanStop := fakeTelnetDevice(t)
	defer lanStop()
	dh, dp := deadAddr(t)

	inv := routeInventory(t)
	inv.Devices = []model.Device{{
		Name: "lab-rt1", Host: dh, Port: dp, Conn: model.ConnTelnet, OSType: "generic",
		Username: "admin", Password: "pw", CommandSet: "chk", Enabled: true,
		AltRoutes: []model.AltRoute{{Name: "LAN 側", Host: lan,
			Bastions: []model.Bastion{{Method: model.BastionSSH, Host: bHost, Port: bPort, Username: "ops", Password: "jp"}}}},
	}}
	var said bool
	res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, func(e Event) {
		if strings.Contains(e.Message, "LAN 側 で接続します") {
			said = true
		}
	})
	r := res[0]
	if !r.Success || r.Route != "LAN 側" {
		t.Fatalf("success=%v route=%q error=%s", r.Success, r.Route, r.Error)
	}
	if len(r.Warnings) == 0 || !strings.Contains(r.Warnings[0], "通常の経路で接続できなかったため、LAN 側 で接続しました") {
		t.Errorf("warnings: %v", r.Warnings)
	}
	if !said {
		t.Error("no progress line named the other route")
	}
	if b, err := os.ReadFile(r.LogPath); err != nil || !strings.Contains(string(b), "LAN 側 で接続します") {
		t.Errorf("the log does not name the other route (%v):\n%s", err, b)
	}

	// A 予約 stays on the usual route.
	res, _ = New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{NoAltRoutes: true}, nil)
	if res[0].Success || res[0].Route != "" {
		t.Errorf("NoAltRoutes: success=%v route=%q", res[0].Success, res[0].Route)
	}
}

// A device that refuses the login on its usual route is not tried by the
// other one: the same password would be typed into it again.
func TestRefusedLoginDoesNotGoOnToTheOtherRoute(t *testing.T) {
	dAddr, logins, dStop := fakeDroppingDevice(t)
	defer dStop()
	lan, lanStop := fakeTelnetDevice(t)
	defer lanStop()
	inv := routeInventory(t)
	dh, dp := splitAddr(dAddr)
	lh, lp := splitAddr(lan)
	inv.Devices = []model.Device{{
		Name: "lab-rt1", Host: dh, Port: dp, Conn: model.ConnTelnet, OSType: "generic",
		Username: "admin", Password: "pw", CommandSet: "chk", Enabled: true,
		AltRoutes: []model.AltRoute{{Host: lh, Port: lp}},
	}}
	if err := inv.Devices[0].Validate(); err != nil {
		t.Fatal(err)
	}
	res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, nil)
	if res[0].Success || res[0].Route != "" {
		t.Errorf("success=%v route=%q (%s)", res[0].Success, res[0].Route, res[0].Error)
	}
	if n := logins(); n != 1 {
		t.Errorf("the password was sent %d times", n)
	}
}

// Every route down: the failure names both.
func TestEveryRouteDown(t *testing.T) {
	dh, dp := deadAddr(t)
	ah, ap := deadAddr(t)
	inv := routeInventory(t)
	inv.Devices = []model.Device{{
		Name: "lab-rt1", Host: dh, Port: dp, Conn: model.ConnTelnet, OSType: "generic",
		Username: "admin", Password: "pw", CommandSet: "chk", Enabled: true,
		AltRoutes: []model.AltRoute{{Host: ah, Port: ap}},
	}}
	res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, nil)
	if res[0].Success || !strings.Contains(res[0].Error, "予備の経路1 でも接続できませんでした") {
		t.Errorf("success=%v error=%s", res[0].Success, res[0].Error)
	}
}

// The usual route is an SSH tunnel and the device behind it is down: the
// other route is tried (a channel the jump host could not open refused no login).
func TestTunnelRouteDownGoesOn(t *testing.T) {
	hop := fakeTunnelBastion(t)
	lan, lanStop := fakeTelnetDevice(t)
	defer lanStop()
	dh, dp := deadAddr(t)
	lh, lp := splitAddr(lan)
	inv := routeInventory(t)
	inv.Devices = []model.Device{{
		Name: "lab-rt1", Host: dh, Port: dp, Conn: model.ConnTelnet, OSType: "generic",
		Username: "admin", Password: "pw", CommandSet: "chk", Enabled: true,
		Bastions: []model.Bastion{hop}, BastionMode: model.BastionViaTunnel,
		AltRoutes: []model.AltRoute{{Host: lh, Port: lp}},
	}}
	res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, nil)
	if !res[0].Success {
		t.Errorf("tunnel: device unreachable behind the tunnel did not go on to the other route")
	}
}

// The other route's jump host echoes its password: masked in the log from
// the start, like the usual route's.
func TestOtherRouteHopSecretIsMasked(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(10 * time.Second))
				read := func() string {
					var sb strings.Builder
					buf := make([]byte, 1)
					for {
						if _, err := c.Read(buf); err != nil {
							return sb.String()
						}
						if buf[0] == '\r' || buf[0] == '\n' {
							if sb.Len() == 0 {
								continue
							}
							return sb.String()
						}
						if buf[0] < 0x80 && buf[0] >= 0x20 {
							sb.WriteByte(buf[0])
						}
					}
				}
				fmt.Fprint(c, "\r\nlogin: ")
				read()
				fmt.Fprint(c, "\r\nPassword: ")
				pw := read()
				fmt.Fprintf(c, "\r\n%s\r\n%% Login invalid\r\n\r\nlogin: ", pw)
				time.Sleep(8 * time.Second)
			}()
		}
	}()
	bh, bp := splitAddr(ln.Addr().String())
	dh, dp := deadAddr(t)
	inv := routeInventory(t)
	inv.Settings.MaskLogSecrets = true
	inv.Settings.CommandTimeout = 3
	inv.Devices = []model.Device{{
		Name: "lab-rt1", Host: dh, Port: dp, Conn: model.ConnTelnet, OSType: "generic",
		Username: "admin", Password: "pw", CommandSet: "chk", Enabled: true,
		AltRoutes: []model.AltRoute{{Host: "192.0.2.129",
			Bastions: []model.Bastion{{Method: model.BastionTelnet, Host: bh, Port: bp, Username: "ops", Password: "hopSecret99"}}}},
	}}
	res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, nil)
	b, err := os.ReadFile(res[0].LogPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "hopSecret99") {
		t.Errorf("the other route's jump-host password is in the log unmasked")
	}
	if strings.Contains(res[0].Error, "hopSecret99") {
		t.Errorf("the other route's jump-host password is in the error")
	}
}

// The second jump host of the usual route takes its password and drops the
// line: not "down" — the other route is not tried.
func TestRefusedJumpHostLoginDoesNotGoOn(t *testing.T) {
	bAddr, bStop := fakeBastion(t)
	defer bStop()
	bh, bp := splitAddr(bAddr)
	h2, logins, h2Stop := fakeDroppingDevice(t)
	defer h2Stop()
	h2h, h2p := splitAddr(h2)
	lan, lanStop := fakeTelnetDevice(t)
	defer lanStop()
	lh, lp := splitAddr(lan)
	inv := routeInventory(t)
	inv.Devices = []model.Device{{
		Name: "lab-rt1", Host: "192.0.2.10", Conn: model.ConnTelnet, OSType: "generic",
		Username: "admin", Password: "pw", CommandSet: "chk", Enabled: true,
		Bastions: []model.Bastion{
			{Method: model.BastionSSH, Host: bh, Port: bp, Username: "ops", Password: "jp", JumpCommand: "telnet {host}:{port}"},
			{Method: model.BastionTelnet, Host: h2h, Port: h2p, Username: "ops", Password: "hop2pw"},
		},
		AltRoutes: []model.AltRoute{{Host: lh, Port: lp}},
	}}
	if err := inv.Devices[0].Validate(); err != nil {
		t.Fatal(err)
	}
	res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, nil)
	if n := logins(); n != 1 {
		t.Errorf("the jump host was sent its password %d times", n)
	}
	if res[0].Route != "" {
		t.Errorf("went on to the other route after a jump host refused its login")
	}
}

// Five devices whose usual route is down fall back at once to the same
// backup jump host, which takes one login at a time: they wait their turn
// there as on a usual route's jump host, and all pass.
func TestOtherRoutesShareAFullJumpHost(t *testing.T) {
	bAddr, peak, bStop := fakeLimitedBastion(t, 1)
	defer bStop()
	bh, bp := splitAddr(bAddr)
	inv := routeInventory(t)
	for i := 0; i < 5; i++ {
		lan, stop := fakeTelnetDevice(t)
		defer stop()
		dh, dp := deadAddr(t)
		inv.Devices = append(inv.Devices, model.Device{
			Name: fmt.Sprintf("lab-rt%d", i+1), Host: dh, Port: dp, Conn: model.ConnTelnet, OSType: "generic",
			Username: "admin", Password: "pw", CommandSet: "chk", Enabled: true,
			AltRoutes: []model.AltRoute{{Host: lan,
				Bastions: []model.Bastion{{Method: model.BastionSSH, Host: bh, Port: bp, Username: "ops", Password: "jp"}}}},
		})
	}
	res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, nil)
	for _, r := range res {
		if !r.Success || r.Route == "" {
			t.Errorf("%s: success=%v route=%q (%s)", r.Device, r.Success, r.Route, r.Error)
		}
	}
	if peak() > 1 {
		t.Errorf("the backup jump host served %d at once", peak())
	}
}
