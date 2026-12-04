package sheet

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/unicode"
)

// Text formats: HTML, SpreadsheetML 2003 and delimited text. Business
// systems often save these with an .xls extension, so they are told apart
// by their first bytes.

func decodeWith(d *encoding.Decoder, b []byte) string {
	out, err := d.Bytes(b)
	if err != nil {
		return toValidUTF8(b)
	}
	return string(out)
}

func decodeShiftJIS(b []byte) string {
	return decodeWith(japanese.ShiftJIS.NewDecoder(), b)
}

func toValidUTF8(b []byte) string {
	return strings.ToValidUTF8(string(b), string(utf8.RuneError))
}

func decodeUTF16(b []byte, bigEndian bool) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		if bigEndian {
			u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
		} else {
			u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
		}
	}
	return string(utf16.Decode(u))
}

// looksUTF16LE catches BOM-less UTF-16LE text (ASCII-heavy content leaves a
// zero in every odd byte).
func looksUTF16LE(b []byte) bool {
	n := min(len(b), 512) &^ 1
	if n < 4 {
		return false
	}
	zeros := 0
	for i := 1; i < n; i += 2 {
		if b[i] == 0 && b[i-1] != 0 {
			zeros++
		}
	}
	return zeros*10 >= (n/2)*7
}

var (
	reHTMLCharset = regexp.MustCompile(`(?i)<meta[^>]*charset\s*=\s*["']?\s*([A-Za-z0-9_.:\-]+)`)
	reXMLEncoding = regexp.MustCompile(`(?i)<\?xml[^>]*encoding\s*=\s*["']([A-Za-z0-9_.:\-]+)`)
)

const sniffLen = 64 << 10

// sniffMarkup returns "xml2003", "html" or "" (delimited text) from the
// start of the (ASCII-compatible) text. HTML is told by how the text
// begins: a tag ("<html", a doctype, or a bare "<table" fragment as a
// system writes "list.xls"); a CSV with an HTML snippet in a 備考 column
// still is a CSV.
func sniffMarkup(head string) string {
	if len(head) > sniffLen {
		head = head[:sniffLen]
	}
	h := strings.ToLower(strings.TrimLeft(head, " \t\r\n\x00"+string(rune(0xFEFF))))
	if strings.HasPrefix(h, "<") && strings.Contains(h, "urn:schemas-microsoft-com:office:spreadsheet") &&
		(strings.HasPrefix(h, "<?xml") || strings.Contains(h, "workbook")) && !strings.HasPrefix(h, "<html") {
		return "xml2003"
	}
	if strings.HasPrefix(h, "<html") || strings.HasPrefix(h, "<!doctype html") ||
		(strings.HasPrefix(h, "<") && strings.Contains(h, "<table")) {
		return "html"
	}
	return ""
}

func readText(data []byte) (*Book, error) {
	var text, kind string
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		text = decodeUTF16(data[2:], false)
		kind = sniffMarkup(text)
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		text = decodeUTF16(data[2:], true)
		kind = sniffMarkup(text)
	case looksUTF16LE(data):
		text = decodeUTF16(data, false)
		kind = sniffMarkup(text)
	default:
		raw := bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
		head := raw[:min(len(raw), sniffLen)]
		kind = sniffMarkup(string(head))
		if kind == "" && bytes.IndexByte(head, 0) >= 0 {
			return nil, errFormat // binary: not text whatever the extension says
		}
		text = decodeBytes(raw, kind, len(raw) < len(data))
	}
	switch kind {
	case "xml2003":
		return readXML2003(text)
	case "html":
		return readHTML(text)
	}
	return readDelimited(text)
}

// decodeBytes picks the text encoding: UTF-8 when valid (or BOM-marked),
// else the charset the markup declares, else Shift_JIS — what Japanese
// Excel and most Japanese business systems write.
func decodeBytes(raw []byte, kind string, hadBOM bool) string {
	if hadBOM || utf8.Valid(raw) {
		return toValidUTF8(raw)
	}
	head := raw[:min(len(raw), 4096)]
	var m [][]byte
	switch kind {
	case "html":
		m = reHTMLCharset.FindSubmatch(head)
	case "xml2003":
		m = reXMLEncoding.FindSubmatch(head)
	}
	if m != nil {
		if enc, err := htmlindex.Get(string(m[1])); err == nil && enc != unicode.UTF8 {
			return decodeWith(enc.NewDecoder(), raw)
		}
	}
	return decodeShiftJIS(raw)
}

