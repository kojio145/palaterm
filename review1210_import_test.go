package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// review 2026-12-10: a bundle / device CSV is applied only as the
// confirmation screen showed it — a file changed after the preview is
// refused, and the preview read again applies.
func TestReview1210ImportRefusesFileChangedAfterPreview(t *testing.T) {
	a := gridApp(t)
	dir := t.TempDir()
	csv := filepath.Join(dir, "devices.csv")
	write := func(s string) {
		if err := os.WriteFile(csv, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("name,group,host,conn\nlab-sw1,lab2,192.0.2.21,ssh\n")
	a.mu.Lock()
	a.importPath = csv
	a.mu.Unlock()
	// Without a preview nothing is applied.
	if _, err := a.ApplyImport(csv, "", false); !errors.Is(err, errImportChanged) {
		t.Fatalf("apply without preview: %v", err)
	}
	if _, err := a.PreviewImportFile(csv, "", false); err != nil {
		t.Fatal(err)
	}
	write("name,group,host,conn\nlab-sw1,lab2,192.0.2.99,ssh\n")
	if _, err := a.ApplyImport(csv, "", false); !errors.Is(err, errImportChanged) {
		t.Fatalf("apply of a changed file: %v", err)
	}
	if n := len(a.GetInventory().Devices); n != 4 {
		t.Fatalf("devices = %d after a refused apply", n)
	}
	pv, err := a.PreviewImportFile(csv, "", false)
	if err != nil || pv.Summary.Devices != 1 {
		t.Fatalf("preview again: %+v %v", pv, err)
	}
	s, err := a.ApplyImport(csv, "", false)
	if err != nil || s.Devices != 1 {
		t.Fatalf("apply after the new preview: %+v %v", s, err)
	}
	if d := devByGroup(t, a, "lab2", "lab-sw1"); d.Host != "192.0.2.99" {
		t.Errorf("imported = %+v", d)
	}
	// Another option on the screen (the group to put them in) previews
	// the same file: still applies.
	if _, err := a.PreviewImportFile(csv, "lab3", false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ApplyImport(csv, "lab3", false); err != nil {
		t.Errorf("apply with another group: %v", err)
	}
	// The lock forgets what was previewed.
	a.Lock()
	if err := a.Unlock("master"); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.importPath = csv
	sig := a.importSig
	a.mu.Unlock()
	if sig != "" {
		t.Error("preview kept over a lock")
	}
}
