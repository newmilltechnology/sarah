package reporting

import (
	"encoding/csv"
	"io"
	"strconv"
)

// writeCSV writes rows as RFC 4180 CSV (CRLF line ends), a header row of
// column keys first. A cell a spreadsheet would read as a formula gets a
// leading apostrophe; a plain number is left as it is.
func writeCSV(w io.Writer, rows Rows) error {
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if err := cw.Write(safeCells(rows.Columns)); err != nil {
		return err
	}
	for _, row := range rows.Values {
		if err := cw.Write(safeCells(row)); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func safeCells(in []string) []string {
	out := make([]string, len(in))
	for i, c := range in {
		out[i] = safeCell(c)
	}
	return out
}

// safeCell guards against formula injection (a cell starting with = + - @,
// tab or carriage return).
func safeCell(c string) string {
	if c == "" {
		return c
	}
	switch c[0] {
	case '=', '+', '-', '@', '\t', '\r':
		if _, err := strconv.ParseFloat(c, 64); err == nil && c[0] != '\t' && c[0] != '\r' {
			return c
		}
		return "'" + c
	}
	return c
}
