package scheduling

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"
)

// Every value in these tests is synthetic: random uuids generated per run and
// made-up times, with SYNTH markers on anything that stands in for real data.

// badUUID is a stand-in for a malformed id. It is not a uuid and carries the
// SYNTH marker, so its absence from an error message proves no value leaked.
const badUUID = "SYNTH-not-a-uuid"

// synthZone is a made-up zone: an error message naming it would be leaking.
var synthZone = time.FixedZone("SYNTH_ZONE_NO_LEAK", 3600)

// synthUUID returns a random synthetic uuid in the canonical form.
func synthUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("generating a synthetic uuid: %v", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func synthTime() time.Time {
	return time.Date(2026, time.November, 2, 15, 4, 5, 0, time.UTC)
}

// synthAppointment returns an appointment that passes Validate, with a fresh
// set of random ids and no room or series.
func synthAppointment(t *testing.T) Appointment {
	t.Helper()
	start := synthTime()
	return Appointment{
		ID:          synthUUID(t),
		TenantID:    synthUUID(t),
		ClinicianID: synthUUID(t),
		ClientRef:   synthUUID(t),
		TypeID:      synthUUID(t),
		Start:       start,
		End:         start.Add(time.Hour),
		Status:      Booked,
		Synthetic:   true,
		CreatedAt:   start.Add(-72 * time.Hour),
		UpdatedAt:   start.Add(-72 * time.Hour),
	}
}

// forbiddenValues lists everything about a that must never show up in a
// validation error message.
func forbiddenValues(a Appointment) []string {
	candidates := []string{
		badUUID,
		"SYNTH",
		a.ID, a.TenantID, a.ClinicianID, a.ClientRef, a.TypeID, a.RoomID, a.SeriesID,
		a.Start.Format(time.RFC3339), a.End.Format(time.RFC3339),
		a.CreatedAt.Format(time.RFC3339), a.UpdatedAt.Format(time.RFC3339),
		a.Start.Format("15:04:05"), a.Start.Format("2006-01-02"),
		synthZone.String(),
		string(a.Status),
	}
	var out []string
	for _, v := range candidates {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func TestValidateAcceptsGoodAppointment(t *testing.T) {
	a := synthAppointment(t)
	if err := a.Validate(); err != nil {
		t.Errorf("Validate on a valid appointment = %v, want nil", err)
	}
	a.RoomID = synthUUID(t)
	a.SeriesID = synthUUID(t)
	if err := a.Validate(); err != nil {
		t.Errorf("Validate with room and series ids = %v, want nil", err)
	}
}

func TestValidateAcceptsMaxLength(t *testing.T) {
	a := synthAppointment(t)
	a.End = a.Start.Add(MaxLength)
	if err := a.Validate(); err != nil {
		t.Errorf("Validate on an appointment of exactly %v = %v, want nil", MaxLength, err)
	}
}

func TestValidateRejectsBadFields(t *testing.T) {
	tests := []struct {
		name   string
		field  string
		change func(t *testing.T, a *Appointment)
	}{
		{"missing id", "id", func(_ *testing.T, a *Appointment) { a.ID = "" }},
		{"bad id", "id", func(_ *testing.T, a *Appointment) { a.ID = badUUID }},
		{"missing tenant id", "tenant_id", func(_ *testing.T, a *Appointment) { a.TenantID = "" }},
		{"bad tenant id", "tenant_id", func(_ *testing.T, a *Appointment) { a.TenantID = "SYNTH-TENANT-NOT-A-UUID" }},
		{"missing clinician id", "clinician_id", func(_ *testing.T, a *Appointment) { a.ClinicianID = "" }},
		{"bad clinician id", "clinician_id", func(_ *testing.T, a *Appointment) { a.ClinicianID = "SYNTH-1" }},
		{"missing client ref", "client_ref", func(_ *testing.T, a *Appointment) { a.ClientRef = "" }},
		{"bad client ref", "client_ref", func(_ *testing.T, a *Appointment) { a.ClientRef = badUUID }},
		{"missing type id", "type_id", func(_ *testing.T, a *Appointment) { a.TypeID = "" }},
		{"bad type id", "type_id", func(_ *testing.T, a *Appointment) { a.TypeID = badUUID }},
		{"bad room id", "room_id", func(_ *testing.T, a *Appointment) { a.RoomID = badUUID }},
		{"bad series id", "series_id", func(_ *testing.T, a *Appointment) { a.SeriesID = badUUID }},
		{"start not UTC", "start", func(_ *testing.T, a *Appointment) { a.Start = a.Start.In(synthZone) }},
		{"end not UTC", "end", func(_ *testing.T, a *Appointment) { a.End = a.End.In(synthZone) }},
		{"end before start", "end", func(_ *testing.T, a *Appointment) { a.End = a.Start.Add(-time.Minute) }},
		{"end equals start", "end", func(_ *testing.T, a *Appointment) { a.End = a.Start }},
		{"too long", "end", func(_ *testing.T, a *Appointment) { a.End = a.Start.Add(MaxLength + time.Nanosecond) }},
	}
	for _, tc := range tests {
		a := synthAppointment(t)
		tc.change(t, &a)
		err := a.Validate()
		if err == nil {
			t.Errorf("%s: Validate = nil, want an error naming %q", tc.name, tc.field)
			continue
		}
		if !errors.Is(err, ErrInvalidAppointment) {
			t.Errorf("%s: Validate = %v, want ErrInvalidAppointment", tc.name, err)
		}
		msg := err.Error()
		if !strings.Contains(msg, tc.field) {
			t.Errorf("%s: error %q does not name field %q", tc.name, msg, tc.field)
		}
		for _, v := range forbiddenValues(a) {
			if strings.Contains(msg, v) {
				t.Errorf("%s: error %q leaks the value %q", tc.name, msg, v)
			}
		}
	}
}

// TestValidateAcceptsEveryKnownStatus checks that Validate passes each of the
// six known statuses.
func TestValidateAcceptsEveryKnownStatus(t *testing.T) {
	if len(allStatuses) != 6 {
		t.Fatalf("allStatuses holds %d statuses, want the six known ones", len(allStatuses))
	}
	for _, s := range allStatuses {
		a := synthAppointment(t)
		a.Status = s
		if err := a.Validate(); err != nil {
			t.Errorf("Validate with status %q = %v, want nil", s, err)
		}
	}
}

// TestValidateRejectsUnknownStatus checks that an empty status and a status
// outside the six are refused with an error that wraps ErrInvalidAppointment
// and names the field "status", and that no value rides inside the message.
// The two messages are asserted equal, which is how the absence of an empty
// value is shown.
func TestValidateRejectsUnknownStatus(t *testing.T) {
	var messages []string
	for _, s := range []Status{Status(""), Status("SYNTH-unknown")} {
		a := synthAppointment(t)
		a.Status = s
		err := a.Validate()
		if err == nil {
			t.Errorf("Validate with status %q = nil, want an error naming %q", s, "status")
			continue
		}
		if !errors.Is(err, ErrInvalidAppointment) {
			t.Errorf("Validate with status %q = %v, want ErrInvalidAppointment", s, err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "status") {
			t.Errorf("Validate with status %q: error %q does not name field %q", s, msg, "status")
		}
		for _, v := range forbiddenValues(a) {
			if strings.Contains(msg, v) {
				t.Errorf("Validate with status %q: error %q leaks the value %q", s, msg, v)
			}
		}
		messages = append(messages, msg)
	}
	if len(messages) == 2 && messages[0] != messages[1] {
		t.Errorf("the two errors differ, so one carries a value: %q vs %q", messages[0], messages[1])
	}
}

func TestValidateAllowsEmptyRoomAndSeries(t *testing.T) {
	a := synthAppointment(t)
	if a.RoomID != "" || a.SeriesID != "" {
		t.Fatalf("synthetic appointment should have no room or series")
	}
	if err := a.Validate(); err != nil {
		t.Errorf("Validate with empty room and series = %v, want nil", err)
	}
}

func TestIsUUID(t *testing.T) {
	good := []string{
		"00000000-0000-4000-8000-000000000000",
		"3f2504e0-4f89-41d3-9a0c-0305e82c3301",
		"3F2504E0-4F89-41D3-9A0C-0305E82C3301",
	}
	for _, s := range good {
		if !isUUID(s) {
			t.Errorf("isUUID(%q) = false, want true", s)
		}
	}
	bad := []string{
		"", " ", "SYNTH-not-a-uuid", "3f2504e04f894 1d39a0c0305e82c3301",
		"3f2504e0-4f89-41d3-9a0c-0305e82c330",
		"3f2504e0-4f89-41d3-9a0c-0305e82c3301-",
		"3f2504e0_4f89_41d3_9a0c_0305e82c3301",
		"g12504e0-4f89-41d3-9a0c-0305e82c3301",
		"{3f2504e0-4f89-41d3-9a0c-0305e82c3301}",
	}
	for _, s := range bad {
		if isUUID(s) {
			t.Errorf("isUUID(%q) = true, want false", s)
		}
	}
}
