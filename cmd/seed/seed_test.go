package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"newmill-platform/internal/fieldcrypt"
	"newmill-platform/internal/switches"
)

// fakeSeedDB is the database side of run without PostgreSQL.
type fakeSeedDB struct {
	applyCalls []string
	seedCalls  []fakeSeedCall
	applyErr   error
	seedErr    error
	closed     int
}

type fakeSeedCall struct {
	appDSN       string
	clinicID     string
	userID       string
	passwordHash string
	sealedSecret []byte
	switchesJSON string
}

func (f *fakeSeedDB) ApplyCore(ctx context.Context, ownerDSN string) error {
	f.applyCalls = append(f.applyCalls, ownerDSN)
	return f.applyErr
}

func (f *fakeSeedDB) Seed(ctx context.Context, appDSN, clinicID, userID, passwordHash string, sealedSecret []byte, switchesJSON string) error {
	f.seedCalls = append(f.seedCalls, fakeSeedCall{
		appDSN:       appDSN,
		clinicID:     clinicID,
		userID:       userID,
		passwordHash: passwordHash,
		sealedSecret: sealedSecret,
		switchesJSON: switchesJSON,
	})
	return f.seedErr
}

func (f *fakeSeedDB) Close() error {
	f.closed++
	return nil
}

// makeEnv writes a temporary .env with the three required keys and returns its
// path, the values, and the decoded field key.
func makeEnv(t *testing.T) (string, map[string]string, []byte) {
	t.Helper()
	dir := t.TempDir()
	fieldKey := make([]byte, 32)
	if _, err := rand.Read(fieldKey); err != nil {
		t.Fatalf("generate field key: %v", err)
	}
	env := map[string]string{
		"NEWMILL_OWNER_DB_DSN": "postgres://SYNTH-owner-dsn-value",
		"NEWMILL_DB_DSN":       "postgres://SYNTH-app-dsn-value",
		"NEWMILL_FIELD_KEY":    base64.StdEncoding.EncodeToString(fieldKey),
	}
	var text strings.Builder
	for _, key := range []string{"NEWMILL_OWNER_DB_DSN", "NEWMILL_DB_DSN", "NEWMILL_FIELD_KEY"} {
		text.WriteString(key + "=" + env[key] + "\n")
	}
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte(text.String()), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	return path, env, fieldKey
}

func randomFieldKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("generate field key: %v", err)
	}
	return key
}

var uuidV4RE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestRunRefusesExistingOutBeforeDatabase(t *testing.T) {
	envPath, _, _ := makeEnv(t)
	outPath := filepath.Join(t.TempDir(), "seed-credentials.txt")
	if err := os.WriteFile(outPath, []byte("SYNTH existing\n"), 0o600); err != nil {
		t.Fatalf("seed credentials file: %v", err)
	}
	fake := &fakeSeedDB{}
	var out bytes.Buffer

	err := run(context.Background(), envPath, outPath, &out, fake)
	if err == nil {
		t.Fatal("run did not refuse an existing output file")
	}
	if out.String() != "refused: "+outPath+" already exists\n" {
		t.Errorf("output = %q; want one refusal line naming the path", out.String())
	}
	if len(fake.applyCalls) != 0 {
		t.Error("migrations were attempted before the refusal")
	}
	if len(fake.seedCalls) != 0 {
		t.Error("seeding was attempted before the refusal")
	}
}

