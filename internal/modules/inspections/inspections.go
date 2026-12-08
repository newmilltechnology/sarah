// Package inspections is the auto repair suite's digital vehicle
// inspections (suites build, 2026-12-07): a technician walks a vehicle,
// rates each item good, watch or needs attention with a measurement, a
// note and photos, and recommends work with the shop's own price; the
// service advisor records what the customer approved, declined or put
// off, and the declined and deferred work comes back as a follow-up list.
// Nothing is sent to the customer from here: the shop shows or prints it.
// A record module on internal/recordkit; an inspection and each item take
// photos (documents owners "inspections.inspection" and
// "inspections.item"), and an inspection points at a vehicle record.
package inspections

import (
	"context"
	"sort"
	"strconv"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "inspections"

// VehicleRef is the reference type of the vehicles module's vehicle.
const VehicleRef = "vehicles.vehicle"

// Ratings, worst last.
const (
	Good      = "Good"
	Watch     = "Watch"
	Attention = "Needs attention"
)

// Areas are where an item sits on the vehicle, in the order offered.
var Areas = []string{"Tires and wheels", "Brakes", "Fluids", "Battery and charging", "Lights", "Steering and suspension",
	"Belts and hoses", "Wipers and glass", "Exhaust", "Engine", "Underbody", "Interior", "Other"}

var shop = recordkit.Roles(authz.RoleAdmin, authz.RoleFrontDesk, authz.RoleMaintenanceTech)

// Spec is the module.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Inspections", Read: shop, Write: shop,
		Kinds: []recordkit.Kind{
			{Name: "inspection", Label: "Inspection", Plural: "Inspections", Documents: true, NewestFirst: true, DayField: "on",
				Statuses: []string{"in_progress", "ready", "reviewed", "closed"},
				Moves: map[string][]string{"in_progress": {"ready"}, "ready": {"in_progress", "reviewed"},
					"reviewed": {"closed", "ready"}, "closed": {"reviewed"}},
				Fields: []recordkit.Field{
					{Key: "vehicle", Label: "Vehicle", Type: recordkit.Ref, RefType: VehicleRef, Required: true, List: true},
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "odometer", Label: "Odometer", Type: recordkit.Int, Min: 0, Max: 3000000},
					{Key: "form", Label: "Inspection", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"Courtesy check", "Full inspection", "Pre-purchase inspection", "Seasonal check"}},
					{Key: "repair_order", Label: "Repair order number", Type: recordkit.Text, Max: 40},
					{Key: "summary", Label: "Summary for the customer", Type: recordkit.LongText},
				}, Rule: inspectionRule},
			{Name: "item", Label: "Item", Plural: "Items", Parent: "inspection", Documents: true,
				Fields: []recordkit.Field{
					{Key: "area", Label: "Area", Type: recordkit.Choice, Choices: Areas, Required: true, List: true},
					{Key: "name", Label: "Item", Type: recordkit.Text, Required: true, Max: 100, List: true},
					{Key: "rating", Label: "Rating", Type: recordkit.Choice, Choices: []string{Good, Watch, Attention}, Required: true, List: true},
					{Key: "measure", Label: "Measurement", Type: recordkit.Text, Max: 60, Hint: "Such as 4/32 in, 3 mm or 12.4 V."},
					{Key: "note", Label: "Technician's note", Type: recordkit.LongText},
					{Key: "recommend", Label: "Recommended work", Type: recordkit.Text, Max: 200, List: true},
					{Key: "estimate", Label: "Estimate", Type: recordkit.Money, List: true, Hint: "From the shop's own price book."},
					{Key: "decision", Label: "Customer decision", Type: recordkit.Choice, Choices: []string{"Approved", "Declined", "Deferred"}, List: true},
					{Key: "follow_up", Label: "Follow up by", Type: recordkit.Date},
				}, Rule: itemRule},
		},
		Views: []recordkit.View{
			{Key: "followup", Label: "Declined and deferred", Hint: "Work the customer did not approve, to offer again.", Build: followUp},
			{Key: "open", Label: "Open inspections", Hint: "Inspections not yet closed, oldest first.", Build: openInspections},
		},
	}
}

