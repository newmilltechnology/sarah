package access

import (
	"reflect"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/scheduling"
)

// Synthetic fixtures only. Every id starts with "SYNTH-" and every appointment
// carries Synthetic = true.
const (
	tenantA     = "SYNTH-TENANT-A"
	tenantB     = "SYNTH-TENANT-B"
	self        = "SYNTH-USER-SELF"
	colleague   = "SYNTH-USER-COLLEAGUE"
	foreigner   = "SYNTH-USER-FOREIGNER"
	unknownRole = authz.Role("SYNTH-unknown-role")
)

var base = time.Date(2026, time.November, 5, 9, 0, 0, 0, time.UTC)

// newAppt builds a synthetic appointment starting n hours after base and
// lasting one hour, so each fixture has a distinct, verifiable Start and End.
func newAppt(id, tenant, clinician string, status scheduling.Status, n int) scheduling.Appointment {
	start := base.Add(time.Duration(n) * time.Hour)
	return scheduling.Appointment{
		ID:          id,
		TenantID:    tenant,
		ClinicianID: clinician,
		ClientRef:   "SYNTH-CLIENT-" + id,
		Start:       start,
		End:         start.Add(time.Hour),
		Status:      status,
		Synthetic:   true,
	}
}

// actions is every defined action, used to check an answer holds across them.
var actions = []Action{View, Book, Move, Cancel, MarkAttendance}

func TestCanEveryRoleAndOwnership(t *testing.T) {
	own := newAppt("SYNTH-APPT-OWN", tenantA, self, scheduling.Booked, 0)
	col := newAppt("SYNTH-APPT-COLLEAGUE", tenantA, colleague, scheduling.Booked, 1)
	other := newAppt("SYNTH-APPT-OTHER", tenantB, self, scheduling.Booked, 2)

	cases := []struct {
		role            authz.Role
		disabled        bool
		ownWant         bool
		colleagueWant   bool
		otherTenantWant bool
	}{
		// admin: every action on any appointment of their tenant.
		{authz.RoleAdmin, false, true, true, false},
		{authz.RoleAdmin, true, false, false, false},
		// clinician: only their own appointments.
		{authz.RoleClinician, false, true, false, false},
		{authz.RoleClinician, true, false, false, false},
		// front_desk: every action on any appointment of their tenant.
		{authz.RoleFrontDesk, false, true, true, false},
		{authz.RoleFrontDesk, true, false, false, false},
		// unknown role: nothing, enabled or disabled.
		{unknownRole, false, false, false, false},
		{unknownRole, true, false, false, false},
	}

	for _, c := range cases {
		actor := authz.Actor{TenantID: tenantA, UserID: self, Role: c.role, Disabled: c.disabled}
		on := []struct {
			name string
			appt scheduling.Appointment
			want bool
		}{
			{"own", own, c.ownWant},
			{"colleague", col, c.colleagueWant},
			{"other_tenant", other, c.otherTenantWant},
		}
		for _, o := range on {
			for _, action := range actions {
				if got := Can(actor, action, o.appt); got != o.want {
					t.Errorf("Can(%q disabled=%v, %q, %s) = %v, want %v",
						c.role, c.disabled, action, o.name, got, o.want)
				}
			}
		}
	}
}

func TestCanUnknownAndEmptyAction(t *testing.T) {
	admin := authz.Actor{TenantID: tenantA, UserID: self, Role: authz.RoleAdmin}
	clin := authz.Actor{TenantID: tenantA, UserID: self, Role: authz.RoleClinician}
	own := newAppt("SYNTH-APPT-OWN", tenantA, self, scheduling.Booked, 0)
	// Unknown actions, including the empty string and near-miss spellings, are
	// refused for the roles that are otherwise allowed to act.
	for _, action := range []Action{"", "SYNTH-unknown-action", "VIEW", "Read", "write", "view "} {
		if Can(admin, action, own) {
			t.Errorf("admin granted unknown action %q", action)
		}
		if Can(clin, action, own) {
			t.Errorf("clinician granted unknown action %q", action)
		}
	}
}

