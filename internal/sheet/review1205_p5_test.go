package sheet

import (
	"encoding/csv"
	"math/rand"
	"os"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Review 2026-12-05 P-5. A cell that begins with a quote and is not closed
// where it should be (`"core" switch`, from a system that never escapes)
// took the lines below it into itself: devices vanished and one got
// another's password, without a word. The reader is v1.10.11's
// (encoding/csv with LazyQuotes; v10ReadDelimited is that version, kept as
// the reference), plus one look at each record it read over several lines.

const (
	p5PerLine = "引用符の閉じていないセルがあり、行ごとに読みました"
	p5Kept    = "引用符の合わないセルが複数行にまたがっています。内容を確かめてください"
)

func p5Has(b *Book, msg, line string) bool {
	for _, w := range b.Warnings {
		if strings.HasPrefix(w, msg) && (line == "" || strings.Contains(w, "（"+line+" 行目")) {
			return true
		}
	}
	return false
}

// p5N is how many random texts a comparison runs (PALATERM_P5_N for more).
func p5N(def int) int {
	if n, err := strconv.Atoi(os.Getenv("PALATERM_P5_N")); err == nil && n > 0 {
		return n
	}
	return def
}

func p5Text(sep, nl string) string {
	rows := [][]string{
		{"name", "host", "user", "memo", "password"},
		{"lab-sw1", "192.0.2.1", "ops1", `"core" switch`, "pw-one"},
		{"lab-sw2", "192.0.2.2", "ops2", "edge", "pw-two"},
		{"lab-sw3", "192.0.2.3", "ops3", `"quoted"`, "pw-three"},
	}
	var sb strings.Builder
	for _, r := range rows {
		sb.WriteString(strings.Join(r, sep) + nl)
	}
	return sb.String()
}

var p5Want = [][]string{
	{"name", "host", "user", "memo", "password"},
	{"lab-sw1", "192.0.2.1", "ops1", `"core" switch`, "pw-one"},
	{"lab-sw2", "192.0.2.2", "ops2", "edge", "pw-two"},
	{"lab-sw3", "192.0.2.3", "ops3", "quoted", "pw-three"},
}

// The form found in the review: v1.10.11 read lab-sw1's memo on to the
// closing quote of lab-sw3's, so lab-sw1 got lab-sw3's password and lab-sw2
// was gone.
func TestReview1205UnclosedQuoteStaysOnItsLine(t *testing.T) {
	cases := []struct {
		name, format string
		data         []byte
	}{
		{"csv lf", "csv", []byte(p5Text(",", "\n"))},
		{"csv crlf", "csv", []byte(p5Text(",", "\r\n"))},
		{"csv bom", "csv", append([]byte{0xEF, 0xBB, 0xBF}, p5Text(",", "\r\n")...)},
		{"tsv", "tsv", []byte(p5Text("\t", "\r\n"))},
		{"tsv utf16", "tsv", append([]byte{0xFF, 0xFE}, utf16le(p5Text("\t", "\r\n"))...)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := mustRead(t, c.data, c.format)
			checkRows(t, b.Sheets[0], p5Want)
			if !p5Has(b, p5PerLine, "2") || len(b.Warnings) != 1 {
				t.Errorf("warnings = %q", b.Warnings)
			}
		})
	}
	// v1.10.11, for the record: two rows, lab-sw1 with lab-sw3's password.
	old, _ := v10ReadDelimited(p5Text(",", "\n"))
	if rows := old.Sheets[0].Rows; len(rows) != 2 || rows[1][4] != "pw-three" {
		t.Errorf("the reference no longer shows the fault: %q", rows)
	}
}

func TestReview1205UnclosedQuoteShiftJIS(t *testing.T) {
	text := "機器名,IP,ユーザー,備考,パスワード\r\n" +
		"lab-sw1,192.0.2.1,ops1,\"コア\" スイッチ,pw-one\r\n" +
		"lab-sw2,192.0.2.2,ops2,エッジ,pw-two\r\n" +
		"lab-sw3,192.0.2.3,ops3,\"予備\",pw-three\r\n"
	b := mustRead(t, sjis(text), "csv")
	checkRows(t, b.Sheets[0], [][]string{
		{"機器名", "IP", "ユーザー", "備考", "パスワード"},
		{"lab-sw1", "192.0.2.1", "ops1", `"コア" スイッチ`, "pw-one"},
		{"lab-sw2", "192.0.2.2", "ops2", "エッジ", "pw-two"},
		{"lab-sw3", "192.0.2.3", "ops3", "予備", "pw-three"},
	})
	if !p5Has(b, p5PerLine, "2") {
		t.Errorf("warnings = %q", b.Warnings)
	}
}

