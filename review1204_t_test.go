package main

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// review 2026-12-04 A-1: a window whose output is back on the jump host's
// shell (or the login prompt) takes no keys from the other windows, says
// so to the main window (not ready), and relays none of its own.
func TestReview1204AtJumpOutOfBroadcast(t *testing.T) {
	o := &orderLog{}
	old := childOut
	childOut = o
	defer func() { childOut = old }()

	tm := newSendTerm(o, true)
	tm.bcastReport()
	if !tm.bc.ready {
		t.Fatal("a live, joined window is not ready")
	}
	tm.atJump = true
	tm.bcastReport()
	if tm.bc.ready {
		t.Error("a window back at the jump host is still ready for 同時入力")
	}
	o.log = nil
	tm.bcastSend("show clock\r")
	if len(o.log) != 0 {
		t.Errorf("another window's keys reached the jump host: %q", o.log)
	}
	_ = tm.sendText("ls\r", true)
	if strings.Join(o.log, "|") != "send:ls\r" {
		t.Errorf("keys typed here: %q (want sent here, not relayed)", o.log)
	}
	// Back on the device: as before.
	tm.atJump = false
	tm.bcastReport()
	o.log = nil
	tm.bcastSend("show clock\r")
	if strings.Join(o.log, "|") != "send:show clock\r" {
		t.Errorf("after leaving the jump host: %q", o.log)
	}
}

// review 2026-12-04 S-4: how long the paste window has been on screen.
func TestReview1204ShownMs(t *testing.T) {
	now := time.Now()
	if got := shownMs(time.Time{}, now); got != -1 {
		t.Errorf("not shown: %d", got)
	}
	if got := shownMs(now.Add(-250*time.Millisecond), now); got != 250 {
		t.Errorf("250 ms: %d", got)
	}
	if got := shownMs(now.Add(time.Second), now); got != 0 {
		t.Errorf("clock skew: %d", got)
	}
}

// review 2026-12-04 S-4: a spare is not on screen until reveal; a window
// that is not a spare is from its start.
func TestReview1204PasteShown(t *testing.T) {
	sp := &Paste{spare: true, hidden: true, gotCh: make(chan struct{})}
	if sp.Shown() != -1 {
		t.Error("a hidden spare reads as shown")
	}
	p := &Paste{shownAt: time.Now().Add(-time.Second), gotCh: make(chan struct{})}
	if p.Shown() < 900 {
		t.Errorf("a window shown 1 s ago: %d", p.Shown())
	}
}

// review 2026-12-04 B: a spare's page reloaded while the first Load still
// waited — both get the text (the first one took the only copy off a
// channel, and the reloaded page waited for ever).
func TestReview1204PasteLoadReload(t *testing.T) {
	p := &Paste{spare: true, hidden: true, gotCh: make(chan struct{})}
	p.readyOnce.Do(func() {}) // no READY line on the test's stdout
	var wg sync.WaitGroup
	got := make([]string, 2)
	for i := range got {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			got[i] = p.Load().Text
		}(i)
	}
	time.Sleep(50 * time.Millisecond)
	p.mu.Lock()
	p.req, p.got = pasteReq{Text: "show clock\nshow version"}, true
	p.mu.Unlock()
	close(p.gotCh)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a Load still waits after the text arrived")
	}
	for i, s := range got {
		if s != "show clock\nshow version" {
			t.Errorf("Load %d: %q", i, s)
		}
	}
	// A third (another reload) gets it at once.
	if s := p.Load().Text; s != "show clock\nshow version" {
		t.Errorf("Load after: %q", s)
	}
}

// review 2026-12-04 A-14: the window is told 同時入力 is on even when no
// other window takes keys yet.
func TestReview1204PasteReqRelay(t *testing.T) {
	b, _ := json.Marshal(pasteReq{Device: "lab-sw1", Text: "a\nb", Relay: true})
	if !strings.Contains(string(b), `"relay":true`) {
		t.Errorf("relay missing: %s", b)
	}
	b, _ = json.Marshal(pasteReq{Device: "lab-sw1", Text: "a\nb"})
	if strings.Contains(string(b), "relay") {
		t.Errorf("relay with 同時入力 off: %s", b)
	}
}

// review 2026-12-04 A-15: a login done within 2 s of opening takes the
// keyboard unless the input since the window opened was in a window that
// is not the main one; past 2 s, as before.
func TestReview1204BusyAtLoginDone(t *testing.T) {
	const own, parent, other = 100, 50, 77
	for _, c := range []struct {
		name     string
		since    int
		fg, idle uint32
		want     bool
	}{
		{"own window in front", 800, own, 10, false},
		{"main window, its click before the open", 800, parent, 1200, false},
		{"main window, typed in after the open", 800, parent, 100, false},
		{"another window, typed in after the open", 800, other, 100, true},
		{"another window, input before the open", 800, other, 1000, false},
		{"another window, no recent input", 800, other, 1600, false},
		{"slow login, main window busy", 3000, parent, 100, true},
		{"slow login, another window busy", 3000, other, 100, true},
		{"slow login, idle", 3000, other, 1600, false},
	} {
		if got := busyAtLoginDone(c.since, c.fg, own, parent, c.idle, c.idle); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
