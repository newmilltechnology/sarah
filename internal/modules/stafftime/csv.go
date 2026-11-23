package stafftime

import (
	"bytes"
	"encoding/csv"
	"strconv"
)

// CSVHeader is the export file's first row.
var CSVHeader = []string{"payroll_ref", "staff_name", "period_start", "period_end", "week_start",
	"regular_hours", "overtime_hours", "total_hours"}

// CSVPerson is one approved timesheet as the export file needs it.
type CSVPerson struct {
	PayrollRef string
	Name       string
	Sheet      Timesheet
}

// WriteCSV writes the export file: RFC 4180, UTF-8, CRLF line ends, a
// header row, then one row per person per workweek with any time, in the
// order given. A cell that a spreadsheet would read as a formula is
// prefixed with an apostrophe.
func WriteCSV(people []CSVPerson) ([]byte, int, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	if err := w.Write(CSVHeader); err != nil {
		return nil, 0, err
	}
	rows := 0
	for _, p := range people {
		for _, wk := range p.Sheet.Weeks {
			if wk.Regular == 0 && wk.Overtime == 0 {
				continue
			}
			reg, ot := centiHours(wk.Regular), centiHours(wk.Overtime)
			rec := []string{cell(p.PayrollRef), cell(p.Name), p.Sheet.PeriodStart, p.Sheet.PeriodEnd, wk.Start,
				hours(reg), hours(ot), hours(reg + ot)}
			if err := w.Write(rec); err != nil {
				return nil, 0, err
			}
			rows++
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), rows, nil
}

// centiHours is minutes as hundredths of an hour, rounded half up. The
// total is the sum of the rounded parts, so a row always adds up.
func centiHours(min int) int { return (min*100 + 30) / 60 }

func hours(c int) string {
	frac := strconv.Itoa(c % 100)
	if len(frac) == 1 {
		frac = "0" + frac
	}
	return strconv.Itoa(c/100) + "." + frac
}

// cell guards a free-text value against formula injection.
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
