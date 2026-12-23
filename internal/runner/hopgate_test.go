package runner

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/kojio145/palaterm/internal/model"
)

// fakeLimitedBastion is fakeBastion that takes only limit logins at once,
// as a router's few VTY lines do: a connection over the limit is closed as
// soon as it is made. peak is the most it served at once.
func fakeLimitedBastion(t *testing.T, limit int) (addr string, peak func() int, stop func()) {
	t.Helper()
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(testSigner(t))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	active, most := 0, 0
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			if active >= limit {
				mu.Unlock()
				conn.Close()
				continue
			}
			active++
			most = max(most, active)
			mu.Unlock()
			go func() {
				serveBastion(conn, cfg, "lab-jump$ ", nil)
				mu.Lock()
				active--
				mu.Unlock()
			}()
		}
	}()
	return ln.Addr().String(), func() int { mu.Lock(); defer mu.Unlock(); return most }, func() { ln.Close() }
}

func gateInventory(t *testing.T, bAddr string, devAddrs []string) *model.Inventory {
	t.Helper()
	bHost, bPortS, _ := net.SplitHostPort(bAddr)
	var bPort int
	fmt.Sscanf(bPortS, "%d", &bPort)
	inv := &model.Inventory{Settings: model.DefaultSettings()}
	inv.Settings.LogDir = t.TempDir()
	inv.Settings.ConnectTimeout = 5
	inv.Settings.CommandTimeout = 6
	inv.Settings.MaxParallel = 10
	inv.CommandSets = []model.CommandSet{{Name: "chk", Commands: []model.Command{{Text: "show version"}}}}
	for i, a := range devAddrs {
		inv.Devices = append(inv.Devices, model.Device{
			Name: fmt.Sprintf("lab-sw%d", i+1), Host: a, Conn: model.ConnTelnet, OSType: "generic",
			Username: "admin", Password: "pw", CommandSet: "chk", Enabled: true,
			Bastions: []model.Bastion{{Method: model.BastionSSH, Host: bHost, Port: bPort, Username: "ops", Password: "jp"}},
		})
	}
	return inv
}

// A jump host that takes fewer logins at once than the batch opens: the
// devices it turned away are tried again after another has finished, and
// the whole batch passes (until v1.10.14 they failed).
func TestBatchThroughAJumpHostWithALoginLimit(t *testing.T) {
	for _, limit := range []int{1, 2} {
		t.Run(fmt.Sprintf("limit %d", limit), func(t *testing.T) {
			bAddr, peak, bStop := fakeLimitedBastion(t, limit)
			defer bStop()
			var addrs []string
			for i := 0; i < 5; i++ {
				a, stop := fakeTelnetDevice(t)
				defer stop()
				addrs = append(addrs, a)
			}
			inv := gateInventory(t, bAddr, addrs)
			var waits atomic.Int32
			res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, func(e Event) {
				if e.Phase == PhaseQueued && strings.Contains(e.Message, "踏み台") {
					waits.Add(1)
				}
			})
			for _, r := range res {
				if !r.Success {
					t.Errorf("%s failed: %s", r.Device, r.Error)
				}
			}
			if peak() > limit {
				t.Errorf("the jump host served %d at once, limit %d", peak(), limit)
			}
			if waits.Load() == 0 {
				t.Error("no device said it was waiting for the jump host")
			}
		})
	}
}

// A device that is down behind a jump host the others pass: tried twice
// at most, it fails with its own reason and the rest are not held up.
func TestBatchDeadDeviceBehindASharedJumpHost(t *testing.T) {
	bAddr, bStop := fakeBastion(t)
	defer bStop()
	a1, s1 := fakeTelnetDevice(t)
	defer s1()
	a2, s2 := fakeTelnetDevice(t)
	defer s2()
	dead, _ := net.Listen("tcp", "127.0.0.1:0")
	deadAddr := dead.Addr().String()
	dead.Close() // nothing listens there: the hop's telnet is refused
	inv := gateInventory(t, bAddr, []string{a1, deadAddr, a2})
	res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, nil)
	for i, r := range res {
		if (i == 1) == r.Success {
			t.Errorf("%s: success=%v (%s)", r.Device, r.Success, r.Error)
		}
	}
}

