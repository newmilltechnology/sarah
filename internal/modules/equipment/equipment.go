// Package equipment is the trades and home services suite's customer
// equipment register (suites build, 2026-12-07): each unit installed at a
// customer's site (a furnace, a heat pump, a water heater, a panel), with
// its make, model, serial number, install date, warranty end and how often
// it is serviced, and the service history of each unit. Reports list the
// units due for service within 30 days and the warranties ending within 90.
// A record module on internal/recordkit; a unit takes files (documents
// owner "equipment.unit"), such as a photo of its data plate. It checks no
// manufacturer's warranty: the business enters the dates. The register is
// the trades technician's (authz.RoleTechnician) with the office's; the
// customers base grants the technician the customer lookup a unit names.
package equipment

import (
	"context"
	"sort"
	"strconv"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "equipment"

// UnitRef is the reference type of a unit.
const UnitRef = ModuleName + ".unit"

// DueDays and WarrantyDays are how far ahead the reports look.
const (
	DueDays      = 30
	WarrantyDays = 90
)

var crew = recordkit.Roles(authz.RoleAdmin, authz.RoleFrontDesk, authz.RoleTechnician)

// Spec is the module.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Customer equipment", Read: crew, Write: crew,
		Kinds: []recordkit.Kind{
			// The warranty end is a sealed field, not the kind's EndField:
			// equipment already at a customer's site often has a warranty end
			// and no known install date, and the kit keeps no end without a day.
			{Name: "unit", Label: "Unit", Plural: "Units", Documents: true, DayField: "installed",
				Statuses: []string{"active", "removed"},
				Moves:    map[string][]string{"active": {"removed"}, "removed": {"active"}},
				Fields: []recordkit.Field{
					{Key: "customer", Label: "Customer", Type: recordkit.Ref, RefType: "customer", Required: true, List: true},
					{Key: "type", Label: "Equipment", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"Furnace", "Air conditioner", "Heat pump", "Boiler", "Water heater", "Water softener",
							"Well pump", "Sump pump", "Generator", "Electrical panel", "Air handler", "Ventilation", "Other"}},
					{Key: "make", Label: "Make", Type: recordkit.Text, Max: 60, List: true},
					{Key: "model", Label: "Model", Type: recordkit.Text, Max: 60, List: true},
					{Key: "serial", Label: "Serial number", Type: recordkit.Text, Max: 60},
					{Key: "site", Label: "Location", Type: recordkit.Text, Max: 150, List: true, Hint: "Such as basement, or the rental unit."},
					{Key: "installed", Label: "Installed", Type: recordkit.Date},
					{Key: "warranty", Label: "Warranty until", Type: recordkit.Date},
					{Key: "every", Label: "Service every (months)", Type: recordkit.Int, Min: 0, Max: 120},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: unitRule},
			{Name: "service", Label: "Service", Plural: "Service history", Parent: "unit", DayField: "on", NewestFirst: true,
				Fields: []recordkit.Field{
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "type", Label: "Service", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"Installation", "Maintenance", "Repair", "Inspection", "Warranty claim", "Other"}},
					{Key: "work", Label: "Work done", Type: recordkit.LongText, Required: true},
					{Key: "job", Label: "Job or invoice", Type: recordkit.Text, Max: 40, List: true},
					{Key: "tech", Label: "Technician", Type: recordkit.Text, Max: 100, List: true},
					{Key: "next", Label: "Next service due", Type: recordkit.Date, Hint: "Leave blank to count from the unit's interval."},
				}, Rule: serviceRule},
		},
		Views: []recordkit.View{
			{Key: "due", Label: "Service due", Hint: "Active units due for service within 30 days, or overdue.", Build: due},
			{Key: "warranty", Label: "Warranties ending", Hint: "Active units whose warranty ends within 90 days.", Build: warranty},
		},
	}
}

// unitRule: a warranty ends after the install when both are set, and
// nothing is installed in the future. A warranty end alone is kept.
func unitRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	if f["installed"] > c.Today || (f["warranty"] != "" && f["installed"] != "" && f["warranty"] <= f["installed"]) {
		return recordkit.ErrInvalid
	}
	return nil
}

