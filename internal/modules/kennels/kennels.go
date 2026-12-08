// Package kennels is the pet care suite's boarding and daycare board
// (suites build, 2026-12-07): the business's runs, suites and condos, each
// stay booked in one (the pet, its owner, arrival and departure, feeding
// and medication instructions, vaccinations seen), with no two stays in a
// run on the same night but in a daycare group, which takes many pets a
// day, and the care log of each stay while the pet is in
// (fed, medication given, walked, an incident). Reports show today's board
// (arriving, in, leaving) and the arrivals of the next 7 days. A record
// module on internal/recordkit; a stay takes files (documents owner
// "kennels.stay"), such as a vaccination certificate.
package kennels

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "kennels"

// ArrivalDays is how far ahead the arrivals report looks.
const ArrivalDays = 7

// The care log entries.
const (
	Fed        = "Fed"
	Medication = "Medication given"
	Walk       = "Walk"
	Play       = "Play"
	Potty      = "Potty"
	Incident   = "Incident"
	Note       = "Note"
)

// DaycareGroup is the run type that takes many pets on a day.
const DaycareGroup = "Daycare group"

// staff are the roles that read and keep the board: the admin, the front
// desk, the pet care suite's attendant and the clinician.
var staff = recordkit.Roles(authz.RoleAdmin, authz.RoleFrontDesk, authz.RoleAttendant, authz.RoleClinician)

// holds is whether a stay holds its run: booked or checked in.
func holds(s recordkit.Record) bool { return s.Status == "booked" || s.Status == "checked_in" }

// Spec is the module.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Boarding", Read: staff, Write: staff,
		Kinds: []recordkit.Kind{
			{Name: "run", Label: "Run", Plural: "Runs and suites",
				Statuses: []string{"open", "closed"},
				Moves:    map[string][]string{"open": {"closed"}, "closed": {"open"}},
				Fields: []recordkit.Field{
					{Key: "name", Label: "Name", Type: recordkit.Text, Required: true, Max: 40, List: true, Hint: "Such as Run 4, or Cat condo B."},
					{Key: "type", Label: "Type", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"Kennel run", "Suite", "Cat condo", DaycareGroup, "Other"}},
					{Key: "size", Label: "Size", Type: recordkit.Choice, List: true, Choices: []string{"Small", "Medium", "Large", "Extra large", "Any"}},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: runRule},
			{Name: "stay", Label: "Stay", Plural: "Stays", Parent: "run", Documents: true, DayField: "arrive", EndField: "leave",
				Statuses: []string{"booked", "checked_in", "checked_out", "cancelled", "no_show"},
				Moves: map[string][]string{
					"booked":      {"checked_in", "cancelled", "no_show"},
					"checked_in":  {"checked_out"},
					"checked_out": {"checked_in"},
					"cancelled":   {"booked"},
					"no_show":     {"booked"},
				},
				Fields: []recordkit.Field{
					{Key: "owner", Label: "Owner", Type: recordkit.Ref, RefType: "customer", Required: true, List: true},
					{Key: "pet", Label: "Pet", Type: recordkit.Text, Required: true, Max: 60, List: true},
					{Key: "species", Label: "Species", Type: recordkit.Choice, Required: true, List: true, Choices: []string{"Dog", "Cat", "Other"}},
					{Key: "breed", Label: "Breed", Type: recordkit.Text, Max: 60},
					{Key: "arrive", Label: "Arrives", Type: recordkit.Date, Required: true, List: true},
					{Key: "leave", Label: "Leaves", Type: recordkit.Date, Required: true, List: true, Hint: "The same day for daycare."},
					{Key: "feeding", Label: "Feeding", Type: recordkit.LongText},
					{Key: "medication", Label: "Medication", Type: recordkit.LongText},
					{Key: "vaccines", Label: "Vaccinations seen", Type: recordkit.Bool, Hint: "Needed to check in."},
					{Key: "contact", Label: "Contact while away", Type: recordkit.Text, Max: 150},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: stayRule},
			{Name: "care", Label: "Care entry", Plural: "Care log", Parent: "stay", AppendOnly: true, NewestFirst: true, DayField: "on",
				Fields: []recordkit.Field{
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "time", Label: "Time", Type: recordkit.Text, Max: 5, List: true, Hint: "HH:MM"},
					{Key: "what", Label: "What", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{Fed, Medication, Walk, Play, Potty, Incident, Note}},
					{Key: "note", Label: "Note", Type: recordkit.Text, Max: 300, List: true},
					{Key: "by", Label: "By", Type: recordkit.Text, Max: 100},
				}, Rule: careRule},
		},
		Views: []recordkit.View{
			{Key: "today", Label: "Today's board", Hint: "Arriving today, in now, and leaving today.", Build: today},
			{Key: "arrivals", Label: "Arrivals", Hint: "Booked stays arriving in the next 7 days.", Build: arrivals},
		},
	}
}

// runRule keeps run names unique, any case, and keeps a daycare group a
// daycare group while two stays holding it share a day: as any other
// type it would hold the stays stayRule refuses.
func runRule(_ context.Context, c recordkit.Check) error {
	n := strings.ToUpper(strings.TrimSpace(c.New.Fields["name"]))
	for _, s := range c.Siblings {
		if strings.ToUpper(strings.TrimSpace(s.Fields["name"])) == n {
			return recordkit.ErrConflict
		}
	}
	if c.Old != nil && c.New.Fields["type"] != DaycareGroup {
		for i, a := range c.Children {
			if !holds(a) {
				continue
			}
			for _, b := range c.Children[i+1:] {
				if holds(b) && Overlap(a, b) {
					return recordkit.ErrConflict
				}
			}
		}
	}
	return nil
}

