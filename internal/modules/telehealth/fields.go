package telehealth

import "newmill-platform/internal/phiguard"

// Field name prefixes used with phiguard.
const (
	visitPrefix = "telehealth.visit."
	tokenPrefix = "telehealth.join_token."
)

type field struct {
	name  string
	class phiguard.Class
}

// visitFields are the fields of Visit, in declaration order. Every one is P1:
// a visit says when a client was seen.
var visitFields = []field{
	{"id", phiguard.P1},
	{"tenant_id", phiguard.P1},
	{"appointment_id", phiguard.P1},
	{"clinician_id", phiguard.P1},
	{"provider", phiguard.P1},
	{"provider_room", phiguard.P1},
	{"status", phiguard.P1},
	{"opened_at", phiguard.P1},
	{"ended_at", phiguard.P1},
	{"synthetic", phiguard.P1},
	{"created_at", phiguard.P1},
	{"updated_at", phiguard.P1},
}

// tokenFields are the fields of JoinToken, in declaration order. The hash is
// P3: it is a credential's hash and must never be logged.
var tokenFields = []field{
	{"id", phiguard.P1},
	{"tenant_id", phiguard.P1},
	{"visit_id", phiguard.P1},
	{"role", phiguard.P1},
	{"hash", phiguard.P3},
	{"expires_at", phiguard.P1},
	{"used_at", phiguard.P1},
	{"synthetic", phiguard.P1},
}

// FieldNames returns every name RegisterFields registers: the visit fields,
// then the join token fields. The caller gets a fresh slice.
func FieldNames() []string {
	out := make([]string, 0, len(visitFields)+len(tokenFields))
	for _, f := range visitFields {
		out = append(out, visitPrefix+f.name)
	}
	for _, f := range tokenFields {
		out = append(out, tokenPrefix+f.name)
	}
	return out
}

// RegisterFields records the class of every field of this package with
// phiguard. It is idempotent.
func RegisterFields() {
	for _, f := range visitFields {
		phiguard.Register(visitPrefix+f.name, f.class)
	}
	for _, f := range tokenFields {
		phiguard.Register(tokenPrefix+f.name, f.class)
	}
}
