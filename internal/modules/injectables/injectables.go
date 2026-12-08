// Package injectables is the med spa suite's injectable product log (suites
// build, 2026-12-07): each product the practice uses (a neurotoxin, a
// filler), each lot received with its lot number, expiry date and units,
// and every use of a lot, administered to a client in a treatment area,
// wasted, returned or corrected, so a lot's balance never goes below zero,
// on any day in date order (a lot's quantity received is fixed once
// saved; a recount is a count correction), nothing is given from an
// expired, quarantined or recalled lot, and a recall can be traced to
// every client who received that lot: recalled is final, so a recalled
// lot's stock leaves by a use (wasted or returned) and the lot stays on
// the recall trace. Reports list lots expiring within 60 days, the stock
// on hand and the recall trace. A record module on internal/recordkit; it
// orders and reports nothing outside the practice.
package injectables

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "injectables"

// The kinds of use of a lot.
const (
	Administered = "Administered"
	Wasted       = "Wasted"
	Returned     = "Returned to supplier"
	Correction   = "Count correction"
)

// ExpiringDays is how far ahead the expiring report looks.
const ExpiringDays = 60

var clinical = recordkit.Roles(authz.RoleAdmin, authz.RoleClinician)

// Spec is the module.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Injectables", Read: clinical, Write: clinical,
		Kinds: []recordkit.Kind{
			{Name: "product", Label: "Product", Plural: "Products",
				Statuses: []string{"active", "discontinued"},
				Moves:    map[string][]string{"active": {"discontinued"}, "discontinued": {"active"}},
				Fields: []recordkit.Field{
					{Key: "name", Label: "Product", Type: recordkit.Text, Required: true, Max: 100, List: true},
					{Key: "maker", Label: "Maker", Type: recordkit.Text, Max: 100, List: true},
					{Key: "type", Label: "Type", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"Neurotoxin", "Dermal filler", "Biostimulator", "Skin booster", "Other"}},
					{Key: "unit", Label: "Counted in", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"units", "mL", "syringes", "vials"}},
					{Key: "storage", Label: "Storage", Type: recordkit.Text, Max: 150, Hint: "Such as refrigerate at 2 to 8 C."},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}},
			{Name: "lot", Label: "Lot", Plural: "Lots", Parent: "product", DayField: "received", EndField: "expires", QtyField: "qty",
				Statuses: []string{"available", "quarantined", "used_up", "recalled", "discarded"},
				// recalled and discarded are final: a recalled lot never
				// leaves the recall trace.
				Moves: map[string][]string{
					"available":   {"quarantined", "used_up", "discarded"},
					"quarantined": {"available", "recalled", "discarded"},
					"used_up":     {"available"},
				},
				Fields: []recordkit.Field{
					{Key: "number", Label: "Lot number", Type: recordkit.Text, Required: true, Max: 40, List: true},
					{Key: "received", Label: "Received", Type: recordkit.Date, Required: true, List: true},
					{Key: "expires", Label: "Expires", Type: recordkit.Date, Required: true, List: true},
					{Key: "qty", Label: "Quantity received", Type: recordkit.Int, Min: 1, Max: 1000000, Required: true, List: true},
					{Key: "supplier", Label: "Supplier", Type: recordkit.Text, Max: 100},
					{Key: "invoice", Label: "Invoice", Type: recordkit.Text, Max: 40},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: lotRule},
			{Name: "use", Label: "Use", Plural: "Uses", Parent: "lot", AppendOnly: true, NewestFirst: true, DayField: "on", QtyField: "qty",
				Fields: []recordkit.Field{
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "kind", Label: "Use", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{Administered, Wasted, Returned, Correction}},
					{Key: "qty", Label: "Quantity", Type: recordkit.Int, Min: -100000, Max: 100000, Required: true, List: true,
						Hint: "In the product's units. A correction is the difference counted: negative when short."},
					{Key: "client", Label: "Client", Type: recordkit.Ref, RefType: "customer", List: true, Hint: "For a use administered."},
					{Key: "area", Label: "Treatment area", Type: recordkit.Text, Max: 100, List: true},
					{Key: "by", Label: "By", Type: recordkit.Text, Max: 100},
					{Key: "note", Label: "Note", Type: recordkit.Text, Max: 200},
				}, Rule: useRule},
		},
		Views: []recordkit.View{
			{Key: "expiring", Label: "Expiring lots", Hint: "Lots with stock left that expire within 60 days, or have expired.", Build: expiring},
			{Key: "stock", Label: "Stock on hand", Hint: "Each product's units in available lots.", Build: stock},
			{Key: "recall", Label: "Recall trace", Hint: "Every client given product from a quarantined or recalled lot.", Build: recall},
		},
	}
}

