// Package conflicts is the law suite's conflict check (suites build,
// 2026-12-07): the firm's list of parties, clients, former clients,
// opposing parties and their counsel, witnesses and related people, each
// with any other names they go by and the matter they came from, and the
// record of every check run before taking on a new matter: the names
// searched, what the check found, and the decision, cleared, a conflict,
// or a conflict waived with the clients' written consent noted. The
// "matches" report sets every open check's names against the party list.
// A record module on internal/recordkit. It finds possible matches for a
// lawyer to judge; it decides nothing.
package conflicts

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/recordkit"
)

// ModuleName is the module's name.
const ModuleName = "conflicts"

// How a searched name matched a party.
const (
	Exact   = "same name"
	Partial = "all words found"
)

var firm = recordkit.Roles(authz.RoleAdmin, authz.RoleClinician, authz.RoleFrontDesk)

// Spec is the module.
func Spec() recordkit.Spec {
	return recordkit.Spec{Module: ModuleName, Label: "Conflict checks", Read: firm, Write: firm,
		Kinds: []recordkit.Kind{
			{Name: "party", Label: "Party", Plural: "Parties", DayField: "since",
				Statuses: []string{"active", "archived"},
				Moves:    map[string][]string{"active": {"archived"}, "archived": {"active"}},
				Fields: []recordkit.Field{
					{Key: "name", Label: "Name", Type: recordkit.Text, Required: true, Max: 150, List: true,
						Hint: "A person or an organisation."},
					{Key: "aliases", Label: "Other names", Type: recordkit.LongText, Max: 2000,
						Hint: "One a line: a former name, a trade name, a parent or subsidiary."},
					{Key: "role", Label: "Role", Type: recordkit.Choice, Required: true, List: true,
						Choices: []string{"Client", "Former client", "Opposing party", "Opposing counsel", "Witness", "Related party",
							"Prospective client", "Other"}},
					{Key: "client", Label: "Client record", Type: recordkit.Ref, RefType: "customer",
						Hint: "When the party is one of the firm's clients."},
					{Key: "matter", Label: "Matter", Type: recordkit.Text, Max: 150, List: true},
					{Key: "since", Label: "Since", Type: recordkit.Date},
					{Key: "notes", Label: "Notes", Type: recordkit.LongText},
				}},
			{Name: "check", Label: "Conflict check", Plural: "Conflict checks", DayField: "on", NewestFirst: true,
				Statuses: []string{"open", "cleared", "conflict", "waived"},
				Moves: map[string][]string{"open": {"cleared", "conflict"}, "conflict": {"waived", "open"},
					"cleared": {"open"}},
				Fields: []recordkit.Field{
					{Key: "on", Label: "Date", Type: recordkit.Date, Required: true, List: true},
					{Key: "matter", Label: "Prospective matter", Type: recordkit.Text, Required: true, Max: 150, List: true},
					{Key: "names", Label: "Names to check", Type: recordkit.LongText, Required: true, Max: 4000,
						Hint: "One a line: the client, every other party, their counsel, related people and companies."},
					{Key: "by", Label: "Checked by", Type: recordkit.Text, Max: 100, List: true},
					{Key: "decision", Label: "Decision note", Type: recordkit.LongText,
						Hint: "Why it was cleared, or what the conflict is."},
					{Key: "waiver", Label: "Waiver", Type: recordkit.LongText,
						Hint: "Who consented in writing, and when; needed to mark a conflict waived."},
				}, Rule: checkRule},
		},
		Views: []recordkit.View{
			{Key: "matches", Label: "Possible matches", Hint: "Every open check's names set against the party list.", Build: matches},
		},
	}
}

