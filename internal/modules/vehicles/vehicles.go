// Package vehicles is the auto repair suite's vehicle records (suites
// build, 2026-12-07): each customer's vehicles, their odometer readings
// over time, outside service history, and the services coming due, with a
// report of what is due in the next 30 days. It uses no labour guide or
// outside vehicle data: the shop types what it sees. A record module on
// internal/recordkit; a vehicle takes files and photos (documents owner
// "vehicles.vehicle"), and inspections and repair orders point at it.
package vehicles

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "vehicles"

// OwnerVehicle is a vehicle's documents owner type, the reference type
// other modules point at.
const OwnerVehicle = ModuleName + ".vehicle"

// vinRE is a 17-character vehicle identification number: letters and
// digits, never I, O or Q.
var vinRE = regexp.MustCompile(`^[A-HJ-NPR-Z0-9]{17}$`)

var (
	shop   = recordkit.Roles(authz.RoleAdmin, authz.RoleFrontDesk, authz.RoleTechnician)
	office = recordkit.Roles(authz.RoleAdmin, authz.RoleFrontDesk)
)

// Spec is the module.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Vehicles", Read: shop, Write: office,
		Kinds: []recordkit.Kind{
			{Name: "vehicle", Label: "Vehicle", Plural: "Vehicles", Documents: true, GuardAll: true,
				Statuses: []string{"active", "gone"},
				Moves:    map[string][]string{"active": {"gone"}, "gone": {"active"}},
				Fields: []recordkit.Field{
					{Key: "owner", Label: "Customer", Type: recordkit.Ref, RefType: "customer", Required: true, List: true},
					{Key: "year", Label: "Year", Type: recordkit.Int, Min: 1900, Max: 2100, List: true},
					{Key: "make", Label: "Make", Type: recordkit.Text, Required: true, Max: 60, List: true},
					{Key: "model", Label: "Model", Type: recordkit.Text, Required: true, Max: 60, List: true},
					{Key: "trim", Label: "Trim or engine", Type: recordkit.Text, Max: 80},
					{Key: "plate", Label: "Plate", Type: recordkit.Text, Max: 16, List: true},
					{Key: "vin", Label: "VIN", Type: recordkit.Text, Max: 17, Hint: "17 letters and digits; never I, O or Q."},
					{Key: "colour", Label: "Colour", Type: recordkit.Text, Max: 40},
					{Key: "unit", Label: "Odometer unit", Type: recordkit.Choice, Choices: []string{"km", "mi"}, Required: true},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: vehicleRule},
			{Name: "reading", Label: "Odometer reading", Plural: "Odometer readings", Parent: "vehicle", AppendOnly: true, NewestFirst: true,
				Write: shop, DayField: "on", QtyField: "reading",
				Fields: []recordkit.Field{
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "reading", Label: "Reading", Type: recordkit.Int, Min: 0, Max: 3000000, Required: true, List: true},
					{Key: "source", Label: "Taken at", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"Check-in", "Check-out", "Customer told us", "Correction"}},
				}, Rule: readingRule},
			{Name: "history", Label: "Service history", Plural: "Service history", Parent: "vehicle", NewestFirst: true, DayField: "on",
				Fields: []recordkit.Field{
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "work", Label: "Work done", Type: recordkit.Text, Required: true, List: true},
					{Key: "where", Label: "Where", Type: recordkit.Text, Max: 100, List: true, Hint: "Another shop, or leave empty for this one."},
					{Key: "odometer", Label: "Odometer", Type: recordkit.Int, Min: 0, Max: 3000000},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}},
			{Name: "due", Label: "Service due", Plural: "Services due", Parent: "vehicle", DayField: "due_on",
				Statuses: []string{"open", "done", "dismissed"},
				Moves:    map[string][]string{"open": {"done", "dismissed"}, "dismissed": {"open"}},
				Fields: []recordkit.Field{
					{Key: "what", Label: "What", Type: recordkit.Text, Required: true, List: true},
					{Key: "due_on", Label: "Due by date", Type: recordkit.Date, List: true},
					{Key: "due_at", Label: "Due by odometer", Type: recordkit.Int, Min: 0, Max: 3000000, List: true},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: dueRule},
		},
		Views: []recordkit.View{{Key: "due", Label: "Due soon", Hint: "Open services due by date within 30 days, or already past.",
			Build: dueSoon}},
	}
}