func TestCanEmptyTenant(t *testing.T) {
	admin := authz.Actor{TenantID: tenantA, UserID: self, Role: authz.RoleAdmin}
	clin := authz.Actor{TenantID: tenantA, UserID: self, Role: authz.RoleClinician}
	emptyActorTenant := authz.Actor{TenantID: "", UserID: self, Role: authz.RoleAdmin}

	apptA := newAppt("SYNTH-APPT-A", tenantA, self, scheduling.Booked, 0)
	apptEmptyTenant := newAppt("SYNTH-APPT-EMPTY-TENANT", "", self, scheduling.Booked, 1)

	// Actor's tenant empty.
	if Can(emptyActorTenant, View, apptA) {
		t.Error("allowed with an empty actor tenant")
	}
	// Appointment's tenant empty, even for a clinician on their own clinician id.
	if Can(admin, View, apptEmptyTenant) {
		t.Error("admin allowed on an appointment with an empty tenant")
	}
	if Can(clin, Book, apptEmptyTenant) {
		t.Error("clinician allowed on an appointment with an empty tenant")
	}
	// Both empty: they match, but an empty tenant is refused regardless.
	if Can(emptyActorTenant, View, apptEmptyTenant) {
		t.Error("allowed when both tenants are empty")
	}
}

func TestCanClinicianNeedsBothIDs(t *testing.T) {
	// A clinician whose UserID is empty may not act, even on an appointment
	// whose ClinicianID is also empty: both ids must be non-empty to match.
	clin := authz.Actor{TenantID: tenantA, UserID: "", Role: authz.RoleClinician}
	blankClinician := newAppt("SYNTH-APPT-BLANK", tenantA, "", scheduling.Booked, 0)
	if Can(clin, View, blankClinician) {
		t.Error("clinician with empty UserID allowed on an appointment with empty ClinicianID")
	}
	// A clinician with a real UserID may not act on an appointment with an
	// empty ClinicianID.
	named := authz.Actor{TenantID: tenantA, UserID: self, Role: authz.RoleClinician}
	if Can(named, View, blankClinician) {
		t.Error("clinician allowed on an appointment with an empty ClinicianID")
	}
}

func TestCanAdminAndFrontDeskIgnoreClinicianID(t *testing.T) {
	// admin and front_desk act on any appointment of their tenant, whatever the
	// ClinicianID holds and even with an empty ClinicianID.
	appt := newAppt("SYNTH-APPT-ANY", tenantA, "", scheduling.Booked, 0)
	for _, role := range []authz.Role{authz.RoleAdmin, authz.RoleFrontDesk} {
		actor := authz.Actor{TenantID: tenantA, UserID: self, Role: role}
		for _, action := range actions {
			if !Can(actor, action, appt) {
				t.Errorf("%s denied %q on a tenant appointment with an empty ClinicianID", role, action)
			}
		}
	}
}

// fixture is an interleaved set of own, colleague (every status) and other
// tenant appointments, used to check ViewFor selects and orders correctly.
type fixture struct {
	ownBooked    scheduling.Appointment
	ownConfirmed scheduling.Appointment
	ownCancelled scheduling.Appointment
	ownLateCanc  scheduling.Appointment
	ownNoShow    scheduling.Appointment
	ownAttended  scheduling.Appointment

	colBooked    scheduling.Appointment
	colConfirmed scheduling.Appointment
	colCancelled scheduling.Appointment
	colLateCanc  scheduling.Appointment
	colNoShow    scheduling.Appointment
	colAttended  scheduling.Appointment

	othBooked    scheduling.Appointment
	othCancelled scheduling.Appointment
}