// lotRule: a lot number is used once a product, a lot expires after it is
// received, and its quantity received never changes once saved (its uses
// are counted against it; a recount is a count correction use).
func lotRule(_ context.Context, c recordkit.Check) error {
	if c.New.Fields["expires"] <= c.New.Fields["received"] || c.New.Fields["received"] > c.Today {
		return recordkit.ErrInvalid
	}
	if c.Old != nil && c.Old.Int("qty") != c.New.Int("qty") {
		return recordkit.ErrConflict
	}
	n := strings.ToUpper(c.New.Fields["number"])
	for _, s := range c.Siblings {
		if strings.ToUpper(s.Fields["number"]) == n {
			return recordkit.ErrConflict
		}
	}
	return nil
}

// Effect is the change a use makes to a lot's balance.
func Effect(u recordkit.Record) int64 {
	q := u.Int("qty")
	if u.Fields["kind"] == Correction {
		return q
	}
	return -q
}

// Balance is a lot's units left after its uses.
func Balance(lot recordkit.Record, uses []recordkit.Record) int64 {
	n := lot.Int("qty")
	for _, u := range uses {
		n += Effect(u)
	}
	return n
}

// sortUses orders a lot's uses by date, then creation, then id: the order
// the store lists them in and the order the balance runs in.
func sortUses(us []recordkit.Record) {
	sort.SliceStable(us, func(i, j int) bool {
		a, b := us[i], us[j]
		if a.Fields["on"] != b.Fields["on"] {
			return a.Fields["on"] < b.Fields["on"]
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
}

// balanceHolds reports whether the lot's running balance, its uses and
// next taken in date order, stays at or above zero from next on. The days
// before next are not changed by it, so they are not its to refuse.
func balanceHolds(lot recordkit.Record, uses []recordkit.Record, next recordkit.Record) bool {
	all := append(append([]recordkit.Record{}, uses...), next)
	sortUses(all)
	n, from := lot.Int("qty"), false
	for _, u := range all {
		n += Effect(u)
		from = from || u.ID == next.ID
		if from && n < 0 {
			return false
		}
	}
	return true
}

// useRule: a use is not in the future, its quantity is above zero (a
// correction's is not zero), a use administered names a client and is
// given from an available lot on or before its expiry, nothing is wasted
// or returned from a lot used up or discarded, and the balance, run in
// date order, never goes below zero from the use's day on.
func useRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	q := c.New.Int("qty")
	if f["on"] > c.Today || q == 0 || (f["kind"] != Correction && q < 0) {
		return recordkit.ErrInvalid
	}
	if f["kind"] == Administered && f["client"] == "" {
		return recordkit.ErrInvalid
	}
	if f["kind"] != Administered && f["client"] != "" {
		return recordkit.ErrInvalid
	}
	if c.Parent == nil {
		return recordkit.ErrInternal
	}
	switch st := c.Parent.Status; f["kind"] {
	case Administered:
		if st != "available" {
			return recordkit.ErrConflict
		}
	case Wasted, Returned:
		if st == "used_up" || st == "discarded" {
			return recordkit.ErrConflict
		}
	}
	if f["kind"] == Administered && f["on"] > c.Parent.Fields["expires"] {
		return recordkit.ErrConflict
	}
	if !balanceHolds(*c.Parent, c.Siblings, c.New) {
		return recordkit.ErrConflict
	}
	return nil
}

type loaded struct {
	products map[string]recordkit.Record
	lots     []recordkit.Record
	uses     map[string][]recordkit.Record
}

func load(in recordkit.ViewInput) (loaded, error) {
	ps, err := in.Load("product")
	if err != nil {
		return loaded{}, err
	}
	ls, err := in.Load("lot")
	if err != nil {
		return loaded{}, err
	}
	us, err := in.Load("use")
	if err != nil {
		return loaded{}, err
	}
	out := loaded{products: map[string]recordkit.Record{}, lots: ls, uses: map[string][]recordkit.Record{}}
	for _, p := range ps {
		out.products[p.ID] = p
	}
	for _, u := range us {
		out.uses[u.ParentID] = append(out.uses[u.ParentID], u)
	}
	return out, nil
}

func expiring(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	d, err := load(in)
	if err != nil {
		return recordkit.Table{}, err
	}
	limit := recordkit.AddDays(in.Today, ExpiringDays)
	var rows []recordkit.Record
	for _, l := range d.lots {
		if (l.Status == "available" || l.Status == "quarantined") && l.Fields["expires"] <= limit && Balance(l, d.uses[l.ID]) > 0 {
			rows = append(rows, l)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Fields["expires"] < rows[j].Fields["expires"] })
	t := recordkit.Table{Title: "Lots expiring within 60 days", Columns: []string{"Expires", "Product", "Lot", "Left", "Status", "State"}}
	for _, l := range rows {
		p := d.products[l.ParentID]
		state := "expires soon"
		if l.Fields["expires"] < in.Today {
			state = "expired: do not use"
		}
		t.Rows = append(t.Rows, []string{l.Fields["expires"], p.Fields["name"], l.Fields["number"],
			strconv.FormatInt(Balance(l, d.uses[l.ID]), 10) + " " + p.Fields["unit"], l.Status, state})
		t.IDs = append(t.IDs, l.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " lots."
	return t, nil
}

func stock(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	d, err := load(in)
	if err != nil {
		return recordkit.Table{}, err
	}
	type sum struct {
		lots   int
		units  int64
		expiry string
	}
	by := map[string]*sum{}
	for _, l := range d.lots {
		if l.Status != "available" || l.Fields["expires"] < in.Today {
			continue
		}
		b := Balance(l, d.uses[l.ID])
		if b <= 0 {
			continue
		}
		s := by[l.ParentID]
		if s == nil {
			s = &sum{}
			by[l.ParentID] = s
		}
		s.lots++
		s.units += b
		if s.expiry == "" || l.Fields["expires"] < s.expiry {
			s.expiry = l.Fields["expires"]
		}
	}
	var ids []string
	for id, p := range d.products {
		if p.Status == "active" || by[id] != nil {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return d.products[ids[i]].Fields["name"] < d.products[ids[j]].Fields["name"] })
	t := recordkit.Table{Title: "Stock on hand", Columns: []string{"Product", "Type", "Usable lots", "On hand", "Next expiry"}}
	for _, id := range ids {
		p, s := d.products[id], by[id]
		if s == nil {
			s = &sum{}
		}
		t.Rows = append(t.Rows, []string{p.Fields["name"], p.Fields["type"], strconv.Itoa(s.lots),
			strconv.FormatInt(s.units, 10) + " " + p.Fields["unit"], s.expiry})
		t.IDs = append(t.IDs, id)
	}
	return t, nil
}

func recall(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	d, err := load(in)
	if err != nil {
		return recordkit.Table{}, err
	}
	t := recordkit.Table{Title: "Recall trace", Columns: []string{"Product", "Lot", "Lot status", "Given on", "Client", "Area", "Quantity", "By"}}
	var lots []recordkit.Record
	for _, l := range d.lots {
		if l.Status == "quarantined" || l.Status == "recalled" {
			lots = append(lots, l)
		}
	}
	sort.SliceStable(lots, func(i, j int) bool { return lots[i].Fields["number"] < lots[j].Fields["number"] })
	clients := map[string]bool{}
	for _, l := range lots {
		p := d.products[l.ParentID]
		us := append([]recordkit.Record{}, d.uses[l.ID]...)
		sort.SliceStable(us, func(i, j int) bool { return us[i].Fields["on"] < us[j].Fields["on"] })
		for _, u := range us {
			if u.Fields["kind"] != Administered {
				continue
			}
			clients[u.Fields["client"]] = true
			t.Rows = append(t.Rows, []string{p.Fields["name"], l.Fields["number"], l.Status, u.Fields["on"],
				recordkit.RefCell("customer", u.Fields["client"]), u.Fields["area"], u.Fields["qty"] + " " + p.Fields["unit"], u.Fields["by"]})
			t.IDs = append(t.IDs, l.ID)
		}
	}
	t.Note = strconv.Itoa(len(clients)) + " clients given product from " + strconv.Itoa(len(lots)) + " quarantined or recalled lots."
	return t, nil
}
