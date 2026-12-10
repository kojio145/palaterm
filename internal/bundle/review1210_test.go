package bundle

import (
	"strings"
	"testing"

	"github.com/kojio145/palaterm/internal/model"
	"github.com/kojio145/palaterm/internal/profile"
)

// review 2026-12-10: the profile steps that type a line guard.Check reads
// as a change are named on the import screen (they go out on every run
// without the change confirmation); the steps themselves are not changed.
func TestReview1210ChangeSteps(t *testing.T) {
	p := profile.Profile{Key: "custom:LabOS", Name: "LabOS", Prompt: "#",
		Login: []profile.Step{
			{Expect: "sername:", Send: "{user}"},
			{Expect: "assword:", Send: "{password}"},
			{Expect: "#", Send: "terminal length 0"},
			{Expect: "#", Send: "write memory"},
		},
		Pager:      []profile.Step{{Expect: "#", SendRaw: "show clock\rreload\r"}},
		Disconnect: []profile.Step{{Expect: "#", Send: "exit"}},
		Answers:    []profile.Step{{Expect: "[confirm]"}, {Expect: "Proceed?", Send: "configure terminal"}},
	}
	got := ChangeSteps(p)
	if len(got) != 3 {
		t.Fatalf("ChangeSteps = %q", got)
	}
	for i, want := range []string{"ログイン手順 4: write memory（", "ページ送り手順 1: reload（", "応答 2: configure terminal（"} {
		if !strings.HasPrefix(got[i], want) {
			t.Errorf("[%d] = %q, want %q…", i, got[i], want)
		}
	}
	// A profile of reads only lists nothing.
	if s := ChangeSteps(profile.Profile{Login: []profile.Step{{Expect: "#", Send: "terminal length 0"}}, Pager: []profile.Step{{Expect: "#", Send: "show version"}}}); len(s) != 0 {
		t.Errorf("harmless profile: %q", s)
	}

	c := Select(labInventory(), "", false)
	c.Profiles = append(c.Profiles, p)
	s := Preview(&model.Inventory{}, c, Options{})
	if len(s.ChangeSteps) != 3 || !strings.HasPrefix(s.ChangeSteps[0], "LabOS: ログイン手順 4: write memory（") {
		t.Errorf("Summary.ChangeSteps = %q", s.ChangeSteps)
	}
	// Apply brings the profile in with its steps as written.
	inv := &model.Inventory{}
	s2, _ := Apply(inv, c, Options{})
	if len(s2.ChangeSteps) != 3 {
		t.Errorf("Apply ChangeSteps = %q", s2.ChangeSteps)
	}
	found := false
	for _, q := range inv.CustomProfiles {
		if q.Name == "LabOS" {
			found = true
			if len(q.Login) != 4 || q.Login[3].Send != "write memory" || q.Pager[0].SendRaw != "show clock\rreload\r" {
				t.Errorf("steps changed: %+v", q)
			}
		}
	}
	if !found {
		t.Error("profile not imported")
	}
	// An empty list is an empty array for the page, not null.
	if s := Preview(&model.Inventory{}, Select(labInventory(), "", false), Options{}); s.ChangeSteps == nil {
		t.Error("ChangeSteps nil")
	}
}

// The built-in profiles' own lines are no warning; a change line added to
// one still is (review 2026-12-10 diff review).
func TestReview1210ChangeStepsSkipBuiltin(t *testing.T) {
	for _, p := range profile.Defaults() {
		p.Answers = append(p.Answers, profile.DefaultAnswers(p.Key)...)
		if got := ChangeSteps(p); len(got) != 0 {
			t.Errorf("%s: built-in steps listed: %v", p.Key, got)
		}
	}
	for _, p := range profile.Defaults() {
		p.Pager = append(p.Pager, profile.Step{Send: "write memory"})
		if got := ChangeSteps(p); len(got) != 1 {
			t.Errorf("%s: want write memory listed, got %v", p.Key, got)
		}
	}
}
