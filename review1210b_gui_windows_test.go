//go:build windows

package main

import (
	"os"
	"strings"
	"testing"
)

// Sixth review 2026-12-10 (B-3): setClipboardText says whether the text was
// copied, so the window's title does not claim a copy that did not happen.
// Only the refusal is tried here (a text Windows cannot take, refused before
// the clipboard is opened): a test must not replace what the person running
// it has copied.
func TestReview1210bClipboardRefusalReported(t *testing.T) {
	if setClipboardText(0, "lab\x00user") {
		t.Fatal("a text with a NUL was reported as copied")
	}
}

// Diff review 2026-12-10: //go:uintptrescapes works only on the line right
// above the func (a blank line or another comment in between turns it off
// without a word), and nothing else would show it gone.
func TestReview1210bComCallKeepsItsDirective(t *testing.T) {
	src, err := os.ReadFile("gui_window_windows.go")
	if err != nil {
		t.Skip(err)
	}
	if !strings.Contains(strings.ReplaceAll(string(src), "\r\n", "\n"), "//go:uintptrescapes\nfunc comCall(") {
		t.Error("comCall has lost //go:uintptrescapes right above it")
	}
}
