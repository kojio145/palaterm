package runner

import (
	"testing"

	"github.com/kojio145/palaterm/internal/model"
)

// A short secret that is part of a longer one must not leave the longer
// one's tail behind (Password "lab1", enable "lab1-enable").
func TestRedactSecretsLongestFirst(t *testing.T) {
	dev := &model.Device{Name: "sw1", Host: "192.0.2.10", Password: "lab1", EnablePassword: "lab1-enable"}
	got := RedactSecrets("pw lab1 en lab1-enable end", dev)
	if got != "pw **** en **** end" {
		t.Fatalf("got %q", got)
	}
}
