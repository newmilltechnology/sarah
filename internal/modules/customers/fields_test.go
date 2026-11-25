package customers

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/phiguard"
)

// wantFieldNames are the names RegisterFields registers and FieldNames returns,
// written out in full here so a change to the table has to be made twice.
var wantFieldNames = []string{
	"customers.id",
	"customers.tenant_id",
	"customers.legal_name",
	"customers.given_name",
	"customers.middle_name",
	"customers.family_name",
	"customers.suffix",
	"customers.preferred_name",
	"customers.pronouns",
	"customers.date_of_birth",
	"customers.phone",
	"customers.email",
	"customers.address_line_1",
	"customers.address_line_2",
	"customers.city",
	"customers.region",
	"customers.postal_code",
	"customers.contact_prefs.channels",
	"customers.contact_prefs.allow_voicemail",
	"customers.emergency_contact.name",
	"customers.emergency_contact.relationship",
	"customers.emergency_contact.phone",
	"customers.status",
	"customers.created_at",
	"customers.updated_at",
	"customers.archived_at",
	"customers.erased_at",
	"customers.synthetic",
}

// wantP0Names are the fields that carry no PHI about the person. Every field
// FieldNames returns and every manifest field not listed here must be P1.
var wantP0Names = []string{
	"customers.id",
	"customers.tenant_id",
	"customers.status",
	"customers.created_at",
	"customers.updated_at",
	"customers.archived_at",
	"customers.erased_at",
	"customers.synthetic",
}

// snakeCase turns a Go field name into the snake_case name this package
// registers, keeping acronyms together and setting a number off from the words
// before it: ClientID becomes client_id, AddressLine1 becomes address_line_1.
func snakeCase(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			prevUpper := i > 0 && s[i-1] >= 'A' && s[i-1] <= 'Z'
			nextLower := i+1 < len(s) && s[i+1] >= 'a' && s[i+1] <= 'z'
			if i > 0 && (!prevUpper || nextLower) {
				b.WriteByte('_')
			}
			c += 'a' - 'A'
		} else if c >= '0' && c <= '9' {
			if i > 0 && isASCIILetter(s[i-1]) {
				b.WriteByte('_')
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

var timeType = reflect.TypeOf(time.Time{})

// leaf reports whether t is reported as one field. A struct other than
// time.Time is walked into, so the fields of ContactPrefs and EmergencyContact
// are registered on their own.
func leaf(t reflect.Type) bool {
	return !(t.Kind() == reflect.Struct && t != timeType)
}

// structFieldNames returns prefix plus the snake_case name of every exported
// field of typ, walking into the nested structs of typ and separating each
// level with a dot, in declaration order.
func structFieldNames(prefix string, typ reflect.Type) []string {
	names := make([]string, 0, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if !f.IsExported() {
			continue
		}
		name := prefix + snakeCase(f.Name)
		if leaf(f.Type) {
			names = append(names, name)
			continue
		}
		names = append(names, structFieldNames(name+".", f.Type)...)
	}
	return names
}

func clientStructFieldNames() []string {
	return structFieldNames("customers.", reflect.TypeOf(Customer{}))
}

func TestFieldNames(t *testing.T) {
	got := FieldNames()
	if !reflect.DeepEqual(got, wantFieldNames) {
		t.Errorf("FieldNames() = %q, want %q", got, wantFieldNames)
	}
}

func TestFieldNamesMatchClientStructFields(t *testing.T) {
	got := FieldNames()
	want := clientStructFieldNames()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FieldNames() = %q, want every exported field of Customer, %q", got, want)
	}
}

func TestFieldNamesAreUnique(t *testing.T) {
	seen := make(map[string]bool)
	for _, name := range FieldNames() {
		if seen[name] {
			t.Errorf("FieldNames() lists %q more than once", name)
		}
		seen[name] = true
	}
}

func TestFieldNamesReturnsACopy(t *testing.T) {
	first := FieldNames()
	for i := range first {
		first[i] = "SYNTH-overwritten"
	}
	if second := FieldNames(); !reflect.DeepEqual(second, wantFieldNames) {
		t.Errorf("FieldNames() shares its slice with the caller: got %q after the caller wrote to an earlier result, want %q", second, wantFieldNames)
	}
}

func TestRegisterFieldsClasses(t *testing.T) {
	RegisterFields()
	p0 := make(map[string]bool, len(wantP0Names))
	for _, name := range wantP0Names {
		p0[name] = true
	}
	for _, name := range FieldNames() {
		class, ok := phiguard.ClassOf(name)
		if !ok {
			t.Errorf("ClassOf(%q) reports no class after RegisterFields", name)
			continue
		}
		want := phiguard.P1
		if p0[name] {
			want = phiguard.P0
		}
		if class != want {
			t.Errorf("ClassOf(%q) = %v, want %v", name, class, want)
		}
	}
}

func TestRegisterFieldsP1FieldsAreExactlyTheNonP0List(t *testing.T) {
	RegisterFields()
	var gotP1 []string
	for _, name := range FieldNames() {
		if phiguard.MustClass(name) == phiguard.P1 {
			gotP1 = append(gotP1, name)
		}
	}
	var wantP1 []string
	p0 := make(map[string]bool, len(wantP0Names))
	for _, name := range wantP0Names {
		p0[name] = true
	}
	for _, name := range wantFieldNames {
		if !p0[name] {
			wantP1 = append(wantP1, name)
		}
	}
	if !reflect.DeepEqual(gotP1, wantP1) {
		t.Errorf("P1 fields = %q, want %q", gotP1, wantP1)
	}
}

func TestRegisterFieldsIsIdempotent(t *testing.T) {
	RegisterFields()
	RegisterFields()
	for _, name := range FieldNames() {
		if _, ok := phiguard.ClassOf(name); !ok {
			t.Errorf("ClassOf(%q) reports no class after a second RegisterFields", name)
		}
	}
}
