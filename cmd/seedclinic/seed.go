package main

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/config"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/identity/totp"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/clientrecord"
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/modules/clientrecord/clientfixtures"
	"newmill-platform/internal/modules/clientrecord/notes"
	"newmill-platform/internal/modules/scheduling"
	"newmill-platform/internal/modules/scheduling/catalogpg"
	"newmill-platform/internal/serverwire"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenancy"
)

const (
	envOwnerDSNKey = "NEWMILL_OWNER_DB_DSN"
	totpIssuer     = "Bedstone"
	clientCount    = 24
	teamCount      = 12
	passwordBytes  = 24
)

// staff is one login the seed makes.
type staff struct {
	role     authz.Role
	name     string
	email    string
	id       string
	password string
	secret   []byte
}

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
func synthClient(r clientfixtures.Record) clientrecord.Client {
	name := r.LegalName
	if !strings.HasPrefix(name, "SYNTH") {
		name = "SYNTH " + name
	}
	return clientrecord.Client{
		LegalName: name, PreferredName: r.PreferredName, DateOfBirth: r.DateOfBirth,
		Phone: r.Phone, Email: r.Email, AddressLine1: r.AddressLine1, City: r.City, Region: r.Region,
		ContactPrefs: clientrecord.ContactPrefs{Channels: []clientapi.Channel{clientapi.ChannelEmail}},
		Synthetic:    true,
	}
}

// newStaff generates one login's id, password and TOTP secret.
func newStaff(role authz.Role, name, email string) (staff, error) {
	id, err := ids.NewUUID()
	if err != nil {
		return staff{}, err
	}
	pw := make([]byte, passwordBytes)
	if _, err := rand.Read(pw); err != nil {
		return staff{}, err
	}
	secret, err := totp.NewSecret()
	if err != nil {
		return staff{}, err
	}
	return staff{role: role, name: name, email: email, id: id, password: base64.RawURLEncoding.EncodeToString(pw), secret: secret}, nil
}

// credentialsText lists the clinic id and each login: role, email,
// password, TOTP secret and its otpauth URI.
func credentialsText(clinicID string, people []staff) string {
	var b strings.Builder
	b.WriteString("SYNTHETIC clinic for trying Bedstone. These logins open synthetic data only.\n")
	b.WriteString("clinic: " + clinicID + "\n")
	for _, p := range people {
		secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(p.secret)
		uri := "otpauth://totp/" + totpIssuer + ":" + p.email + "?secret=" + secret + "&issuer=" + totpIssuer + "&digits=6&period=30&algorithm=SHA1"
		b.WriteString("\n" + string(p.role) + "\n")
		b.WriteString("email: " + p.email + "\npassword: " + p.password + "\ntotp secret: " + secret + "\ntotp uri: " + uri + "\n")
	}
	return b.String()
}

