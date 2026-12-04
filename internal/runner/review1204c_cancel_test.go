package runner

import (
	"context"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/profile"
)

// review 2026-12-04 final2 B (接続): a run stopped (中止) while the device sat
// on a question taking free text had the logout's "exit" typed in as its
// answer — the Ctrl+C first was done only after a timeout.

// Stopped while waiting on the question.
func TestReview1204cCancelAtFreeQuestion(t *testing.T) {
	addr, got, stop := fakeAsking(t)
	defer stop()
	dev, s := askingDevice(t, addr, "cisco-ios")
	s.CommandTimeout = 30
	set := &model.CommandSet{Name: "s", Commands: []model.Command{{Text: "copy tftp: flash:"}}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		waitLines(got, "copy tftp: flash:")
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	res := New(testRegistry()).RunDevice(ctx, dev, set, s, s.LogDir, time.Now(), nil)
	if res.Success {
		t.Fatal("a stopped run should not succeed")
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

// Stopped in the pause after a command whose 待つ文字列 is the question (the
// next line being its answer): the wait consumed the question already.
func TestReview1204cCancelInPauseAfterQuestion(t *testing.T) {
	addr, got, stop := fakeAsking(t)
	defer stop()
	dev, s := askingDevice(t, addr, "cisco-ios")
	set := &model.CommandSet{Name: "s", Commands: []model.Command{
		{Text: "copy tftp: flash:", Wait: "[]?", PauseSec: 30},
		{Text: "192.0.2.50"},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		waitLines(got, "copy tftp: flash:")
		time.Sleep(500 * time.Millisecond)
		cancel()
	}()
	res := New(testRegistry()).RunDevice(ctx, dev, set, s, s.LogDir, time.Now(), nil)
	if res.Success {
		t.Fatal("a stopped run should not succeed")
	}
	lines := waitLines(got, "exit")
	i := indexOf(lines, "copy tftp: flash:")
	if i < 0 || i+1 >= len(lines) || lines[i+1] != "^C" {
		t.Fatalf("the question was answered, not cancelled: %q", lines)
	}
	if indexOf(lines, "192.0.2.50") >= 0 {
		t.Errorf("the next line was sent after 中止: %q", lines)
	}
	if indexOf(lines[i+1:], "exit") < 0 {
		t.Errorf("no logout after the question was cancelled: %q", lines)
	}
}

// Stopped at the prompt (in a pause after an ordinary command): the logout
// stays as it was, "exit" with no Ctrl+C.
func TestReview1204cCancelAtPromptUnchanged(t *testing.T) {
	addr, got, stop := fakeAsking(t)
	defer stop()
	dev, s := askingDevice(t, addr, "cisco-ios")
	set := &model.CommandSet{Name: "s", Commands: []model.Command{
		{Text: "show clock", PauseSec: 30},
		{Text: "show version"},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		waitLines(got, "show clock")
		time.Sleep(500 * time.Millisecond)
		cancel()
	}()
	_ = New(testRegistry()).RunDevice(ctx, dev, set, s, s.LogDir, time.Now(), nil)
	lines := waitLines(got, "exit")
	if indexOf(lines, "^C") >= 0 {
		t.Errorf("Ctrl+C sent at the prompt: %q", lines)
	}
	i := indexOf(lines, "show clock")
	if i < 0 || i+1 >= len(lines) || lines[i+1] != "exit" {
		t.Errorf("logout changed at the prompt: %q", lines)
	}
}

func TestReview1204cEndsOnFreeQuestion(t *testing.T) {
	for out, want := range map[string]bool{
		"copy tftp: flash:\r\nAddress or name of remote host []? ": true,
		"\r\nNew password: ":                     true,
		"\r\nProceed with reload? [confirm]":     false,
		"\r\nAre you sure (yes/no)? ":            false,
		"show clock\r\n*10:00:00.000 UTC\r\nR1#": false,
		"":                                       false,
	} {
		if got := endsOnFreeQuestion(out); got != want {
			t.Errorf("%q: endsOnFreeQuestion = %v, want %v", out, got, want)
		}
	}
}

// serialScripted is a scripted device that says it is a serial line.
type serialScripted struct{ *scriptedDevice }

func (serialScripted) Describe() string { return "COM9 @ 9600" }

// review 2026-12-04 final2 B (接続): a serial console that a Ctrl+C does not
// bring back gets a second one; when that fails too the run is told, the
// console staying logged in (closing a COM port ends nothing).
func TestReview1204cSerialCancelQuestion(t *testing.T) {
	old := serialCancelSettle
	serialCancelSettle = 300 * time.Millisecond
	defer func() { serialCancelSettle = old }()
	prof := profile.Profile{Prompt: `R1#`}

	for _, answerOn := range []int{0, 2, 1} { // 0: never
		dev, _ := newScriptedDevice()
		exp := newExpecter(serialScripted{dev})
		if !isSerial(exp) {
			t.Fatal("the scripted serial line is not seen as serial")
		}
		dev.say("\r\nAddress or name of remote host []? ")
		n := 0
		done := make(chan struct{})
		go func() {
			defer close(done)
			for s := range dev.sent {
				if s != "\x03" {
					t.Errorf("typed %q at the question", s)
					return
				}
				n++
				if n == answerOn {
					dev.say("^C\r\nR1#")
				}
				if n == 2 {
					return
				}
			}
		}()
		ok := (&Runner{}).cancelQuestion(context.Background(), exp, prof)
		if ok != (answerOn != 0) {
			t.Errorf("answerOn=%d: cancelQuestion = %v", answerOn, ok)
		}
		exp.Close()
		select {
		case <-done:
		case <-time.After(200 * time.Millisecond):
		}
		want := 2
		if answerOn == 1 {
			want = 1
		}
		if n != want {
			t.Errorf("answerOn=%d: %d Ctrl+C sent, want %d", answerOn, n, want)
		}
	}
}

// A network line keeps the single Ctrl+C: closing it ends the session.
func TestReview1204cNetworkCancelOnce(t *testing.T) {
	dev, sess := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	if isSerial(exp) {
		t.Fatal("a network line seen as serial")
	}
	dev.say("\r\nNew password: ")
	start := time.Now()
	if (&Runner{}).cancelQuestion(context.Background(), exp, profile.Profile{Prompt: `R1#`}) {
		t.Fatal("no prompt came back")
	}
	if len(dev.sent) != 1 {
		t.Errorf("%d sends, want one Ctrl+C", len(dev.sent))
	}
	if d := time.Since(start); d > disconnectSettle+time.Second {
		t.Errorf("waited %v", d)
	}
}
