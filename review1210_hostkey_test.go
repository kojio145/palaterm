package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/schedule"
)

// review 2026-12-10 A-3: a host key a terminal window (--connect) accepts on
// first sight reaches the vault through the main window, only where the
// vault has none.

func review1210Pin(t *testing.T, a *App, addr string) string {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil {
		t.Fatal("vault locked")
	}
	return a.inv.KnownHostKeys[addr]
}

func TestReview1210ChildPinLineRoundTrip(t *testing.T) {
	for _, c := range []struct{ addr, fp string }{
		{"192.0.2.1:22", "ssh-ed25519 SHA256:abc/def+ghi"},
		{"192.0.2.10:22>10.0.0.5:22", "ssh-rsa SHA256:x"},
		{"[2001:db8::1]:22", "ecdsa-sha2-nistp256 SHA256:y"},
	} {
		line := childPinLine(c.addr, c.fp)
		if strings.ContainsAny(line, "\r\n") || !strings.HasPrefix(line, termEventPinHostKey+" ") {
			t.Fatalf("line %q", line)
		}
		addr, fp, ok := parseChildPinLine(strings.TrimPrefix(line, termEventPinHostKey+" "))
		if !ok || addr != c.addr || fp != c.fp {
			t.Errorf("round trip %q → %q %q %v", line, addr, fp, ok)
		}
	}
	for _, bad := range []string{"", "x", "a b c", "!!! ???", "YQ== ", " YQ=="} {
		if _, _, ok := parseChildPinLine(bad); ok {
			t.Errorf("parsed %q", bad)
		}
	}
}

// The window's store tells the main window a first sight only (SetHostKey
// is VerifyHostKey's first-sight call), and keeps the key itself as before.
func TestReview1210ChildStoreEmitsFirstSight(t *testing.T) {
	var lines []string
	hk := seedHostKeys(map[string]string{"192.0.2.2:22": "ssh-rsa SHA256:old"}, map[string]string{})
	c := &childHostKeys{mem: hk, emit: func(s string) { lines = append(lines, s) }}
	if got := c.GetHostKey("192.0.2.2:22"); got != "ssh-rsa SHA256:old" || len(lines) != 0 {
		t.Fatalf("get = %q, lines %v", got, lines)
	}
	c.SetHostKey("192.0.2.3:22", "ssh-ed25519 SHA256:new")
	if hk.GetHostKey("192.0.2.3:22") != "ssh-ed25519 SHA256:new" {
		t.Error("window's own pin not kept")
	}
	if len(lines) != 1 || lines[0] != childPinLine("192.0.2.3:22", "ssh-ed25519 SHA256:new") {
		t.Errorf("lines = %v", lines)
	}
}

func TestReview1210MainRecordsChildPinOnlyWhenAbsent(t *testing.T) {
	a := gridApp(t)
	const addr, addr2 = "192.0.2.1:22", "192.0.2.10:22>192.0.2.1:22"
	a.mu.Lock()
	if a.inv.KnownHostKeys == nil {
		a.inv.KnownHostKeys = map[string]string{}
	}
	a.inv.KnownHostKeys[addr] = "ssh-rsa SHA256:vault"
	a.mu.Unlock()
	// A pin the vault holds is never replaced from a window.
	a.termLine(nil, childPinLine(addr, "ssh-rsa SHA256:other"))
	if got := review1210Pin(t, a, addr); got != "ssh-rsa SHA256:vault" {
		t.Errorf("existing pin replaced: %q", got)
	}
	// A first sight (a jump host's chain name too) is recorded and saved.
	a.termLine(nil, childPinLine(addr2, "ssh-ed25519 SHA256:hop"))
	if got := review1210Pin(t, a, addr2); got != "ssh-ed25519 SHA256:hop" {
		t.Errorf("first sight not recorded: %q", got)
	}
	a.writePending()
	a2 := NewApp()
	a2.vaultPath = a.vaultPath
	if err := a2.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	if got := review1210Pin(t, a2, addr2); got != "ssh-ed25519 SHA256:hop" {
		t.Errorf("after reopen: %q", got)
	}
	// Malformed lines change nothing.
	a.termLine(nil, termEventPinHostKey+" garbage")
	a.termLine(nil, termEventPinHostKey+" ")
}

// 機器を交換したので許可して再接続: the window drops the stale pin (clear-hostkey)
// and the new key it then accepts follows on the same pipe — recorded.
func TestReview1210ReplacedKeyRecordedAfterClear(t *testing.T) {
	a := gridApp(t)
	a.mu.Lock()
	dev := a.inv.Devices[a.inv.DeviceIndex("rt1")]
	resolved := a.inv.ResolveCredentials(dev)
	name := resolved.OwnHostKeyName()
	if a.inv.KnownHostKeys == nil {
		a.inv.KnownHostKeys = map[string]string{}
	}
	a.inv.KnownHostKeys[name] = "ssh-rsa SHA256:before"
	a.mu.Unlock()
	a.termLine(nil, termEventClearHostKey+" "+dev.ID)
	a.termLine(nil, childPinLine(name, "ssh-ed25519 SHA256:after"))
	if got := review1210Pin(t, a, name); got != "ssh-ed25519 SHA256:after" {
		t.Errorf("pin after replace = %q", got)
	}
}