// serviceRule: a service is not in the future nor before the install, and
// its next date is after it.
func serviceRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	if f["on"] > c.Today || (f["next"] != "" && f["next"] <= f["on"]) {
		return recordkit.ErrInvalid
	}
	if c.Parent != nil && c.Parent.Fields["installed"] != "" && f["on"] < c.Parent.Fields["installed"] {
		return recordkit.ErrInvalid
	}
	return nil
}

// AddMonths is day moved n months on, kept within the target month (a
// month on from January 31 is February's last day), "" for a malformed
// day.
func AddMonths(day string, n int) string {
	t, ok := recordkit.ParseDate(day)
	if !ok {
		return ""
	}
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(t.Day(), last)-1).Format("2006-01-02")
}

// NextDue is when a unit is next due for service: among the services on
// the latest date, the largest next date any of them sets; when none sets
// one, that date (or the install, with no service) plus the unit's
// interval; "" when nothing says. last is the latest service's date.
func NextDue(unit recordkit.Record, services []recordkit.Record) (due, last string) {
	seen, next := false, ""
	for _, s := range services {
		on, n := s.Fields["on"], s.Fields["next"]
		switch {
		case !seen || on > last:
			seen, last, next = true, on, n
		case on == last && n > next:
			next = n
		}
	}
	every := int(unit.Int("every"))
	switch {
	case next != "":
		return next, last
	case seen && every > 0:
		return AddMonths(last, every), last
	case seen:
		return "", last
	case every > 0 && unit.Fields["installed"] != "":
		return AddMonths(unit.Fields["installed"], every), ""
	}
	return "", ""
}

func due(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	units, err := in.Load("unit")
	if err != nil {
		return recordkit.Table{}, err
	}
	svcs, err := in.Load("service")
	if err != nil {
		return recordkit.Table{}, err
	}
	by := map[string][]recordkit.Record{}
	for _, s := range svcs {
		by[s.ParentID] = append(by[s.ParentID], s)
	}
	limit := recordkit.AddDays(in.Today, DueDays)
	type row struct {
		u         recordkit.Record
		due, last string
	}
	var rows []row
	for _, u := range units {
		if u.Status != "active" {
			continue
		}
		if d, l := NextDue(u, by[u.ID]); d != "" && d <= limit {
			rows = append(rows, row{u, d, l})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].due < rows[j].due })
	t := recordkit.Table{Title: "Service due in the next 30 days", Columns: []string{"Due", "State", "Customer", "Equipment", "Make", "Model", "Location", "Last service"}}
	for _, r := range rows {
		state := "due"
		if r.due < in.Today {
			state = "overdue"
		}
		t.Rows = append(t.Rows, []string{r.due, state, recordkit.RefCell("customer", r.u.Fields["customer"]), r.u.Fields["type"],
			r.u.Fields["make"], r.u.Fields["model"], r.u.Fields["site"], r.last})
		t.IDs = append(t.IDs, r.u.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " units."
	return t, nil
}

func warranty(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	units, err := in.Load("unit")
	if err != nil {
		return recordkit.Table{}, err
	}
	limit := recordkit.AddDays(in.Today, WarrantyDays)
	var rows []recordkit.Record
	for _, u := range units {
		if w := u.Fields["warranty"]; u.Status == "active" && w != "" && w >= in.Today && w <= limit {
			rows = append(rows, u)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Fields["warranty"] < rows[j].Fields["warranty"] })
	t := recordkit.Table{Title: "Warranties ending in the next 90 days", Columns: []string{"Warranty until", "Customer", "Equipment", "Make", "Model", "Installed"}}
	for _, u := range rows {
		t.Rows = append(t.Rows, []string{u.Fields["warranty"], recordkit.RefCell("customer", u.Fields["customer"]), u.Fields["type"],
			u.Fields["make"], u.Fields["model"], u.Fields["installed"]})
		t.IDs = append(t.IDs, u.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " warranties."
	return t, nil
}
