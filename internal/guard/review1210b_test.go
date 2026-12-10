package guard

import "testing"

// Sixth final review 2026-12-10: two keys that left a piece the device
// does not read. Lab values only.

// {esc} followed by the rest of an escape sequence (the arrow keys), and
// {ctrl+h} erasing the character before it.
func TestReview1210bEditedPieces(t *testing.T) {
	r10want(t, map[string]string{
		// The rest of an escape sequence is not part of the command.
		"show clock{esc}[Areload{enter}":    ReasonReload,
		"show clock{esc}[Areload":           ReasonReload,
		"show clock{ctrl+[}[Areload{enter}": ReasonReload,
		"{esc}[Bconf t{enter}":              ReasonConfigMode,
		"show users{esc}[1;5Dwrite erase":   ReasonErase,
		"show clock{enter}{esc}[Areload":    ReasonReload,
		"show clock{esc}[A{esc}[Breload":    ReasonReload,
		"show users{esc}[3~wr{enter}":       ReasonWrite,
		// A backspace erases, and the typing goes on.
		"relx{ctrl+h}oad{enter}":                     ReasonReload,
		"relx{ctrl+h}oad":                            ReasonReload,
		"show clock{enter}relx{ctrl+h}oad{enter}":    ReasonReload,
		"conx{ctrl+h}f t{enter}":                     ReasonConfigMode,
		"wrx{ctrl+h}{ctrl+h}r{enter}":                ReasonWrite,
		"show{ctrl+h}{ctrl+h}{ctrl+h}{ctrl+h}reload": ReasonReload,
		"show clock{ctrl+u}relx{ctrl+h}oad{enter}":   ReasonReload,
		"relo{ctrl+h}{ctrl+h}load{enter}":            ReasonReload,
	})
}

// Every line flagged by the cut at control keys alone stays flagged, with
// its reason: the new reading only adds.
func TestReview1210bKeptHits(t *testing.T) {
	r10want(t, map[string]string{
		"show clock{ctrl+u}reload{enter}":   ReasonReload,
		"show clock{ctrl+u}reload":          ReasonReload,
		"show version{ctrl+c}conf t{enter}": ReasonConfigMode,
		"{ctrl+z}wr{enter}":                 ReasonWrite,
		"show users{esc}write erase{enter}": ReasonErase,
		"show clock{enter}reload{enter}":    ReasonReload,
		"copy run{tab} sta{tab}{enter}":     ReasonWrite,
		"conf{tab} t{enter}":                ReasonConfigMode,
		// Cut at the backspace, as before the erasing was read.
		"show clock{ctrl+h}reload{enter}": ReasonReload,
		"x{ctrl+h}reload{enter}":          ReasonReload,
		"show clock{esc}reload{enter}":    ReasonReload,
		"reload{ctrl+h}":                  ReasonReload,
		"conf t{esc}[A":                   ReasonConfigMode,
	})
}

// The lines that only read stay unflagged.
func TestReview1210bReadsStaySafe(t *testing.T) {
	for _, s := range []string{
		"show clock{ctrl+c}", "{ctrl+]}quit{enter}", "show users{ctrl+c}",
		"ping 192.0.2.1{ctrl+^}x", "sh{tab}run{enter}", "{ctrl+u}show clock{enter}",
		"show version{enter}{ctrl+c}show clock{enter}", "show int{tab} status{enter}",
		// The arrow keys and a backspace around reads.
		"show clock{esc}[A{enter}", "{esc}[A{enter}", "{esc}[Bshow clock{enter}",
		"show clock{esc}[D{esc}[D{enter}", "show clock{esc}[1;5C{enter}",
		"show clocj{ctrl+h}k{enter}", "show verx{ctrl+h}sion{enter}",
		"show clock{ctrl+h}{ctrl+h}{ctrl+h}{ctrl+h}{ctrl+h}users{enter}",
		"{ctrl+h}show clock{enter}", "show clock{ctrl+h}", "{esc}", "{esc}[", "{ctrl+h}",
		"show reload{ctrl+h}{enter}", "show users{esc}[3~{enter}",
		"ping 192.0.2.1{esc}[A", "show ip route{esc}[Z",
	} {
		if hits := Check([]string{s}); len(hits) != 0 {
			t.Errorf("safe line flagged: %q %+v", s, hits)
		}
	}
}

// A line without the two keys gives the pieces it gave.
func TestReview1210bPiecesUnchanged(t *testing.T) {
	for text, want := range map[string][]string{
		"show clock":                      {"show clock"},
		"show clock{enter}reload{enter}":  {"show clock", "reload", "show clock", "reload"},
		"show clock{ctrl+u}reload{enter}": {"show clockreload", "show clock", "reload"},
		"sh{tab}run{enter}":               {"shrun", "shrun"},
	} {
		got := pieces(text)
		if len(got) != len(want) {
			t.Errorf("pieces(%q) = %q, want %q", text, got, want)
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("pieces(%q) = %q, want %q", text, got, want)
				break
			}
		}
	}
}
