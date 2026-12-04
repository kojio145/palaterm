package vault

import (
	"os"
	"path/filepath"
	"testing"
)

// S-3: Backups names the copies an earlier vault left (temporary files of a
// failed save aside).
func TestReview1204Backups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.enc")
	if bak, _, broken := Backups(path); bak || broken != 0 {
		t.Fatalf("empty folder: bak=%v broken=%d", bak, broken)
	}
	for _, n := range []string{".palaterm-1.tmp", "vault.enc.broken-20261204-120000", "vault.enc.broken-20261204-120000_2", "other.enc.broken-1"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if bak, _, broken := Backups(path); bak || broken != 2 {
		t.Errorf("bak=%v broken=%d, want false 2", bak, broken)
	}
	if err := os.WriteFile(path+".bak", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if bak, at, _ := Backups(path); !bak || at.IsZero() {
		t.Errorf("backup not found: %v %v", bak, at)
	}
}