// Records over several lines whose quotes do not add up: read line by line
// when every line is a row of the list.
func TestReview1205ReadLineByLine(t *testing.T) {
	for _, c := range []struct {
		name, in string
		want     [][]string
		line     string
	}{
		{"the memo in the last column",
			"name,host,memo\nlab-sw1,192.0.2.1,\"core\" switch\nlab-sw2,192.0.2.2,edge\nlab-sw3,192.0.2.3,\"quoted\"\n",
			[][]string{{"name", "host", "memo"}, {"lab-sw1", "192.0.2.1", `core" switch`}, {"lab-sw2", "192.0.2.2", "edge"}, {"lab-sw3", "192.0.2.3", "quoted"}}, "2"},
		{"never closed, no quote below: the rest of the file was one cell",
			"name,memo,password\nlab-sw1,\"core,pw1\nlab-sw2,edge,pw2\n",
			[][]string{{"name", "memo", "password"}, {"lab-sw1", `"core`, "pw1"}, {"lab-sw2", "edge", "pw2"}}, "2"},
		{"never closed, a quoted cell far below",
			"name,memo,password\nlab-sw1,\"core,pw1\nlab-sw2,edge,pw2\n\nlab-sw3,\"spare\",pw3\nlab-sw4,x,pw4\n",
			[][]string{{"name", "memo", "password"}, {"lab-sw1", `"core`, "pw1"}, {"lab-sw2", "edge", "pw2"}, {"lab-sw3", "spare", "pw3"}, {"lab-sw4", "x", "pw4"}}, "2"},
		{"a quoted cell with a delimiter on one of the lines",
			"name,memo,password\nlab-sw1,\"core\" switch,pw1\nlab-sw2,\"a, b\",\"p,w\"\n",
			[][]string{{"name", "memo", "password"}, {"lab-sw1", `"core" switch`, "pw1"}, {"lab-sw2", "a, b", "p,w"}}, "2"},
		{"sep= line counts in the line number",
			"sep=;\nname;memo;password\n\nlab-sw1;\"core\" switch;pw1\nlab-sw2;\"x\";pw2\n",
			[][]string{{"name", "memo", "password"}, {"lab-sw1", `"core" switch`, "pw1"}, {"lab-sw2", "x", "pw2"}}, "4"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := mustRead(t, []byte(c.in), "csv")
			checkRows(t, b.Sheets[0], c.want)
			if !p5Has(b, p5PerLine, c.line) || len(b.Warnings) != 1 {
				t.Errorf("warnings = %q", b.Warnings)
			}
		})
	}
}

