package mileage

import (
	"bytes"
	"encoding/csv"
	"strconv"
)

// CSVLine is one trip as the file needs it.
type CSVLine struct {
	Trip  Trip
	Name  string
	Claim Claim
}

// WriteCSV writes the file: RFC 4180, UTF-8, CRLF line ends, a header row,
// then one row per trip. A cell a spreadsheet would read as a formula is
// prefixed with an apostrophe.
func WriteCSV(unit string, lines []CSVLine) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	if err := w.Write([]string{"date", "staff_name", "from", "to", "purpose", unit + "_driven", "less_commute_" + unit,
		"claim_" + unit, "amount", "status"}); err != nil {
		return nil, err
	}
	for _, l := range lines {
		t := l.Trip
		if err := w.Write([]string{t.Date, cell(l.Name), cell(t.From), cell(t.To), cell(t.Purpose), tenths(t.Tenths),
			tenths(l.Claim.Commute), tenths(l.Claim.Claim), money(l.Claim.Amount), t.Status}); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func tenths(n int) string { return strconv.Itoa(n/10) + "." + strconv.Itoa(n%10) }

// money writes thousandths as a decimal with two places (amounts are
// whole cents).
func money(th int) string {
	c := th / 10
	frac := strconv.Itoa(c % 100)
	if len(frac) == 1 {
		frac = "0" + frac
	}
	return strconv.Itoa(c/100) + "." + frac
}

func cell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}
