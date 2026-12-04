package main

import (
	"reflect"
	"testing"

	"github.com/kojio145/palaterm/internal/model"
)

// The run tab's recent groups stay in memory across page reloads, are not
// given out while locked, and are capped and de-duplicated.
func TestReview1204RunRecent(t *testing.T) {
	a := &App{}
	a.SetRunRecent([]string{"lab"}) // locked: ignored
	if got := a.GetRunRecent(); len(got) != 0 {
		t.Fatalf("locked: %v", got)
	}
	a.inv = &model.Inventory{}
	a.SetRunRecent([]string{"lab", "", "lab_copy", "lab", "g3", "g4", "g5", "g6"})
	want := []string{"lab", "lab_copy", "g3", "g4", "g5"}
	if got := a.GetRunRecent(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	a.inv = nil
	if got := a.GetRunRecent(); len(got) != 0 {
		t.Fatalf("locked again: %v", got)
	}
}
