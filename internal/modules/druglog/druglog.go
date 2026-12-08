// Package druglog is the veterinary suite's controlled drug log (suites
// build, 2026-12-07): each controlled drug the practice keeps, each
// container received (its number, lot, expiry and the amount it held), and
// every entry against a container, administered or dispensed for a
// patient, wasted, returned, disposed of, or a count correction, each by a
// named person, with a second person witnessing every waste, disposal and
// correction. A container's balance never goes below zero at any point in
// its log, a container is emptied or disposed of only when nothing is
// left in it, nothing is given from a quarantined or expired container,
// and nothing is edited (a container's notes, supplier and order aside):
// a mistake is answered by a correction. Reports show each container's
// balance, the running log with the balance after each entry, and the
// witnessed entries. A record module on internal/recordkit. It is the
// practice's own log; it files nothing with a regulator.
package druglog

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "druglog"

// The entry kinds.
const (
	Administered = "Administered"
	Dispensed    = "Dispensed"
	Wasted       = "Wasted"
	Returned     = "Returned to supplier"
	Disposed     = "Disposed of"
	Over         = "Correction: count over"
	Short        = "Correction: count short"
)

var vets = recordkit.Roles(authz.RoleAdmin, authz.RoleClinician)

// Spec is the module.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Controlled drug log", Read: vets, Write: vets,
		Kinds: []recordkit.Kind{
			{Name: "drug", Label: "Drug", Plural: "Drugs",
				Statuses: []string{"active", "discontinued"},
				Moves:    map[string][]string{"active": {"discontinued"}, "discontinued": {"active"}},
				Fields: []recordkit.Field{
					{Key: "name", Label: "Drug", Type: recordkit.Text, Required: true, Max: 100, List: true},
					{Key: "strength", Label: "Strength", Type: recordkit.Text, Max: 40, List: true, Hint: "Such as 100 mg/mL."},
					{Key: "schedule", Label: "Schedule", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"Schedule II", "Schedule III", "Schedule IV", "Schedule V", "Other controlled", "Logged by choice"}},
					{Key: "form", Label: "Form", Type: recordkit.Choice, Choices: []string{"Injectable", "Tablet", "Capsule", "Oral liquid", "Other"}},
					{Key: "unit", Label: "Counted in", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"mL", "tablets", "capsules", "mg", "units"}},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}},
			{Name: "container", Label: "Container", Plural: "Containers", Parent: "drug", DayField: "received", EndField: "expires",
				Statuses: []string{"in_use", "quarantined", "empty", "disposed"},
				Moves: map[string][]string{
					"in_use":      {"quarantined", "empty"},
					"quarantined": {"in_use", "disposed"},
					"empty":       {"in_use"},
				},
				Fields: []recordkit.Field{
					{Key: "number", Label: "Container number", Type: recordkit.Text, Required: true, Max: 40, List: true},
					{Key: "lot", Label: "Lot", Type: recordkit.Text, Max: 40, List: true},
					{Key: "received", Label: "Received", Type: recordkit.Date, Required: true, List: true},
					{Key: "expires", Label: "Expires", Type: recordkit.Date, Required: true, List: true},
					{Key: "amount", Label: "Amount received", Type: recordkit.Money, Required: true, List: true, Hint: "In the drug's units, up to two places."},
					{Key: "supplier", Label: "Supplier", Type: recordkit.Text, Max: 100},
					{Key: "order", Label: "Order form or invoice", Type: recordkit.Text, Max: 40},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: containerRule},
			{Name: "entry", Label: "Log entry", Plural: "Log entries", Parent: "container", AppendOnly: true, DayField: "on",
				Fields: []recordkit.Field{
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "time", Label: "Time", Type: recordkit.Text, Max: 5, List: true, Hint: "HH:MM"},
					{Key: "kind", Label: "Entry", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{Administered, Dispensed, Wasted, Returned, Disposed, Over, Short}},
					{Key: "amount", Label: "Amount", Type: recordkit.Money, Required: true, List: true},
					{Key: "patient", Label: "Patient", Type: recordkit.Text, Max: 60, List: true, Hint: "For a dose administered or dispensed."},
					{Key: "owner", Label: "Owner", Type: recordkit.Ref, RefType: "customer"},
					{Key: "by", Label: "By", Type: recordkit.Text, Required: true, Max: 100, List: true},
					{Key: "witness", Label: "Witness", Type: recordkit.Text, Max: 100, List: true,
						Hint: "A second person, for a waste, a disposal or a correction."},
					{Key: "reason", Label: "Reason or note", Type: recordkit.Text, Max: 300},
				}, Rule: entryRule},
		},
		Views: []recordkit.View{
			{Key: "balances", Label: "Balances", Hint: "Each container in use or quarantined, with what is left.", Build: balances},
			{Key: "log", Label: "Running log", Hint: "Every entry on containers in use or quarantined, with the balance after it.", Build: runningLog},
			{Key: "witnessed", Label: "Witnessed entries", Hint: "Every waste, disposal and correction, with its witness.", Build: witnessed},
		},
	}
}

