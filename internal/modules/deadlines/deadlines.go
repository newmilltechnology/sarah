// Package deadlines is the accounting and law suites' matters and their
// deadlines (suites build, 2026-12-07): each client's engagements or
// matters (a tax return, a year's bookkeeping, a lawsuit, a purchase),
// and under each the dates that must not be missed, filing, payment,
// court, limitation and response dates, with where each stands, from not
// started through waiting on the client to done or extended. Reports list
// what is due in the next 30 days and what is overdue. A record module on
// internal/recordkit; a matter takes files (documents owner
// "deadlines.matter"). It computes no statutory date: the firm enters each
// one.
package deadlines

import (
	"context"
	"sort"
	"strconv"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "deadlines"

// MatterRef is the reference type of a matter.
const MatterRef = ModuleName + ".matter"

// The deadline statuses that still need work.
var openStatuses = map[string]bool{"not_started": true, "waiting_on_client": true, "in_progress": true, "in_review": true, "extended": true}

var firm = recordkit.Roles(authz.RoleAdmin, authz.RoleClinician, authz.RoleFrontDesk)

// Spec is the module.
func Spec() recordkit.Spec {
	working := []string{"not_started", "waiting_on_client", "in_progress", "in_review", "extended"}
	moves := map[string][]string{}
	for _, from := range working {
		var to []string
		for _, x := range append(append([]string{}, working...), "done", "cancelled") {
			if x != from {
				to = append(to, x)
			}
		}
		moves[from] = to
	}
	moves["done"] = []string{"in_review"}
	moves["cancelled"] = []string{"not_started"}
	return recordkit.Spec{Module: ModuleName, Label: "Matters and deadlines", Read: firm, Write: firm,
		Kinds: []recordkit.Kind{
			{Name: "matter", Label: "Matter", Plural: "Matters", Documents: true, DayField: "opened", NewestFirst: true,
				Statuses: []string{"open", "closed"},
				Moves:    map[string][]string{"open": {"closed"}, "closed": {"open"}},
				Fields: []recordkit.Field{
					{Key: "client", Label: "Client", Type: recordkit.Ref, RefType: "customer", Required: true, List: true},
					{Key: "name", Label: "Matter", Type: recordkit.Text, Required: true, Max: 150, List: true,
						Hint: "Such as 2026 personal tax return, or SYNTH v. SYNTH."},
					{Key: "type", Label: "Type", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"Tax return", "Bookkeeping", "Payroll", "Advisory", "Audit or review", "Litigation", "Real estate",
							"Corporate", "Wills and estates", "Family", "Employment", "Other"}},
					{Key: "number", Label: "File number", Type: recordkit.Text, Max: 40, List: true},
					{Key: "lead", Label: "Responsible", Type: recordkit.Text, Max: 100},
					{Key: "opened", Label: "Opened", Type: recordkit.Date, Required: true},
					{Key: "fee", Label: "Fee arrangement", Type: recordkit.Choice, Choices: []string{"Fixed fee", "Hourly", "Contingency", "Retainer", "Other"}},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}},
			{Name: "deadline", Label: "Deadline", Plural: "Deadlines", Parent: "matter", DayField: "due",
				Statuses: append(working, "done", "cancelled"), Moves: moves,
				Fields: []recordkit.Field{
					{Key: "what", Label: "What", Type: recordkit.Text, Required: true, Max: 150, List: true},
					{Key: "due", Label: "Due", Type: recordkit.Date, Required: true, List: true},
					{Key: "type", Label: "Type", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"Filing", "Payment", "Court date", "Limitation date", "Response due", "Client documents due",
							"Internal review", "Meeting", "Other"}},
					{Key: "original", Label: "Original due date", Type: recordkit.Date, Hint: "When the date was extended."},
					{Key: "who", Label: "Who", Type: recordkit.Text, Max: 100, List: true},
					{Key: "remind", Label: "Remind this many days before", Type: recordkit.Int, Min: 0, Max: 365},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: deadlineRule},
		},
		Views: []recordkit.View{
			{Key: "upcoming", Label: "Next 30 days", Hint: "Open deadlines due within 30 days, and any already past.", Build: upcoming(false)},
			{Key: "overdue", Label: "Overdue", Hint: "Open deadlines past their date.", Build: upcoming(true)},
		},
	}
}

// deadlineRule: an extended deadline keeps its original date, which is
// earlier than the new one; a closed matter takes no new deadline.
func deadlineRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	if c.New.Status == "extended" && (f["original"] == "" || f["original"] >= f["due"]) {
		return recordkit.ErrInvalid
	}
	if c.Old == nil && c.Parent != nil && c.Parent.Status == "closed" {
		return recordkit.ErrConflict
	}
	return nil
}

// DaysLeft is the days from today to due: negative when past.
func DaysLeft(today, due string) int {
	a, ok1 := recordkit.ParseDate(today)
	b, ok2 := recordkit.ParseDate(due)
	if !ok1 || !ok2 {
		return 0
	}
	return int(b.Sub(a) / (24 * time.Hour))
}

func upcoming(overdueOnly bool) func(context.Context, recordkit.ViewInput) (recordkit.Table, error) {
	return func(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
		ms, err := in.Load("matter")
		if err != nil {
			return recordkit.Table{}, err
		}
		ds, err := in.Load("deadline")
		if err != nil {
			return recordkit.Table{}, err
		}
		byID := map[string]recordkit.Record{}
		for _, m := range ms {
			byID[m.ID] = m
		}
		limit := recordkit.AddDays(in.Today, 30)
		var rows []recordkit.Record
		for _, d := range ds {
			due := d.Fields["due"]
			if !openStatuses[d.Status] || byID[d.ParentID].ID == "" {
				continue
			}
			if (overdueOnly && due < in.Today) || (!overdueOnly && due <= limit) {
				rows = append(rows, d)
			}
		}
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Fields["due"] < rows[j].Fields["due"] })
		title := "Deadlines in the next 30 days"
		if overdueOnly {
			title = "Overdue deadlines"
		}
		t := recordkit.Table{Title: title, Columns: []string{"Due", "Days", "Client", "Matter", "What", "Type", "Status", "Who"}}
		for _, d := range rows {
			m := byID[d.ParentID]
			t.Rows = append(t.Rows, []string{d.Fields["due"], strconv.Itoa(DaysLeft(in.Today, d.Fields["due"])),
				recordkit.RefCell("customer", m.Fields["client"]), m.Fields["name"], d.Fields["what"], d.Fields["type"],
				humanStatus(d.Status), d.Fields["who"]})
			t.IDs = append(t.IDs, m.ID)
		}
		t.Note = strconv.Itoa(len(rows)) + " deadlines."
		return t, nil
	}
}

func humanStatus(s string) string {
	switch s {
	case "not_started":
		return "not started"
	case "waiting_on_client":
		return "waiting on client"
	case "in_progress":
		return "in progress"
	case "in_review":
		return "in review"
	}
	return s
}
