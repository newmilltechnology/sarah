// Package credentials is the staff credential register (suites build,
// 2026-12-07) for the suites whose staff must hold current papers, home
// care above all: each staff member's licences, registrations, CPR and
// first aid, background checks, TB tests, immunizations, driver's licence
// and vehicle insurance, and training, with issue and expiry dates.
// Reports list what has expired or expires within 60 days, and the whole
// register by person. A record module on internal/recordkit; a credential
// takes files (documents owner "credentials.credential"), such as a copy
// of the certificate. It verifies nothing with an issuer: the office
// enters what it has seen.
package credentials

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "credentials"

// ExpiringDays is how far ahead the expiring report looks.
const ExpiringDays = 60

// Types are the kinds of credential, in the order offered.
var Types = []string{"Professional licence", "Registration", "CPR and first aid", "Background check", "TB test", "Immunization",
	"Driver's licence", "Vehicle insurance", "Training", "Other"}

var (
	office = recordkit.Roles(authz.RoleAdmin, authz.RoleFrontDesk)
	admin  = recordkit.Roles(authz.RoleAdmin)
)

// Spec is the module. "expires" is not the kit's EndField: the kit keeps
// no end date without its day, and a credential may carry an expiry with
// no issue date (a TB test result, a licence whose issue date the office
// does not have). It is sealed with the other fields; credentialRule
// keeps it after "issued" when both are set.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Staff credentials", Read: office, Write: admin,
		Kinds: []recordkit.Kind{
			{Name: "credential", Label: "Credential", Plural: "Credentials", Documents: true, DayField: "issued",
				Statuses: []string{"active", "archived"},
				Moves:    map[string][]string{"active": {"archived"}, "archived": {"active"}},
				Fields: []recordkit.Field{
					{Key: "person", Label: "Staff member", Type: recordkit.Text, Required: true, Max: 100, List: true},
					{Key: "type", Label: "Type", Type: recordkit.Choice, Required: true, List: true, Choices: Types},
					{Key: "name", Label: "Credential", Type: recordkit.Text, Max: 120, List: true, Hint: "Such as Registered Nurse, or Level C first aid."},
					{Key: "issuer", Label: "Issued by", Type: recordkit.Text, Max: 120},
					{Key: "number", Label: "Number", Type: recordkit.Text, Max: 40},
					{Key: "issued", Label: "Issued", Type: recordkit.Date, List: true},
					{Key: "expires", Label: "Expires", Type: recordkit.Date, List: true, Hint: "Blank when it does not expire."},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}, Rule: credentialRule},
		},
		Views: []recordkit.View{
			{Key: "expiring", Label: "Expiring", Hint: "Active credentials expired, or expiring within 60 days.", Build: expiring},
			{Key: "register", Label: "Register", Hint: "Every active credential, by staff member.", Build: register},
		},
	}
}

// credentialRule: a credential is not issued in the future, and, when it
// has both dates, expires after it is issued. Either date may be blank.
func credentialRule(_ context.Context, c recordkit.Check) error {
	f := c.New.Fields
	if f["issued"] > c.Today || (f["expires"] != "" && f["issued"] != "" && f["expires"] <= f["issued"]) {
		return recordkit.ErrInvalid
	}
	return nil
}

// State is a credential's standing on today: "expired", "expires in N
// days", "current", or "no expiry".
func State(today, expires string) string {
	if expires == "" {
		return "no expiry"
	}
	a, ok1 := recordkit.ParseDate(today)
	b, ok2 := recordkit.ParseDate(expires)
	if !ok1 || !ok2 {
		return ""
	}
	days := int(b.Sub(a).Hours() / 24)
	switch {
	case days < 0:
		return "expired"
	case days == 0:
		return "expires today"
	case days == 1:
		return "expires tomorrow"
	case days <= ExpiringDays:
		return "expires in " + strconv.Itoa(days) + " days"
	}
	return "current"
}

func label(c recordkit.Record) string {
	if c.Fields["name"] != "" {
		return c.Fields["type"] + ": " + c.Fields["name"]
	}
	return c.Fields["type"]
}

func expiring(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	cs, err := in.Load("credential")
	if err != nil {
		return recordkit.Table{}, err
	}
	limit := recordkit.AddDays(in.Today, ExpiringDays)
	var rows []recordkit.Record
	for _, c := range cs {
		if e := c.Fields["expires"]; c.Status == "active" && e != "" && e <= limit {
			rows = append(rows, c)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Fields["expires"] < rows[j].Fields["expires"] })
	t := recordkit.Table{Title: "Credentials expired or expiring", Columns: []string{"Expires", "State", "Staff member", "Credential", "Issued by"}}
	for _, c := range rows {
		t.Rows = append(t.Rows, []string{c.Fields["expires"], State(in.Today, c.Fields["expires"]), c.Fields["person"], label(c), c.Fields["issuer"]})
		t.IDs = append(t.IDs, c.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " credentials."
	return t, nil
}

func register(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	cs, err := in.Load("credential")
	if err != nil {
		return recordkit.Table{}, err
	}
	var rows []recordkit.Record
	for _, c := range cs {
		if c.Status == "active" {
			rows = append(rows, c)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := strings.ToLower(rows[i].Fields["person"]), strings.ToLower(rows[j].Fields["person"])
		if a != b {
			return a < b
		}
		return rows[i].Fields["type"] < rows[j].Fields["type"]
	})
	t := recordkit.Table{Title: "Credential register", Columns: []string{"Staff member", "Credential", "Issued", "Expires", "State"}}
	people := map[string]bool{}
	for _, c := range rows {
		people[strings.ToLower(c.Fields["person"])] = true
		t.Rows = append(t.Rows, []string{c.Fields["person"], label(c), c.Fields["issued"], c.Fields["expires"], State(in.Today, c.Fields["expires"])})
		t.IDs = append(t.IDs, c.ID)
	}
	t.Note = strconv.Itoa(len(rows)) + " credentials for " + strconv.Itoa(len(people)) + " staff."
	return t, nil
}