// containerRule: a container number is used once a drug, is not received
// in the future, and expires after it is received; it holds more than
// nothing. Once saved, its number, lot, amount, received date and expiry
// are never changed (a wrong amount is answered by a witnessed
// correction), and it
// is moved to empty or disposed only when its balance is zero.
func containerRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	if f["received"] > c.Today || f["expires"] <= f["received"] || c.New.Money("amount") <= 0 {
		return recordkit.ErrInvalid
	}
	if o := c.Old; o != nil {
		if c.New.Money("amount") != o.Money("amount") || f["received"] != o.Fields["received"] || f["expires"] != o.Fields["expires"] ||
			f["number"] != o.Fields["number"] || f["lot"] != o.Fields["lot"] {
			return recordkit.ErrConflict
		}
		if st := c.New.Status; st != o.Status && (st == "empty" || st == "disposed") {
			var es []recordkit.Record
			for _, ch := range c.Children {
				if ch.Kind == "entry" {
					es = append(es, ch)
				}
			}
			if Balance(c.New, es) != 0 {
				return recordkit.ErrConflict
			}
		}
	}
	n := strings.ToUpper(f["number"])
	for _, s := range c.Siblings {
		if strings.ToUpper(s.Fields["number"]) == n {
			return recordkit.ErrConflict
		}
	}
	return nil
}

// Effect is the change an entry makes to its container's balance, in
// hundredths.
func Effect(e recordkit.Record) int64 {
	if e.Fields["kind"] == Over {
		return e.Money("amount")
	}
	return -e.Money("amount")
}

// Balance is a container's amount left after its entries, in hundredths.
func Balance(container recordkit.Record, entries []recordkit.Record) int64 {
	n := container.Money("amount")
	for _, e := range entries {
		n += Effect(e)
	}
	return n
}

func patientEntry(kind string) bool { return kind == Administered || kind == Dispensed }

func isWitnessed(kind string) bool {
	return kind == Wasted || kind == Disposed || kind == Over || kind == Short
}

// entryRule: see the package comment.
func entryRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	kind := f["kind"]
	if f["on"] > c.Today || c.New.Money("amount") <= 0 || (f["time"] != "" && !clock(f["time"])) {
		return recordkit.ErrInvalid
	}
	if patientEntry(kind) != (f["patient"] != "") || (!patientEntry(kind) && f["owner"] != "") {
		return recordkit.ErrInvalid
	}
	if isWitnessed(kind) && (f["witness"] == "" || strings.EqualFold(strings.TrimSpace(f["witness"]), strings.TrimSpace(f["by"]))) {
		return recordkit.ErrInvalid
	}
	if c.Parent == nil {
		return recordkit.ErrInternal
	}
	switch st := c.Parent.Status; {
	case patientEntry(kind) && (st != "in_use" || f["on"] > c.Parent.Fields["expires"]):
		return recordkit.ErrConflict
	case st == "disposed" || st == "empty":
		// An empty container holds nothing (it is emptied only at a zero
		// balance), so any entry would leave it holding, or owing, drug
		// that no report shows; it goes back in use first.
		return recordkit.ErrConflict
	}
	if f["on"] < c.Parent.Fields["received"] {
		return recordkit.ErrInvalid
	}
	if dipsBelowZero(*c.Parent, append(append([]recordkit.Record{}, c.Siblings...), c.New)) {
		return recordkit.ErrConflict
	}
	return nil
}

// dipsBelowZero is whether a container's balance, its entries taken in the
// order they happened, is below zero after any of them: a back-dated dose
// the container could not have held that day is refused, even when a later
// count-over correction makes the total come right.
func dipsBelowZero(container recordkit.Record, entries []recordkit.Record) bool {
	es := append([]recordkit.Record{}, entries...)
	sortEntries(es)
	n := container.Money("amount")
	for _, e := range es {
		if n += Effect(e); n < 0 {
			return true
		}
	}
	return false
}

// clock is whether t is HH:MM on a 24-hour clock.
func clock(t string) bool {
	if len(t) != 5 || t[2] != ':' {
		return false
	}
	h, err1 := strconv.Atoi(t[:2])
	m, err2 := strconv.Atoi(t[3:])
	return err1 == nil && err2 == nil && h >= 0 && h < 24 && m >= 0 && m < 60
}

type book struct {
	drugs      map[string]recordkit.Record
	containers []recordkit.Record
	entries    map[string][]recordkit.Record
}

