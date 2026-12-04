package main

import (
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/logstore"
)

// review 2026-12-04 2nd B: a paste window that is not a spare counts its
// time on screen from when its page has drawn the confirmation (Focus →
// markDrawn), not from the process start (WebView2 can take longer than
// pasteArmMs to come up). Once: a second Focus does not restart it.
func TestReview1204cPasteShownFromDrawn(t *testing.T) {
	p := &Paste{gotCh: make(chan struct{})}
	if p.Shown() != -1 {
		t.Fatalf("before its page has drawn: %d (want -1)", p.Shown())
	}
	p.markDrawn()
	if ms := p.Shown(); ms < 0 || ms > 200 {
		t.Errorf("just drawn: %d", ms)
	}
	p.mu.Lock()
	p.shownAt = time.Now().Add(-time.Second)
	p.mu.Unlock()
	p.markDrawn() // a reload's Focus
	if p.Shown() < 900 {
		t.Errorf("a second Focus restarted the clock: %d", p.Shown())
	}
	// A spare's clock is reveal's, not Focus's.
	sp := &Paste{spare: true, hidden: true, gotCh: make(chan struct{})}
	sp.markDrawn()
	if sp.Shown() != -1 {
		t.Errorf("a hidden spare reads as shown after markDrawn: %d", sp.Shown())
	}
}

// review 2026-12-04 2nd B: with 並べて接続, moving the mouse (in a sibling
// terminal, the foreground) does not make a quick login flash; a key does,
// as before (A-15). Past 2 s any input counts, as before.
func TestReview1204cBusyMouseOnly(t *testing.T) {
	const own, parent, sibling = 100, 50, 77
	never := ^uint32(0)
	if busyAtLoginDone(800, sibling, own, parent, 100, never) {
		t.Error("quick login, only the mouse moved: flashes")
	}
	if !busyAtLoginDone(800, sibling, own, parent, 100, 100) {
		t.Error("quick login, a key typed in a sibling after the open: takes the keyboard")
	}
	if busyAtLoginDone(800, sibling, own, parent, 100, 1000) {
		t.Error("quick login, the key was before the open: flashes")
	}
	if !busyAtLoginDone(3000, sibling, own, parent, 100, never) {
		t.Error("slow login, mouse moving: no longer flashes (was before)")
	}
}

// inputKinds tells a mouse move (the cursor moved since the last sample)
// from a key, a click or the wheel (input with the cursor where it was).
func TestReview1204cInputKinds(t *testing.T) {
	var k inputKinds
	if got := k.keyIdle(5000, 120); got != 120 {
		t.Errorf("nothing sampled: %d (want idle as is)", got)
	}
	k.step(1000, 10, 10) // first sample: the baseline
	k.step(1040, 30, 12) // moved
	k.step(1080, 60, 15) // moved
	if got := k.keyIdle(1100, 20); got != ^uint32(0) {
		t.Errorf("only moves: %d", got)
	}
	k.step(1120, 60, 15) // input, cursor still: a key
	if got := k.keyIdle(1200, 80); got != 80 {
		t.Errorf("a key 80 ms ago: %d", got)
	}
	k.step(1160, 90, 20) // a move after the key
	if got := k.keyIdle(1200, 40); got != 80 {
		t.Errorf("a key, then a move: %d (want the key's 80)", got)
	}
	k.step(1160, 90, 20) // nothing new
	if got := k.keyIdle(1300, 140); got != 180 {
		t.Errorf("idle since: %d", got)
	}
}

// review 2026-12-04 2nd B: a failed write is told only while its stream is
// the live one — not after its session closed (the next session's window
// read ログ記録失敗).
func TestReview1204cLogFailLive(t *testing.T) {
	a := logstore.NewStream(t.TempDir()+"/a.log", nil)
	b := logstore.NewStream(t.TempDir()+"/b.log", nil)
	if !logFailLive(a, a) {
		t.Error("the live stream's failure is not told")
	}
	if logFailLive(nil, a) || logFailLive(b, a) {
		t.Error("a closed session's failure is told over the next one")
	}
	if logFailLive(nil, nil) {
		t.Error("nil")
	}
	_, _ = a.Close()
	_, _ = b.Close()
}