// readDelimited parses CSV or TSV. The delimiter is whichever of tab and
// comma dominates the first lines; Excel's "sep=;" first line is honoured.
func readDelimited(text string) (*Book, error) {
	comma, line := ',', 1 // line: the file line the next record begins on
	first, rest, _ := strings.Cut(text, "\n")
	first = strings.TrimRight(first, "\r")
	// Excel writes one ASCII character after "sep=": counted in bytes, so a
	// full-width "；" is not taken as the delimiter.
	if strings.HasPrefix(strings.ToLower(first), "sep=") && len(first) == 5 {
		r, _ := utf8.DecodeRuneInString(first[4:])
		if r != '"' && r != '\r' && r != '\n' && r != utf8.RuneError {
			comma, text, line = r, rest, 2
		}
	} else if guessTab(text) {
		comma = '\t'
	}
	format := "csv"
	if comma == '\t' {
		format = "tsv"
	}
	b := newBook(format)
	sb := &sheetBuilder{name: strings.ToUpper(format), book: b}

	cr := csv.NewReader(strings.NewReader(text))
	cr.Comma = comma
	cr.LazyQuotes = true
	cr.FieldsPerRecord = -1
	put := func(row int, rec []string) {
		for c, v := range rec {
			sb.set(row, c, v)
		}
		if len(rec) > maxGridCols {
			sb.clipped = true
		}
	}
	// The record over several lines whose quotes do not add up (see
	// lineReader): the file lines of those read line by line, and of those
	// left as read.
	lr := newLineReader(comma)
	var perLine, kept []int
	row, want, seen := 0, 0, false
	for row < maxGridRows {
		off := cr.InputOffset()
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			var pe *csv.ParseError
			if !errors.As(err, &pe) {
				break
			}
			b.warn("区切り文字の解析に失敗した行以降は、引用符を無視して単純に分割しました")
			row = splitLines(sb, text[min(int(off), len(text)):], comma, row)
			break
		}
		end := min(int(cr.InputOffset()), len(text))
		src := text[min(int(off), end):end]
		blank, body := recordBody(src)
		var lines [][]string
		if strings.IndexByte(body, '\n') >= 0 && !lr.wellFormed(body) {
			// want is 0 for the first record: nothing to tell its lines by.
			if lines = lr.lines(body, want); lines != nil {
				perLine = append(perLine, line+blank)
			} else {
				kept = append(kept, line+blank)
			}
		}
		line += strings.Count(src, "\n")
		if !seen {
			seen, want = true, len(rec)
		}
		if lines == nil {
			put(row, rec)
			row++
			continue
		}
		for _, l := range lines {
			if row >= maxGridRows {
				break
			}
			put(row, l)
			row++
		}
	}
	if len(perLine) > 0 {
		b.warn("引用符の閉じていないセルがあり、行ごとに読みました（%s）", fileLines(perLine))
	}
	if len(kept) > 0 {
		b.warn("引用符の合わないセルが複数行にまたがっています。内容を確かめてください（%s）", fileLines(kept))
	}
	if row >= maxGridRows {
		sb.clipped = true
	}
	sb.finish(b)
	return b, nil
}

// recordBody is the text of one record as encoding/csv consumed it, without
// the empty lines skipped before it (blank, their number) and without its
// own line end.
func recordBody(src string) (blank int, body string) {
	for {
		if strings.HasPrefix(src, "\n") {
			src = src[1:]
		} else if strings.HasPrefix(src, "\r\n") {
			src = src[2:]
		} else {
			break
		}
		blank++
	}
	return blank, strings.TrimSuffix(strings.TrimSuffix(src, "\n"), "\r")
}

// fileLines words the file lines of a warning: "3 行目", "3, 8 行目",
// "3, 8, 9 行目 ほか 4 行".
func fileLines(lines []int) string {
	const show = 3
	var sb strings.Builder
	for i, n := range lines[:min(len(lines), show)] {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(strconv.Itoa(n))
	}
	sb.WriteString(" 行目")
	if len(lines) > show {
		sb.WriteString(" ほか " + strconv.Itoa(len(lines)-show) + " 行")
	}
	return sb.String()
}