func open(in recordkit.ViewInput) (book, error) {
	ds, err := in.Load("drug")
	if err != nil {
		return book{}, err
	}
	cs, err := in.Load("container")
	if err != nil {
		return book{}, err
	}
	es, err := in.Load("entry")
	if err != nil {
		return book{}, err
	}
	b := book{drugs: map[string]recordkit.Record{}, entries: map[string][]recordkit.Record{}}
	for _, d := range ds {
		b.drugs[d.ID] = d
	}
	for _, e := range es {
		b.entries[e.ParentID] = append(b.entries[e.ParentID], e)
	}
	for id := range b.entries {
		sortEntries(b.entries[id])
	}
	b.containers = cs
	sort.SliceStable(b.containers, func(i, j int) bool {
		a, c := b.drugs[b.containers[i].ParentID].Fields["name"], b.drugs[b.containers[j].ParentID].Fields["name"]
		if a != c {
			return a < c
		}
		return b.containers[i].Fields["received"] < b.containers[j].Fields["received"]
	})
	return b, nil
}

// sortEntries orders a container's entries as they happened.
func sortEntries(es []recordkit.Record) {
	sort.SliceStable(es, func(i, j int) bool {
		if es[i].Fields["on"] != es[j].Fields["on"] {
			return es[i].Fields["on"] < es[j].Fields["on"]
		}
		if es[i].Fields["time"] != es[j].Fields["time"] {
			return es[i].Fields["time"] < es[j].Fields["time"]
		}
		return es[i].CreatedAt.Before(es[j].CreatedAt)
	})
}

func live(c recordkit.Record) bool { return c.Status == "in_use" || c.Status == "quarantined" }

func balances(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	b, err := open(in)
	if err != nil {
		return recordkit.Table{}, err
	}
	t := recordkit.Table{Title: "Container balances", Columns: []string{"Drug", "Strength", "Container", "Status", "Expires", "Received", "Left", "Last entry"}}
	for _, c := range b.containers {
		if !live(c) {
			continue
		}
		d, es := b.drugs[c.ParentID], b.entries[c.ID]
		last := ""
		if len(es) > 0 {
			last = es[len(es)-1].Fields["on"]
		}
		status := strings.ReplaceAll(c.Status, "_", " ")
		if c.Fields["expires"] < in.Today {
			status += ", expired"
		}
		t.Rows = append(t.Rows, []string{d.Fields["name"], d.Fields["strength"], c.Fields["number"], status, c.Fields["expires"],
			c.Fields["amount"], recordkit.MoneyText(Balance(c, es)) + " " + d.Fields["unit"], last})
		t.IDs = append(t.IDs, c.ID)
	}
	return t, nil
}

func runningLog(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	b, err := open(in)
	if err != nil {
		return recordkit.Table{}, err
	}
	t := recordkit.Table{Title: "Running log", Columns: []string{"Drug", "Container", "Date", "Time", "Entry", "Amount", "Patient", "Owner", "By", "Witness", "Balance"}}
	for _, c := range b.containers {
		if !live(c) {
			continue
		}
		d := b.drugs[c.ParentID]
		bal := c.Money("amount")
		t.Rows = append(t.Rows, []string{d.Fields["name"], c.Fields["number"], c.Fields["received"], "", "Received", c.Fields["amount"], "", "", "", "",
			recordkit.MoneyText(bal)})
		t.IDs = append(t.IDs, c.ID)
		for _, e := range b.entries[c.ID] {
			bal += Effect(e)
			owner := ""
			if e.Fields["owner"] != "" {
				owner = recordkit.RefCell("customer", e.Fields["owner"])
			}
			t.Rows = append(t.Rows, []string{d.Fields["name"], c.Fields["number"], e.Fields["on"], e.Fields["time"], e.Fields["kind"],
				e.Fields["amount"], e.Fields["patient"], owner, e.Fields["by"], e.Fields["witness"], recordkit.MoneyText(bal)})
			t.IDs = append(t.IDs, c.ID)
		}
	}
	return t, nil
}

func witnessed(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	b, err := open(in)
	if err != nil {
		return recordkit.Table{}, err
	}
	type row struct {
		c, e recordkit.Record
	}
	var rows []row
	for _, c := range b.containers {
		for _, e := range b.entries[c.ID] {
			if isWitnessed(e.Fields["kind"]) {
				rows = append(rows, row{c, e})
			}
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].e.Fields["on"] > rows[j].e.Fields["on"] })
	t := recordkit.Table{Title: "Witnessed entries", Columns: []string{"Date", "Drug", "Container", "Entry", "Amount", "By", "Witness", "Reason"}}
	for _, r := range rows {
		d := b.drugs[r.c.ParentID]
		t.Rows = append(t.Rows, []string{r.e.Fields["on"], d.Fields["name"], r.c.Fields["number"], r.e.Fields["kind"],
			r.e.Fields["amount"] + " " + d.Fields["unit"], r.e.Fields["by"], r.e.Fields["witness"], r.e.Fields["reason"]})
		t.IDs = append(t.IDs, r.c.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " witnessed entries."
	return t, nil
}