// Records over several lines whose quotes do not add up, with a line that
// is no row of the list: a note with line breaks and bare quotes. Read as
// v1.10.11 read them, with the other warning.
func TestReview1205NotesKeptAsRead(t *testing.T) {
	for _, c := range []struct {
		name, in string
		want     [][]string
	}{
		{"bare quotes on the second line",
			"name,memo,host\nlab-sw1,\"line1\nsay \"hi\" there\",192.0.2.1\nlab-sw2,edge,192.0.2.2\n",
			[][]string{{"name", "memo", "host"}, {"lab-sw1", "line1\nsay \"hi\" there", "192.0.2.1"}, {"lab-sw2", "edge", "192.0.2.2"}}},
		{"an inch mark on the first line",
			"name,ip,note\nlab-sw1,192.0.2.1,\"19\" rack\nfloor 2\"\nlab-sw2,192.0.2.2,edge\n",
			[][]string{{"name", "ip", "note"}, {"lab-sw1", "192.0.2.1", "19\" rack\nfloor 2"}, {"lab-sw2", "192.0.2.2", "edge"}}},
		{"bare quotes on the first line",
			"name,ip,note\nlab-sw1,192.0.2.1,\"the \"core\" switch\nfloor 2\"\n",
			[][]string{{"name", "ip", "note"}, {"lab-sw1", "192.0.2.1", "the \"core\" switch\nfloor 2"}}},
		{"the second line begins with a quote",
			"name,ip,note\nlab-sw1,192.0.2.1,\"rack 3\n\"core\" switch\"\n",
			[][]string{{"name", "ip", "note"}, {"lab-sw1", "192.0.2.1", "rack 3\n\"core\" switch"}}},
		{"a delimiter on the second line",
			"name,ip,note\nlab-sw1,192.0.2.1,\"rack 3\nfloor 2,\"core\" switch\"\n",
			[][]string{{"name", "ip", "note"}, {"lab-sw1", "192.0.2.1", "rack 3\nfloor 2,\"core\" switch"}}},
		{"fewer cells than the header",
			"name,ip,note,owner\nlab-sw1,192.0.2.1,\"rack 3\nsay \"hi\" there\"\n",
			[][]string{{"name", "ip", "note", "owner"}, {"lab-sw1", "192.0.2.1", "rack 3\nsay \"hi\" there"}}},
		{"the first record itself: nothing to tell its lines by",
			"name,\"memo\nof \"the\" list\",host\nlab-sw1,edge,192.0.2.1\n",
			[][]string{{"name", "memo\nof \"the\" list", "host"}, {"lab-sw1", "edge", "192.0.2.1"}}},
		{"a single column tells nothing",
			"memo\n\"core\" switch\nedge\n\"quoted\"\n",
			[][]string{{"memo"}, {"core\" switch\nedge\n\"quoted"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := mustRead(t, []byte(c.in), "csv")
			checkRows(t, b.Sheets[0], c.want)
			if !p5Has(b, p5Kept, "") || len(b.Warnings) != 1 {
				t.Errorf("warnings = %q", b.Warnings)
			}
			old, _ := v10ReadDelimited(c.in)
			if !reflect.DeepEqual(old.Sheets, b.Sheets) {
				t.Errorf("not as v1.10.11 read it:\n got %q\nwant %q", b.Sheets[0].Rows, old.Sheets[0].Rows)
			}
		})
	}
}

// What is on one line, and what is properly quoted, reads as it always did
// and without a warning.
func TestReview1205OneLineAndProperCellsUnchanged(t *testing.T) {
	for _, in := range []string{
		"name,memo,password\r\nlab-sw1,\"line one\r\nline two\",\"p\"\"w,1\"\r\n\r\nlab-sw2,\"\",\" pw 2 \"\r\nlab-sw3,\"a\nb\nc\",pw3",
		"name,memo\n\"lab-sw1\",\"the \"core\" switch\"\n\"lab-sw2\",\"edge\"\n",
		"name,memo,role,password\nlab-sw1,\"old\" core,\"edge\",\"pw1\"\nlab-sw2,x,y,pw2\n",
		"name,memo\nlab-sw1,19\" rack\nlab-sw2,edge\n",
		"sep=;\nname;memo\nlab-sw1;\"a\nb\"\n",
	} {
		b, err := readDelimited(in)
		old, _ := v10ReadDelimited(in)
		if err != nil || !reflect.DeepEqual(b, old) {
			t.Errorf("input %q:\n got %+v\nwant %+v", in, b, old)
		}
		if len(b.Warnings) != 0 {
			t.Errorf("input %q: warnings %q", in, b.Warnings)
		}
	}
}

func TestReview1205WarningLines(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("name,memo,password\n")
	for i := 0; i < 6; i++ {
		sb.WriteString("lab-sw,\"core\" switch,pw\nlab-sw,\"x\",pw\n")
	}
	b := mustRead(t, []byte(sb.String()), "csv")
	want := p5PerLine + "（2, 4, 6 行目 ほか 3 行）"
	if len(b.Warnings) != 1 || b.Warnings[0] != want {
		t.Errorf("warnings = %q, want %q", b.Warnings, want)
	}
	if n := len(b.Sheets[0].Rows); n != 13 {
		t.Errorf("rows = %d", n)
	}
}

// lineReader swaps the input under two readers it keeps: each line must
// read as a reader made for it alone reads it.
func TestReview1205LineReaderAsFreshReaders(t *testing.T) {
	rng := rand.New(rand.NewSource(12057))
	lr := newLineReader(',')
	fresh := func(s string, lazy bool) ([]string, error) {
		cr := csv.NewReader(strings.NewReader(s))
		cr.LazyQuotes, cr.FieldsPerRecord = lazy, -1
		return cr.Read()
	}
	for n := 0; n < 200000; n++ {
		s := p5Random(rng, 10)
		for _, lazy := range []bool{true, false} {
			cr := lr.lazy
			if !lazy {
				cr = lr.strict
			}
			got, gerr := lr.read(cr, s)
			want, werr := fresh(s, lazy)
			if (gerr == nil) != (werr == nil) || (gerr == nil && !reflect.DeepEqual(got, want)) {
				t.Fatalf("input %q lazy %v:\n got %q %v\nwant %q %v", s, lazy, got, gerr, want, werr)
			}
		}
	}
}

var p5Pieces = []string{"a", "b c", `"`, `"`, `""`, ",", ",", ",", ",", "\n", "\n", "\n", "\r\n", "\r", " ", `"x"`, `"x,y"`, "\"p\nq\"", `"e""f"`, "\t", "ops", "", `"k":1`, `,"`, `",`, "\"\n", "\n\"", "x,y,z\n", "x,y\n"}

func p5Random(rng *rand.Rand, max int) string {
	var sb strings.Builder
	for k := rng.Intn(max); k >= 0; k-- {
		sb.WriteString(p5Pieces[rng.Intn(len(p5Pieces))])
	}
	return sb.String()
}

// p5StrictOK reports whether text is CSV that needs no LazyQuotes.
func p5StrictOK(text string, format string) bool {
	cr := csv.NewReader(strings.NewReader(text))
	if format == "tsv" {
		cr.Comma = '\t'
	}
	cr.FieldsPerRecord = -1
	_, err := cr.ReadAll()
	return err == nil
}

// Against v1.10.11 on random texts: the cells differ only where records
// were read line by line, which the warning says; the warnings differ only
// by the two new ones; and text that needs no LazyQuotes reads exactly as
// before, with no warning added.
func TestReview1205AgainstV10(t *testing.T) {
	rng := rand.New(rand.NewSource(12055))
	total := p5N(300000)
	differ, kept := 0, 0
	for n := total; n > 0; n-- {
		in := p5Random(rng, 30)
		got, err := readDelimited(in)
		old, _ := v10ReadDelimited(in)
		if err != nil {
			t.Fatalf("input %q: %v", in, err)
		}
		var rest []string
		for _, w := range got.Warnings {
			if !strings.HasPrefix(w, p5PerLine) && !strings.HasPrefix(w, p5Kept) {
				rest = append(rest, w)
			}
		}
		if got.Format != old.Format || !reflect.DeepEqual(rest, append([]string(nil), old.Warnings...)) {
			t.Fatalf("input %q:\n got %s %q\nwant %s %q", in, got.Format, got.Warnings, old.Format, old.Warnings)
		}
		same := reflect.DeepEqual(got.Sheets, old.Sheets)
		if same == p5Has(got, p5PerLine, "") {
			t.Fatalf("input %q: same cells %v, warnings %q\n got %q\nwant %q", in, same, got.Warnings, got.Sheets[0].Rows, old.Sheets[0].Rows)
		}
		if !same {
			differ++
		}
		if p5Has(got, p5Kept, "") {
			kept++
		}
		if !strings.HasPrefix(strings.ToLower(in), "sep=") && p5StrictOK(in, got.Format) && (!same || len(got.Warnings) != len(old.Warnings)) {
			t.Fatalf("input %q is proper CSV:\n got %q %q\nwant %q %q", in, got.Sheets[0].Rows, got.Warnings, old.Sheets[0].Rows, old.Warnings)
		}
	}
	if differ == 0 || kept == 0 {
		t.Fatalf("read line by line %d, kept as read %d: the generator no longer makes the cases", differ, kept)
	}
	t.Logf("%d texts: %d read line by line (differ from v1.10.11), %d kept as read with the warning", total, differ, kept)
}

// p5List writes a list as a system that never escapes writes it: rows of
// cols cells, the first a name of its own, the others mostly plain, some
// with quotes that do not add up and some notes with line breaks. truth is
// what each row says, quotes aside.
func p5List(rng *rand.Rand) (text string, truth [][]string) {
	cols := 3 + rng.Intn(4)
	rows := 3 + rng.Intn(8)
	var sb strings.Builder
	head := make([]string, cols)
	for c := range head {
		head[c] = "h" + strconv.Itoa(c)
	}
	sb.WriteString(strings.Join(head, ",") + "\n")
	for i := 0; i < rows; i++ {
		row := []string{"dev" + strconv.Itoa(i)}
		for c := 1; c < cols; c++ {
			v := "v" + strconv.Itoa(i) + "x" + strconv.Itoa(c)
			if rng.Intn(100) < 12 {
				switch rng.Intn(12) {
				case 0:
					v = `"` + v + `" switch` // closed too early
				case 1:
					v = `"` + v // never closed
				case 2:
					v = v + `"` // a quote at the end
				case 3:
					v = "19\" " + v // a bare quote inside
				case 4:
					v = `"` + v + `"`
				case 5:
					v = `"` + v + `, more"`
				case 6:
					v = "\"" + v + "\nline two\"" // a proper cell with a line break
				case 7:
					v = "\"" + v + "\nsay \"hi\" there\""
				case 8:
					v = "\"19\" rack " + v + "\nfloor 2\""
				case 9:
					v = "\"" + v + "\n\"core\" switch\""
				case 10:
					v = "\"" + v + "\nfloor 2, \"core\" switch\nrow 3\""
				case 11:
					v = "\"the \"" + v + "\" one\""
				}
			}
			row = append(row, v)
		}
		sb.WriteString(strings.Join(row, ",") + "\n")
		for c := range row {
			row[c] = strings.ReplaceAll(row[c], `"`, "")
		}
		truth = append(truth, row)
	}
	return sb.String(), truth
}

// p5Right reports, for each row of truth, whether the sheet has it: a row
// with those cells, quotes aside.
func p5Right(s Sheet, truth [][]string) []bool {
	have := map[string]bool{}
	for _, r := range s.Rows {
		have[strings.ReplaceAll(strings.Join(r, "\x00"), `"`, "")] = true
	}
	out := make([]bool, len(truth))
	for i, r := range truth {
		out[i] = have[strings.Join(r, "\x00")]
	}
	return out
}

// On lists with broken quotes and notes: a device v1.10.11 read right is
// read right still, except in a file whose records were read line by line —
// the warning is there then (a note whose every line happens to be a row's
// worth of cells). The log says how many devices v1.10.11 got wrong are
// right now.
func TestReview1205ListsWithBrokenQuotes(t *testing.T) {
	rng := rand.New(rand.NewSource(12056))
	total := p5N(200000)
	var devices, oldWrong, fixed, stillWrong, broke, brokeFiles int
	example := ""
	for n := total; n > 0; n-- {
		in, truth := p5List(rng)
		got, _ := readDelimited(in)
		old, _ := v10ReadDelimited(in)
		rn, ro := p5Right(got.Sheets[0], truth), p5Right(old.Sheets[0], truth)
		lost := false
		for i := range truth {
			devices++
			switch {
			case !ro[i] && rn[i]:
				oldWrong++
				fixed++
			case !ro[i]:
				oldWrong++
				stillWrong++
			case !rn[i]:
				broke++
				lost = true
				if !p5Has(got, p5PerLine, "") {
					t.Fatalf("input %q: row %d was right in v1.10.11 and is wrong, with no warning\n got %q\nwant %q", in, i, got.Sheets[0].Rows, old.Sheets[0].Rows)
				}
			}
		}
		if lost {
			brokeFiles++
			if example == "" {
				example = in
			}
		}
	}
	if fixed == 0 {
		t.Fatal("nothing fixed: the generator no longer makes the case")
	}
	t.Logf("%d lists, %d devices: v1.10.11 wrong for %d, of which right now %d (%.1f%%), still wrong %d; right in v1.10.11 and wrong now %d devices in %d lists (all with the warning)",
		total, devices, oldWrong, fixed, 100*float64(fixed)/float64(oldWrong), stillWrong, broke, brokeFiles)
	if example != "" {
		t.Logf("for example: %q", example)
	}
}

func p5Alloc(f func()) uint64 {
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	f()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

// The time is proportional to the size of the text, and the memory a small
// multiple of what v1.10.11 took: the inputs the reviews found slow in the
// readers written by hand, each within two seconds (they take tens of
// milliseconds; the 30 MB one a few hundred).
func TestReview1205TimeAndMemory(t *testing.T) {
	rep := strings.Repeat
	for _, c := range []struct {
		name, in string
	}{
		{`"""a lines x 20000, then "z"`, rep("\"\"\"a\n", 20000) + "\"z\"\n"},
		{`"""a / b "c lines x 32000, then x,"",y`, rep("\"\"\"a\nb \"c\n", 32000) + "x,\"\",y\n"},
		{`h,h,h then ","x" y," x 20000`, "h,h,h\n" + rep("\",\"x\" y,\"\n", 20000)},
		{`h,h then """"a  ,""","  x 7000`, "h,h\n" + rep("\"\"\"\"a  ,\"\"\",\"\n", 7000)},
		{"200,000 lines ending in CR only", rep("lab-sw1,192.0.2.1,ops\r", 200000)},
		{`300,000 cells "k":1 on one line`, rep(`"k":1,`, 300000)},
		{"200,000 plain cells on one line", rep("abc,", 200000)},
		{"4 MB on one line beginning with a quote never closed", `"` + rep("abcdefg,", 500000)},
		{"30 MB of rows after a cell never closed (read line by line)", "name,memo,password\n" + rep("lab-sw1,\"core switch,pw\n", 1300000)},
		{"30 MB of lines after a cell never closed (kept as read)", "name,memo,password\nlab-sw1,\"core switch,pw\n" + rep("floor 2 of the lab building\n", 1100000)},
		{"notes with line breaks and bare quotes x 100000", "a,b,c\n" + rep("lab-sw1,\"m\nsay \"hi\" there\",x\n", 100000)},
		{"proper cells with line breaks x 200000", "a,b,c\n" + rep("lab-sw1,\"m\nline two\",x\n", 200000)},
	} {
		t.Run(c.name, func(t *testing.T) {
			var oldAlloc, newAlloc uint64
			oldAlloc = p5Alloc(func() { v10ReadDelimited(c.in) })
			start := time.Now()
			newAlloc = p5Alloc(func() { readDelimited(c.in) })
			d := time.Since(start)
			t.Logf("%d bytes: %v, allocated %d MB (v1.10.11: %d MB)", len(c.in), d, newAlloc>>20, oldAlloc>>20)
			if d > 2*time.Second {
				t.Errorf("took %v", d)
			}
			if newAlloc > 4*oldAlloc+(8<<20) {
				t.Errorf("allocated %d MB, v1.10.11 %d MB", newAlloc>>20, oldAlloc>>20)
			}
		})
	}
}

// No short pattern, repeated, makes the reader slower than v1.10.11 by more
// than a constant: twice the text never takes four times as long. (Timings
// under 50 ms are not judged: they are noise.)
func TestReview1205NoQuadraticPattern(t *testing.T) {
	rng := rand.New(rand.NewSource(12058))
	run := func(in string) time.Duration {
		start := time.Now()
		readDelimited(in)
		return time.Since(start)
	}
	for n := p5N(300000) / 1000; n > 0; n-- {
		pat := p5Random(rng, 6)
		if pat == "" {
			continue
		}
		head := ""
		if rng.Intn(2) == 0 {
			head = "h,h,h\n"
		}
		reps := 400000 / len(pat)
		one, two := run(head+strings.Repeat(pat, reps)), run(head+strings.Repeat(pat, 2*reps))
		if two > 50*time.Millisecond && two > 3*one+20*time.Millisecond {
			// Once more: a pause of the machine is not the reader.
			one, two = run(head+strings.Repeat(pat, reps)), run(head+strings.Repeat(pat, 2*reps))
			if two > 50*time.Millisecond && two > 3*one+20*time.Millisecond {
				t.Errorf("pattern %q (header %q): %v for %d repeats, %v for twice as many", pat, head, one, reps, two)
			}
		}
	}
}