func TestHopGateCountsDownAndBack(t *testing.T) {
	g := newHopGate("192.0.2.10:22")
	ctx := context.Background()
	if !g.enter(ctx, nil) {
		t.Fatal("an open gate refused")
	}
	if g.turnedAway() {
		t.Error("a device alone on the jump host gets a second try")
	}
	g.enter(ctx, nil)
	g.enter(ctx, nil) // three on it
	if !g.turnedAway() || g.limit != 2 || g.inUse != 2 {
		t.Fatalf("after one refusal: limit=%d inUse=%d, want 2 and 2", g.limit, g.inUse)
	}
	entered := make(chan bool, 1)
	go func() { entered <- g.enter(ctx, nil) }()
	select {
	case <-entered:
		t.Fatal("entered a full gate")
	case <-time.After(100 * time.Millisecond):
	}
	g.leave()
	if !<-entered {
		t.Fatal("not let in after a place was given back")
	}
	// The second try failed too: it was not the limit, the gate is open again.
	g.failedAgain()
	if g.limit != 0 {
		t.Errorf("limit=%d after a second failure, want 0 (open)", g.limit)
	}
	// 中止 ends the wait.
	g.limit = 1
	cctx, cancel := context.WithCancel(ctx)
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	if g.enter(cctx, nil) {
		t.Error("entered a full gate after the run was stopped")
	}
}

// The user's own jump hosts take the whole batch: only a device's own
// last jump host is gated.
func TestHopGateKeySkipsTheUsersOwnJumpHost(t *testing.T) {
	d := &model.Device{Name: "lab-sw1", Host: "192.0.2.21", Conn: model.ConnSSH, Bastions: []model.Bastion{
		{Method: model.BastionSSH, Host: "jump1", Username: "ops", Mine: true}}}
	if k := hopGateKey(d); k != "" {
		t.Errorf("own jump host gated: %q", k)
	}
	d.Bastions = append(d.Bastions, model.Bastion{Method: model.BastionSSH, Host: "192.0.2.10", Username: "ops"})
	if k := hopGateKey(d); k != "192.0.2.10:22" {
		t.Errorf("key = %q", k)
	}
	if hopGateKey(&model.Device{Name: "c1", Conn: model.ConnSerial}) != "" {
		t.Error("a serial device gated")
	}
}

// fakeDroppingDevice asks for a login and a password and then drops the
// line, as a device does on a wrong password: logins counts the passwords
// it was sent.
func fakeDroppingDevice(t *testing.T) (addr string, logins func() int, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var n atomic.Int32
	readLine := func(c net.Conn) bool {
		buf := make([]byte, 1)
		for {
			if _, err := c.Read(buf); err != nil {
				return false
			}
			if buf[0] == '\r' || buf[0] == '\n' {
				return true
			}
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(10 * time.Second))
				fmt.Fprint(c, "\r\nlogin: ")
				if !readLine(c) {
					return
				}
				fmt.Fprint(c, "\r\nPassword: ")
				if !readLine(c) {
					return
				}
				n.Add(1)
				fmt.Fprint(c, "\r\n% Login invalid\r\n")
			}()
		}
	}()
	return ln.Addr().String(), func() int { return int(n.Load()) }, func() { ln.Close() }
}

// A device that drops the line after the password (a wrong one), behind a
// jump host other devices are on: the hop's prompt is back, which reads as
// a failed jump — but a password was asked for, so it is not tried again
// (a second wrong password is a step toward a lockout).
func TestRefusedLoginBehindASharedJumpHostIsNotRetried(t *testing.T) {
	bAddr, bStop := fakeBastion(t)
	defer bStop()
	good, gStop := fakeTelnetDevice(t)
	defer gStop()
	bad, logins, dStop := fakeDroppingDevice(t)
	defer dStop()
	inv := gateInventory(t, bAddr, []string{good, bad, good})
	res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, nil)
	if res[1].Success {
		t.Fatalf("the dropping device passed: %+v", res[1])
	}
	if n := logins(); n != 1 {
		t.Errorf("the password was sent %d times, want once (error: %s)", n, res[1].Error)
	}
	if !res[0].Success || !res[2].Success {
		t.Errorf("the others: %q / %q", res[0].Error, res[2].Error)
	}
}

// 中止 while a device waits for the jump host: it is not dialed.
func TestStoppedWhileWaitingForTheJumpHostDialsNothing(t *testing.T) {
	g := newHopGate("192.0.2.10:22")
	g.limit, g.inUse = 1, 1
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	// 198.51.100.x would take the connect timeout to fail if it were dialed.
	dev := &model.Device{Name: "lab-sw1", Host: "198.51.100.9", Conn: model.ConnTelnet, OSType: "generic", Enabled: true,
		Bastions: []model.Bastion{{Method: model.BastionSSH, Host: "198.51.100.1", Username: "ops", Password: "jp"}}}
	s := model.DefaultSettings()
	s.LogDir = t.TempDir()
	s.ConnectTimeout = 8
	start := time.Now()
	res := New(testRegistry()).runDevice(ctx, dev, nil, s, s.LogDir, time.Now(), nil, Options{gate: g})
	if !res.Canceled || time.Since(start) > 3*time.Second {
		t.Errorf("canceled=%v after %v: %s", res.Canceled, time.Since(start), res.Error)
	}
	if g.inUse != 1 {
		t.Errorf("inUse=%d after a wait that was stopped, want 1", g.inUse)
	}
}

