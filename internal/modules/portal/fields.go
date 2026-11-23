package portal

import "newmill-platform/internal/phiguard"

// Field name prefixes used with phiguard: the prefix for its type plus the
// field name in snake_case.
const (
	linkPrefix       = "portal.link."
	formPrefix       = "portal.form."
	submissionPrefix = "portal.submission."
	bookingPrefix    = "portal.booking_request."
)

type fieldSpec struct {
	name  string
	class phiguard.Class
}

// linkFields are the fields of Link. Which subject a link is for is P1; the
// token hash is a secret, at the most restricted class so nothing shows it;
// the rest, the purpose and verifier included, is bookkeeping (P0, safe to
// log).
var linkFields = []fieldSpec{
	{"id", phiguard.P0},
	{"tenant_id", phiguard.P0},
	{"subject_id", phiguard.P1},
	{"ref_id", phiguard.P0},
	{"purpose", phiguard.P0},
	{"verify", phiguard.P0},
	{"token_hash", phiguard.P3},
	{"created_by", phiguard.P0},
	{"created_at", phiguard.P0},
	{"expires_at", phiguard.P0},
	{"used_at", phiguard.P0},
	{"failed_checks", phiguard.P0},
	{"locked_at", phiguard.P0},
	{"revoked_at", phiguard.P0},
	{"synthetic", phiguard.P0},
}

// formFields are the fields of Form: clinic configuration, not PHI. Each
// answer's own class is in its FormField.
var formFields = []fieldSpec{
	{"id", phiguard.P0},
	{"tenant_id", phiguard.P0},
	{"name", phiguard.P0},
	{"version", phiguard.P0},
	{"fields", phiguard.P0},
	{"created_at", phiguard.P0},
	{"synthetic", phiguard.P0},
}

// submissionFields are the fields of Submission. The answers blob takes the
// intake default, P2; which client it is for is P1.
var submissionFields = []fieldSpec{
	{"id", phiguard.P0},
	{"tenant_id", phiguard.P0},
	{"link_id", phiguard.P0},
	{"client_id", phiguard.P1},
	{"form_id", phiguard.P0},
	{"form_version", phiguard.P0},
	{"answers", phiguard.P2},
	{"submitted_at", phiguard.P1},
	{"synthetic", phiguard.P0},
}

// bookingFields are the fields of BookingRequest: operational personal data (P1) as
// Scheduling's appointments are, except the ids of the request and tenant,
// the deciding staff member and the synthetic flag.
var bookingFields = []fieldSpec{
	{"id", phiguard.P0},
	{"tenant_id", phiguard.P0},
	{"staff_id", phiguard.P1},
	{"appointment_type_id", phiguard.P1},
	{"start", phiguard.P1},
	{"end", phiguard.P1},
	{"requester_name", phiguard.P1},
	{"requester_contact", phiguard.P1},
	{"status", phiguard.P1},
	{"created_at", phiguard.P1},
	{"decided_by", phiguard.P0},
	{"decided_at", phiguard.P1},
	{"appointment_id", phiguard.P1},
	{"synthetic", phiguard.P0},
}

var fieldGroups = []struct {
	prefix string
	fields []fieldSpec
}{
	{linkPrefix, linkFields},
	{formPrefix, formFields},
	{submissionPrefix, submissionFields},
	{bookingPrefix, bookingFields},
}

// FieldNames returns every field name RegisterFields registers: links, forms,
// submissions, then booking requests, each in declaration order. The caller
// gets a fresh slice.
func FieldNames() []string {
	var names []string
	for _, g := range fieldGroups {
		for _, f := range g.fields {
			names = append(names, g.prefix+f.name)
		}
	}
	return names
}

// RegisterFields records the class of every field of this package with
// phiguard. It is idempotent.
func RegisterFields() {
	for _, g := range fieldGroups {
		for _, f := range g.fields {
			phiguard.Register(g.prefix+f.name, f.class)
		}
	}
}

// classOf returns the class this package gives name, for the manifest.
func classOf(name string) phiguard.Class {
	for _, g := range fieldGroups {
		for _, f := range g.fields {
			if g.prefix+f.name == name {
				return f.class
			}
		}
	}
	return phiguard.P3
}
