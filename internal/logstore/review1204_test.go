package logstore

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// review 2026-12-04 A-16: the first failed write is told, once; nothing
// after it is recorded, and Close says it failed.
func TestReview1204OnFailOnce(t *testing.T) {
	dir := t.TempDir()
	// A file where the log's folder should be: the folder cannot be made.
	block := filepath.Join(dir, "lab")
	if err := os.WriteFile(block, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	l := NewStream(filepath.Join(block, "sub", "lab-sw1.log"), nil)
	var calls atomic.Int32
	l.OnFail(func(error) { calls.Add(1) })
	l.Write([]byte("lab-sw1#show clock\r\n"))
	l.Write([]byte("more\r\n"))
	if _, err := l.Flush(); err == nil {
		t.Fatal("Flush: no error")
	}
	if _, err := l.Close(); err == nil {
		t.Fatal("Close: no error")
	}
	deadline := time.Now().Add(time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if n := calls.Load(); n != 1 {
		t.Fatalf("OnFail called %d times", n)
	}
}

// A stream that writes fine never calls OnFail; one that failed before
// OnFail was set is told at once.
func TestReview1204OnFailLate(t *testing.T) {
	ok := NewStream(filepath.Join(t.TempDir(), "lab-sw1.log"), nil)
	var calls atomic.Int32
	ok.OnFail(func(error) { calls.Add(1) })
	ok.Write([]byte("lab-sw1#\r\n"))
	_, _ = ok.Close()

	dir := t.TempDir()
	block := filepath.Join(dir, "lab")
	_ = os.WriteFile(block, []byte("x"), 0o644)
	bad := NewStream(filepath.Join(block, "lab-sw1.log"), nil)
	bad.Write([]byte("lab-sw1#\r\n"))
	_, _ = bad.Flush()
	late := make(chan struct{})
	bad.OnFail(func(error) { close(late) })
	select {
	case <-late:
	case <-time.After(time.Second):
		t.Fatal("a failure before OnFail was not told")
	}
	if calls.Load() != 0 {
		t.Fatal("OnFail called for a log that wrote fine")
	}
}