// vehicleRule checks a VIN's shape and that no other vehicle of the
// business has it.
func vehicleRule(_ context.Context, c recordkit.Check) error {
	vin := strings.ToUpper(c.New.Fields["vin"])
	if vin == "" {
		return nil
	}
	if !vinRE.MatchString(vin) || vin != c.New.Fields["vin"] {
		return recordkit.ErrInvalid
	}
	for _, s := range c.Siblings {
		if s.Fields["vin"] == vin {
			return recordkit.ErrConflict
		}
	}
	return nil
}

// readingRule keeps the odometer going one way. No reading is dated after
// today, a correction included. A correction is a new baseline: it is
// taken as it is, and the readings before it no longer count. Readings go
// in order by date, then creation, a new one last on its day. A reading
// that is not a correction is no lower than the latest correction dated on
// or before it, nor than any reading between that correction and it; and
// no higher than any later reading before the next later correction.
func readingRule(_ context.Context, c recordkit.Check) error {
	day, v := c.New.Fields["on"], c.New.Int("reading")
	if day > c.Today {
		return recordkit.ErrInvalid
	}
	if c.New.Fields["source"] == "Correction" {
		return nil
	}
	sib := append([]recordkit.Record(nil), c.Siblings...)
	sort.SliceStable(sib, func(i, j int) bool {
		a, b := sib[i], sib[j]
		if a.Fields["on"] != b.Fields["on"] {
			return a.Fields["on"] < b.Fields["on"]
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	var floor int64
	i := 0
	for ; i < len(sib) && sib[i].Fields["on"] <= day; i++ {
		if sv := sib[i].Int("reading"); sib[i].Fields["source"] == "Correction" {
			floor = sv
		} else if sv > floor {
			floor = sv
		}
	}
	if v < floor {
		return recordkit.ErrConflict
	}
	for ; i < len(sib) && sib[i].Fields["source"] != "Correction"; i++ {
		if sib[i].Int("reading") < v {
			return recordkit.ErrConflict
		}
	}
	return nil
}

// dueRule needs a date or an odometer to be due by.
func dueRule(_ context.Context, c recordkit.Check) error {
	if c.New.Fields["due_on"] == "" && c.New.Fields["due_at"] == "" {
		return recordkit.ErrInvalid
	}
	return nil
}

// Name is a vehicle as a list names it: year, make, model, plate.
func Name(v recordkit.Record) string {
	var parts []string
	for _, k := range []string{"year", "make", "model"} {
		if x := v.Fields[k]; x != "" {
			parts = append(parts, x)
		}
	}
	if p := v.Fields["plate"]; p != "" {
		parts = append(parts, "("+p+")")
	}
	return strings.Join(parts, " ")
}

func dueSoon(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	vs, err := in.Load("vehicle")
	if err != nil {
		return recordkit.Table{}, err
	}
	dues, err := in.Load("due")
	if err != nil {
		return recordkit.Table{}, err
	}
	byID := map[string]recordkit.Record{}
	for _, v := range vs {
		byID[v.ID] = v
	}
	limit := recordkit.AddDays(in.Today, 30)
	var rows []recordkit.Record
	for _, d := range dues {
		v, ok := byID[d.ParentID]
		if d.Status != "open" || !ok || v.Status != "active" || d.Fields["due_on"] == "" || d.Fields["due_on"] > limit {
			continue
		}
		rows = append(rows, d)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Fields["due_on"] < rows[j].Fields["due_on"] })
	t := recordkit.Table{Title: "Services due soon", Columns: []string{"Due", "Vehicle", "Customer", "What", "Or at"}}
	for _, d := range rows {
		v := byID[d.ParentID]
		due := d.Fields["due_on"]
		if due < in.Today {
			due += " (past)"
		}
		at := d.Fields["due_at"]
		if at != "" {
			at += " " + v.Fields["unit"]
		}
		t.Rows = append(t.Rows, []string{due, Name(v), recordkit.RefCell("customer", v.Fields["owner"]), d.Fields["what"], at})
		t.IDs = append(t.IDs, v.ID)
	}
	t.Note = strconv.Itoa(len(t.Rows)) + " due."
	return t, nil
}
