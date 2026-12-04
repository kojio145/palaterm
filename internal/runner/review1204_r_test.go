package runner

import (
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
)

// review 2026-12-04 A-2: a hop whose MOTD pauses on a line ending in "%"
// (or "#") had that line taken for its shell prompt — on a Telnet first
// hop, on later hops and after a key's passphrase — and the prompt saved
// for the next jump was the MOTD fragment, not the hop's own.
func TestReview1204A2MotdFragmentIsNotTheHopPrompt(t *testing.T) {
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()

	motd := func(host string) {
		dev.say("\r\nLast login: lab\r\nMemory usage: 23%")
		time.Sleep(400 * time.Millisecond)
		dev.say("\r\nSwap usage: 0%\r\n[ops@" + host + " ~]$ ")
	}
	go func() {
		// Hop 1, Telnet: login, password, MOTD.
		dev.say("login: ")
		<-dev.sent
		dev.say("\r\nPassword: ")
		<-dev.sent
		motd("jump1")
		// Hop 2, ssh with a key on hop 1 that has a passphrase.
		<-dev.sent // ssh ops@192.0.2.12
		dev.say("\r\nEnter passphrase for key '/home/ops/.ssh/id_ed25519': ")
		<-dev.sent // passphrase
		motd("jump2")
		// Hop 3, ssh with a password.
		<-dev.sent // ssh ops@192.0.2.13
		dev.say("\r\nops@192.0.2.13's password: ")
		<-dev.sent // password
		motd("hop")
		// The device.
		<-dev.sent // telnet 192.0.2.21
		dev.say("\r\nTrying 192.0.2.21...\r\nUsername: ")
	}()

	bastions := []model.Bastion{
		{Host: "192.0.2.11", Method: model.BastionTelnet, Username: "ops", Password: "pw1"},
		{Host: "192.0.2.12", Method: model.BastionSSH, Username: "ops", AuthMethod: model.AuthPublicKey, KeyPassphrase: "pp"},
		{Host: "192.0.2.13", Method: model.BastionSSH, Username: "ops", Password: "pw3"},
	}
	devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
	r := &Runner{}
	to, err := r.traverseBastions(context.Background(), exp, bastions, devm, 5*time.Second)
	if err != nil {
		t.Fatalf("traverseBastions: %v", err)
	}
	if to.prompt != "[ops@hop ~]$" {
		t.Errorf("last hop prompt = %q, want the hop's own prompt", to.prompt)
	}
	if strings.Contains(to.prompt, "%") {
		t.Errorf("prompt %q is a MOTD fragment", to.prompt)
	}
}

// The Telnet first hop alone, through loginHop: the shell wait ends on the
// hop's prompt, not on the MOTD fragment.
func TestReview1204A2TelnetHopWaitsPastMotd(t *testing.T) {
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	go func() {
		dev.say("login: ")
		<-dev.sent
		dev.say("\r\nPassword: ")
		<-dev.sent
		dev.say("\r\n# Authorized use only #")
		time.Sleep(400 * time.Millisecond)
		dev.say("\r\njump1# ")
	}()
	b := model.Bastion{Host: "192.0.2.11", Method: model.BastionTelnet, Username: "ops", Password: "pw"}
	if err := loginHop(context.Background(), exp, b, 5*time.Second); err != nil {
		t.Fatalf("loginHop: %v", err)
	}
	if got := currentLine(exp.Transcript()); got != "jump1#" {
		t.Errorf("landed on %q, want the hop's prompt", got)
	}
}

// review 2026-12-04 B: StartRaw handed the transcript to sink after letting
// go of the lock, so a chunk read meanwhile could reach the screen and the
// log ahead of it.
func TestReview1204StartRawKeepsOrder(t *testing.T) {
	for _, shown := range []bool{false, true} {
		dev, sess := newScriptedDevice()
		exp := newExpecter(sess)
		dev.say("OLD\r\n")
		deadline := time.Now().Add(2 * time.Second)
		for !strings.Contains(exp.Transcript(), "OLD") && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		var mu sync.Mutex
		var got []string
		add := func(b []byte) {
			if strings.Contains(string(b), "OLD") {
				// A slow first write: the new chunk arrives meanwhile.
				time.Sleep(300 * time.Millisecond)
			}
			mu.Lock()
			got = append(got, string(b))
			mu.Unlock()
		}
		go func() {
			time.Sleep(50 * time.Millisecond)
			dev.say("NEW")
		}()
		if shown {
			exp.StartRawShown(add, add)
		} else {
			exp.StartRaw(add)
		}
		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			n := len(got)
			mu.Unlock()
			if n >= 2 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		if len(got) != 2 || !strings.Contains(got[0], "OLD") || got[1] != "NEW" {
			t.Errorf("shown=%v: sink got %q, want the transcript first", shown, got)
		}
		mu.Unlock()
		exp.Close()
	}
}