// lineReader looks again at a record that encoding/csv, with LazyQuotes,
// read over several lines of the file. LazyQuotes is what reads the files
// of systems that never escape a quote, and it is kept for every record;
// but a cell that begins with a quote and is not closed where it should be
// (`"core" switch`) is then read on to the next quote followed by a
// delimiter, lines below included: the devices on those lines are gone and
// one takes another's password. So, for such a record only:
//
//   - read strictly it is one record: a proper cell with line breaks, kept
//     as it is (wellFormed);
//   - else, when every line of it is a row of the list by itself — as many
//     cells as the first record, read lazily or, failing that, split on the
//     delimiter with the quotes left as text — the lines are the rows
//     (lines);
//   - else it is left as LazyQuotes read it: a note with line breaks and
//     bare quotes, most likely.
//
// The record's text is gone over once for each, by two readers kept for
// the whole file (their input is swapped under them: encoding/csv keeps
// nothing from one record to the next, and a bufio.Reader of the default
// size is taken as its buffer as it is), so a list of many such records
// allocates little more than its cells.
type lineReader struct {
	sep          string
	sr           strings.Reader
	br           *bufio.Reader
	strict, lazy *csv.Reader
}

func newLineReader(comma rune) *lineReader {
	lr := &lineReader{sep: string(comma)}
	lr.br = bufio.NewReader(&lr.sr)
	lr.strict, lr.lazy = csv.NewReader(lr.br), csv.NewReader(lr.br)
	for _, cr := range []*csv.Reader{lr.strict, lr.lazy} {
		cr.Comma = comma
		cr.FieldsPerRecord = -1
	}
	lr.lazy.LazyQuotes = true
	lr.strict.ReuseRecord = true
	return lr
}

// read reads the first record of s with cr.
func (lr *lineReader) read(cr *csv.Reader, s string) ([]string, error) {
	lr.sr.Reset(s)
	lr.br.Reset(&lr.sr)
	return cr.Read()
}

// wellFormed reports whether body, a record's text, reads without
// LazyQuotes.
func (lr *lineReader) wellFormed(body string) bool {
	_, err := lr.read(lr.strict, body)
	return err == nil
}

// lines reads each line of body as a record of its own; nil unless every
// one of them has want cells (and want is more than one: a single column
// tells nothing).
func (lr *lineReader) lines(body string, want int) [][]string {
	if want < 2 {
		return nil
	}
	var out [][]string
	for len(body) > 0 {
		line, rest, _ := strings.Cut(body, "\n")
		body = rest
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		var rec []string
		if strings.IndexByte(line, '"') >= 0 {
			if r, err := lr.read(lr.lazy, line); err == nil && len(r) == want {
				rec = r
			}
		}
		if rec == nil {
			// No quote in it, or the quotes do not give a row: the
			// delimiters alone, the quotes left as text.
			if strings.Count(line, lr.sep)+1 != want {
				return nil
			}
			rec = strings.Split(line, lr.sep)
		}
		out = append(out, rec)
	}
	return out
}

func guessTab(text string) bool {
	tabs, commas, lines := 0, 0, 0
	for line := range strings.SplitSeq(text[:min(len(text), sniffLen)], "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		tabs += strings.Count(line, "\t")
		commas += strings.Count(line, ",")
		if lines++; lines >= 10 {
			break
		}
	}
	return tabs > 0 && tabs >= commas
}

// splitLines is the fallback for text encoding/csv cannot parse: one record
// per line, fields split on the delimiter, surrounding quotes removed.
func splitLines(sb *sheetBuilder, text string, comma rune, row int) int {
	for line := range strings.SplitSeq(text, "\n") {
		if row >= maxGridRows {
			sb.clipped = true
			break
		}
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		for c, f := range strings.Split(line, string(comma)) {
			if len(f) >= 2 && f[0] == '"' && f[len(f)-1] == '"' {
				f = strings.ReplaceAll(f[1:len(f)-1], `""`, `"`)
			}
			sb.set(row, c, f)
		}
		row++
	}
	return row
}
