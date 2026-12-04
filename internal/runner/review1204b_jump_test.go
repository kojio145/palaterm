package runner

import (
	"sync/atomic"
	"testing"
	"time"
)

// Second final review 2026-12-04 A-1: 踏み台に戻りました / ログイン画面に
//戻りました stays while the output rests on a step of a login still under
// way (a name half typed, a password asked for, a log line after Press
// RETURN) or on the same jump host's shell with its prompt changed (cd,
// sudo -i); it goes once a device's or another host's prompt is reached.

type jumpWatch struct {
	sess         *scriptedDevice
	exp          *expecter
	backs, lefts atomic.Int32
	settle       time.Duration
}

func newJumpWatch(t *testing.T, jumpPrompt string) *jumpWatch {
	t.Helper()
	sess, _ := newScriptedDevice()
	w := &jumpWatch{sess: sess, exp: newExpecter(sess), settle: loginSettle + 300*time.Millisecond}
	t.Cleanup(func() { w.exp.Close() })
	if jumpPrompt == "" {
		w.exp.setLoginWatch()
	} else {
		w.exp.setJumpPrompt(jumpPrompt)
	}
	w.exp.StartRaw(func([]byte) {})
	w.exp.OnJumpChange(func() { w.backs.Add(1) }, func() { w.lefts.Add(1) })
	return w
}

func (w *jumpWatch) say(s string) { w.sess.say(s); time.Sleep(w.settle) }

func (w *jumpWatch) want(t *testing.T, step string, backs, lefts int32) {
	t.Helper()
	if b, l := w.backs.Load(), w.lefts.Load(); b != backs || l != lefts {
		t.Fatalf("%s: back %d left %d, want back %d left %d", step, b, l, backs, lefts)
	}
}

func TestReview1204bLoginStepsStay(t *testing.T) {
	w := newJumpWatch(t, "")
	w.say("lab-sw1#exit\r\n\r\nlab-sw1 con0 is now available\r\n\r\nPress RETURN to get started.\r\n")
	w.want(t, "press return", 1, 0)
	// A log line with no new line after it.
	w.say("*lab: %LINK-3-UPDOWN: Interface Gi0/1, changed state to up")
	w.want(t, "log line after press return", 1, 0)
	w.say("\r\n\r\nUsername: ")
	w.want(t, "username asked", 1, 0)
	w.say("o")
	w.want(t, "one letter typed", 1, 0)
	w.say("ps\r\nPassword: ")
	w.want(t, "password asked", 1, 0)
	w.say("\r\nlab-sw1>")
	w.want(t, "device prompt", 1, 1)
}

func TestReview1204bLoginTypedLinuxStyle(t *testing.T) {
	w := newJumpWatch(t, "")
	w.say("\r\nh1 login: ")
	w.want(t, "login asked", 1, 0)
	w.say("ops")
	w.want(t, "name typed", 1, 0)
	w.say("\r\nPassword: \r\nLast login: Fri Dec  4 10:00:00 2026 from 192.0.2.5\r\n[ops@h1 ~]$ ")
	w.want(t, "shell prompt", 1, 1)
}

func TestReview1204bJumpHostCdAndSudoStay(t *testing.T) {
	w := newJumpWatch(t, "[ops@jump1 ~]$")
	w.sess.say("lab-sw1#exit\r\nConnection to 192.0.2.10 closed.\r\n[ops@jump1 ~]$ ")
	time.Sleep(100 * time.Millisecond)
	w.want(t, "back at jump", 1, 0)
	w.say("cd /tmp\r\n[ops@jump1 tmp]$ ")
	w.want(t, "cd on the jump host", 1, 0)
	w.say("ls\r\nlab.txt\r\n[ops@jump1 tmp]$ ")
	w.want(t, "ls on the jump host", 1, 0)
	w.say("sudo -i\r\n[sudo] password for ops: ")
	w.want(t, "sudo password", 1, 0)
	w.say("\r\n[root@jump1 ~]# ")
	w.want(t, "root on the jump host", 1, 0)
	w.say("exit\r\nlogout\r\n[ops@jump1 tmp]$ ")
	w.want(t, "back from root", 1, 0)
	// On to the device again, then back: told both, on the changed prompt.
	w.say("ssh ops@192.0.2.10\r\nPassword: ")
	w.want(t, "device password", 1, 0)
	w.say("\r\nlab-sw1#")
	w.want(t, "device prompt", 1, 1)
	w.sess.say("exit\r\nConnection to 192.0.2.10 closed.\r\n[ops@jump1 tmp]$ ")
	time.Sleep(100 * time.Millisecond)
	w.want(t, "back on the changed prompt", 2, 1)
}

func TestReview1204bOtherHostLeaves(t *testing.T) {
	w := newJumpWatch(t, "[ops@jump1 ~]$")
	w.sess.say("lab-sw1#exit\r\nConnection to 192.0.2.10 closed.\r\n[ops@jump1 ~]$ ")
	time.Sleep(100 * time.Millisecond)
	w.want(t, "back at jump", 1, 0)
	w.say("ssh ops@192.0.2.20\r\nops@192.0.2.20's password: \r\n[ops@srv1 ~]$ ")
	w.want(t, "another host", 1, 1)
	// That host's prompt is not the jump host's even after a closing line.
	if backAtJump("Connection to 192.0.2.30 closed.\r\n[ops@srv1 ~]$ ", "[ops@jump1 ~]$") {
		t.Fatal("another host's prompt read as the jump host's")
	}
}

func TestReview1204bSameJumpHost(t *testing.T) {
	cases := []struct {
		line, prompt string
		want         bool
	}{
		{"[ops@jump1 tmp]$", "[ops@jump1 ~]$", true},
		{"[root@jump1 ~]#", "[ops@jump1 ~]$", true},
		{"ops@jump1:/tmp$", "ops@jump1:~$", true},
		{"[ops@srv1 ~]$", "[ops@jump1 ~]$", false},
		{"[ops@h1 ~]$", "[ops@h ~]$", false},
		{"jump1(config)#", "jump1#", true},
		{"jump1-sw#", "jump1#", false},
		{"lab-sw1#", "jump1#", false},
		{"x#", "$", false},
	}
	for _, c := range cases {
		if got := sameJumpHost(c.line, c.prompt); got != c.want {
			t.Errorf("sameJumpHost(%q, %q) = %v", c.line, c.prompt, got)
		}
	}
}