// nights is the days a stay holds its run, from arrive up to (not
// including) leave; a daycare stay holds its one day.
func nights(s recordkit.Record) (from, to string) {
	from, to = s.Fields["arrive"], s.Fields["leave"]
	if to <= from {
		to = recordkit.AddDays(from, 1)
	}
	return from, to
}

// Overlap is whether two stays hold the run on a same day.
func Overlap(a, b recordkit.Record) bool {
	af, at := nights(a)
	bf, bt := nights(b)
	return af < bt && bf < at
}

// stayRule: a stay leaves on or after it arrives; a new or rebooked stay
// needs an open run; no two stays holding a run share a night, but a
// daycare group takes many pets a day; a pet checks in only with its
// vaccinations seen.
func stayRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	if f["leave"] < f["arrive"] {
		return recordkit.ErrInvalid
	}
	if c.New.Status == "checked_in" && f["vaccines"] != "yes" {
		return recordkit.ErrInvalid
	}
	if c.New.Status == "booked" && (c.Old == nil || c.Old.Status != "booked") && c.Parent != nil && c.Parent.Status != "open" {
		return recordkit.ErrConflict
	}
	if holds(c.New) && (c.Parent == nil || c.Parent.Fields["type"] != DaycareGroup) {
		for _, s := range c.Siblings {
			if holds(s) && Overlap(c.New, s) {
				return recordkit.ErrConflict
			}
		}
	}
	return nil
}

// careRule: care is logged only while the pet is checked in, not in the
// future, and medication given and incidents say what.
func careRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	if f["on"] > c.Today {
		return recordkit.ErrInvalid
	}
	if (f["what"] == Medication || f["what"] == Incident) && f["note"] == "" {
		return recordkit.ErrInvalid
	}
	if t := f["time"]; t != "" && !clock(t) {
		return recordkit.ErrInvalid
	}
	if c.Parent == nil || c.Parent.Status != "checked_in" {
		return recordkit.ErrConflict
	}
	return nil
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

func loadBoard(in recordkit.ViewInput) (map[string]recordkit.Record, []recordkit.Record, error) {
	runs, err := in.Load("run")
	if err != nil {
		return nil, nil, err
	}
	stays, err := in.Load("stay")
	if err != nil {
		return nil, nil, err
	}
	byID := map[string]recordkit.Record{}
	for _, r := range runs {
		byID[r.ID] = r
	}
	return byID, stays, nil
}

func yes(v string) string {
	if strings.TrimSpace(v) != "" {
		return "yes"
	}
	return ""
}

func today(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	runs, stays, err := loadBoard(in)
	if err != nil {
		return recordkit.Table{}, err
	}
	type row struct {
		order int
		what  string
		s     recordkit.Record
	}
	var rows []row
	for _, s := range stays {
		switch {
		case s.Status == "booked" && s.Fields["arrive"] <= in.Today && s.Fields["leave"] >= in.Today:
			rows = append(rows, row{0, "arriving", s})
		case s.Status == "checked_in" && s.Fields["leave"] <= in.Today:
			rows = append(rows, row{2, "leaving", s})
		case s.Status == "checked_in":
			rows = append(rows, row{1, "in", s})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].order != rows[j].order {
			return rows[i].order < rows[j].order
		}
		return runs[rows[i].s.ParentID].Fields["name"] < runs[rows[j].s.ParentID].Fields["name"]
	})
	t := recordkit.Table{Title: "Today's board", Columns: []string{"", "Run", "Pet", "Species", "Owner", "Arrives", "Leaves", "Medication", "Feeding notes"}}
	for _, r := range rows {
		s := r.s
		t.Rows = append(t.Rows, []string{r.what, runs[s.ParentID].Fields["name"], s.Fields["pet"], s.Fields["species"],
			recordkit.RefCell("customer", s.Fields["owner"]), s.Fields["arrive"], s.Fields["leave"], yes(s.Fields["medication"]), yes(s.Fields["feeding"])})
		t.IDs = append(t.IDs, s.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " pets on the board."
	return t, nil
}

func arrivals(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	runs, stays, err := loadBoard(in)
	if err != nil {
		return recordkit.Table{}, err
	}
	limit := recordkit.AddDays(in.Today, ArrivalDays)
	var rows []recordkit.Record
	for _, s := range stays {
		if s.Status == "booked" && s.Fields["arrive"] >= in.Today && s.Fields["arrive"] <= limit {
			rows = append(rows, s)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Fields["arrive"] < rows[j].Fields["arrive"] })
	t := recordkit.Table{Title: "Arrivals in the next 7 days", Columns: []string{"Arrives", "Leaves", "Run", "Pet", "Species", "Owner", "Vaccinations seen"}}
	for _, s := range rows {
		t.Rows = append(t.Rows, []string{s.Fields["arrive"], s.Fields["leave"], runs[s.ParentID].Fields["name"], s.Fields["pet"],
			s.Fields["species"], recordkit.RefCell("customer", s.Fields["owner"]), s.Fields["vaccines"]})
		t.IDs = append(t.IDs, s.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " arrivals."
	return t, nil
}
