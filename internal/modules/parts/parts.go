// Package parts is the auto repair suite's parts inventory (suites build,
// 2026-12-07): the shop's own parts list and price book (its cost and its
// price, typed by the shop; no outside catalogue or labour guide), and
// every stock movement, received, used on a job, sold, returned or
// corrected, with the stock on hand never going below zero. Reports show
// what is at or below its reorder point and what the stock is worth at
// cost. A record module on internal/recordkit; it orders nothing from a
// supplier.
package parts

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "parts"

// Movement kinds, and the sign each takes.
const (
	Received   = "Received"
	UsedOnJob  = "Used on a job"
	Sold       = "Sold over the counter"
	ToSupplier = "Returned to supplier"
	FromCust   = "Customer return"
	Correction = "Count correction"
)

// Categories are offered in this order.
var Categories = []string{"Filters", "Brakes", "Fluids and chemicals", "Electrical", "Engine", "Suspension and steering",
	"Tires", "Exhaust", "Cooling", "Belts and hoses", "Wipers and lighting", "Shop supplies", "Other"}

var (
	shop   = recordkit.Roles(authz.RoleAdmin, authz.RoleFrontDesk, authz.RoleMaintenanceTech)
	office = recordkit.Roles(authz.RoleAdmin, authz.RoleFrontDesk)
)

// Spec is the module.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Parts", Read: shop, Write: office,
		Kinds: []recordkit.Kind{
			{Name: "part", Label: "Part", Plural: "Parts", GuardAll: true,
				Statuses: []string{"active", "discontinued"},
				Moves:    map[string][]string{"active": {"discontinued"}, "discontinued": {"active"}},
				Fields: []recordkit.Field{
					{Key: "number", Label: "Part number", Type: recordkit.Text, Required: true, Max: 40, List: true},
					{Key: "description", Label: "Description", Type: recordkit.Text, Required: true, Max: 120, List: true},
					{Key: "brand", Label: "Brand", Type: recordkit.Text, Max: 60, List: true},
					{Key: "category", Label: "Category", Type: recordkit.Choice, Choices: Categories, Required: true},
					{Key: "bin", Label: "Bin or shelf", Type: recordkit.Text, Max: 30, List: true},
					{Key: "unit", Label: "Sold by", Type: recordkit.Choice, Required: true,
						Choices: []string{"each", "pair", "set", "litre", "quart", "gallon", "box", "metre", "foot"}},
					{Key: "cost", Label: "Cost", Type: recordkit.Money},
					{Key: "price", Label: "Price", Type: recordkit.Money, List: true, Hint: "The shop's own price."},
					{Key: "core", Label: "Core charge", Type: recordkit.Money},
					{Key: "taxable", Label: "Taxable", Type: recordkit.Bool},
					{Key: "reorder_at", Label: "Reorder at", Type: recordkit.Int, Min: 0, Max: 100000},
					{Key: "reorder_qty", Label: "Reorder quantity", Type: recordkit.Int, Min: 0, Max: 100000},
					{Key: "supplier", Label: "Supplier", Type: recordkit.Text, Max: 100},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: partRule},
			{Name: "move", Label: "Stock movement", Plural: "Stock movements", Parent: "part", AppendOnly: true, NewestFirst: true,
				Write: shop, DayField: "on", QtyField: "qty",
				Fields: []recordkit.Field{
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "kind", Label: "Movement", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{Received, UsedOnJob, Sold, ToSupplier, FromCust, Correction}},
					{Key: "qty", Label: "Quantity", Type: recordkit.Int, Min: -100000, Max: 100000, Required: true, List: true,
						Hint: "Positive in, negative out. A correction is the difference counted."},
					{Key: "ref", Label: "Repair order or invoice", Type: recordkit.Text, Max: 40, List: true},
					{Key: "unit_cost", Label: "Unit cost", Type: recordkit.Money, Hint: "For stock received."},
					{Key: "note", Label: "Note", Type: recordkit.Text, Max: 200},
				}, Rule: moveRule},
		},
		Views: []recordkit.View{
			{Key: "low", Label: "To reorder", Hint: "Active parts at or below their reorder point.", Build: lowStock},
			{Key: "value", Label: "Stock value", Hint: "Stock on hand at cost, by category.", Build: stockValue},
		},
	}
}

