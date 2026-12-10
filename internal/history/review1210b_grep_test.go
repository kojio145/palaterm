package history

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// Sixth review 2026-12-10 (B-4, B-5): the regular expression's error quoted
// a (?i) the user had not typed, and a hit in a line of megabytes crossed to
// the page whole. Lab values only.

func r10bErr(t *testing.T, req GrepRequest) string {
	t.Helper()
	req.Root = t.TempDir()
	_, err := Grep(context.Background(), req)
	if err == nil {
		t.Fatalf("%q: no error", req.Query)
	}
	return err.Error()
}

func TestReview1210bRegexErrorWithoutAddedFlag(t *testing.T) {
	// Case-insensitive (the default): the (?i) put in front is not shown.
	msg := r10bErr(t, GrepRequest{Query: "(a+", Regex: true})
	if strings.Contains(msg, "(?i)") || !strings.Contains(msg, "`(a+`") {
		t.Fatalf("added flag shown: %s", msg)
	}
	// One the user typed stays, with the added one or without.
	msg = r10bErr(t, GrepRequest{Query: "(?i)(a+", Regex: true})
	if !strings.Contains(msg, "`(?i)(a+`") {
		t.Fatalf("typed flag lost: %s", msg)
	}
	msg = r10bErr(t, GrepRequest{Query: "(?i)(a+", Regex: true, CaseSensitive: true})
	if !strings.Contains(msg, "`(?i)(a+`") {
		t.Fatalf("typed flag lost (case-sensitive): %s", msg)
	}
	// An error that quotes only a part of the expression is as it was.
	msg = r10bErr(t, GrepRequest{Query: "a**", Regex: true})
	if !strings.Contains(msg, "`**`") || strings.Contains(msg, "(?i)") {
		t.Fatalf("partial quote: %s", msg)
	}
}

// r10bLit is what the page lights: the spans cut out of text by character.
func r10bLit(text string, spans [][2]int) []string {
	r := []rune(text)
	var out []string
	for _, sp := range spans {
		out = append(out, string(r[sp[0]:sp[1]]))
	}
	return out
}

func TestReview1210bClipHitShortLinesUntouched(t *testing.T) {
	for _, line := range []string{
		"",
		"Gi1/0/1 lab-port connected",
		strings.Repeat("a", grepHitMax-4) + "port",
		// As many characters as the limit, three times the bytes.
		strings.Repeat("あ", grepHitMax-4) + "port",
	} {
		spans := [][2]int{{utf8.RuneCountInString(line) - 4, utf8.RuneCountInString(line)}}
		if line == "" {
			spans = nil
		}
		text, got := clipHit(line, spans)
		if text != line || !reflect.DeepEqual(got, spans) {
			t.Fatalf("a line of %d characters changed", utf8.RuneCountInString(line))
		}
	}
}

func TestReview1210bClipHitLongLine(t *testing.T) {
	m := newTestMatcher(t, "port")
	check := func(name, line string, wantLit []string, head, tail bool) {
		t.Helper()
		spans := m(line)
		orig := append([][2]int(nil), spans...)
		text, got := clipHit(line, spans)
		if !utf8.ValidString(text) {
			t.Fatalf("%s: cut inside a character", name)
		}
		if n := utf8.RuneCountInString(text); n > grepHitMax+2 {
			t.Fatalf("%s: %d characters returned", name, n)
		}
		if strings.HasPrefix(text, "…") != head || strings.HasSuffix(text, "…") != tail {
			t.Fatalf("%s: ellipsis head %v tail %v: %.20q … %.20q", name, head, tail, text, text[len(text)-20:])
		}
		if lit := r10bLit(text, got); !reflect.DeepEqual(lit, wantLit) {
			t.Fatalf("%s: lit %q, want %q", name, lit, wantLit)
		}
		if !reflect.DeepEqual(spans, orig) {
			t.Fatalf("%s: the caller's spans were changed", name)
		}
	}
	pad := strings.Repeat("x", 3*grepHitMax)
	wide := strings.Repeat("あ", 3*grepHitMax)
	check("match in the middle", pad+"port"+pad, []string{"port"}, true, true)
	check("match at the start", "port"+pad, []string{"port"}, false, true)
	check("match at the end", pad+"port", []string{"port"}, true, false)
	check("wide characters", wide+"port"+wide, []string{"port"}, true, true)
	// A second match inside the part kept is lit, one outside is dropped.
	check("two near, one far", pad+"port 1 PORT 2"+pad+"port", []string{"port", "PORT"}, true, true)
	// A match across the cut is lit up to it.
	check("across the cut", pad+"port"+strings.Repeat("x", grepHitSide-6)+"port"+pad, []string{"port", "po"}, true, true)
	// The text kept is the line's own, around the match.
	text, _ := clipHit(pad+"<port>"+pad, m(pad+"<port>"+pad))
	if !strings.Contains(text, "x<port>x") || utf8.RuneCountInString(text) != grepHitMax+2 {
		t.Fatalf("kept part: %d characters", utf8.RuneCountInString(text))
	}
}

func newTestMatcher(t *testing.T, q string) grepMatcher {
	t.Helper()
	m, err := newGrepMatcher(GrepRequest{Query: q})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Through Grep: the long line's hit is short, its line number and the
// counts are the same, and the short lines of the same file are returned
// byte for byte.
func TestReview1210bGrepLongLine(t *testing.T) {
	root := t.TempDir()
	d := filepath.Join(root, "20260101_090000_lab")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	short1 := "lab-sw1#show int status | include port"
	long := strings.Repeat("0123456789", 300000) + " port " + strings.Repeat("abcdefghij", 1000)
	short2 := "Gi1/0/1  lab-port  connected  10  ポート port"
	if err := os.WriteFile(filepath.Join(d, "lab-sw1.txt"), []byte(short1+"\n"+long+"\n"+short2+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Grep(context.Background(), GrepRequest{Root: root, Query: "port"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Hits != 3 || len(res.Files) != 1 || res.Files[0].Count != 3 || len(res.Files[0].Hits) != 3 {
		t.Fatalf("hits %d files %d", res.Hits, len(res.Files))
	}
	h := res.Files[0].Hits
	if h[0].Line != 1 || h[1].Line != 2 || h[2].Line != 3 {
		t.Fatalf("lines %d %d %d", h[0].Line, h[1].Line, h[2].Line)
	}
	if h[0].Text != short1 || h[2].Text != short2 {
		t.Fatalf("a short line changed: %q / %q", h[0].Text, h[2].Text)
	}
	if lit := r10bLit(h[2].Text, h[2].Spans); !reflect.DeepEqual(lit, []string{"port", "port"}) {
		t.Fatalf("short line lit %q", lit)
	}
	if n := utf8.RuneCountInString(h[1].Text); n != grepHitMax+2 {
		t.Fatalf("long line: %d characters returned", n)
	}
	if lit := r10bLit(h[1].Text, h[1].Spans); !reflect.DeepEqual(lit, []string{"port"}) {
		t.Fatalf("long line lit %q", lit)
	}
}
