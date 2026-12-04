package runner

import (
	"sync/atomic"
	"testing"
	"time"
)

// review 2026-12-04 A-3: a session without jump hosts that goes on from the
// device to another host (telnet 192.0.2.30) shows that host's login prompt,
// which reads as ログイン画面に戻りました; once the user has logged in there
// and the output rests on its prompt, the window is told it is no longer
// at a login prompt — and a console log line that ends in a new line while
// the device still waits at its login prompt tells it nothing.
func TestReview1204JumpLeftAfterLogin(t *testing.T) {
	sess, _ := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	exp.setLoginWatch()
	var backs, lefts atomic.Int32
	exp.StartRaw(func([]byte) {})
	exp.OnJumpChange(func() { backs.Add(1) }, func() { lefts.Add(1) })
	settle := loginSettle + 300*time.Millisecond

	sess.say("lab-sw1#telnet 192.0.2.30\r\nTrying 192.0.2.30 ... Open\r\n\r\nUsername: ")
	time.Sleep(settle)
	if backs.Load() != 1 || lefts.Load() != 0 {
		t.Fatalf("at the login prompt: back %d, left %d", backs.Load(), lefts.Load())
	}
	// A log line while still at the login prompt: no change.
	sess.say("\r\n*lab log: interface up\r\n")
	time.Sleep(settle)
	if lefts.Load() != 0 {
		t.Fatalf("left told for a log line ending in a new line")
	}
	sess.say("ops\r\nPassword: \r\nlab-r2#")
	time.Sleep(settle)
	if lefts.Load() != 1 {
		t.Fatalf("left told %d times after logging in on the next host", lefts.Load())
	}
	// Logged out again: told again (v1.10.7 as before).
	sess.say("exit\r\n\r\nUsername: ")
	time.Sleep(settle)
	if backs.Load() != 2 {
		t.Fatalf("back told %d times after the second logout", backs.Load())
	}
}

// The same through a jump host: typing on the jump host's prompt keeps
// 踏み台に戻りました; the device's prompt again (ssh by hand) clears it.
func TestReview1204JumpLeftThroughBastion(t *testing.T) {
	sess, _ := newScriptedDevice()
	exp := newExpecter(sess)
	defer exp.Close()
	exp.setJumpPrompt("[ops@jump1 ~]$")
	var backs, lefts atomic.Int32
	exp.StartRaw(func([]byte) {})
	exp.OnJumpChange(func() { backs.Add(1) }, func() { lefts.Add(1) })
	settle := loginSettle + 300*time.Millisecond

	sess.say("lab-sw1#exit\r\nConnection to 192.0.2.10 closed.\r\n[ops@jump1 ~]$ ")
	time.Sleep(100 * time.Millisecond)
	if backs.Load() != 1 {
		t.Fatalf("back told %d times", backs.Load())
	}
	sess.say("ssh ops@192.0.2.10")
	time.Sleep(settle)
	if lefts.Load() != 0 {
		t.Fatalf("left told while typing on the jump host's prompt")
	}
	sess.say("\r\nPassword: \r\nlab-sw1#")
	time.Sleep(settle)
	if lefts.Load() != 1 {
		t.Fatalf("left told %d times at the device's prompt", lefts.Load())
	}
	sess.say("exit\r\nConnection to 192.0.2.10 closed.\r\n[ops@jump1 ~]$ ")
	time.Sleep(100 * time.Millisecond)
	if backs.Load() != 2 {
		t.Fatalf("back told %d times after the second exit", backs.Load())
	}
}