// With the vault locked the key is dropped (no new window opens until the
// unlock; the window keeps it for itself).
func TestReview1210ChildPinWhileLockedDropped(t *testing.T) {
	a := gridApp(t)
	a.Lock()
	a.termLine(nil, childPinLine("192.0.2.7:22", "ssh-rsa SHA256:z"))
	a.mu.Lock()
	n := len(a.pendingPins)
	a.mu.Unlock()
	if n != 0 {
		t.Errorf("pending pins = %d", n)
	}
	if err := a.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	if got := review1210Pin(t, a, "192.0.2.7:22"); got != "" {
		t.Errorf("recorded while locked: %q", got)
	}
}

// 入れ替え: while the swap is under way, a 予約 waits as for a busy slot and a
// batch by hand is refused; with the mark down both go as before.
func TestReview1210SwappingHoldsBatches(t *testing.T) {
	a, id := review1204cApp(t)
	job := schedJob{sc: schedule.Schedule{ID: id}, due: time.Now().Round(0)}
	a.sched.mu.Lock()
	a.sched.queue = []schedJob{job}
	a.sched.mu.Unlock()
	a.mu.Lock()
	a.swapping = true
	a.mu.Unlock()
	if err := a.startScheduled(job); !errors.Is(err, errBatchBusy) {
		t.Errorf("schedule during swap: %v, want errBatchBusy", err)
	}
	err := a.run(RunRequest{Group: "lab", Names: []string{"sw1"}, Stage: "before", AdHoc: []model.Command{{Text: "show clock"}}})
	if !errors.Is(err, errSwapping) {
		t.Errorf("run by hand during swap: %v, want errSwapping", err)
	}
	a.mu.Lock()
	active := a.runActive
	a.swapping = false
	a.mu.Unlock()
	if active {
		t.Error("the batch slot was taken during the swap")
	}
}

// SwapUpdateAndRestart that does not go through (nothing downloaded) leaves
// no swap mark behind.
func TestReview1210FailedSwapClearsMark(t *testing.T) {
	a := gridApp(t)
	lastUpdate.Lock()
	keep := lastUpdate.path
	lastUpdate.path = ""
	lastUpdate.Unlock()
	defer func() {
		lastUpdate.Lock()
		lastUpdate.path = keep
		lastUpdate.Unlock()
	}()
	if err := a.SwapUpdateAndRestart(); err == nil {
		t.Fatal("swap without a download went through")
	}
	a.mu.Lock()
	sw := a.swapping
	a.mu.Unlock()
	if sw {
		t.Error("swap mark left after a failed swap")
	}
	// A batch running: refused, and no mark either.
	a.mu.Lock()
	a.runActive = true
	a.mu.Unlock()
	if err := a.SwapUpdateAndRestart(); err == nil {
		t.Error("swap during a batch went through")
	}
	a.mu.Lock()
	sw = a.swapping
	a.runActive = false
	a.mu.Unlock()
	if sw {
		t.Error("swap mark set while a batch ran")
	}
}

func TestReview1210ReplacedExeHome(t *testing.T) {
	root := t.TempDir()
	mk := func(p string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tool := filepath.Join(root, "PalaTerm")
	old := filepath.Join(tool, "old")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := replacedExeHome(old); got != "" {
		t.Errorf("no vault in the parent: %q", got)
	}
	mk(filepath.Join(tool, "data", "palaterm_vault.enc"))
	if got := replacedExeHome(old); got != tool {
		t.Errorf("old\\ of a tool folder: %q, want %q", got, tool)
	}
	upper := filepath.Join(root, "X", "OLD")
	mk(filepath.Join(root, "X", "data", "palaterm_vault.enc"))
	if err := os.MkdirAll(upper, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := replacedExeHome(upper); got == "" {
		t.Error("OLD (upper case) not recognised")
	}
	if got := replacedExeHome(tool); got != "" {
		t.Errorf("the tool folder itself: %q", got)
	}
	// An old\ with a vault of its own is a PalaTerm folder of that name.
	mk(filepath.Join(old, "data", "palaterm_vault.enc"))
	if got := replacedExeHome(old); got != "" {
		t.Errorf("old\\ with its own vault: %q", got)
	}
	other := filepath.Join(tool, "older")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := replacedExeHome(other); got != "" {
		t.Errorf("another folder name: %q", got)
	}
}

// undo that stops with the running exe still in old\ removes the copy of
// the same version it had set aside (.prev).
func TestReview1210UndoDropsAside(t *testing.T) {
	dir := t.TempDir()
	write := func(p, s string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	running := filepath.Join(dir, "PalaTerm.exe")
	download := filepath.Join(dir, "PalaTerm-v9.9.9.exe")
	kept := filepath.Join(dir, "old", oldExeName("9.9.8"))
	write(running, "cur")
	write(download, "new")
	write(kept, "same version, earlier copy")
	sum, err := fileSHA256(download)
	if err != nil {
		t.Fatal(err)
	}
	sw, err := swapExe(running, download, sum, "9.9.8")
	if err != nil {
		t.Fatal(err)
	}
	if sw.aside == "" {
		t.Fatal("nothing set aside")
	}
	// The new exe cannot go back to its own name (a folder there now): undo
	// stops with the new one at PalaTerm.exe and the current one in old\.
	if err := os.MkdirAll(filepath.Join(download, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := sw.undo(); err == nil {
		t.Fatal("undo went through")
	}
	if _, err := os.Stat(sw.aside); !os.IsNotExist(err) {
		t.Errorf(".prev left: %v", err)
	}
	if b, err := os.ReadFile(kept); err != nil || string(b) != "cur" {
		t.Errorf("old\\ copy = %q, %v", b, err)
	}
}
