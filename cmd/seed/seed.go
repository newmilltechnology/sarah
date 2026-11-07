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

	"newmill-platform/internal/config"
	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/identity/password"
	"newmill-platform/internal/identity/totp"
	"newmill-platform/internal/switches"
)

const (
	envOwnerDSNKey = "NEWMILL_OWNER_DB_DSN"

	clinicName       = "SYNTH Clinic"
	adminEmail       = "synth.admin@example.test"
	adminDisplayName = "SYNTH Admin"
	totpIssuer       = "Bedstone"

	passwordBytes = 24
)

// seedDB is the small database side of run. The real one talks to PostgreSQL
// through pgx; tests use a fake and never need a database.
type seedDB interface {
	// ApplyCore connects with the owner DSN and applies the core migrations,
	// then closes that connection.
	ApplyCore(ctx context.Context, ownerDSN string) error
	// Seed inserts the tenant and its admin user in one tenant transaction.
	Seed(ctx context.Context, appDSN, clinicID, userID, passwordHash string, sealedSecret []byte, switchesJSON string) error
	// Close releases every connection.
	Close() error
}

// seedValues holds the generated values of one seed.
type seedValues struct {
	clinicID     string
	userID       string
	password     string
	secret       []byte
	sealed       []byte
	hash         string
	switchesJSON string
}

// run writes one synthetic clinic and admin login. On any failure it writes one
// short line naming the step, never a value, to out and returns an error. On
// success it writes exactly the one closing line.
func run(ctx context.Context, envPath, outPath string, out io.Writer, database seedDB) error {
	fail := func(step string) error {
		msg := "failed: " + step
		fmt.Fprintln(out, msg)
		return errors.New(msg)
	}

	defer func() { _ = database.Close() }()

	// 1. Refuse an existing output file before touching the database.
	if _, err := os.Stat(outPath); err == nil {
		msg := "refused: " + outPath + " already exists"
		fmt.Fprintln(out, msg)
		return errors.New(msg)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail("check output file")
	}

	// 2. Load the environment and require the three keys.
	env, err := config.Load(envPath)
	if err != nil {
		return fail("load env file")
	}
	if err := config.Require(env, envOwnerDSNKey, config.EnvDBDSN, config.EnvFieldKey); err != nil {
		msg := "failed: " + err.Error()
		fmt.Fprintln(out, msg)
		return err
	}
	cfg, err := config.FromMap(env)
	if err != nil {
		msg := "failed: " + err.Error()
		fmt.Fprintln(out, msg)
		return err
	}

	// 3. Generate the ids, password, TOTP secret and sealed secret.
	sv, err := newSeed(cfg.FieldKey)
	if err != nil {
		return fail("generate seed values")
	}

	// 4. Apply the core migrations as the owner, then seed as the app role.
	if err := database.ApplyCore(ctx, env[envOwnerDSNKey]); err != nil {
		return fail("apply core migrations")
	}
	if err := database.Seed(ctx, env[config.EnvDBDSN], sv.clinicID, sv.userID, sv.hash, sv.sealed, sv.switchesJSON); err != nil {
		return fail("seed tenant and admin user")
	}

	// 5. Write the credentials only after the seed transaction commits.
	if err := writeNewFile(outPath, credentialsText(sv)); err != nil {
		return fail("write credentials file")
	}
	fmt.Fprintf(out, "seeded; login written to %s\n", outPath)
	return nil
}

// newSeed returns the generated ids, password, secret, sealed secret, hash and
// switches JSON. Every value comes from crypto/rand except the fixed names.
func newSeed(fieldKey []byte) (seedValues, error) {
	clinicID, err := newUUID()
	if err != nil {
		return seedValues{}, err
	}
	userID, err := newUUID()
	if err != nil {
		return seedValues{}, err
	}

	pw := make([]byte, passwordBytes)
	if _, err := rand.Read(pw); err != nil {
		return seedValues{}, err
	}
	plain := base64.RawURLEncoding.EncodeToString(pw)

	secret, err := totp.NewSecret()
	if err != nil {
		return seedValues{}, err
	}
	sealed, err := fieldcrypt.Seal(fieldKey, secret, fieldcrypt.TOTPSecretAAD(clinicID, userID))
	if err != nil {
		return seedValues{}, err
	}

	hash, err := password.Hash(plain)
	if err != nil {
		return seedValues{}, err
	}

	sw, err := json.Marshal(switches.Defaults())
	if err != nil {
		return seedValues{}, err
	}

	return seedValues{
		clinicID:     clinicID,
		userID:       userID,
		password:     plain,
		secret:       secret,
		sealed:       sealed,
		hash:         hash,
		switchesJSON: string(sw),
	}, nil
}

// newUUID returns a lower-case canonical version 4 uuid from crypto/rand.
func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	const hexDigits = "0123456789abcdef"
	out := make([]byte, 0, 36)
	for i, v := range b {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = append(out, hexDigits[v>>4], hexDigits[v&0x0f])
	}
	return string(out), nil
}

// credentialsText returns the five lines of the credentials file.
func credentialsText(sv seedValues) string {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sv.secret)
	uri := "otpauth://totp/" + totpIssuer + ":" + adminEmail +
		"?secret=" + secret + "&issuer=" + totpIssuer + "&digits=6&period=30&algorithm=SHA1"
	return sv.clinicID + "\n" + adminEmail + "\n" + sv.password + "\n" + secret + "\n" + uri + "\n"
}

// writeNewFile creates path with mode 0600 and refuses a file that already
// exists, even one that appears between check and write.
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