// Second tries that keep failing the same way, none getting through: it is
// not a login limit (the jump host is down, devices are down). The gate
// goes off for the rest of the batch instead of holding every device back.
func TestHopGateGoesOffWhenSecondTriesKeepFailing(t *testing.T) {
	g := newHopGate("192.0.2.10:22")
	ctx := context.Background()
	for i := 0; i < maxGateMisses; i++ {
		g.enter(ctx, nil)
		g.enter(ctx, nil)
		if !g.turnedAway() {
			t.Fatalf("round %d: no second try", i)
		}
		g.leave() // the other device finishes: the place for the second try
		g.enter(ctx, nil)
		g.failedAgain()
		g.leave()
	}
	if !g.off || g.limit != 0 || g.inUse != 0 {
		t.Fatalf("off=%v limit=%d inUse=%d, want off and open", g.off, g.limit, g.inUse)
	}
	g.enter(ctx, nil)
	g.enter(ctx, nil)
	if g.turnedAway() {
		t.Error("a second try after the gate went off")
	}
	// A second try that got through first keeps the gate.
	p := newHopGate("192.0.2.11:22")
	p.confirmed()
	for i := 0; i < maxGateMisses+1; i++ {
		p.enter(ctx, nil)
		p.enter(ctx, nil)
		p.turnedAway()
		p.leave() // the other device finishes: the place for the second try
		p.enter(ctx, nil)
		p.failedAgain()
		p.leave()
	}
	if p.off {
		t.Error("a proved gate went off")
	}
}

// lineShell reads lines typed on rw and hands each to on, after the banner
// and the first prompt: the least of a shell a jump can be typed on.
func lineShell(rw io.ReadWriter, banner, prompt string, on func(cmd string)) {
	io.WriteString(rw, banner+"\r\n"+prompt)
	buf := make([]byte, 1024)
	var line strings.Builder
	for {
		n, err := rw.Read(buf)
		for i := 0; i < n; i++ {
			b := buf[i]
			if b == '\n' && line.Len() == 0 {
				continue
			}
			if b == '\r' || b == '\n' {
				cmd := strings.TrimSpace(line.String())
				line.Reset()
				on(cmd)
				io.WriteString(rw, "\r\n"+prompt)
			} else {
				line.WriteByte(b)
			}
		}
		if err != nil {
			return
		}
	}
}

