// Package volunteers is the nonprofit suite's volunteer rota (suites
// build, 2026-12-07): the organisation's teams, each team's shifts (the
// date, the hours, the place and how many people are needed), and who
// signed up for each shift and whether they came, with nobody on a shift
// twice and no shift taking more people than it needs. Reports list the
// coming shifts still short of people and each volunteer's hours this
// year. A record module on internal/recordkit; the volunteers are the
// organisation's own contacts (customer records).
package volunteers

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "volunteers"

var office = recordkit.Roles(authz.RoleAdmin, authz.RoleFrontDesk)

// takes is whether a signup takes a place on its shift.
func takes(s recordkit.Record) bool { return s.Status == "signed_up" || s.Status == "attended" }

// Spec is the module.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Volunteers", Read: office, Write: office,
		Kinds: []recordkit.Kind{
			{Name: "team", Label: "Team", Plural: "Teams",
				Statuses: []string{"active", "archived"},
				Moves:    map[string][]string{"active": {"archived"}, "archived": {"active"}},
				Fields: []recordkit.Field{
					{Key: "name", Label: "Team", Type: recordkit.Text, Required: true, Max: 80, List: true, Hint: "Such as Food bank, or Front of house."},
					{Key: "lead", Label: "Lead", Type: recordkit.Text, Max: 100, List: true},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: teamRule},
			{Name: "shift", Label: "Shift", Plural: "Shifts", Parent: "team", DayField: "on", QtyField: "needed",
				Statuses: []string{"open", "done", "cancelled"},
				Moves:    map[string][]string{"open": {"done", "cancelled"}, "done": {"open"}, "cancelled": {"open"}},
				Fields: []recordkit.Field{
					{Key: "title", Label: "Shift", Type: recordkit.Text, Required: true, Max: 100, List: true},
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "start", Label: "Starts", Type: recordkit.Text, Required: true, Max: 5, List: true, Hint: "HH:MM"},
					{Key: "end", Label: "Ends", Type: recordkit.Text, Required: true, Max: 5, List: true, Hint: "HH:MM"},
					{Key: "place", Label: "Where", Type: recordkit.Text, Max: 150},
					{Key: "needed", Label: "People needed", Type: recordkit.Int, Min: 1, Max: 500, Required: true, List: true},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: shiftRule},
			{Name: "signup", Label: "Signup", Plural: "Signups", Parent: "shift",
				Statuses: []string{"signed_up", "attended", "no_show", "cancelled"},
				Moves: map[string][]string{
					"signed_up": {"attended", "no_show", "cancelled"},
					"attended":  {"signed_up"},
					"no_show":   {"signed_up"},
					"cancelled": {"signed_up"},
				},
				Fields: []recordkit.Field{
					{Key: "volunteer", Label: "Volunteer", Type: recordkit.Ref, RefType: "customer", Required: true, List: true},
					{Key: "task", Label: "Task", Type: recordkit.Text, Max: 100, List: true},
					{Key: "hours", Label: "Hours", Type: recordkit.Money, List: true, Hint: "Leave blank for the shift's length."},
					{Key: "notes", Label: "Notes", Type: recordkit.Text, Max: 300},
				}, Rule: signupRule},
		},
		Views: []recordkit.View{
			{Key: "gaps", Label: "Shifts short of people", Hint: "Open shifts from today on with fewer people than needed.", Build: gaps},
			{Key: "hours", Label: "Volunteer hours", Hint: "Each volunteer's shifts attended and hours this year.", Build: hours},
		},
	}
}

// teamRule keeps team names unique, any case.
func teamRule(_ context.Context, c recordkit.Check) error {
	n := strings.ToUpper(strings.TrimSpace(c.New.Fields["name"]))
	for _, s := range c.Siblings {
		if strings.ToUpper(strings.TrimSpace(s.Fields["name"])) == n {
			return recordkit.ErrConflict
		}
	}
	return nil
}

// Minutes is an HH:MM clock time as minutes after midnight, -1 for a
// malformed one: two ASCII digits, a colon and two ASCII digits, no sign.
func Minutes(t string) int {
	if len(t) != 5 || t[2] != ':' {
		return -1
	}
	for _, i := range []int{0, 1, 3, 4} {
		if t[i] < '0' || t[i] > '9' {
			return -1
		}
	}
	h, err1 := strconv.Atoi(t[:2])
	m, err2 := strconv.Atoi(t[3:])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return -1
	}
	return h*60 + m
}

// shiftRule: a shift starts and ends on clock times, the end after the
// start; a new shift goes on an active team. A change to a shift keeps its
// signups (the kit's Children, read under their lock) whole: needed is
// never lowered below the people signed up or attended, and once anyone
// has attended, the date never moves past today.
func shiftRule(_ context.Context, c recordkit.Check) error {
	s, e := Minutes(c.New.Fields["start"]), Minutes(c.New.Fields["end"])
	if s < 0 || e <= s {
		return recordkit.ErrInvalid
	}
	if c.Old == nil {
		if c.Parent != nil && c.Parent.Status != "active" {
			return recordkit.ErrConflict
		}
		return nil
	}
	var taken int64
	attended := false
	for _, u := range c.Children {
		if u.Kind != "signup" {
			continue
		}
		if takes(u) {
			taken++
		}
		attended = attended || u.Status == "attended"
	}
	if needed := c.New.Int("needed"); needed < c.Old.Int("needed") && needed < taken {
		return recordkit.ErrConflict
	}
	if on := c.New.Fields["on"]; attended && on != c.Old.Fields["on"] && on > c.Today {
		return recordkit.ErrConflict
	}
	return nil
}