// review 2026-12-04 B: a command that timed out on a question taking free
// text had the logout's "exit" typed in as its answer. The question is
// cancelled with Ctrl+C first; the logout follows once the prompt is back.
func TestReview1204NoExitIntoAFreeQuestion(t *testing.T) {
	addr, got, stop := fakeAsking(t)
	defer stop()
	dev, s := askingDevice(t, addr, "cisco-ios")
	set := &model.CommandSet{Name: "s", Commands: []model.Command{{Text: "copy tftp: flash:"}}}
	res := New(testRegistry()).RunDevice(context.Background(), dev, set, s, s.LogDir, time.Now(), nil)
	if res.Success {
		t.Fatal("the unanswered question should end in a timeout")
	}
	lines := waitLines(got, "exit")
	i := indexOf(lines, "copy tftp: flash:")
	if i < 0 || i+1 >= len(lines) || lines[i+1] != "^C" {
		t.Fatalf("the question was answered, not cancelled: %q", lines)
	}
	if indexOf(lines[i+1:], "exit") < 0 {
		t.Errorf("no logout after the question was cancelled: %q", lines)
	}
}

// A choice question ([confirm]) left open keeps the logout as it was: "exit"
// with no Ctrl+C.
func TestReview1204ConfirmLogoutUnchanged(t *testing.T) {
	addr, got, stop := fakeAsking(t)
	defer stop()
	dev, s := askingDevice(t, addr, "generic")
	set := &model.CommandSet{Name: "s", Commands: []model.Command{{Text: "clear counters"}}}
	_ = New(testRegistry()).RunDevice(context.Background(), dev, set, s, s.LogDir, time.Now(), nil)
	lines := waitLines(got, "exit")
	if indexOf(lines, "^C") >= 0 {
		t.Errorf("Ctrl+C sent at a [confirm]: %q", lines)
	}
	i := indexOf(lines, "clear counters")
	if i < 0 || i+1 >= len(lines) || lines[i+1] != "exit" {
		t.Errorf("logout changed at a [confirm]: %q", lines)
	}
}

func askingDevice(t *testing.T, addr, osType string) (*model.Device, model.Settings) {
	host, portS, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portS)
	dev := &model.Device{Name: "r1", Host: host, Port: port, Conn: model.ConnTelnet,
		OSType: osType, Username: "ops", Password: "pw", CommandSet: "s", Enabled: true}
	s := model.DefaultSettings()
	s.LogDir = t.TempDir()
	s.ConnectTimeout = 5
	s.CommandTimeout = 2
	return dev, s
}

// waitLines waits a moment for want among what the fake device received.
func waitLines(got func() []string, want string) []string {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if indexOf(got(), want) >= 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return got()
}

func indexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

func TestReview1204AtFreeQuestion(t *testing.T) {
	for out, want := range map[string]bool{
		"\r\nDestination filename [startup-config]? ": true,
		"\r\nAddress or name of remote host []? ":     true,
		"\r\nNew password: ":                          true,
		"\r\nProceed with reload? [confirm]":          false,
		"\r\nAre you sure (yes/no)? ":                 false,
		"\r\nContinue? [yes,no] (no) ":                false,
		"\r\nDo you want to continue (y/n)? [n] ":     false,
		"\r\nR1#": false,
	} {
		dev, sess := newScriptedDevice()
		exp := newExpecter(sess)
		dev.say(out)
		deadline := time.Now().Add(time.Second)
		for exp.Pending() != out && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got := atFreeQuestion(exp); got != want {
			t.Errorf("%q: atFreeQuestion = %v, want %v", out, got, want)
		}
		exp.Close()
	}
}
