// Package workouts is the fitness suite's training records (suites build,
// 2026-12-07): each member's fitness assessments (goals, the health
// screening questionnaire's answer, measurements, the date to reassess),
// their training plans with the sessions each plan holds, and the log of
// each session done, partly done or missed with how hard it felt. Reports
// list the members due for reassessment and each active plan's sessions
// in the last 28 days against its target. A record module on
// internal/recordkit; the admin, the staff and the trainers only, since an
// assessment holds health answers. It gives no medical advice and clears no
// one to train.
package workouts

import (
	"context"
	"sort"
	"strconv"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "workouts"

// The health screening answers.
const (
	ScreenClear      = "All answers no"
	ScreenCleared    = "Some yes: cleared by a doctor"
	ScreenNotCleared = "Some yes: not yet cleared"
)

// ReassessDays is how far ahead the reassessment report looks, and
// WindowDays the days the attendance report counts.
const (
	ReassessDays = 14
	WindowDays   = 28
)

// trainers are the admin, the staff (the front desk role) and the fitness
// suite's trainer role: a plan or an assessment names its member, and only
// these roles work with the members' training. Every other role, the other
// suites' roles and the clinician included, is refused.
var trainers = recordkit.Roles(authz.RoleAdmin, authz.RoleFrontDesk, authz.RoleTrainer)

// Spec is the module.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Training", Read: trainers, Write: trainers,
		Kinds: []recordkit.Kind{
			{Name: "assessment", Label: "Assessment", Plural: "Assessments", DayField: "on", EndField: "reassess", NewestFirst: true,
				Fields: []recordkit.Field{
					{Key: "member", Label: "Member", Type: recordkit.Ref, RefType: "customer", Required: true, List: true},
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "screen", Label: "Health questionnaire", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{ScreenClear, ScreenCleared, ScreenNotCleared}},
					{Key: "goals", Label: "Goals", Type: recordkit.LongText},
					{Key: "health", Label: "Injuries and health notes", Type: recordkit.LongText},
					{Key: "weight", Label: "Weight", Type: recordkit.Text, Max: 20, Hint: "With its unit."},
					{Key: "bodyfat", Label: "Body fat (%)", Type: recordkit.Text, Max: 10},
					{Key: "rhr", Label: "Resting heart rate", Type: recordkit.Int, Min: 20, Max: 250},
					{Key: "bp", Label: "Blood pressure", Type: recordkit.Text, Max: 10},
					{Key: "tests", Label: "Measurements and tests", Type: recordkit.LongText},
					{Key: "by", Label: "Trainer", Type: recordkit.Text, Max: 100, List: true},
					{Key: "reassess", Label: "Reassess by", Type: recordkit.Date, List: true},
				}, Rule: assessmentRule},
			{Name: "plan", Label: "Training plan", Plural: "Training plans", DayField: "start", EndField: "end", NewestFirst: true,
				Statuses: []string{"active", "completed", "stopped"},
				Moves:    map[string][]string{"active": {"completed", "stopped"}, "completed": {"active"}, "stopped": {"active"}},
				Fields: []recordkit.Field{
					{Key: "member", Label: "Member", Type: recordkit.Ref, RefType: "customer", Required: true, List: true},
					{Key: "title", Label: "Plan", Type: recordkit.Text, Required: true, Max: 100, List: true},
					{Key: "goal", Label: "Goal", Type: recordkit.LongText},
					{Key: "start", Label: "Starts", Type: recordkit.Date, Required: true, List: true},
					{Key: "end", Label: "Ends", Type: recordkit.Date, List: true},
					{Key: "per_week", Label: "Sessions a week", Type: recordkit.Int, Min: 1, Max: 14, Required: true},
					{Key: "trainer", Label: "Trainer", Type: recordkit.Text, Max: 100, List: true},
				}, Rule: planRule},
			{Name: "session", Label: "Session", Plural: "Sessions", Parent: "plan",
				Fields: []recordkit.Field{
					{Key: "name", Label: "Session", Type: recordkit.Text, Required: true, Max: 60, List: true, Hint: "Such as Day A: lower body."},
					{Key: "exercises", Label: "Exercises", Type: recordkit.LongText, Required: true,
						Hint: "One a line: the exercise, sets by reps, the load."},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}},
			{Name: "log", Label: "Session log", Plural: "Session log", Parent: "plan", AppendOnly: true, NewestFirst: true, DayField: "on",
				Fields: []recordkit.Field{
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "session", Label: "Session", Type: recordkit.Text, Max: 60, List: true},
					{Key: "done", Label: "Done", Type: recordkit.Choice, Required: true, List: true, Choices: []string{"Completed", "Partly", "Missed"}},
					{Key: "effort", Label: "Effort (1 to 10)", Type: recordkit.Int, Min: 1, Max: 10, List: true},
					{Key: "notes", Label: "Notes", Type: recordkit.Text, Max: 300},
				}, Rule: logRule},
		},
		Views: []recordkit.View{
			{Key: "reassess", Label: "Due for reassessment", Hint: "Members whose reassessment is due within 14 days, or past.", Build: reassess},
			{Key: "attendance", Label: "Attendance", Hint: "Each active plan's sessions in the last 28 days, against its target.", Build: attendance},
		},
	}
}

