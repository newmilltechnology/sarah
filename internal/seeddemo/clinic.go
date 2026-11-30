//go:build !assembly || a_clinic

package seeddemo

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	clinicassembly "newmill-platform/internal/assembly/clinic"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/clinical/clinicallayer"
	"newmill-platform/internal/modules/clinical/notes"
	"newmill-platform/internal/modules/customers"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custfixtures"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	"newmill-platform/internal/wire/clinicwire"
)

// The synthetic clinic: the clinic build's seed.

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

// synthClient turns a fixture record into a client record marked SYNTH.
func synthClient(r custfixtures.Record) customers.Customer {
	name := r.LegalName
	if !strings.HasPrefix(name, "SYNTH") {
		name = "SYNTH " + name
	}
	return customers.Customer{
		LegalName: name, PreferredName: r.PreferredName, DateOfBirth: r.DateOfBirth,
		Phone: r.Phone, Email: r.Email, AddressLine1: r.AddressLine1, City: r.City, Region: r.Region,
		ContactPrefs: customers.ContactPrefs{Channels: []custapi.Channel{custapi.ChannelEmail}},
		Synthetic:    true,
	}
}

// seedClinic makes the synthetic clinic: an admin, a front desk and a
// clinician, clients, a care team, a week of appointments, three session
// notes and the portal's sample intake form.
func seedClinic(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, loc *time.Location, now time.Time, hipaa bool) (string, []staff, error) {
	clinicID, people, err := seedTenant(ctx, pool, fieldKey, "SYNTH Clinic", hipaa, []seat{
		{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleFrontDesk, "SYNTH Front Desk"}, {authz.RoleClinician, "SYNTH Clinician"}})
	if err != nil {
		return "", nil, err
	}
	admin, clin := people[0], people[2]

	catalog, err := catalogpg.New(pool)
	if err != nil {
		return "", nil, errors.New("catalog")
	}
	sessionType, _ := ids.NewUUID()
	intakeType, _ := ids.NewUUID()
	if err := catalog.AddBookableType(ctx, scheduling.BookableType{ID: sessionType, TenantID: clinicID, Name: "SYNTH Session", Length: 50 * time.Minute}); err != nil {
		return "", nil, errors.New("appointment types")
	}
	if err := catalog.AddBookableType(ctx, scheduling.BookableType{ID: intakeType, TenantID: clinicID, Name: "SYNTH Intake", Length: 80 * time.Minute}); err != nil {
		return "", nil, errors.New("appointment types")
	}
	if err := catalog.PutSchedule(ctx, scheduling.Schedule{TenantID: clinicID, StaffID: clin.id, TimeZone: loc.String()}); err != nil {
		return "", nil, errors.New("clinician schedule")
	}

	data, relay, err := clinicwire.DataDeps(pool, fieldKey)
	if err != nil {
		return "", nil, errors.New("services")
	}
	adminActor := authz.Actor{TenantID: clinicID, UserID: admin.id, Role: authz.RoleAdmin, MFAVerified: true}
	clinActor := authz.Actor{TenantID: clinicID, UserID: clin.id, Role: authz.RoleClinician, MFAVerified: true}

	var clientIDs []string
	for _, r := range custfixtures.Generate(now.Unix(), clientCount, clinicID) {
		id, err := data.Clients.CreateCustomer(ctx, clinicID, adminActor, synthClient(r))
		if err != nil {
			return "", nil, errors.New("create clients")
		}
		clientIDs = append(clientIDs, id)
	}
	for _, id := range clientIDs[:teamCount] {
		if _, err := data.CareTeam.Add(ctx, adminActor, clin.id, id); err != nil {
			return "", nil, errors.New("care team")
		}
	}
	for {
		n, err := relay.Run(ctx, clinicID)
		if err != nil {
			return "", nil, errors.New("care team relay")
		}
		if n == 0 {
			break
		}
	}
	for _, p := range planWeek(now, loc) {
		apptID, _ := ids.NewUUID()
		stamp := now.UTC()
		if _, err := data.Schedule.Book(ctx, adminActor, scheduling.Appointment{
			ID: apptID, TenantID: clinicID, StaffID: clin.id, CustomerRef: clientIDs[p.client], TypeID: sessionType,
			Start: p.start, End: p.end, Status: scheduling.Booked, Synthetic: true, CreatedAt: stamp, UpdatedAt: stamp,
		}); err != nil {
			return "", nil, errors.New("book appointments")
		}
	}
	for i, id := range clientIDs[:3] {
		day := now.AddDate(0, 0, -7*(i+1))
		if _, err := data.Notes.Write(ctx, clinActor, id, notes.KindSession, "", day,
			"SYNTH session note. Invented text for trying the chart; no real person."); err != nil {
			return "", nil, errors.New("session notes")
		}
	}

	// Intake moved out of the portal (plan v2): the clinical layer's sample
	// intake is a forms template, sent as a forms.sign link.
	if err := publishTemplates(ctx, pool, fieldKey, relay, adminActor, clinicassembly.Modules(),
		[]template{{clinicallayer.IntakeTemplateName, clinicallayer.IntakeDefinition()}}); err != nil {
		return "", nil, errors.New("intake template: " + err.Error())
	}

	// The chain must verify after all of it.
	chainOK, err := verifyChain(ctx, pool, clinicID)
	if err != nil || !chainOK {
		return "", nil, errors.New("audit chain check")
	}
	return clinicID, people, nil
}

// Clinic makes one synthetic clinic over pool (all migrations already
// applied) and returns its id and the text of its three logins. The text
// holds passwords and TOTP secrets: write it only to a file the caller
// creates, never to a log.
func Clinic(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, loc *time.Location, now time.Time) (string, string, error) {
	return ClinicWith(ctx, pool, fieldKey, loc, now, true)
}

// ClinicWith is Clinic with the clinic's HIPAA flag chosen: a clinic build
// is covered; the core demo the installer makes is not, so every setting can
// be tried (Nicky, 2026-11-20).
func ClinicWith(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, loc *time.Location, now time.Time, hipaa bool) (string, string, error) {
	id, people, err := seedClinic(ctx, pool, fieldKey, loc, now, hipaa)
	if err != nil {
		return "", "", err
	}
	return id, credentialsText("clinic", id, people), nil
}
