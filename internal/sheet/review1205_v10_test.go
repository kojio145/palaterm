package sheet

import (
	"encoding/csv"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// v10ReadDelimited is readDelimited as v1.10.11 shipped it, word for word:
// the reference the reader is compared with (review1205_p5_test.go).
// v10ReadDelimited parses CSV or TSV. The delimiter is whichever of tab and
// comma dominates the first lines; Excel's "sep=;" first line is honoured.
func v10ReadDelimited(text string) (*Book, error) {
	comma := ','
	first, rest, _ := strings.Cut(text, "\n")
	first = strings.TrimRight(first, "\r")
	// Excel writes one ASCII character after "sep=": counted in bytes, so a
	// full-width "；" is not taken as the delimiter.
	if strings.HasPrefix(strings.ToLower(first), "sep=") && len(first) == 5 {
		r, _ := utf8.DecodeRuneInString(first[4:])
		if r != '"' && r != '\r' && r != '\n' && r != utf8.RuneError {
			comma, text = r, rest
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
	row := 0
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
		for c, v := range rec {
			sb.set(row, c, v)
		}
		if len(rec) > maxGridCols {
			sb.clipped = true
		}
		row++
	}
	if row >= maxGridRows {
		sb.clipped = true
	}
	sb.finish(b)
	return b, nil
}