// checkRule: a decided check is kept as it was decided, so its fields
// change only while it is open or a conflict; a waiver is written before a
// conflict is marked waived; a check is not dated in the future.
func checkRule(_ context.Context, c recordkit.Check) error {
	if c.New.Fields["on"] > c.Today {
		return recordkit.ErrInvalid
	}
	if c.New.Status == "waived" && c.New.Fields["waiver"] == "" {
		return recordkit.ErrInvalid
	}
	if c.Old != nil && (c.Old.Status == "cleared" || c.Old.Status == "waived") && !sameFields(c.Old.Fields, c.New.Fields) {
		return recordkit.ErrConflict
	}
	return nil
}

func sameFields(a, b map[string]string) bool {
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	for k, v := range b {
		if a[k] != v {
			return false
		}
	}
	return true
}

// words is a name as lower-case words, punctuation dropped.
func words(name string) []string {
	return strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// lines is a field of one name a line, blank lines dropped.
func lines(v string) []string {
	var out []string
	for _, l := range strings.Split(v, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// Match says how a searched name matches one of a party's names: the same
// words in the same order, or every word of the shorter found in the
// longer; "" for no match. Single letters count only in an exact match:
// they are dropped, and a repeated word counts once, before the words are
// counted and compared, so an initial in either name neither blocks a
// match nor decides which name is the shorter, and the result does not
// depend on the order of the names.
func Match(searched, party string) string {
	a, b := words(searched), words(party)
	if len(a) == 0 || len(b) == 0 {
		return ""
	}
	if strings.Join(a, " ") == strings.Join(b, " ") {
		return Exact
	}
	aa, bb := longWords(a), longWords(b)
	if len(aa) == 0 || len(bb) == 0 {
		return ""
	}
	if len(aa) > len(bb) {
		aa, bb = bb, aa
	}
	have := map[string]bool{}
	for _, w := range bb {
		have[w] = true
	}
	for _, w := range aa {
		if !have[w] {
			return ""
		}
	}
	return Partial
}

// longWords is ws without its single letters, each word once: a name that
// repeats a word ("SYNTH Mohamed Mohamed") is the set of its words, so the
// shorter of two names is the one with fewer different words.
func longWords(ws []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range ws {
		if len([]rune(w)) >= 2 && !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

// Hit is one possible match.
type Hit struct {
	Searched string
	Party    recordkit.Record
	Name     string // the party's name or other name that matched
	How      string
}

// Matches sets names against the parties, each party at most once a name.
func Matches(names []string, parties []recordkit.Record) []Hit {
	var out []Hit
	for _, n := range names {
		for _, p := range parties {
			for _, pn := range append([]string{p.Fields["name"]}, lines(p.Fields["aliases"])...) {
				if how := Match(n, pn); how != "" {
					out = append(out, Hit{Searched: n, Party: p, Name: pn, How: how})
					break
				}
			}
		}
	}
	return out
}

func matches(_ context.Context, in recordkit.ViewInput) (recordkit.Table, error) {
	parties, err := in.Load("party")
	if err != nil {
		return recordkit.Table{}, err
	}
	checks, err := in.Load("check")
	if err != nil {
		return recordkit.Table{}, err
	}
	sort.SliceStable(checks, func(i, j int) bool { return checks[i].Fields["on"] > checks[j].Fields["on"] })
	t := recordkit.Table{Title: "Possible matches on open checks",
		Columns: []string{"Checked", "Prospective matter", "Name searched", "Party", "Matched on", "How", "Role", "Party's matter", "Party status"}}
	open, n := 0, 0
	for _, c := range checks {
		if c.Status != "open" {
			continue
		}
		open++
		for _, h := range Matches(lines(c.Fields["names"]), parties) {
			t.Rows = append(t.Rows, []string{c.Fields["on"], c.Fields["matter"], h.Searched, h.Party.Fields["name"], h.Name, h.How,
				h.Party.Fields["role"], h.Party.Fields["matter"], h.Party.Status})
			t.IDs = append(t.IDs, c.ID)
			n++
		}
	}
	t.Note = strconv.Itoa(n) + " possible matches on " + strconv.Itoa(open) + " open checks. A lawyer judges each one."
	return t, nil
}