// partRule keeps part numbers unique in the business, any case.
func partRule(_ context.Context, c recordkit.Check) error {
	n := strings.ToUpper(c.New.Fields["number"])
	for _, s := range c.Siblings {
		if strings.ToUpper(s.Fields["number"]) == n {
			return recordkit.ErrConflict
		}
	}
	return nil
}

// sign is the direction a movement kind must take: 1 in, -1 out, 0 either.
func sign(kind string) int {
	switch kind {
	case Received, FromCust:
		return 1
	case UsedOnJob, Sold, ToSupplier:
		return -1
	}
	return 0
}

// moveRule: each kind moves stock its own way, never by zero; a
// discontinued part receives nothing; stock on hand never goes below zero.
func moveRule(_ context.Context, c recordkit.Check) error {
	q := c.New.Int("qty")
	s := sign(c.New.Fields["kind"])
	if q == 0 || (s > 0 && q < 0) || (s < 0 && q > 0) {
		return recordkit.ErrInvalid
	}
	if c.New.Fields["on"] > c.Today {
		return recordkit.ErrInvalid
	}
	if c.Parent != nil && c.Parent.Status != "active" && q > 0 && c.New.Fields["kind"] == Received {
		return recordkit.ErrConflict
	}
	if OnHand(c.Siblings)+q < 0 {
		return recordkit.ErrConflict
	}
	return nil
}

// OnHand is the stock a part's movements leave.
func OnHand(moves []recordkit.Record) int64 {
	var n int64
	for _, m := range moves {
		n += m.Int("qty")
	}
	return n
}

func byPart(moves []recordkit.Record) map[string]int64 {
	out := map[string]int64{}
	for _, m := range moves {
		out[m.ParentID] += m.Int("qty")
	}
	return out
}

func lowStock(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	parts, err := in.Load("part")
	if err != nil {
		return recordkit.Table{}, err
	}
	moves, err := in.Load("move")
	if err != nil {
		return recordkit.Table{}, err
	}
	have := byPart(moves)
	var rows []recordkit.Record
	for _, p := range parts {
		if p.Status == "active" && p.Fields["reorder_at"] != "" && have[p.ID] <= p.Int("reorder_at") {
			rows = append(rows, p)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Fields["supplier"] != rows[j].Fields["supplier"] {
			return rows[i].Fields["supplier"] < rows[j].Fields["supplier"]
		}
		return rows[i].Fields["number"] < rows[j].Fields["number"]
	})
	t := recordkit.Table{Title: "Parts to reorder", Columns: []string{"Supplier", "Part number", "Description", "Bin", "On hand", "Reorder at", "Order"}}
	for _, p := range rows {
		t.Rows = append(t.Rows, []string{p.Fields["supplier"], p.Fields["number"], p.Fields["description"], p.Fields["bin"],
			strconv.FormatInt(have[p.ID], 10), p.Fields["reorder_at"], p.Fields["reorder_qty"]})
		t.IDs = append(t.IDs, p.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " parts to reorder."
	return t, nil
}

func stockValue(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	parts, err := in.Load("part")
	if err != nil {
		return recordkit.Table{}, err
	}
	moves, err := in.Load("move")
	if err != nil {
		return recordkit.Table{}, err
	}
	have := byPart(moves)
	type sum struct{ units, cost, retail int64 }
	by := map[string]*sum{}
	var total sum
	for _, p := range parts {
		n := have[p.ID]
		if n <= 0 {
			continue
		}
		s := by[p.Fields["category"]]
		if s == nil {
			s = &sum{}
			by[p.Fields["category"]] = s
		}
		s.units += n
		s.cost += n * p.Money("cost")
		s.retail += n * p.Money("price")
		total.units += n
		total.cost += n * p.Money("cost")
		total.retail += n * p.Money("price")
	}
	t := recordkit.Table{Title: "Stock value", Columns: []string{"Category", "Units", "At cost", "At price"}}
	for _, c := range Categories {
		if s := by[c]; s != nil {
			t.Rows = append(t.Rows, []string{c, strconv.FormatInt(s.units, 10), recordkit.MoneyText(s.cost), recordkit.MoneyText(s.retail)})
		}
	}
	t.Rows = append(t.Rows, []string{"All", strconv.FormatInt(total.units, 10), recordkit.MoneyText(total.cost), recordkit.MoneyText(total.retail)})
	return t, nil
}
