package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// B: AltGr (European layouts) reaches the GUI window as Ctrl+Alt with the
// right Alt down; the characters typed with it are not swallowed as
// shortcuts. Without the right Alt, Ctrl+Alt keys stay as they were, and
// the function keys stay blocked either way.
func TestReview1204AltGrTypes(t *testing.T) {
	for _, vk := range []uint{'Q', 'E', '2', '7', '8', '9', '0', 0xBB, 0xDB, 0xDD, 0xDC, 0xE2, 'S', 'P'} {
		if guiKeyBlocked(vk, true, true, false, true) {
			t.Errorf("AltGr+%#x swallowed", vk)
		}
		if guiKeyBlocked(vk, true, true, true, true) {
			t.Errorf("AltGr+Shift+%#x swallowed", vk)
		}
	}
	for _, vk := range []uint{'Q', 'S', 'P', 'U'} {
		if !guiKeyBlocked(vk, true, true, false, false) {
			t.Errorf("Ctrl+left Alt+%#x passed", vk)
		}
	}
	for _, vk := range []uint{0x7B, 0x7A, 0x70} {
		if !guiKeyBlocked(vk, true, true, false, true) {
			t.Errorf("AltGr+F-key %#x passed", vk)
		}
	}
	// Without the right Alt, exactly the rules as before.
	for vk := uint(0); vk < 256; vk++ {
		for m := 0; m < 8; m++ {
			c, a, s := m&1 != 0, m&2 != 0, m&4 != 0
			if guiKeyBlocked(vk, c, a, s, false) != guiShortcutBlocked(vk, c, a, s) {
				t.Fatalf("vk %#x ctrl=%v alt=%v shift=%v changed", vk, c, a, s)
			}
		}
	}
}

// B: the page's repeat guard (guiBlockedJS) and the Go rule agree on every
// key and modifier combination, the right Alt included (4096 cases; needs
// node, skipped without it).
func TestReview1204RepeatGuardMatchesGo(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	js := guiBlockedJS + `
var out=[]; for(var vk=0;vk<256;vk++) for(var m=0;m<16;m++){
 out.push(blocked({keyCode:vk,ctrlKey:!!(m&1),altKey:!!(m&2),shiftKey:!!(m&4)},!!(m&8))?"1":"0"); }
process.stdout.write(out.join(""));`
	p := filepath.Join(t.TempDir(), "guard.js")
	if err := os.WriteFile(p, []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command(node, p).Output()
	if err != nil {
		t.Fatal(err)
	}
	var want strings.Builder
	for vk := uint(0); vk < 256; vk++ {
		for m := 0; m < 16; m++ {
			if guiKeyBlocked(vk, m&1 != 0, m&2 != 0, m&4 != 0, m&8 != 0) {
				want.WriteByte('1')
			} else {
				want.WriteByte('0')
			}
		}
	}
	got := string(b)
	if got != want.String() {
		for i := range want.String() {
			if i >= len(got) || got[i] != want.String()[i] {
				t.Fatalf("first difference at vk %#x mods %d: js=%q go=%q", i/16, i%16, got[i:i+1], fmt.Sprint(want.String()[i:i+1]))
			}
		}
		t.Fatalf("length js=%d go=%d", len(got), want.Len())
	}
	// The guard as the page gets it parses.
	q := filepath.Join(t.TempDir(), "page.js")
	if err := os.WriteFile(q, []byte("var window={addEventListener:function(){}};"+guiRepeatGuardJS), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, q).CombinedOutput(); err != nil {
		t.Fatalf("guiRepeatGuardJS: %v %s", err, out)
	}
}