// inspectionRule keeps an inspection's date no later than today.
func inspectionRule(_ context.Context, c recordkit.Check) error {
	if c.New.Fields["on"] > c.Today {
		return recordkit.ErrInvalid
	}
	return nil
}

// itemRule: an item that needs attention says what to do; a decision is
// only on recommended work; items of a closed inspection do not change.
func itemRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	if f["rating"] == Attention && f["recommend"] == "" {
		return recordkit.ErrInvalid
	}
	if f["decision"] != "" && f["recommend"] == "" {
		return recordkit.ErrInvalid
	}
	if c.Parent != nil && c.Parent.Status == "closed" {
		return recordkit.ErrConflict
	}
	return nil
}

func followUp(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	insp, err := in.Load("inspection")
	if err != nil {
		return recordkit.Table{}, err
	}
	items, err := in.Load("item")
	if err != nil {
		return recordkit.Table{}, err
	}
	byID := map[string]recordkit.Record{}
	for _, i := range insp {
		byID[i.ID] = i
	}
	var rows []recordkit.Record
	for _, it := range items {
		if d := it.Fields["decision"]; (d == "Declined" || d == "Deferred") && byID[it.ParentID].ID != "" {
			rows = append(rows, it)
		}
	}
	key := func(r recordkit.Record) string {
		if f := r.Fields["follow_up"]; f != "" {
			return f
		}
		return byID[r.ParentID].Fields["on"]
	}
	sort.SliceStable(rows, func(i, j int) bool { return key(rows[i]) < key(rows[j]) })
	t := recordkit.Table{Title: "Declined and deferred work", Columns: []string{"Follow up", "Inspected", "Vehicle", "Item", "Rating", "Work", "Estimate", "Decision"}}
	var total int64
	for _, it := range rows {
		p := byID[it.ParentID]
		t.Rows = append(t.Rows, []string{it.Fields["follow_up"], p.Fields["on"], recordkit.RefCell(VehicleRef, p.Fields["vehicle"]),
			it.Fields["name"], it.Fields["rating"], it.Fields["recommend"], it.Fields["estimate"], it.Fields["decision"]})
		t.IDs = append(t.IDs, p.ID)
		total += it.Money("estimate")
	}
	t.Note = strconv.Itoa(len(rows)) + " items, " + recordkit.MoneyText(total) + " estimated in all."
	return t, nil
}

func openInspections(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	insp, err := in.Load("inspection")
	if err != nil {
		return recordkit.Table{}, err
	}
	items, err := in.Load("item")
	if err != nil {
		return recordkit.Table{}, err
	}
	count := map[string][3]int{}
	for _, it := range items {
		c := count[it.ParentID]
		switch it.Fields["rating"] {
		case Good:
			c[0]++
		case Watch:
			c[1]++
		case Attention:
			c[2]++
		}
		count[it.ParentID] = c
	}
	t := recordkit.Table{Title: "Open inspections", Columns: []string{"Date", "Vehicle", "Inspection", "Status", "Good", "Watch", "Needs attention"}}
	for _, i := range insp {
		if i.Status == "closed" {
			continue
		}
		c := count[i.ID]
		t.Rows = append(t.Rows, []string{i.Fields["on"], recordkit.RefCell(VehicleRef, i.Fields["vehicle"]), i.Fields["form"],
			humanStatus(i.Status), strconv.Itoa(c[0]), strconv.Itoa(c[1]), strconv.Itoa(c[2])})
		t.IDs = append(t.IDs, i.ID)
	}
	return t, nil
}

func humanStatus(s string) string {
	switch s {
	case "in_progress":
		return "in progress"
	case "ready":
		return "ready to review"
	}
	return s
}
