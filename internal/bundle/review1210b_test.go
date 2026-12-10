package bundle

import (
	"strings"
	"testing"

	"github.com/kojio145/palaterm/internal/profile"
)

// Sixth final review 2026-12-10: a raw step that types a change after a
// control character ("\x03reload\r": Ctrl+C, then reload) was read as one
// line with the key in front and not listed.
func TestReview1210bChangeStepsRawControlKeys(t *testing.T) {
	p := profile.Profile{Key: "custom:LabOS", Name: "LabOS", Prompt: "#",
		Login: []profile.Step{
			{Expect: "#", SendRaw: "\x03reload\r"},
			{Expect: "#", SendRaw: "show clock\x15reload\r"},
			{Expect: "#", SendRaw: "show clock\x1bwrite memory\r"},
			{Expect: "#", SendRaw: "show\tclock\r"},
			{Expect: "#", SendRaw: "\x03show clock\r"},
		},
		Pager:      []profile.Step{{Expect: "#", SendRaw: "show clock\x7fconf t\n"}},
		Disconnect: []profile.Step{{Expect: "#", SendRaw: "\x1a"}},
	}
	got := ChangeSteps(p)
	want := []string{"ログイン手順 1: reload（", "ログイン手順 2: reload（", "ログイン手順 3: write memory（", "ページ送り手順 1: conf t（"}
	if len(got) != len(want) {
		t.Fatalf("ChangeSteps = %q", got)
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("[%d] = %q, want %q…", i, got[i], want[i])
		}
	}
	// Line ends cut as before.
	if s := stepTexts(profile.Step{Send: " write memory ", SendRaw: "conf t\rwrite\r\n"}); len(s) != 3 || s[0] != "write memory" || s[1] != "conf t" || s[2] != "write" {
		t.Errorf("stepTexts = %q", s)
	}
}

// Diff review 2026-12-10: cutting at the control characters replaced the
// line as cut at its ends, and a line listed before ("copy running-config"
// with a stray NUL inside, which a device may drop) was no longer listed.
func TestReview1210bChangeStepsKeepWholeRawLine(t *testing.T) {
	for _, raw := range []string{"copy running-config\x00 startup-config\r", "copy run\x00 start\r"} {
		p := profile.Profile{Key: "custom:LabOS", Name: "LabOS", Prompt: "#", Login: []profile.Step{{Expect: "#", SendRaw: raw}}}
		if got := ChangeSteps(p); len(got) != 1 || !strings.HasPrefix(got[0], "ログイン手順 1: ") {
			t.Errorf("%q: ChangeSteps = %q", raw, got)
		}
	}
}
