package main

import (
	"testing"

	"github.com/kojio145/palaterm/internal/model"
)

// 2nd final review 2026-12-04 A-2: a command set file with ambiguous lines
// waits for the page's answer; the answer decides how each line is read,
// and a conflict answer cannot import the placeholder.
func TestReview1204bResolveCommandSetLines(t *testing.T) {
	a := newTestApp(t)
	if err := a.CreateVault("master"); err != nil {
		t.Fatal(err)
	}
	before := len(a.GetInventory().CommandSets)
	text := "show clock\r\nswitchport trunk allowed vlan 10,20,30\r\nswitchport trunk allowed vlan 40,50,60\r\n"
	pend := func() {
		a.mu.Lock()
		a.pendingImport = &pendingImport{set: &model.CommandSet{Name: "lab-trunk"}, text: text}
		a.mu.Unlock()
	}
	// A conflict answer drops it: nothing imported.
	pend()
	if res, err := a.ResolveFileImport(importReplace); err != nil || res.Imported {
		t.Fatalf("replace on a pending read = %+v, %v", res, err)
	}
	if n := len(a.GetInventory().CommandSets); n != before {
		t.Fatalf("sets %d -> %d", before, n)
	}
	// Line 2 as pauses, line 3 whole.
	pend()
	res, err := a.ResolveCommandSetLines([]int{2})
	if err != nil || !res.Imported || res.Name != "lab-trunk" {
		t.Fatalf("resolve = %+v, %v", res, err)
	}
	var c []model.Command
	for _, s := range a.GetInventory().CommandSets {
		if s.Name == "lab-trunk" {
			c = s.Commands
		}
	}
	if len(c) != 3 {
		t.Fatalf("lab-trunk = %+v", c)
	}
	if c[1].Text != "switchport trunk allowed vlan 10" || c[1].PauseSec != 20 || c[1].SerialSec != 30 {
		t.Errorf("line 2 = %+v", c[1])
	}
	if c[2].Text != "switchport trunk allowed vlan 40,50,60" || c[2].PauseSec != 1 {
		t.Errorf("line 3 = %+v", c[2])
	}
	// Nothing pending: nothing happens.
	if res, err := a.ResolveCommandSetLines(nil); err != nil || res.Imported {
		t.Errorf("no pending = %+v, %v", res, err)
	}
}
