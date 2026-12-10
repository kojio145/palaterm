package history

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Final review 2026-12-10 (B, ③): a search the time limit stopped counted
// the files it never read as searched, and listed them as "no hit" with an
// empty name. Lab values only.

// r10ctx reports itself done after its first `left` calls to Err.
type r10ctx struct {
	context.Context
	left int64
}

func (c *r10ctx) Err() error {
	if atomic.AddInt64(&c.left, -1) < 0 {
		return context.DeadlineExceeded
	}
	return nil
}

func r10root(t *testing.T, n int, text string) string {
	t.Helper()
	root := t.TempDir()
	d := filepath.Join(root, "20260101_090000_lab")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(d, fmt.Sprintf("lab-sw%02d.txt", i)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestReview1210GrepStoppedBeforeStart(t *testing.T) {
	root := r10root(t, 12, "lab-sw1#show clock\r\n10:00:00 UTC\r\nlab-sw1#")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Grep(ctx, GrepRequest{Root: root, Query: "not-there"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Searched != 0 || len(res.NoHit) != 0 || !res.Truncated {
		t.Fatalf("searched %d no-hit %v truncated %v", res.Searched, res.NoHit, res.Truncated)
	}
}

// Wherever the limit falls: every file listed as "no hit" was read and has
// a name, the counts add up, and a file with a hit is never "no hit".
func TestReview1210GrepStoppedPartway(t *testing.T) {
	hit := r10root(t, 12, "lab-sw1#show clock\r\n10:00:00 UTC\r\nlab-sw1#")
	for left := int64(0); left < 30; left++ {
		res, err := Grep(&r10ctx{Context: context.Background(), left: left}, GrepRequest{Root: hit, Query: "10:00"})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.NoHit) != 0 || res.Searched != len(res.Files) || res.Hits != res.Searched {
			t.Fatalf("left %d: searched %d files %d hits %d no-hit %q", left, res.Searched, len(res.Files), res.Hits, res.NoHit)
		}
		res, err = Grep(&r10ctx{Context: context.Background(), left: left}, GrepRequest{Root: hit, Query: "not-there"})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.NoHit) != res.Searched || len(res.Files) != 0 {
			t.Fatalf("left %d: searched %d no-hit %q", left, res.Searched, res.NoHit)
		}
		for _, r := range res.NoHit {
			if !strings.HasPrefix(filepath.Base(r), "lab-sw") {
				t.Fatalf("left %d: no-hit name %q", left, r)
			}
		}
	}
	// Not stopped: as before.
	res, err := Grep(context.Background(), GrepRequest{Root: hit, Query: "not-there"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Searched != 12 || len(res.NoHit) != 12 || res.Truncated {
		t.Fatalf("searched %d no-hit %d truncated %v", res.Searched, len(res.NoHit), res.Truncated)
	}
}