// signupRule: a volunteer is on a shift once; a shift takes no more people
// than it needs and none once cancelled or done; attendance is marked on
// or after the shift's day; hours are at most 24.
func signupRule(_ context.Context, c recordkit.Check) error {
	if h := c.New.Money("hours"); h > 2400 {
		return recordkit.ErrInvalid
	}
	if c.Parent == nil {
		return recordkit.ErrInternal
	}
	if c.New.Status == "attended" && c.Parent.Fields["on"] > c.Today {
		return recordkit.ErrConflict
	}
	if !takes(c.New) {
		return nil
	}
	newPlace := c.Old == nil || !takes(*c.Old)
	if newPlace && c.Parent.Status != "open" {
		return recordkit.ErrConflict
	}
	n := 1
	for _, s := range c.Siblings {
		if !takes(s) {
			continue
		}
		if s.Fields["volunteer"] == c.New.Fields["volunteer"] {
			return recordkit.ErrConflict
		}
		n++
	}
	if newPlace && int64(n) > c.Parent.Int("needed") {
		return recordkit.ErrConflict
	}
	return nil
}

func gaps(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	teams, err := in.Load("team")
	if err != nil {
		return recordkit.Table{}, err
	}
	shifts, err := in.Load("shift")
	if err != nil {
		return recordkit.Table{}, err
	}
	signups, err := in.Load("signup")
	if err != nil {
		return recordkit.Table{}, err
	}
	teamName := map[string]string{}
	for _, t := range teams {
		teamName[t.ID] = t.Fields["name"]
	}
	have := map[string]int64{}
	for _, s := range signups {
		if takes(s) {
			have[s.ParentID]++
		}
	}
	var rows []recordkit.Record
	for _, s := range shifts {
		if s.Status == "open" && s.Fields["on"] >= in.Today && have[s.ID] < s.Int("needed") {
			rows = append(rows, s)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Fields["on"] != rows[j].Fields["on"] {
			return rows[i].Fields["on"] < rows[j].Fields["on"]
		}
		return rows[i].Fields["start"] < rows[j].Fields["start"]
	})
	t := recordkit.Table{Title: "Shifts short of people", Columns: []string{"Date", "Time", "Team", "Shift", "Needed", "Signed up", "Short"}}
	var short int64
	for _, s := range rows {
		gap := s.Int("needed") - have[s.ID]
		short += gap
		t.Rows = append(t.Rows, []string{s.Fields["on"], s.Fields["start"] + " to " + s.Fields["end"], teamName[s.ParentID], s.Fields["title"],
			s.Fields["needed"], strconv.FormatInt(have[s.ID], 10), strconv.FormatInt(gap, 10)})
		t.IDs = append(t.IDs, s.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " shifts short of " + strconv.FormatInt(short, 10) + " people."
	return t, nil
}

func hours(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	shifts, err := in.Load("shift")
	if err != nil {
		return recordkit.Table{}, err
	}
	signups, err := in.Load("signup")
	if err != nil {
		return recordkit.Table{}, err
	}
	year := in.Today[:4]
	byID := map[string]recordkit.Record{}
	for _, s := range shifts {
		byID[s.ID] = s
	}
	type sum struct {
		shifts int
		hours  int64 // hundredths
	}
	by := map[string]*sum{}
	var total int64
	for _, u := range signups {
		s, ok := byID[u.ParentID]
		if !ok || u.Status != "attended" || !strings.HasPrefix(s.Fields["on"], year) {
			continue
		}
		h := u.Money("hours")
		if u.Fields["hours"] == "" {
			h = int64(Minutes(s.Fields["end"])-Minutes(s.Fields["start"])) * 100 / 60
		}
		x := by[u.Fields["volunteer"]]
		if x == nil {
			x = &sum{}
			by[u.Fields["volunteer"]] = x
		}
		x.shifts++
		x.hours += h
		total += h
	}
	ids := make([]string, 0, len(by))
	for id := range by {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if by[ids[i]].hours != by[ids[j]].hours {
			return by[ids[i]].hours > by[ids[j]].hours
		}
		return ids[i] < ids[j]
	})
	t := recordkit.Table{Title: "Volunteer hours, " + year, Columns: []string{"Volunteer", "Shifts attended", "Hours"}}
	for _, id := range ids {
		t.Rows = append(t.Rows, []string{recordkit.RefCell("customer", id), strconv.Itoa(by[id].shifts), recordkit.MoneyText(by[id].hours)})
	}
	t.Note = strconv.Itoa(len(ids)) + " volunteers, " + recordkit.MoneyText(total) + " hours."
	return t, nil
}
