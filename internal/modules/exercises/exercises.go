// Package exercises is the allied health suite's home exercise programs
// (suites build, 2026-12-07): the practice's own exercise library, each
// client's program built from it with the sets, reps, hold and how often,
// a review date, and the client's own reports of how it went (adherence
// and pain, 0 to 10). A report lists programs due for review. A record
// module on internal/recordkit; library exercises take pictures and
// handouts (documents owner "exercises.exercise"), and a program step
// points at one. Clinical: only clinicians and admins read it.
package exercises

import (
	"context"
	"sort"
	"strconv"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "exercises"

// ExerciseRef is the reference type of a library exercise.
const ExerciseRef = ModuleName + ".exercise"

// Regions are offered in this order.
var Regions = []string{"Neck", "Shoulder", "Elbow, wrist and hand", "Upper back", "Lower back", "Hip", "Knee", "Ankle and foot",
	"Core", "Balance", "Breathing", "Whole body"}

var clinical = recordkit.Roles(authz.RoleAdmin, authz.RoleClinician)

// Spec is the module.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Exercise programs", Read: clinical, Write: clinical,
		Kinds: []recordkit.Kind{
			{Name: "program", Label: "Program", Plural: "Programs", DayField: "start", EndField: "review", NewestFirst: true,
				Statuses: []string{"active", "completed", "stopped"},
				Moves:    map[string][]string{"active": {"completed", "stopped"}, "completed": {"active"}, "stopped": {"active"}},
				Fields: []recordkit.Field{
					{Key: "client", Label: "Client", Type: recordkit.Ref, RefType: "customer", Required: true, List: true},
					{Key: "title", Label: "Program", Type: recordkit.Text, Required: true, Max: 120, List: true},
					{Key: "start", Label: "Start", Type: recordkit.Date, Required: true, List: true},
					{Key: "review", Label: "Review by", Type: recordkit.Date, List: true},
					{Key: "goal", Label: "Goal", Type: recordkit.LongText},
					{Key: "precautions", Label: "Precautions", Type: recordkit.LongText},
				}},
			{Name: "step", Label: "Exercise", Plural: "Exercises", Parent: "program",
				Fields: []recordkit.Field{
					{Key: "exercise", Label: "Exercise", Type: recordkit.Ref, RefType: ExerciseRef, Required: true, List: true},
					{Key: "sets", Label: "Sets", Type: recordkit.Int, Min: 1, Max: 20, List: true},
					{Key: "reps", Label: "Reps", Type: recordkit.Int, Min: 1, Max: 200, List: true},
					{Key: "hold", Label: "Hold (seconds)", Type: recordkit.Int, Min: 1, Max: 600, List: true},
					{Key: "often", Label: "How often", Type: recordkit.Text, Max: 60, List: true, Hint: "Such as twice a day."},
					{Key: "notes", Label: "Notes for the client", Type: recordkit.LongText},
				}},
			{Name: "log", Label: "Client report", Plural: "Client reports", Parent: "program", AppendOnly: true, NewestFirst: true, DayField: "on",
				Fields: []recordkit.Field{
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "done", Label: "Done", Type: recordkit.Choice, Choices: []string{"All of it", "Some of it", "None of it"}, Required: true, List: true},
					{Key: "pain", Label: "Pain (0 to 10)", Type: recordkit.Int, Min: 0, Max: 10, List: true},
					{Key: "note", Label: "Note", Type: recordkit.Text, Max: 300, List: true},
				}, Rule: logRule},
			{Name: "exercise", Label: "Library exercise", Plural: "Exercise library", Documents: true,
				Statuses: []string{"active", "retired"},
				Moves:    map[string][]string{"active": {"retired"}, "retired": {"active"}},
				Fields: []recordkit.Field{
					{Key: "name", Label: "Name", Type: recordkit.Text, Required: true, Max: 100, List: true},
					{Key: "region", Label: "Region", Type: recordkit.Choice, Choices: Regions, Required: true, List: true},
					{Key: "how", Label: "How to do it", Type: recordkit.LongText, Required: true},
					{Key: "sets", Label: "Usual sets", Type: recordkit.Int, Min: 1, Max: 20},
					{Key: "reps", Label: "Usual reps", Type: recordkit.Int, Min: 1, Max: 200},
					{Key: "hold", Label: "Usual hold (seconds)", Type: recordkit.Int, Min: 1, Max: 600},
					{Key: "cautions", Label: "Cautions", Type: recordkit.LongText},
				}},
		},
		Views: []recordkit.View{{Key: "reviews", Label: "Reviews due", Hint: "Active programs whose review date is within 7 days or past.", Build: reviews}},
	}
}

// logRule: a report is not dated ahead of today, and a stopped or
// completed program takes none.
func logRule(_ context.Context, c recordkit.Check) error {
	if c.New.Fields["on"] > c.Today {
		return recordkit.ErrInvalid
	}
	if c.Parent != nil && c.Parent.Status != "active" {
		return recordkit.ErrConflict
	}
	return nil
}

func reviews(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	ps, err := in.Load("program")
	if err != nil {
		return recordkit.Table{}, err
	}
	logs, err := in.Load("log")
	if err != nil {
		return recordkit.Table{}, err
	}
	last := map[string]recordkit.Record{}
	for _, l := range logs {
		if l.Fields["on"] >= last[l.ParentID].Fields["on"] {
			last[l.ParentID] = l
		}
	}
	limit := recordkit.AddDays(in.Today, 7)
	var rows []recordkit.Record
	for _, p := range ps {
		if p.Status == "active" && p.Fields["review"] != "" && p.Fields["review"] <= limit {
			rows = append(rows, p)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Fields["review"] < rows[j].Fields["review"] })
	t := recordkit.Table{Title: "Program reviews due", Columns: []string{"Review by", "Client", "Program", "Last report", "Done", "Pain"}}
	for _, p := range rows {
		l := last[p.ID]
		due := p.Fields["review"]
		if due < in.Today {
			due += " (past)"
		}
		t.Rows = append(t.Rows, []string{due, recordkit.RefCell("customer", p.Fields["client"]), p.Fields["title"], l.Fields["on"], l.Fields["done"], l.Fields["pain"]})
		t.IDs = append(t.IDs, p.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " due."
	return t, nil
}
