package stafftime

import "testing"

func TestWriteCSV(t *testing.T) {
	c := cfg(Biweekly)
	p := c.PeriodFor(Date(2026, 11, 22))
	var ps []Punch
	for d := 22; d <= 26; d++ {
		ps = append(ps, punch(at(2026, 11, d, 8, 0), 545)) // 45 h 25 min in week one
	}
	ps = append(ps, punch(at(2026, 11, 30, 9, 0), 20)) // 20 min in week two
	a := c.Build(p, SheetRow{}, ps, nil)
	b := c.Build(p, SheetRow{}, []Punch{punch(at(2026, 12, 1, 9, 0), 61)}, nil)
	none := c.Build(p, SheetRow{}, nil, nil)
	got, rows, err := WriteCSV([]CSVPerson{
		{PayrollRef: "SYNTH-001", Name: "SYNTH Staff, One", Sheet: a},
		{PayrollRef: "SYNTH-002", Name: "=SYNTH(Formula)", Sheet: b},
		{PayrollRef: "SYNTH-003", Name: "SYNTH No Time", Sheet: none},
	})
	if err != nil || rows != 3 {
		t.Fatalf("rows %d err %v", rows, err)
	}
	// Inline, not a golden file: the repo checks text out with LF line ends
	// (.gitattributes), and the export's CRLF is part of what is tested.
	want := "payroll_ref,staff_name,period_start,period_end,week_start,regular_hours,overtime_hours,total_hours\r\n" +
		"SYNTH-001,\"SYNTH Staff, One\",2026-11-22,2026-12-05,2026-11-22,40.00,5.42,45.42\r\n" +
		"SYNTH-001,\"SYNTH Staff, One\",2026-11-22,2026-12-05,2026-11-29,0.33,0.00,0.33\r\n" +
		"SYNTH-002,'=SYNTH(Formula),2026-11-22,2026-12-05,2026-11-29,1.02,0.00,1.02\r\n"
	if string(got) != want {
		t.Fatalf("csv:\n%q\nwant:\n%q", got, want)
	}
}

func TestHoursAndCell(t *testing.T) {
	for min, want := range map[int]string{0: "0.00", 1: "0.02", 20: "0.33", 60: "1.00", 61: "1.02", 2400: "40.00", 325: "5.42"} {
		if got := hours(centiHours(min)); got != want {
			t.Errorf("%d min: %s, want %s", min, got, want)
		}
	}
	for in, want := range map[string]string{"=1": "'=1", "+1": "'+1", "-1": "'-1", "@a": "'@a", "\tx": "'\tx", "ok": "ok", "": ""} {
		if got := cell(in); got != want {
			t.Errorf("cell(%q) = %q", in, got)
		}
	}
}
