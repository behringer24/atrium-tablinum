package collections

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

const maxHeaderColumns = 500

// csvReader reads a CSV export as people make them: UTF-8 with or without byte order mark, or
// Windows-1252 (older Excel versions); separated by semicolons, commas or tabs, whichever the header
// line uses most; quotes as loose as Excel writes them.
func csvReader(r io.Reader) (*csv.Reader, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	head, err := br.Peek(64 << 10)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return nil, err
	}
	var src io.Reader = br
	if bytes.HasPrefix(head, []byte("\xEF\xBB\xBF")) {
		_, _ = br.Discard(3)
		head = head[3:]
	} else if !validUTF8Prefix(head) {
		src = charmap.Windows1252.NewDecoder().Reader(br)
	}
	cr := csv.NewReader(src)
	cr.Comma = detectDelimiter(head)
	cr.LazyQuotes = true
	cr.FieldsPerRecord = -1
	return cr, nil
}

// validUTF8Prefix tells whether a buffer is UTF-8, allowing a sequence cut at its end.
func validUTF8Prefix(b []byte) bool {
	for i := 0; i < 3 && len(b) > 0 && !utf8.Valid(b); i++ {
		b = b[:len(b)-1]
	}
	return utf8.Valid(b)
}

// detectDelimiter counts the candidates outside quotes in the first line.
func detectDelimiter(head []byte) rune {
	counts := map[rune]int{}
	inQuote := false
	for _, r := range string(head) {
		if r == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && (r == '\n' || r == '\r') {
			break
		}
		if !inQuote && (r == ';' || r == ',' || r == '\t') {
			counts[r]++
		}
	}
	best, n := ',', 0
	for _, r := range []rune{';', '\t', ','} {
		if counts[r] > n {
			best, n = r, counts[r]
		}
	}
	return best
}

// readHeader reads and cleans the header line: names trimmed, empty ones named, doubles numbered.
func readHeader(cr *csv.Reader) ([]string, error) {
	rec, err := cr.Read()
	if errors.Is(err, io.EOF) {
		return nil, invalid("the CSV is empty")
	}
	if err != nil {
		return nil, invalid("the CSV cannot be read: %v", err)
	}
	if len(rec) > maxHeaderColumns {
		return nil, invalid("the CSV has more than %d columns", maxHeaderColumns)
	}
	seen := map[string]int{}
	out := make([]string, len(rec))
	for i, h := range rec {
		h = strings.TrimSpace(h)
		if h == "" {
			h = "column_" + itoa(i+1)
		}
		if utf8.RuneCountInString(h) > 200 {
			h = string([]rune(h)[:200])
		}
		seen[h]++
		if seen[h] > 1 {
			h = h + "_" + itoa(seen[h])
		}
		out[i] = h
	}
	return out, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// rowEmpty tells whether all cells of a row are empty (Excel writes such rows at the end).
func rowEmpty(rec []string) bool {
	for _, c := range rec {
		if strings.TrimSpace(c) != "" {
			return false
		}
	}
	return true
}
