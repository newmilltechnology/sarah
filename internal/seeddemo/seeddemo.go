// Package seeddemo makes one synthetic business to try Bedstone with,
// through the server's own services, so every change is in its audit
// chain: the synthetic clinic (clinic.go, on the care seed in care.go), a
// synthetic property company (property.go), construction company
// (construction.go) or neutral business (neutral.go), or one business of
// each suite (suites.go: allied.go to vet.go). Each seed sits behind its
// assembly's tags and calls only the modules that build carries; with no
// assembly tag (development) all of them are here. Used by
// cmd/seedclinic and by the installer's setup.
package seeddemo

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/identity/totp"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenancy"
)

const (
	totpIssuer    = "Bedstone"
	passwordBytes = 24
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

// credentialsText lists the business id and each login: role, email,
// password, TOTP secret and its otpauth URI. kind names the business
// ("clinic", "property company", "business"); the id's label stays
// "clinic", the field the window prefills.
func credentialsText(kind, clinicID string, people []staff) string {
	var b strings.Builder
	b.WriteString("SYNTHETIC " + kind + " for trying Bedstone. These logins open synthetic data only.\n")
	b.WriteString("clinic: " + clinicID + "\n")
	for _, p := range people {
		secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(p.secret)
		uri := "otpauth://totp/" + totpIssuer + ":" + p.email + "?secret=" + secret + "&issuer=" + totpIssuer + "&digits=6&period=30&algorithm=SHA1"
		b.WriteString("\n" + string(p.role) + "\n")
		b.WriteString("email: " + p.email + "\npassword: " + p.password + "\ntotp secret: " + secret + "\ntotp uri: " + uri + "\n")
	}
	return b.String()
}

// seat is one login a seed asks for.
type seat struct {
	role authz.Role
	name string
}

// seedTenant makes the synthetic business named name (plus a suffix of
// its id) with default switches, HIPAA-covered or not, and one login per
// seat, each with a password and TOTP secret. It returns the business id
// and the logins, in seat order.
func seedTenant(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte, name string, hipaa bool, seats []seat) (string, []staff, error) {
	clinicID, err := ids.NewUUID()
	if err != nil {
		return "", nil, errors.New("generate ids")
	}
	suffix := clinicID[:8]
	var people []staff
	for _, p := range seats {
		email := "synth." + strings.ReplaceAll(string(p.role), "_", "") + "." + suffix + "@example.test"
		s, err := newStaff(p.role, p.name, email)
		if err != nil {
			return "", nil, errors.New("generate logins")
		}
		people = append(people, s)
	}

	sw, _ := json.Marshal(switches.Defaults())
	if err := tenancy.WithTenant(ctx, pool, clinicID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, hipaa_covered, switches, synthetic) VALUES ($1, $2, $4, $3, true)`,
			clinicID, name+" "+suffix, string(sw), hipaa)
		return err
	}); err != nil {
		return "", nil, errors.New("insert business")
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