func newFixture() fixture {
	return fixture{
		ownBooked:    newAppt("SYNTH-APPT-OWN-BOOKED", tenantA, self, scheduling.Booked, 1),
		ownConfirmed: newAppt("SYNTH-APPT-OWN-CONFIRMED", tenantA, self, scheduling.Confirmed, 6),
		ownCancelled: newAppt("SYNTH-APPT-OWN-CANCELLED", tenantA, self, scheduling.Cancelled, 4),
		ownLateCanc:  newAppt("SYNTH-APPT-OWN-LATECANC", tenantA, self, scheduling.LateCancelled, 9),
		ownNoShow:    newAppt("SYNTH-APPT-OWN-NOSHOW", tenantA, self, scheduling.NoShow, 11),
		ownAttended:  newAppt("SYNTH-APPT-OWN-ATTENDED", tenantA, self, scheduling.Attended, 13),

		colBooked:    newAppt("SYNTH-APPT-COL-BOOKED", tenantA, colleague, scheduling.Booked, 0),
		colConfirmed: newAppt("SYNTH-APPT-COL-CONFIRMED", tenantA, colleague, scheduling.Confirmed, 8),
		colCancelled: newAppt("SYNTH-APPT-COL-CANCELLED", tenantA, colleague, scheduling.Cancelled, 3),
		colLateCanc:  newAppt("SYNTH-APPT-COL-LATECANC", tenantA, colleague, scheduling.LateCancelled, 10),
		colNoShow:    newAppt("SYNTH-APPT-COL-NOSHOW", tenantA, colleague, scheduling.NoShow, 5),
		colAttended:  newAppt("SYNTH-APPT-COL-ATTENDED", tenantA, colleague, scheduling.Attended, 12),

		othBooked:    newAppt("SYNTH-APPT-OTH-BOOKED", tenantB, foreigner, scheduling.Booked, 2),
		othCancelled: newAppt("SYNTH-APPT-OTH-CANCELLED", tenantB, foreigner, scheduling.Cancelled, 7),
	}
}

// appts returns the fixture as one interleaved slice in a fixed order, so the
// order tests are meaningful for both full and busy.
func (f fixture) appts() []scheduling.Appointment {
	return []scheduling.Appointment{
		f.colBooked,    // 0
		f.ownBooked,    // 1
		f.othBooked,    // 2
		f.colCancelled, // 3
		f.ownCancelled, // 4
		f.colNoShow,    // 5
		f.ownConfirmed, // 6
		f.othCancelled, // 7
		f.colConfirmed, // 8
		f.ownLateCanc,  // 9
		f.colLateCanc,  // 10
		f.ownNoShow,    // 11
		f.colAttended,  // 12
		f.ownAttended,  // 13
	}
}

func ids(appts []scheduling.Appointment) []string {
	out := make([]string, len(appts))
	for i, a := range appts {
		out[i] = a.ID
	}
	return out
}

func blockOf(a scheduling.Appointment) BusyBlock {
	return BusyBlock{ClinicianID: a.ClinicianID, Start: a.Start, End: a.End}
}

func TestViewForKnownRoles(t *testing.T) {
	f := newFixture()
	appts := f.appts()

	cases := []struct {
		name     string
		actor    authz.Actor
		wantFull []string
		wantBusy []BusyBlock
	}{
		{
			name:  "admin sees every appointment of their tenant, in full",
			actor: authz.Actor{TenantID: tenantA, UserID: self, Role: authz.RoleAdmin},
			wantFull: []string{
				f.colBooked.ID, f.ownBooked.ID, f.colCancelled.ID, f.ownCancelled.ID,
				f.colNoShow.ID, f.ownConfirmed.ID, f.colConfirmed.ID, f.ownLateCanc.ID,
				f.colLateCanc.ID, f.ownNoShow.ID, f.colAttended.ID, f.ownAttended.ID,
			},
			wantBusy: nil,
		},
		{
			name:  "front_desk sees every appointment of their tenant, in full",
			actor: authz.Actor{TenantID: tenantA, UserID: self, Role: authz.RoleFrontDesk},
			wantFull: []string{
				f.colBooked.ID, f.ownBooked.ID, f.colCancelled.ID, f.ownCancelled.ID,
				f.colNoShow.ID, f.ownConfirmed.ID, f.colConfirmed.ID, f.ownLateCanc.ID,
				f.colLateCanc.ID, f.ownNoShow.ID, f.colAttended.ID, f.ownAttended.ID,
			},
			wantBusy: nil,
		},
		{
			name:  "clinician sees own appointments whole and a colleague's open slots as busy blocks",
			actor: authz.Actor{TenantID: tenantA, UserID: self, Role: authz.RoleClinician},
			wantFull: []string{
				f.ownBooked.ID, f.ownCancelled.ID, f.ownConfirmed.ID,
				f.ownLateCanc.ID, f.ownNoShow.ID, f.ownAttended.ID,
			},
			wantBusy: []BusyBlock{
				blockOf(f.colBooked), blockOf(f.colNoShow),
				blockOf(f.colConfirmed), blockOf(f.colAttended),
			},
		},
	}

	for _, c := range cases {
		full, busy := ViewFor(c.actor, appts)
		if got := ids(full); !reflect.DeepEqual(got, c.wantFull) {
			t.Errorf("%s: full = %v, want %v", c.name, got, c.wantFull)
		}
		if !reflect.DeepEqual(busy, c.wantBusy) {
			t.Errorf("%s: busy = %+v, want %+v", c.name, busy, c.wantBusy)
		}
	}
}

