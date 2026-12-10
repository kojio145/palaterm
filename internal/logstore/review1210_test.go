package logstore

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// review 2026-12-10: a template of the device or group name alone keeps
// the "_" sanitize gives a reserved name (the trim of the name's ends used
// to take it off: "CON.log", a folder "NUL").
func TestReview1210ReservedNameKeepsUnderscore(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 8, 7, 0, time.Local)
	for _, c := range []struct {
		tmpl, host, stage, want string
	}{
		{"{host}.log", "CON", "", "CON_.log"},
		{"{host}.log", "com1", "", "com1_.log"},
		{"{host}", "NUL", "", "NUL_"},
		{"{site}_{host}.log", "LPT1", "", "LPT1_.log"},
		{"{host}/x.log", "PRN", "", "PRN_/x.log"},
		{"CON.log", "lab-sw1", "", "CON.log"}, // typed so: CheckTemplates refuses it
		{"{group}/{host}.log", "AUX", "", "lab/AUX_.log"},
		{"{host}.log", "lab-sw1", "", "lab-sw1.log"},
		{"{host}_{stage}.log", "CON", "before", "CON__before.log"},
	} {
		f := Fields{Host: c.host, IP: "192.0.2.1", Group: "lab", Stage: c.stage, Tokens: DefaultStageTokens}
		if got := filepath.ToSlash(expandName(c.tmpl, f, now)); got != c.want {
			t.Errorf("%q host %q stage %q = %q, want %q", c.tmpl, c.host, c.stage, got, c.want)
		}
	}
	root := t.TempDir()
	for _, c := range []struct{ tmpl, group, want string }{
		{"{group}", "NUL", "NUL_"},
		{"{group}_{stage}", "com9", "com9_"},
		{"{group}", "lab", "lab"},
	} {
		got := filepath.Base(runDirBase(root, c.tmpl, c.group, "", DefaultStageTokens, now))
		if got != c.want {
			t.Errorf("dir %q group %q = %q, want %q", c.tmpl, c.group, got, c.want)
		}
	}
}

// The default templates name exactly what they did, reserved names and all.
func TestReview1210DefaultTemplatesUnchanged(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 8, 7, 0, time.Local)
	for _, host := range []string{"lab-sw1", "CON", "NUL", "COM1", "_CON", "_x_", "a.b", ""} {
		for _, stage := range []string{"", "before", "work"} {
			f := Fields{Host: host, IP: "192.0.2.1", OS: "cisco-ios", Group: "lab", Stage: stage, Tokens: DefaultStageTokens}
			got := expandName(DefaultTemplate, f, now)
			if old := review1210OldName(DefaultTemplate, f, now); got != old {
				t.Errorf("default name %q, was %q", got, old)
			}
		}
	}
	for _, g := range []string{"lab", "CON", "NUL", "_NUL", ""} {
		for _, stage := range []string{"", "before"} {
			tok := ""
			if stage != "" {
				tok = DefaultStageTokens.Token(stage)
			}
			vals := map[string]string{"{group}": sanitize(g), "{stage}": sanitize(tok),
				"{date}": now.Format("20060102"), "{time}": now.Format("150405"), "{hhmm}": now.Format("1504")}
			old := strings.Trim(expand(dropEmpty(DefaultDirTemplate, vals), vals), "_. ")
			if got := filepath.Base(runDirBase("", DefaultDirTemplate, g, stage, DefaultStageTokens, now)); got != old {
				t.Errorf("default folder %q, was %q", got, old)
			}
		}
	}
}

// review1210OldName is expandName as it was before trimNameEnds.
func review1210OldName(tmpl string, f Fields, now time.Time) string {
	if f.Stage != "" && !strings.Contains(tmpl, "{stage}") {
		ext := filepath.Ext(tmpl)
		tmpl = strings.TrimSuffix(tmpl, ext) + "_{stage}" + ext
	}
	vals := map[string]string{
		"{host}": sanitize(f.Host), "{ip}": sanitize(f.IP), "{os}": sanitize(f.OS), "{group}": sanitize(f.Group),
		"{site}": sanitize(f.Site), "{role}": sanitize(f.Role), "{stage}": sanitize(f.Tokens.Token(f.Stage)),
		"{date}": now.Format("20060102"), "{time}": now.Format("150405"), "{hhmm}": now.Format("1504"),
	}
	name := expand(dropEmpty(tmpl, vals), vals)
	ext := filepath.Ext(name)
	base := strings.Trim(strings.TrimSuffix(name, ext), "_")
	name = base + ext
	if base == "" {
		name = sanitize(f.Host) + ".txt"
	}
	return name
}

// ClaimPath takes a name with an empty file, so two windows of one device
// opened at once get two files, never the same one.
func TestReview1210ClaimPathTwoAtOnce(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "lab-sw1_work.log")
	const n = 8
	var wg sync.WaitGroup
	got := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			q, err := ClaimPath(p)
			if err != nil {
				t.Error(err)
			}
			got[i] = q
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, q := range got {
		if seen[q] {
			t.Errorf("%q claimed twice", q)
		}
		seen[q] = true
		if fi, err := os.Stat(q); err != nil || fi.Size() != 0 {
			t.Errorf("%q: %v", q, err)
		}
	}
	if !seen[p] || !seen[filepath.Join(dir, "lab-sw1_work_2.log")] {
		t.Errorf("names = %v", got)
	}
	// The same names UniquePath gave one at a time.
	if q := UniquePath(p); q != filepath.Join(dir, "lab-sw1_work_9.log") {
		t.Errorf("next free = %q", q)
	}
}
