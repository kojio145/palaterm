package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 入れ替えて起動し直す (update_swap.go): the running exe goes to
// old\PalaTerm-v<版>.exe, the downloaded one takes the running one's name
// (its own when that was a versioned name), and nothing moves when the
// download is not the one checked.

func swapFixture(t *testing.T, running string) (dir, run, dl, sum string) {
	t.Helper()
	dir = t.TempDir()
	run = filepath.Join(dir, running)
	dl = filepath.Join(dir, "PalaTerm-v9.9.9.exe")
	if err := os.WriteFile(run, []byte("old exe"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dl, []byte("new exe"), 0o755); err != nil {
		t.Fatal(err)
	}
	sum, err := fileSHA256(dl)
	if err != nil {
		t.Fatal(err)
	}
	return dir, run, dl, sum
}

func TestSwapExeMovesRunningToOld(t *testing.T) {
	for name, versioned := range map[string]bool{"PalaTerm.exe": false, "PalaTerm-v1.10.13.exe": true, "palaterm-lab.exe": false} {
		dir, run, dl, sum := swapFixture(t, name)
		sw, err := swapExe(run, dl, sum, "1.10.13")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want := filepath.Join(dir, "old", "PalaTerm-v1.10.13.exe"); sw.kept != want {
			t.Errorf("%s: kept = %s, want %s", name, sw.kept, want)
		}
		if b, _ := os.ReadFile(sw.kept); string(b) != "old exe" {
			t.Errorf("%s: old holds %q", name, b)
		}
		want := run // the new exe takes the running one's name
		if versioned {
			want = dl // a versioned name is not passed on: the new one keeps its own
		}
		if sw.start != want {
			t.Errorf("%s: starts from %s, want %s", name, sw.start, want)
		}
		if b, _ := os.ReadFile(want); string(b) != "new exe" {
			t.Errorf("%s: %s holds %q, want the new exe", name, want, b)
		}
		if !versioned {
			if _, err := os.Stat(dl); !os.IsNotExist(err) {
				t.Errorf("%s: the downloaded file is still there by its own name", name)
			}
		}
		if err := sw.undo(); err != nil {
			t.Fatalf("%s: undo: %v", name, err)
		}
		if b, _ := os.ReadFile(run); string(b) != "old exe" {
			t.Errorf("%s: undo: %s holds %q", name, run, b)
		}
		if b, _ := os.ReadFile(dl); string(b) != "new exe" {
			t.Errorf("%s: undo: %s holds %q", name, dl, b)
		}
		if _, err := os.Stat(filepath.Join(dir, "old")); !os.IsNotExist(err) {
			t.Errorf("%s: undo left the folder old it made", name)
		}
	}
}

func TestSwapExeReplacesSameVersionInOld(t *testing.T) {
	dir, run, dl, sum := swapFixture(t, "PalaTerm.exe")
	if err := os.MkdirAll(filepath.Join(dir, "old"), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := filepath.Join(dir, "old", "PalaTerm-v1.10.13.exe")
	if err := os.WriteFile(prev, []byte("earlier copy"), 0o755); err != nil {
		t.Fatal(err)
	}
	sw, err := swapExe(run, dl, sum, "v1.10.13")
	if err != nil {
		t.Fatal(err)
	}
	if sw.kept != prev {
		t.Errorf("kept = %s, want %s (no _2)", sw.kept, prev)
	}
	if b, _ := os.ReadFile(prev); string(b) != "old exe" {
		t.Errorf("old holds %q, want the running exe", b)
	}
	sw.commit()
	es, _ := os.ReadDir(filepath.Join(dir, "old"))
	if len(es) != 1 {
		t.Errorf("old has %d files after commit, want 1 (the set-aside copy removed)", len(es))
	}
}

// A swap undone (the waiter could not start) puts the copy that was in old\
// back too.
func TestSwapExeUndoKeepsOldCopy(t *testing.T) {
	dir, run, dl, sum := swapFixture(t, "PalaTerm.exe")
	prev := filepath.Join(dir, "old", "PalaTerm-v1.10.13.exe")
	_ = os.MkdirAll(filepath.Dir(prev), 0o755)
	if err := os.WriteFile(prev, []byte("earlier copy"), 0o755); err != nil {
		t.Fatal(err)
	}
	sw, err := swapExe(run, dl, sum, "1.10.13")
	if err != nil {
		t.Fatal(err)
	}
	if err := sw.undo(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{run: "old exe", dl: "new exe", prev: "earlier copy"} {
		if b, _ := os.ReadFile(path); string(b) != want {
			t.Errorf("after undo %s holds %q, want %q", path, b, want)
		}
	}
	es, _ := os.ReadDir(filepath.Dir(prev))
	if len(es) != 1 {
		t.Errorf("old has %d files after undo, want 1", len(es))
	}
}

func TestSwapExeRefusesAndMovesNothing(t *testing.T) {
	cases := []struct {
		name string
		prep func(dir, run, dl, sum string) (string, string, string) // running, downloaded, sha
		want string
	}{
		{"no download", func(dir, run, dl, sum string) (string, string, string) { return run, "", sum }, "ダウンロードした最新版がありません"},
		{"changed since download", func(dir, run, dl, sum string) (string, string, string) {
			_ = os.WriteFile(dl, []byte("tampered"), 0o755)
			return run, dl, sum
		}, "ダウンロードしたときと変わっています"},
		{"no sha recorded", func(dir, run, dl, sum string) (string, string, string) { return run, dl, "" }, "ダウンロードしたときと変わっています"},
		{"another folder", func(dir, run, dl, sum string) (string, string, string) {
			other := filepath.Join(dir, "sub")
			_ = os.MkdirAll(other, 0o755)
			moved := filepath.Join(other, filepath.Base(dl))
			_ = os.Rename(dl, moved)
			return run, moved, sum
		}, "同じフォルダにありません"},
		{"the running exe itself", func(dir, run, dl, sum string) (string, string, string) {
			s, _ := fileSHA256(run)
			return run, run, s
		}, "今動いている exe そのもの"},
		{"old is a folder", func(dir, run, dl, sum string) (string, string, string) {
			_ = os.MkdirAll(filepath.Join(dir, "old", "PalaTerm-v1.10.13.exe"), 0o755)
			return run, dl, sum
		}, "がフォルダなので"},
	}
	for _, c := range cases {
		dir, run, dl, sum := swapFixture(t, "PalaTerm.exe")
		r, d, s := c.prep(dir, run, dl, sum)
		_, err := swapExe(r, d, s, "1.10.13")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
		if b, _ := os.ReadFile(run); string(b) != "old exe" {
			t.Errorf("%s: the running exe moved", c.name)
		}
	}
}

func TestSwapTargetAndOldName(t *testing.T) {
	for in, want := range map[string]string{"1.10.13": "PalaTerm-v1.10.13.exe", "v2.0.0": "PalaTerm-v2.0.0.exe"} {
		if got := oldExeName(in); got != want {
			t.Errorf("oldExeName(%q) = %q, want %q", in, got, want)
		}
	}
	dl := `C:\lab\PalaTerm-v9.9.9.exe`
	for run, want := range map[string]string{
		`C:\lab\PalaTerm.exe`:              `C:\lab\PalaTerm.exe`,
		`C:\lab\PalaTerm-v1.10.13.exe`:     dl,
		`C:\lab\palaterm-v1.10.13.exe`:     dl,
		`C:\lab\PalaTerm-lab.exe`:          `C:\lab\PalaTerm-lab.exe`,
		`C:\lab\PalaTerm-v1.10.13 (2).exe`: `C:\lab\PalaTerm-v1.10.13 (2).exe`,
	} {
		if got := swapTarget(run, dl); got != want {
			t.Errorf("swapTarget(%s) = %s, want %s", run, got, want)
		}
	}
}