// assessmentRule: an assessment is not in the future, and is reassessed
// after it.
func assessmentRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	if f["on"] > c.Today || (f["reassess"] != "" && f["reassess"] <= f["on"]) {
		return recordkit.ErrInvalid
	}
	return nil
}

// planRule: a plan ends after it starts.
func planRule(_ context.Context, c recordkit.Check) error {
	if e := c.New.Fields["end"]; e != "" && e <= c.New.Fields["start"] {
		return recordkit.ErrInvalid
	}
	return nil
}

// logRule: sessions are logged on an active plan, on or after it starts
// and not in the future; a missed session has no effort.
func logRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	if f["on"] > c.Today || (f["done"] == "Missed" && f["effort"] != "") {
		return recordkit.ErrInvalid
	}
	if c.Parent == nil || c.Parent.Status != "active" || f["on"] < c.Parent.Fields["start"] {
		return recordkit.ErrConflict
	}
	return nil
}

func reassess(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	as, err := in.Load("assessment")
	if err != nil {
		return recordkit.Table{}, err
	}
	latest := map[string]recordkit.Record{}
	for _, a := range as {
		m := a.Fields["member"]
		if l, ok := latest[m]; !ok || a.Fields["on"] > l.Fields["on"] {
			latest[m] = a
		}
	}
	limit := recordkit.AddDays(in.Today, ReassessDays)
	var rows []recordkit.Record
	for _, a := range latest {
		if r := a.Fields["reassess"]; r != "" && r <= limit {
			rows = append(rows, a)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Fields["reassess"] < rows[j].Fields["reassess"] })
	t := recordkit.Table{Title: "Due for reassessment", Columns: []string{"Reassess by", "State", "Member", "Last assessed", "Health questionnaire", "Trainer"}}
	for _, a := range rows {
		state := "due"
		if a.Fields["reassess"] < in.Today {
			state = "overdue"
		}
		t.Rows = append(t.Rows, []string{a.Fields["reassess"], state, recordkit.RefCell("customer", a.Fields["member"]), a.Fields["on"],
			a.Fields["screen"], a.Fields["by"]})
		t.IDs = append(t.IDs, a.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " members."
	return t, nil
}

func attendance(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	plans, err := in.Load("plan")
	if err != nil {
		return recordkit.Table{}, err
	}
	logs, err := in.Load("log")
	if err != nil {
		return recordkit.Table{}, err
	}
	from := recordkit.AddDays(in.Today, -(WindowDays - 1))
	byPlan := map[string][]recordkit.Record{}
	for _, l := range logs {
		byPlan[l.ParentID] = append(byPlan[l.ParentID], l)
	}
	var rows []recordkit.Record
	for _, p := range plans {
		if p.Status == "active" {
			rows = append(rows, p)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Fields["trainer"] < rows[j].Fields["trainer"] })
	t := recordkit.Table{Title: "Attendance, last 28 days", Columns: []string{"Member", "Plan", "Trainer", "Done", "Missed", "Target", "Of target"}}
	for _, p := range rows {
		// The target counts only the plan's days in the window: from the
		// later of its start and the window's first day to the earlier of
		// its end and today, both days counted.
		start, end := p.Fields["start"], in.Today
		if start < from {
			start = from
		}
		if e := p.Fields["end"]; e != "" && e < end {
			end = e
		}
		// Sessions count over the same days as the target, so a session
		// logged after the plan ended does not lift it past its target.
		done, missed := 0, 0
		for _, l := range byPlan[p.ID] {
			if on := l.Fields["on"]; on < start || on > end {
				continue
			}
			if l.Fields["done"] == "Missed" {
				missed++
			} else {
				done++
			}
		}
		days := 0
		if a, ok1 := recordkit.ParseDate(start); ok1 {
			if b, ok2 := recordkit.ParseDate(end); ok2 && !b.Before(a) {
				days = int(b.Sub(a).Hours()/24) + 1
			}
		}
		target := int(p.Int("per_week")) * days / 7
		pct := ""
		if target > 0 {
			pct = strconv.Itoa(done*100/target) + "%"
		}
		t.Rows = append(t.Rows, []string{recordkit.RefCell("customer", p.Fields["member"]), p.Fields["title"], p.Fields["trainer"],
			strconv.Itoa(done), strconv.Itoa(missed), strconv.Itoa(target), pct})
		t.IDs = append(t.IDs, p.ID)
	}
	return t, nil
}
