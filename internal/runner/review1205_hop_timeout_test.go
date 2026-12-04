package runner

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
)

// review 2026-12-05, second review of the D-2 fix: a hop whose prompt never
// stands at the tail within the login wait ends as in v1.10.11 — "no prompt
// after the login", on that hop. Letting it through when the time was up
// (a prompt line somewhere in its output) typed the next jump command, and
// then a password, into whatever the hop was really showing.

const errNoHopPrompt = "ログイン後にプロンプトが出ませんでした"

// typedLog records the lines a scripted hop was sent.
type typedLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *typedLog) add(s string) {
	l.mu.Lock()
	l.lines = append(l.lines, strings.TrimSpace(s))
	l.mu.Unlock()
}

// other returns the lines typed that are not bare Enters.
func (l *typedLog) other() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, s := range l.lines {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (l *typedLog) enters() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, s := range l.lines {
		if s == "" {
			n++
		}
	}
	return n
}

// record keeps taking what is typed into log until stop is closed.
func record(dev *scriptedDevice, log *typedLog, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case s := <-dev.sent:
			log.add(s)
		}
	}
}

// A hop that never falls silent (a line every 300 ms after its prompt)
// gets no Enter and fails when the login wait is up, as in v1.10.11.
func TestReview1205HopThatNeverFallsSilent(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	stop := make(chan struct{})
	defer close(stop)
	var typed typedLog
	go func() {
		telnetLogin(dev)
		dev.say("\r\njump1# ")
		go record(dev, &typed, stop)
		for {
			select {
			case <-stop:
				return
			case <-time.After(300 * time.Millisecond):
				dev.say("\r\n12/05 10:00:00 lab: debug line.\r\n")
			}
		}
	}()
	err := loginHop(context.Background(), exp, telnetHop, 3*time.Second)
	if err == nil || !strings.Contains(err.Error(), errNoHopPrompt) {
		t.Fatalf("err = %v, want no prompt after the login", err)
	}
	if n := len(typed.lines); n != 0 {
		t.Errorf("typed %q at a hop that is printing", typed.lines)
	}
}

// A hop that answers no Enter (a line ending in a prompt character, then
// nothing): two Enters, then the same failure. Nothing else is typed.
func TestReview1205HopThatAnswersNoEnter(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	stop := make(chan struct{})
	defer close(stop)
	var typed typedLog
	go func() {
		telnetLogin(dev)
		dev.say("\r\nStarting lab recorder ... [ OK ]\r\n")
		record(dev, &typed, stop)
	}()
	devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnSSH, Username: "ops", Password: "pw"}
	_, err := (&Runner{}).traverseBastions(context.Background(), exp, []model.Bastion{telnetHop}, devm, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "踏み台1段目のログインに失敗") || !strings.Contains(err.Error(), errNoHopPrompt) {
		t.Fatalf("err = %v, want hop 1's login failed, no prompt", err)
	}
	time.Sleep(300 * time.Millisecond)
	if n := typed.enters(); n != hopNudges {
		t.Errorf("%d Enters typed, want %d", n, hopNudges)
	}
	if o := typed.other(); len(o) != 0 {
		t.Errorf("typed %q at a hop that showed no prompt", o)
	}
}

// secondHop plays a Telnet first hop at "jump1# " and the ssh to hop 2 up
// to its password, then hands over to after.
func secondHop(dev *scriptedDevice, after func()) {
	telnetLogin(dev)
	dev.say("\r\njump1# ")
	<-dev.sent // ssh ops@192.0.2.12
	dev.say("ssh ops@192.0.2.12\r\nops@192.0.2.12's password: ")
	<-dev.sent
	after()
}

var lab1205Hops = []model.Bastion{
	{Host: "192.0.2.11", Method: model.BastionTelnet, Username: "ops", Password: "pw1"},
	{Host: "192.0.2.12", Method: model.BastionSSH, Username: "ops", Password: "pw2"},
}