func TestViewForBusyBlockCarriesAppointmentFields(t *testing.T) {
	a := newAppt("SYNTH-APPT-COL-BOOKED", tenantA, colleague, scheduling.Booked, 3)
	clin := authz.Actor{TenantID: tenantA, UserID: self, Role: authz.RoleClinician}
	full, busy := ViewFor(clin, []scheduling.Appointment{a})
	if len(full) != 0 {
		t.Errorf("full = %v, want empty", ids(full))
	}
	if len(busy) != 1 {
		t.Fatalf("busy has %d blocks, want 1", len(busy))
	}
	want := BusyBlock{ClinicianID: colleague, Start: a.Start, End: a.End}
	if busy[0] != want {
		t.Errorf("busy block = %+v, want %+v", busy[0], want)
	}
}

func TestViewForDropsForDisabledAndUnknown(t *testing.T) {
	appts := newFixture().appts()
	actors := []authz.Actor{
		{TenantID: tenantA, UserID: self, Role: authz.RoleAdmin, Disabled: true},
		{TenantID: tenantA, UserID: self, Role: authz.RoleClinician, Disabled: true},
		{TenantID: tenantA, UserID: self, Role: authz.RoleFrontDesk, Disabled: true},
		{TenantID: tenantA, UserID: self, Role: unknownRole},
		{TenantID: tenantA, UserID: self, Role: unknownRole, Disabled: true},
	}
	for _, actor := range actors {
		full, busy := ViewFor(actor, appts)
		if len(full) != 0 {
			t.Errorf("actor %+v: full = %v, want empty", actor, ids(full))
		}
		if len(busy) != 0 {
			t.Errorf("actor %+v: busy = %+v, want empty", actor, busy)
		}
	}
}

func TestViewForEmptyInput(t *testing.T) {
	clin := authz.Actor{TenantID: tenantA, UserID: self, Role: authz.RoleClinician}
	full, busy := ViewFor(clin, nil)
	if len(full) != 0 || len(busy) != 0 {
		t.Errorf("nil input: full=%v busy=%+v, want both empty", ids(full), busy)
	}
	full, busy = ViewFor(clin, []scheduling.Appointment{})
	if len(full) != 0 || len(busy) != 0 {
		t.Errorf("empty input: full=%v busy=%+v, want both empty", ids(full), busy)
	}
}

func TestViewForClinicianEmptyTenantGetsNothing(t *testing.T) {
	f := newFixture()
	// A clinician with an empty tenant may not see anything: not even a busy
	// block, because ViewFor needs a non-empty matching tenant for that.
	clin := authz.Actor{TenantID: "", UserID: self, Role: authz.RoleClinician}
	full, busy := ViewFor(clin, f.appts())
	if len(full) != 0 || len(busy) != 0 {
		t.Errorf("clinician with empty tenant: full=%v busy=%+v, want both empty", ids(full), busy)
	}
}

func TestBusyBlockHasExactlyThreeFields(t *testing.T) {
	typ := reflect.TypeOf(BusyBlock{})
	if typ.Kind() != reflect.Struct {
		t.Fatalf("BusyBlock is a %s, want a struct", typ.Kind())
	}
	if typ.NumField() != 3 {
		t.Fatalf("BusyBlock has %d fields, want exactly 3", typ.NumField())
	}
	want := []struct {
		name string
		typ  reflect.Type
	}{
		{"ClinicianID", reflect.TypeOf("")},
		{"Start", reflect.TypeOf(time.Time{})},
		{"End", reflect.TypeOf(time.Time{})},
	}
	for i, w := range want {
		field := typ.Field(i)
		if field.Name != w.name {
			t.Errorf("BusyBlock field %d = %q, want %q", i, field.Name, w.name)
		}
		if field.Type != w.typ {
			t.Errorf("BusyBlock.%s type = %v, want %v", w.name, field.Type, w.typ)
		}
	}
}