func TestRunMissingEnvKeysAreNamedAndNoValuePrinted(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	hidden := "SYNTH-hidden-owner-dsn"
	if err := os.WriteFile(envPath, []byte("NEWMILL_OWNER_DB_DSN="+hidden+"\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	outPath := filepath.Join(dir, "seed-credentials.txt")
	fake := &fakeSeedDB{}
	var out bytes.Buffer

	err := run(context.Background(), envPath, outPath, &out, fake)
	if err == nil {
		t.Fatal("run did not fail on missing environment keys")
	}
	got := out.String()
	for _, key := range []string{"NEWMILL_DB_DSN", "NEWMILL_FIELD_KEY"} {
		if !strings.Contains(got, key) {
			t.Errorf("output does not name missing key %s", key)
		}
	}
	if strings.Contains(got, hidden) {
		t.Error("output holds a configuration value")
	}
	if len(fake.applyCalls) != 0 || len(fake.seedCalls) != 0 {
		t.Error("database was touched")
	}
}

func TestNewSeedUUIDsAreLowercaseCanonicalV4(t *testing.T) {
	sv, err := newSeed(randomFieldKey(t))
	if err != nil {
		t.Fatalf("newSeed: %v", err)
	}
	if sv.clinicID == sv.userID {
		t.Error("clinic and user ids are equal")
	}
	for _, id := range []string{sv.clinicID, sv.userID} {
		if !uuidV4RE.MatchString(id) {
			t.Errorf("id %q is not a lower-case canonical version 4 uuid", id)
		}
	}
}

func TestSealedSecretOpensWithOwnAADOnly(t *testing.T) {
	key := randomFieldKey(t)
	sv, err := newSeed(key)
	if err != nil {
		t.Fatalf("newSeed: %v", err)
	}

	opened, err := fieldcrypt.Open(key, sv.sealed, fieldcrypt.TOTPSecretAAD(sv.clinicID, sv.userID))
	if err != nil {
		t.Fatalf("open with its own aad: %v", err)
	}
	if !bytes.Equal(opened, sv.secret) {
		t.Error("sealed secret did not open to the generated secret")
	}

	otherID, err := newUUID()
	if err != nil {
		t.Fatalf("generate other user id: %v", err)
	}
	if _, err := fieldcrypt.Open(key, sv.sealed, fieldcrypt.TOTPSecretAAD(sv.clinicID, otherID)); !errors.Is(err, fieldcrypt.ErrDecrypt) {
		t.Errorf("open with another user's aad = %v; want ErrDecrypt", err)
	}
}

func TestRunWritesFiveLineCredentialsAndOnlyFinalLine(t *testing.T) {
	envPath, env, _ := makeEnv(t)
	outPath := filepath.Join(t.TempDir(), "seed-credentials.txt")
	fake := &fakeSeedDB{}
	var out bytes.Buffer

	if err := run(context.Background(), envPath, outPath, &out, fake); err != nil {
		t.Fatalf("run: %v (printed: %s)", err, out.String())
	}
	if out.String() != "seeded; login written to "+outPath+"\n" {
		t.Errorf("output = %q; want exactly the final line", out.String())
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read credentials file: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("credentials file has %d lines, want 5", len(lines))
	}
	if len(fake.seedCalls) != 1 {
		t.Fatalf("seed calls = %d, want 1", len(fake.seedCalls))
	}
	call := fake.seedCalls[0]

	if lines[0] != call.clinicID {
		t.Error("first line is not the clinic id")
	}
	if lines[1] != adminEmail {
		t.Error("second line is not the admin email")
	}
	pwBytes, err := base64.RawURLEncoding.DecodeString(lines[2])
	if err != nil || len(pwBytes) != passwordBytes {
		t.Error("third line is not a 24-byte raw URL base64 password")
	}
	secretBytes, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(lines[3])
	if err != nil || len(secretBytes) != 20 {
		t.Error("fourth line is not a base32 no-padding TOTP secret")
	}
	wantURI := "otpauth://totp/" + totpIssuer + ":" + adminEmail +
		"?secret=" + lines[3] + "&issuer=" + totpIssuer + "&digits=6&period=30&algorithm=SHA1"
	if lines[4] != wantURI {
		t.Error("fifth line is not the expected otpauth uri")
	}

	wantSwitches, err := json.Marshal(switches.Defaults())
	if err != nil {
		t.Fatalf("marshal default switches: %v", err)
	}
	if call.switchesJSON != string(wantSwitches) {
		t.Error("tenant switches are not switches.Defaults() JSON")
	}
	if call.appDSN != env["NEWMILL_DB_DSN"] {
		t.Error("seed did not use the app DSN")
	}
	if len(fake.applyCalls) != 1 || fake.applyCalls[0] != env["NEWMILL_OWNER_DB_DSN"] {
		t.Error("migrations did not use the owner DSN")
	}

	if strings.Contains(out.String(), lines[2]) || strings.Contains(out.String(), lines[3]) {
		t.Error("printed output holds the password or TOTP secret")
	}

	if runtime.GOOS == "windows" {
		t.Log("file modes are not honoured on Windows; skipping the mode check")
		return
	}
	info, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("stat credentials file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("credentials file mode is %v, want 0600", info.Mode().Perm())
	}
}

func TestRunFailingDatabaseStepWritesNoFile(t *testing.T) {
	cases := []struct {
		name string
		fake *fakeSeedDB
		step string
	}{
		{"migrations", &fakeSeedDB{applyErr: errors.New("fake: migrations failed")}, "apply core migrations"},
		{"seed", &fakeSeedDB{seedErr: errors.New("fake: seed failed")}, "seed tenant and admin user"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			envPath, _, _ := makeEnv(t)
			outPath := filepath.Join(t.TempDir(), "seed-credentials.txt")
			var out bytes.Buffer

			err := run(context.Background(), envPath, outPath, &out, tc.fake)
			if err == nil {
				t.Fatal("run did not fail at the database step")
			}
			if !strings.Contains(out.String(), "failed: "+tc.step) {
				t.Errorf("output %q does not name the failing step", out.String())
			}
			if _, err := os.Stat(outPath); !os.IsNotExist(err) {
				t.Error("credentials file was written after the database failure")
			}
			if tc.name == "migrations" && len(tc.fake.seedCalls) != 0 {
				t.Error("seeding ran after migrations failed")
			}
		})
	}
}