// wantHop2NoPrompt checks that the run stopped on hop 2 for want of a
// prompt, and that nothing but bare Enters was typed at it.
func wantHop2NoPrompt(t *testing.T, err error, typed *typedLog) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "踏み台2段目のログインに失敗") || !strings.Contains(err.Error(), errNoHopPrompt) {
		t.Fatalf("err = %v, want hop 2's login failed, no prompt", err)
	}
	time.Sleep(1500 * time.Millisecond) // whatever was on its way has been typed by now
	if o := typed.other(); len(o) != 0 {
		t.Errorf("typed at hop 2 after it showed no prompt: %q", o)
	}
}

// A-1: hop 2 prints a banner line ending in a prompt character, shows no
// prompt for the whole wait, and only then "Last login" and its prompt.
// The run stops on hop 2: no jump command goes to it (to be dropped, with
// the hop's own prompt then read as the device's), whether the device is
// an SSH one on a password or a third hop follows.
func TestReview1205A1LateHopIsNotLetThrough(t *testing.T) {
	for _, name := range []string{"ssh device", "third hop"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dev, sess := newScriptedDevice()
			exp := newExpecter(sess)
			defer exp.Close()
			stop := make(chan struct{})
			defer close(stop)
			var typed typedLog
			go secondHop(dev, func() {
				dev.say("\r\n#### lab jump2 ####\r\n")
				go record(dev, &typed, stop)
				time.Sleep(4300 * time.Millisecond) // past the 4 s wait
				dev.say("Last login: lab\r\njump2# ")
			})
			bastions := lab1205Hops
			if name == "third hop" {
				bastions = append(append([]model.Bastion{}, lab1205Hops...),
					model.Bastion{Host: "192.0.2.13", Method: model.BastionSSH, Username: "ops", Password: "pw3"})
			}
			devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnSSH, Username: "ops", Password: "pw"}
			_, err := (&Runner{}).traverseBastions(context.Background(), exp, bastions, devm, 4*time.Second)
			wantHop2NoPrompt(t, err, &typed)
		})
	}
}

// A-2: hop 2 logs a line every 0.4 s after its prompt, for the whole wait.
// It is not let through with no prompt kept (a device jump falling back to
// "jump2# " then went unnoticed): the run stops on hop 2.
func TestReview1205A2HopLoggingAllTheWhileIsNotLetThrough(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	stop := make(chan struct{})
	defer close(stop)
	var typed typedLog
	go secondHop(dev, func() {
		dev.say("\r\njump2# ")
		go record(dev, &typed, stop)
		for {
			select {
			case <-stop:
				return
			case <-time.After(400 * time.Millisecond):
				dev.say("\r\n12/05 10:00:00 lab: port 3 flap.\r\n")
			}
		}
	})
	devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
	_, err := (&Runner{}).traverseBastions(context.Background(), exp, lab1205Hops, devm, 4*time.Second)
	wantHop2NoPrompt(t, err, &typed)
	if n := typed.enters(); n != 0 {
		t.Errorf("%d Enters typed at a hop that is printing", n)
	}
}

// A-3: hop 2 prints a banner line and then waits for a passcode, on a line
// with no punctuation. Two Enters at most go to it; no jump command into
// the passcode line, and hop 3's password to nobody.
func TestReview1205A3HopAtAnUnmarkedQuestionGetsNoPassword(t *testing.T) {
	t.Parallel()
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	stop := make(chan struct{})
	defer close(stop)
	var typed typedLog
	go secondHop(dev, func() {
		dev.say("\r\n#### lab jump2 ####\r\nEnter PASSCODE")
		for {
			select {
			case <-stop:
				return
			case s := <-dev.sent:
				typed.add(s)
				if strings.TrimSpace(s) != "" {
					dev.say("\r\nPassword: ") // the passcode taken, it asks on
				}
			}
		}
	})
	bastions := append(append([]model.Bastion{}, lab1205Hops...),
		model.Bastion{Host: "192.0.2.13", Method: model.BastionSSH, Username: "ops", Password: "pw3"})
	devm := &model.Device{Host: "192.0.2.21", Conn: model.ConnTelnet}
	_, err := (&Runner{}).traverseBastions(context.Background(), exp, bastions, devm, 4*time.Second)
	wantHop2NoPrompt(t, err, &typed)
	if n := typed.enters(); n > hopNudges {
		t.Errorf("%d Enters typed, want %d at most", n, hopNudges)
	}
}