// writeNewFile creates path with mode 0600 and refuses a file that exists.
func writeNewFile(path, content string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// run seeds one clinic. On failure it prints one line naming the step,
// never a value.
func run(ctx context.Context, envPath, outPath string, loc *time.Location, now time.Time, out io.Writer) error {
	fail := func(step string) error {
		fmt.Fprintln(out, "failed: "+step)
		return errors.New(step)
	}
	if _, err := os.Stat(outPath); err == nil {
		fmt.Fprintln(out, "refused: "+outPath+" already exists")
		return errors.New("output exists")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail("check output file")
	}
	env, err := config.Load(envPath)
	if err != nil {
		return fail("load env file")
	}
	if err := config.Require(env, envOwnerDSNKey, config.EnvDBDSN, config.EnvFieldKey); err != nil {
		return fail("env file is missing a required key")
	}
	cfg, err := config.FromMap(env)
	if err != nil {
		return fail("field key")
	}

	// Migrations as the owner.
	owner, err := pgx.Connect(ctx, env[envOwnerDSNKey])
	if err != nil {
		return fail("connect as owner")
	}
	all, err := allmigrations.FS()
	if err != nil {
		_ = owner.Close(ctx)
		return fail("merge migrations")
	}
	err = migrate.Up(ctx, owner, all)
	_ = owner.Close(ctx)
	if err != nil {
		return fail("apply migrations")
	}

	pool, err := pgxpool.New(ctx, cfg.DBDSN)
	if err != nil {
		return fail("open app pool")
	}
	defer pool.Close()

	clinicID, people, err := seedClinic(ctx, pool, cfg.FieldKey, loc, now)
	if err != nil {
		return fail(err.Error())
	}
	if err := writeNewFile(outPath, credentialsText(clinicID, people)); err != nil {
		return fail("write credentials file")
	}
	fmt.Fprintf(out, "seeded a synthetic clinic; logins written to %s\n", outPath)
	return nil
}

// seedClinic makes the clinic, its staff and its data. Its errors name a
// step only.
func seedClinic(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, loc *time.Location, now time.Time) (string, []staff, error) {
	clinicID, err := ids.NewUUID()
	if err != nil {
		return "", nil, errors.New("generate ids")
	}
	suffix := clinicID[:8]
	var people []staff
	for _, p := range []struct {
		role authz.Role
		name string
	}{{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleFrontDesk, "SYNTH Front Desk"}, {authz.RoleClinician, "SYNTH Clinician"}} {
		email := "synth." + strings.ReplaceAll(string(p.role), "_", "") + "." + suffix + "@example.test"
		s, err := newStaff(p.role, p.name, email)
		if err != nil {
			return "", nil, errors.New("generate logins")
		}
		people = append(people, s)
	}
	admin, clin := people[0], people[2]

	sw, _ := json.Marshal(switches.Defaults())
	if err := tenancy.WithTenant(ctx, pool, clinicID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, hipaa_covered, switches, synthetic) VALUES ($1, $2, true, $3, true)`,
			clinicID, "SYNTH Clinic "+suffix, string(sw))
		return err
	}); err != nil {
		return "", nil, errors.New("insert clinic")
	}
	us := pgusers.New(pool)
	for _, p := range people {
		hash, err := password.Hash(p.password)
		if err != nil {
			return "", nil, errors.New("hash password")
		}
		sealed, err := fieldcrypt.Seal(fieldKey, p.secret, fieldcrypt.TOTPSecretAAD(clinicID, p.id))
		if err != nil {
			return "", nil, errors.New("seal totp secret")
		}
		if err := us.Create(ctx, users.User{ID: p.id, TenantID: clinicID, Email: p.email, DisplayName: p.name, Role: p.role,
			PasswordHash: hash, TOTPSecretEnc: sealed, MFAEnabled: true, Synthetic: true}); err != nil {
			return "", nil, errors.New("insert staff")
		}
	}

	catalog, err := catalogpg.New(pool)
	if err != nil {
		return "", nil, errors.New("catalog")
	}
	sessionType, _ := ids.NewUUID()
	intakeType, _ := ids.NewUUID()
	if err := catalog.AddAppointmentType(ctx, scheduling.AppointmentType{ID: sessionType, TenantID: clinicID, Name: "SYNTH Session", Length: 50 * time.Minute}); err != nil {
		return "", nil, errors.New("appointment types")
	}
	if err := catalog.AddAppointmentType(ctx, scheduling.AppointmentType{ID: intakeType, TenantID: clinicID, Name: "SYNTH Intake", Length: 80 * time.Minute}); err != nil {
		return "", nil, errors.New("appointment types")
	}
	if err := catalog.PutSchedule(ctx, scheduling.Schedule{TenantID: clinicID, ClinicianID: clin.id, TimeZone: loc.String()}); err != nil {
		return "", nil, errors.New("clinician schedule")
	}

	data, relay, err := serverwire.DataDeps(pool, fieldKey)
	if err != nil {
		return "", nil, errors.New("services")
	}
	adminActor := authz.Actor{TenantID: clinicID, UserID: admin.id, Role: authz.RoleAdmin, MFAVerified: true}
	clinActor := authz.Actor{TenantID: clinicID, UserID: clin.id, Role: authz.RoleClinician, MFAVerified: true}

	var clientIDs []string
	for _, r := range clientfixtures.Generate(now.Unix(), clientCount, clinicID) {
		id, err := data.Clients.CreateClient(ctx, clinicID, adminActor, synthClient(r))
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
			ID: apptID, TenantID: clinicID, ClinicianID: clin.id, ClientRef: clientIDs[p.client], TypeID: sessionType,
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

	// The chain must verify after all of it.
	chainOK, err := verifyChain(ctx, pool, clinicID)
	if err != nil || !chainOK {
		return "", nil, errors.New("audit chain check")
	}
	return clinicID, people, nil
}

// verifyChain reads the clinic's chain and checks every link.
func verifyChain(ctx context.Context, pool *pgxpool.Pool, clinicID string) (bool, error) {
	events, err := chainStore(pool).All(ctx, clinicID)
	if err != nil {
		return false, err
	}
	ok, _ := audit.Verify(events)
	return ok, nil
}

// chainStore is the clinic chain's store.
func chainStore(pool *pgxpool.Pool) audit.Store { return pgstore.New(pool) }
