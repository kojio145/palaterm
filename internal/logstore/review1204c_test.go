package logstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Second final review 2026-12-04, B: a short secret inside a longer one
// must not leave the longer one's tail in clear. Lab values only.
func TestReview1204cMaskLongestFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.log")
	s := NewStream(path, []string{"lab1", "lab1-enable"})
	s.Write([]byte("enable secret lab1-enable\r\npassword lab1\r\n"))
	if _, err := s.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	if strings.Contains(got, "enable\r\n") && strings.Contains(got, "****-enable") || strings.Contains(got, "lab1") {
		t.Fatalf("not masked whole: %q", got)
	}
	if got != "enable secret ****\r\npassword ****\r\n" {
		t.Fatalf("got %q", got)
	}
}
