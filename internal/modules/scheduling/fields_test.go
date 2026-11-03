package scheduling

import (
	"reflect"
	"strings"
	"testing"

	"newmill-platform/internal/phiguard"
)

var wantAppointmentFieldNames = []string{
	"scheduling.appointment.id",
	"scheduling.appointment.tenant_id",
	"scheduling.appointment.clinician_id",
	"scheduling.appointment.client_ref",
	"scheduling.appointment.type_id",
	"scheduling.appointment.room_id",
	"scheduling.appointment.series_id",
	"scheduling.appointment.start",
	"scheduling.appointment.end",
	"scheduling.appointment.status",
	"scheduling.appointment.synthetic",
	"scheduling.appointment.created_at",
	"scheduling.appointment.updated_at",
}

var wantScheduleFieldNames = []string{
	"scheduling.schedule.id",
	"scheduling.schedule.tenant_id",
	"scheduling.schedule.clinician_id",
	"scheduling.schedule.time_zone",
}

var wantAppointmentTypeFieldNames = []string{
	"scheduling.appointment_type.id",
	"scheduling.appointment_type.tenant_id",
	"scheduling.appointment_type.name",
	"scheduling.appointment_type.length",
}

// snakeCase turns a Go field name into the snake_case name used with
// phiguard, keeping acronyms together: ClientRef becomes client_ref and ID
// becomes id.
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
		}
		b.WriteByte(c)
	}
	return b.String()
}

// structFieldNames returns prefix plus the snake_case name of every exported
// field of the zero value of T, in declaration order.
func structFieldNames[T any](prefix string) []string {
	typ := reflect.TypeOf((*T)(nil)).Elem()
	names := make([]string, 0, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if !f.IsExported() {
			continue
		}
		names = append(names, prefix+snakeCase(f.Name))
	}
	return names
}

func expectedFieldNames() []string {
	names := append([]string{}, wantAppointmentFieldNames...)
	names = append(names, wantScheduleFieldNames...)
	names = append(names, wantAppointmentTypeFieldNames...)
	return names
}

func TestFieldNames(t *testing.T) {
	got := FieldNames()
	if !reflect.DeepEqual(got, expectedFieldNames()) {
		t.Errorf("FieldNames() = %q, want %q", got, expectedFieldNames())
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
	want := expectedFieldNames()
	first := FieldNames()
	if !reflect.DeepEqual(first, want) {
		t.Fatalf("FieldNames() = %q, want %q", first, want)
	}
	for i := range first {
		first[i] = "SYNTH-overwritten"
	}
	if second := FieldNames(); !reflect.DeepEqual(second, want) {
		t.Errorf("FieldNames() shares its slice with the caller: got %q after the caller wrote to an earlier result, want %q", second, want)
	}
}

func TestFieldNamesMatchStructFields(t *testing.T) {
	// The expected lists in this file hold the full registered names, so a
	// prefix typo is caught by TestFieldNames; here the package's own prefixes
	// are paired with the struct fields to check nothing is missing or extra.
	tests := []struct {
		name string
		want []string
		got  func() []string
	}{
		{"Appointment", wantAppointmentFieldNames, func() []string { return structFieldNames[Appointment](appointmentPrefix) }},
		{"Schedule", wantScheduleFieldNames, func() []string { return structFieldNames[Schedule](schedulePrefix) }},
		{"AppointmentType", wantAppointmentTypeFieldNames, func() []string { return structFieldNames[AppointmentType](appointmentTypePrefix) }},
	}
	for _, tc := range tests {
		if got := tc.got(); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s struct fields = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRegisterFieldsClasses(t *testing.T) {
	RegisterFields()
	for _, name := range wantAppointmentFieldNames {
		class, ok := phiguard.ClassOf(name)
		if !ok {
			t.Errorf("ClassOf(%q) reports no class after RegisterFields", name)
			continue
		}
		if class != phiguard.P1 {
			t.Errorf("ClassOf(%q) = %v, want %v", name, class, phiguard.P1)
		}
	}
	others := append(append([]string{}, wantScheduleFieldNames...), wantAppointmentTypeFieldNames...)
	for _, name := range others {
		class, ok := phiguard.ClassOf(name)
		if !ok {
			t.Errorf("ClassOf(%q) reports no class after RegisterFields", name)
			continue
		}
		if class != phiguard.P0 {
			t.Errorf("ClassOf(%q) = %v, want %v", name, class, phiguard.P0)
		}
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
