package stafftime

import (
	"sort"
	"time"
)

// Day is one calendar day of a timesheet.
type Day struct {
	Date      string  `json:"date"`
	Punches   []Punch `json:"punches"`
	Worked    int     `json:"worked_minutes"`
	Scheduled *int    `json:"scheduled_minutes"` // nil when the build has no scheduling
}

// Week is the part of one workweek that falls in the period. Overtime
// counts the whole workweek, so a week that starts in the period before
// takes its earlier days into account.
type Week struct {
	Start    string `json:"week_start"`
	Regular  int    `json:"regular_minutes"`
	Overtime int    `json:"overtime_minutes"`
}

// Timesheet is one person's time for one pay period.
type Timesheet struct {
	UserID      string     `json:"user_id"`
	PeriodStart string     `json:"period_start"`
	PeriodEnd   string     `json:"period_end"`
	Status      Status     `json:"status"`
	SubmittedAt *time.Time `json:"submitted_at"`
	ApprovedBy  string     `json:"approved_by,omitempty"`
	ApprovedAt  *time.Time `json:"approved_at"`
	Days        []Day      `json:"days"`
	Weeks       []Week     `json:"weeks"`
	Regular     int        `json:"regular_minutes"`
	Overtime    int        `json:"overtime_minutes"`
	Flags       []string   `json:"flags"`
}

// Minutes is the whole minutes of a closed punch; an open punch counts 0.
func (p Punch) Minutes() int {
	if p.Out == nil {
		return 0
	}
	return int(p.Out.Sub(p.In) / time.Minute)
}

// FetchFrom is the first instant whose punches a timesheet for p needs:
// the start of the workweek holding the period's first day, for overtime.
func (c Config) FetchFrom(p Period) time.Time { return StartOfDay(c.WeekStart(p.Start), c.Loc) }

// FetchTo is the instant just after the period's last day.
func (c Config) FetchTo(p Period) time.Time { return StartOfDay(addDays(p.End, 1), c.Loc) }

// Build lays punches (one person's, from FetchFrom to FetchTo) out as a
// timesheet for period p. sched holds scheduled minutes by YYYY-MM-DD, or
// is nil when the build has no scheduling. Status fields come from row.
func (c Config) Build(p Period, row SheetRow, punches []Punch, sched map[string]int) Timesheet {
	ps := append([]Punch(nil), punches...)
	sort.Slice(ps, func(i, j int) bool { return ps[i].In.Before(ps[j].In) })

	// Worked minutes by date, over the whole fetched span.
	worked := map[string]int{}
	for _, pu := range ps {
		worked[FormatDate(DayOf(pu.In, c.Loc))] += pu.Minutes()
	}

	ts := Timesheet{UserID: row.UserID, PeriodStart: FormatDate(p.Start), PeriodEnd: FormatDate(p.End),
		Status: row.Status, SubmittedAt: row.SubmittedAt, ApprovedBy: row.ApprovedBy, ApprovedAt: row.ApprovedAt,
		Days: []Day{}, Weeks: []Week{}, Flags: []string{}}
	if ts.Status == "" {
		ts.Status = StatusOpen
	}
	flags := map[string]bool{}
	for d := p.Start; !d.After(p.End); d = addDays(d, 1) {
		key := FormatDate(d)
		day := Day{Date: key, Punches: []Punch{}, Worked: worked[key]}
		for _, pu := range ps {
			if FormatDate(DayOf(pu.In, c.Loc)) != key {
				continue
			}
			day.Punches = append(day.Punches, pu)
			switch {
			case pu.Out == nil:
				flags[FlagOpenPunch] = true
			case pu.Out.Sub(pu.In) > LongPunch:
				flags[FlagLongPunch] = true
			}
			if pu.Edited || pu.Source == SourceAdmin {
				flags[FlagEdited] = true
			}
		}
		if sched != nil {
			m := sched[key]
			day.Scheduled = &m
		}
		ts.Days = append(ts.Days, day)
	}
	for _, f := range []string{FlagOpenPunch, FlagLongPunch, FlagEdited} {
		if flags[f] {
			ts.Flags = append(ts.Flags, f)
		}
	}

	// Overtime per workweek, allocated to days in order.
	for ws := c.WeekStart(p.Start); !ws.After(p.End); ws = addDays(ws, 7) {
		w := Week{Start: FormatDate(ws)}
		cum := 0
		for i := 0; i < 7; i++ {
			d := addDays(ws, i)
			m := worked[FormatDate(d)]
			reg, ot := m, 0
			if c.OvertimeWeekly > 0 {
				room := c.OvertimeWeekly - cum
				if room < 0 {
					room = 0
				}
				if reg > room {
					reg, ot = room, m-room
				}
			}
			cum += m
			if d.Before(p.Start) || d.After(p.End) {
				continue
			}
			w.Regular += reg
			w.Overtime += ot
		}
		ts.Weeks = append(ts.Weeks, w)
		ts.Regular += w.Regular
		ts.Overtime += w.Overtime
	}
	return ts
}