// pipeTo joins rw and the listener at target ("host port" or "host:port")
// until either side closes. False: nothing listens there.
func pipeTo(rw io.ReadWriter, target string) bool {
	conn, err := net.DialTimeout("tcp", strings.Replace(strings.TrimSpace(target), " ", ":", 1), 3*time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()
	done := make(chan struct{}, 2)
	go func() { io.Copy(conn, rw); done <- struct{}{} }()
	go func() { io.Copy(rw, conn); done <- struct{}{} }()
	<-done
	return true
}

// The user's own Linux jump host in front, then a router reached from its
// shell by Telnet that takes only a few sessions at once: over the limit
// the Linux hop's telnet says "Connection refused" and its prompt comes
// back. Those devices are tried again and the whole batch passes.
func TestBatchThroughARouterBehindTheUsersOwnJumpHost(t *testing.T) {
	for _, limit := range []int{1, 2} {
		t.Run(fmt.Sprintf("limit %d", limit), func(t *testing.T) {
			// The router: a Telnet login, then a shell a telnet is typed on.
			rt, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close()
			go func() {
				for {
					c, err := rt.Accept()
					if err != nil {
						return
					}
					go func() {
						defer c.Close()
						io.WriteString(c, "login: ")
						buf := make([]byte, 512)
						var line strings.Builder
						stage := 0
						for {
							n, err := c.Read(buf)
							for i := 0; i < n; i++ {
								b := buf[i]
								if b == '\n' && line.Len() == 0 {
									continue
								}
								if b != '\r' && b != '\n' {
									line.WriteByte(b)
									continue
								}
								cmd := strings.TrimSpace(line.String())
								line.Reset()
								switch {
								case stage == 0:
									stage = 1
									io.WriteString(c, "\r\nPassword: ")
									continue
								case stage == 1:
									stage = 2
								case strings.HasPrefix(cmd, "telnet "):
									pipeTo(c, strings.TrimPrefix(cmd, "telnet "))
								}
								io.WriteString(c, "\r\nlab-rt1# ")
							}
							if err != nil {
								return
							}
						}
					}()
				}
			}()
			rtHost, rtPortS, _ := net.SplitHostPort(rt.Addr().String())
			var rtPort int
			fmt.Sscanf(rtPortS, "%d", &rtPort)

			// The Linux hop: refuses the telnet to the router over the limit.
			var mu sync.Mutex
			active, most, refused := 0, 0, 0
			cfg := &ssh.ServerConfig{NoClientAuth: true}
			cfg.AddHostKey(testSigner(t))
			jl, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer jl.Close()
			go func() {
				for {
					conn, err := jl.Accept()
					if err != nil {
						return
					}
					go func() {
						sc, chans, reqs, err := ssh.NewServerConn(conn, cfg)
						if err != nil {
							return
						}
						defer sc.Close()
						go ssh.DiscardRequests(reqs)
						for newCh := range chans {
							ch, chReqs, err := newCh.Accept()
							if err != nil {
								return
							}
							go func() {
								for req := range chReqs {
									req.Reply(req.Type == "shell" || req.Type == "pty-req", nil)
								}
							}()
							go func() {
								defer ch.Close()
								lineShell(ch, "Last login: Mon Jan  5 10:00:00 2026 from 192.0.2.50", "[ops@jump1 ~]$ ", func(cmd string) {
									if !strings.HasPrefix(cmd, "telnet ") {
										return
									}
									target := strings.TrimPrefix(cmd, "telnet ")
									io.WriteString(ch, "\r\nTrying "+target+"...")
									mu.Lock()
									if active >= limit {
										refused++
										mu.Unlock()
										io.WriteString(ch, "\r\ntelnet: connect to address "+strings.Fields(target)[0]+": Connection refused")
										return
									}
									active++
									most = max(most, active)
									mu.Unlock()
									pipeTo(ch, target)
									mu.Lock()
									active--
									mu.Unlock()
								})
							}()
						}
					}()
				}
			}()
			jHost, jPortS, _ := net.SplitHostPort(jl.Addr().String())
			var jPort int
			fmt.Sscanf(jPortS, "%d", &jPort)

			var addrs []string
			for i := 0; i < 5; i++ {
				a, stop := fakeTelnetDevice(t)
				defer stop()
				addrs = append(addrs, a)
			}
			inv := gateInventory(t, jl.Addr().String(), addrs)
			for i := range inv.Devices {
				inv.Devices[i].Bastions = []model.Bastion{
					{Method: model.BastionSSH, Host: jHost, Port: jPort, Username: "ops", Password: "jp", Mine: true},
					{Method: model.BastionTelnet, Host: rtHost, Port: rtPort, Username: "ops", Password: "rp"},
				}
			}
			res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, nil)
			for _, r := range res {
				if !r.Success {
					t.Errorf("%s failed: %s", r.Device, r.Error)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if refused == 0 {
				t.Error("the router never refused: the test did not reach its limit")
			}
			if most > limit {
				t.Errorf("the router served %d at once, limit %d", most, limit)
			}
		})
	}
}

// A device that is down behind a jump host that takes one login at once:
// the devices that are fine all pass. (The dead one, tried again, used to
// come back as "the limit was not real" and let one more in.)
func TestBatchDeadDeviceBehindAFullJumpHost(t *testing.T) {
	for round := 0; round < 4; round++ {
		bAddr, peak, bStop := fakeLimitedBastion(t, 1)
		var addrs []string
		var stops []func()
		for i := 0; i < 5; i++ {
			a, stop := fakeTelnetDevice(t)
			stops = append(stops, stop)
			addrs = append(addrs, a)
		}
		dead, _ := net.Listen("tcp", "127.0.0.1:0")
		deadAddr := dead.Addr().String()
		dead.Close()
		addrs = append(addrs[:2:2], append([]string{deadAddr}, addrs[2:]...)...)
		inv := gateInventory(t, bAddr, addrs)
		res, _ := New(testRegistry()).RunBatchOpts(context.Background(), inv, Options{}, nil)
		for i, r := range res {
			if (i == 2) == r.Success {
				t.Errorf("round %d %s: success=%v (%s)", round, r.Device, r.Success, r.Error)
			}
		}
		if peak() > 1 {
			t.Errorf("round %d: the jump host served %d at once", round, peak())
		}
		bStop()
		for _, s := range stops {
			s()
		}
	}
}
