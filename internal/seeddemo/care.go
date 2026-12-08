//go:build !assembly || a_clinic || a_allied || a_medspa || a_homecare || a_vet

package seeddemo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/module"
	"newmill-platform/internal/modules/clinical/clinicallayer"
	"newmill-platform/internal/modules/clinical/notes"
	"newmill-platform/internal/modules/customers/custfixtures"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	"newmill-platform/internal/wire/clinicwire"
)

// The care seed: a business on the clinical layer (the clinic, and the
// allied health, med spa, home care and veterinary suites), with its staff,
// clients, a care team, a week of appointments, three notes and the
// clinical layer's sample intake form.

const (
	clientCount = 24
	teamCount   = 12
)

// plannedAppt is one appointment of the week, by client index.
type plannedAppt struct {
	client int
	start  time.Time
	end    time.Time
}

// planWeek lays out a week of appointments for the clinician: from the day
// after now, the next five weekdays, at 9, 10, 11, 13, 14 and 15 o'clock in
// loc, 50 minutes each, cycling through the first teamCount clients. Times
// are UTC.
func planWeek(now time.Time, loc *time.Location) []plannedAppt {
	var out []plannedAppt
	local := now.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
	n := 0
	for weekdays := 0; weekdays < 5; day = day.AddDate(0, 0, 1) {
		if wd := day.Weekday(); wd == time.Saturday || wd == time.Sunday {
			continue
		}
		weekdays++
		for _, hour := range []int{9, 10, 11, 13, 14, 15} {
			start := time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, loc).UTC()
			out = append(out, plannedAppt{client: n % teamCount, start: start, end: start.Add(50 * time.Minute)})
			n++
		}
	}
	return out
}

// care is one care business a seed makes.
type care struct {
	business string // the business's name, "SYNTH ..."
	// seats are the admin, the front desk and the clinician, in that order.
	seats [3]seat
	// visit and first are the two appointment types: the usual visit (50
	// minutes) and the first one (80 minutes).
	visit, first string
	// mods is the build's modules, whose settings the forms service reads.
	mods []module.Module
}

// cared is what seedCare made.
type cared struct {
	id      string
	people  []staff
	admin   authz.Actor
	clients []string
	data    clinicwire.ClinicData
	relay   *audit.Relay
}

// seedCare makes the care business c: its three logins, clients, the
// clinician's care team of the first teamCount clients, a week of
// appointments, three notes and the portal's sample intake form. The audit
// chain is not checked here: the caller adds its own records first.
func seedCare(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, loc *time.Location, now time.Time, hipaa bool, c care) (cared, error) {
	clinicID, people, err := seedTenant(ctx, pool, fieldKey, c.business, hipaa, c.seats[:])
	if err != nil {
		return cared{}, err
	}
	admin, clin := people[0], people[2]

	catalog, err := catalogpg.New(pool)
	if err != nil {
		return cared{}, errors.New("catalog")
	}
	sessionType, _ := ids.NewUUID()
	intakeType, _ := ids.NewUUID()
	if err := catalog.AddBookableType(ctx, scheduling.BookableType{ID: sessionType, TenantID: clinicID, Name: c.visit, Length: 50 * time.Minute}); err != nil {
		return cared{}, errors.New("appointment types")
	}
	if err := catalog.AddBookableType(ctx, scheduling.BookableType{ID: intakeType, TenantID: clinicID, Name: c.first, Length: 80 * time.Minute}); err != nil {
		return cared{}, errors.New("appointment types")
	}
	if err := catalog.PutSchedule(ctx, scheduling.Schedule{TenantID: clinicID, StaffID: clin.id, TimeZone: loc.String()}); err != nil {
		return cared{}, errors.New("clinician schedule")
	}

	data, relay, err := clinicwire.DataDeps(pool, fieldKey)
	if err != nil {
		return cared{}, errors.New("services")
	}
	adminActor := authz.Actor{TenantID: clinicID, UserID: admin.id, Role: authz.RoleAdmin, MFAVerified: true}
	clinActor := authz.Actor{TenantID: clinicID, UserID: clin.id, Role: authz.RoleClinician, MFAVerified: true}

	var clientIDs []string
	for _, r := range custfixtures.Generate(now.Unix(), clientCount, clinicID) {
		id, err := data.Clients.CreateCustomer(ctx, clinicID, adminActor, synthClient(r))
		if err != nil {
			return cared{}, errors.New("create clients")
		}
		clientIDs = append(clientIDs, id)
	}
	for _, id := range clientIDs[:teamCount] {
		if _, err := data.CareTeam.Add(ctx, adminActor, clin.id, id); err != nil {
			return cared{}, errors.New("care team")
		}
	}
	if err := drain(ctx, relay, clinicID); err != nil {
		return cared{}, errors.New("care team relay")
	}
	for _, p := range planWeek(now, loc) {
		apptID, _ := ids.NewUUID()
		stamp := now.UTC()
		if _, err := data.Schedule.Book(ctx, adminActor, scheduling.Appointment{
			ID: apptID, TenantID: clinicID, StaffID: clin.id, CustomerRef: clientIDs[p.client], TypeID: sessionType,
			Start: p.start, End: p.end, Status: scheduling.Booked, Synthetic: true, CreatedAt: stamp, UpdatedAt: stamp,
		}); err != nil {
			return cared{}, errors.New("book appointments")
		}
	}
	for i, id := range clientIDs[:3] {
		day := now.AddDate(0, 0, -7*(i+1))
		if _, err := data.Notes.Write(ctx, clinActor, id, notes.KindSession, "", day,
			"SYNTH session note. Invented text for trying the chart; no real person."); err != nil {
			return cared{}, errors.New("session notes")
		}
	}

	// Intake moved out of the portal (plan v2): the clinical layer's sample
	// intake is a forms template, sent as a forms.sign link.
	if err := publishTemplates(ctx, pool, fieldKey, relay, adminActor, c.mods,
		[]template{{clinicallayer.IntakeTemplateName, clinicallayer.IntakeDefinition()}}); err != nil {
		return cared{}, errors.New("intake template: " + err.Error())
	}
	return cared{id: clinicID, people: people, admin: adminActor, clients: clientIDs, data: data, relay: relay}, nil
}

// drain runs the audit relay for the business until nothing is pending.
func drain(ctx context.Context, relay *audit.Relay, tenantID string) error {
	for {
		n, err := relay.Run(ctx, tenantID)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
	}
}
