package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/config"
)

// fakeDB is the database side of run without PostgreSQL.
type fakeDB struct {
	connectUser string
	roles       map[string]bool
	dbs         map[string]bool
	statements  []string
	execFailOn  int // 0-based statement index whose Exec fails; -1 for none
	migrateUser string
	migrateErr  error
	closed      int
}

func newFakeDB() *fakeDB {
	return &fakeDB{roles: map[string]bool{}, dbs: map[string]bool{}, execFailOn: -1}
}

func (f *fakeDB) Connect(user, password string) error {
	f.connectUser = user
	return nil
}

func (f *fakeDB) RoleExists(name string) (bool, error) { return f.roles[name], nil }

func (f *fakeDB) DatabaseExists(name string) (bool, error) { return f.dbs[name], nil }

func (f *fakeDB) Exec(statement string) error {
	if len(f.statements) == f.execFailOn {
		return errors.New("fake: exec failed")
	}
	f.statements = append(f.statements, statement)
	return nil
}

func (f *fakeDB) MigrateAs(owner, password string) error {
	f.migrateUser = owner
	return f.migrateErr
}

func (f *fakeDB) Close() error {
	f.closed++
	return nil
}

const synthSuperPW = "SYNTH-super-pw"

// runIn runs setup with a fake database in dir and returns everything it
// printed.
func runIn(t *testing.T, dir, stdin string, database *fakeDB) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(strings.NewReader(stdin), &out, func() ([]byte, error) {
		return []byte(synthSuperPW), nil
	}, dir, database)
	return out.String(), err
}

// seedRepo makes a temporary folder that looks like the repo root.
func seedRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module newmill-platform\n\ngo 1.27.3\n"), 0o600)
	if err != nil {
		t.Fatalf("seed go.mod: %v", err)
	}
	return dir
}

// extractPW lifts the hex password out of a generated CREATE ROLE statement.
func extractPW(t *testing.T, statement string) string {
	t.Helper()
	const marker = "PASSWORD '"
	i := strings.Index(statement, marker)
	if i < 0 {
		t.Fatalf("statement has no password clause")
	}
	rest := statement[i+len(marker):]
	j := strings.Index(rest, "'")
	if j < 0 {
		t.Fatalf("password clause is not closed")
	}
	return rest[:j]
}

func TestSetupStatementsExact(t *testing.T) {
	ownerPW := strings.Repeat("a", 64)
	appPW := strings.Repeat("0123456789abcdef", 4)
	got, err := setupStatements(ownerPW, appPW)
	if err != nil {
		t.Fatalf("setupStatements: %v", err)
	}
	want := []string{
		`CREATE ROLE newmill_owner LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD '` + ownerPW + `'`,
		`CREATE ROLE newmill_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD '` + appPW + `'`,
		`GRANT newmill_app TO newmill_owner`,
		`CREATE DATABASE newmill_dev OWNER newmill_owner`,
		`CREATE DATABASE newmill_test OWNER newmill_owner`,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d statements, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("statement %d:\n got %q\nwant %q", i, got[i], want[i])
		}
	}
}

func TestSetupStatementsRefuses(t *testing.T) {
	good := strings.Repeat("a", 64)
	bad := []struct {
		name, pw string
	}{
		{"quote", strings.Repeat("a", 63) + "'"},
		{"space", strings.Repeat("a", 63) + " "},
		{"uppercase", strings.Repeat("A", 64)},
		{"too short", strings.Repeat("a", 63)},
		{"too long", strings.Repeat("a", 65)},
		{"empty", ""},
		{"non hex", strings.Repeat("g", 64)},
	}
	for _, tc := range bad {
		for _, asOwner := range []bool{true, false} {
			ownerPW, appPW := good, tc.pw
			if asOwner {
				ownerPW, appPW = tc.pw, good
			}
			role := "app"
			if asOwner {
				role = "owner"
			}
			statements, err := setupStatements(ownerPW, appPW)
			if err == nil {
				t.Errorf("%s as %s: refused nothing", tc.name, role)
			}
			if statements != nil {
				t.Errorf("%s as %s: returned statements anyway", tc.name, role)
			}
			if err != nil && tc.pw != "" && strings.Contains(err.Error(), tc.pw) {
				t.Errorf("%s as %s: error repeats the password", tc.name, role)
			}
		}
	}
}

func TestEnvText(t *testing.T) {
	ownerPW := strings.Repeat("a", 64)
	appPW := strings.Repeat("b", 64)
	fieldKey := bytes.Repeat([]byte{0x42}, 32)

	text := envText(ownerPW, appPW, fieldKey)
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(envPath, []byte(text), 0o600); err != nil {
		t.Fatalf("write env: %v", err)
	}

	m, err := config.Load(envPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	want := map[string]string{
		"NEWMILL_DB_DSN":          "postgres://newmill_app:" + appPW + "@localhost:5432/newmill_dev?sslmode=disable",
		"NEWMILL_OWNER_DB_DSN":    "postgres://newmill_owner:" + ownerPW + "@localhost:5432/newmill_dev?sslmode=disable",
		"NEWMILL_TEST_DB_DSN":     "postgres://newmill_owner:" + ownerPW + "@localhost:5432/newmill_test?sslmode=disable",
		"NEWMILL_TEST_APP_DB_DSN": "postgres://newmill_app:" + appPW + "@localhost:5432/newmill_test?sslmode=disable",
		"NEWMILL_FIELD_KEY":       base64.StdEncoding.EncodeToString(fieldKey),
	}
	if len(m) != len(want) {
		t.Fatalf("env has %d keys, want %d", len(m), len(want))
	}
	for key, wantValue := range want {
		got, ok := m[key]
		if !ok {
			t.Errorf("missing key %s", key)
			continue
		}
		if got != wantValue {
			t.Errorf("value of %s is not the expected one", key)
		}
	}

	for key, wantRoleAndDB := range map[string]string{
		"NEWMILL_DB_DSN":          "newmill_app|" + devDB,
		"NEWMILL_OWNER_DB_DSN":    "newmill_owner|" + devDB,
		"NEWMILL_TEST_DB_DSN":     "newmill_owner|" + testDB,
		"NEWMILL_TEST_APP_DB_DSN": "newmill_app|" + testDB,
	} {
		cfg, err := pgx.ParseConfig(m[key])
		if err != nil {
			t.Errorf("%s does not parse with pgx.ParseConfig", key)
			continue
		}
		want := strings.SplitN(wantRoleAndDB, "|", 2)
		if cfg.User != want[0] || cfg.Database != want[1] {
			t.Errorf("%s parses to an unexpected role or database", key)
		}
		if cfg.Host != "localhost" || cfg.Port != 5432 {
			t.Errorf("%s does not point at localhost:5432", key)
		}
	}

	if _, err := config.FromMap(m); err != nil {
		t.Errorf("NEWMILL_FIELD_KEY fails config.FromMap: %v", err)
	}
}

func TestWriteNewFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")

	if err := writeNewFile(path, "first\n"); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if err := writeNewFile(path, "second\n"); err == nil {
		t.Fatal("second write did not refuse the existing file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(data) != "first\n" {
		t.Error("existing content was changed")
	}
	if runtime.GOOS == "windows" {
		t.Log("file modes are not honoured on Windows; skipping the mode check")
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode is %v, want 0600", info.Mode().Perm())
	}
}

func TestRunFullFake(t *testing.T) {
	dir := seedRepo(t)
	fake := newFakeDB()

	out, err := runIn(t, dir, "postgres\n", fake)
	if err != nil {
		t.Fatalf("run: %v (printed: %s)", err, out)
	}
	if out != "roles and databases created\nwrote .env\nwrote dev/certs\n" {
		t.Errorf("printed %q, want exactly the three closing lines", out)
	}
	if fake.connectUser != "postgres" {
		t.Errorf("connected as %q, want postgres", fake.connectUser)
	}
	if len(fake.statements) != 5 {
		t.Fatalf("ran %d statements, want 5", len(fake.statements))
	}
	if fake.migrateUser != ownerRole {
		t.Errorf("migrations ran as %q, want %s", fake.migrateUser, ownerRole)
	}
	if fake.closed == 0 {
		t.Error("database was never closed")
	}

	ownerPW := extractPW(t, fake.statements[0])
	appPW := extractPW(t, fake.statements[1])
	if ownerPW == appPW || len(ownerPW) != 64 || len(appPW) != 64 {
		t.Fatal("role passwords are not two distinct 64-character values")
	}

	m, err := config.Load(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatalf("load .env: %v", err)
	}
	if len(m) != 5 {
		t.Errorf(".env has %d keys, want 5", len(m))
	}
	fieldKeyB64 := m[config.EnvFieldKey]
	if decoded, err := base64.StdEncoding.DecodeString(fieldKeyB64); err != nil || len(decoded) != 32 {
		t.Error("NEWMILL_FIELD_KEY is not 32 bytes of base64 std")
	}

	for _, secret := range []string{ownerPW, appPW, fieldKeyB64, synthSuperPW} {
		if strings.Contains(out, secret) {
			t.Error("output holds a secret value")
		}
	}

	for _, name := range []string{certFileName, keyFileName} {
		if _, err := os.Stat(filepath.Join(dir, "dev", "certs", name)); err != nil {
			t.Errorf("dev/certs/%s was not written", name)
		}
	}
}

func TestRunEmptySuperuserMeansPostgres(t *testing.T) {
	dir := seedRepo(t)
	fake := newFakeDB()
	if _, err := runIn(t, dir, "\n", fake); err != nil {
		t.Fatalf("run: %v", err)
	}
	if fake.connectUser != "postgres" {
		t.Errorf("connected as %q, want postgres", fake.connectUser)
	}
}

func TestRunRefusesBeforeCreate(t *testing.T) {
	cases := []struct {
		name string
		seed func(t *testing.T, dir string, fake *fakeDB)
		// want names what the refusal line must name.
		want string
		// connected tells whether the run must reach the database at all.
		connected bool
	}{
		{
			name: "existing .env",
			seed: seedFile(".env"),
			want: ".env already exists",
		},
		{
			name: "existing cert.pem",
			seed: seedFile(filepath.Join("dev", "certs", "cert.pem")),
			want: "dev/certs/cert.pem already exists",
		},
		{
			name: "existing key.pem",
			seed: seedFile(filepath.Join("dev", "certs", "key.pem")),
			want: "dev/certs/key.pem already exists",
		},
		{
			name: "missing go.mod",
			seed: func(*testing.T, string, *fakeDB) {},
			want: "go.mod with module newmill-platform not found",
		},
		{
			name:      "existing owner role",
			seed:      func(_ *testing.T, _ string, fake *fakeDB) { fake.roles[ownerRole] = true },
			want:      "role newmill_owner already exists",
			connected: true,
		},
		{
			name:      "existing app role",
			seed:      func(_ *testing.T, _ string, fake *fakeDB) { fake.roles[appRole] = true },
			want:      "role newmill_app already exists",
			connected: true,
		},
		{
			name:      "existing dev database",
			seed:      func(_ *testing.T, _ string, fake *fakeDB) { fake.dbs[devDB] = true },
			want:      "database newmill_dev already exists",
			connected: true,
		},
		{
			name:      "existing test database",
			seed:      func(_ *testing.T, _ string, fake *fakeDB) { fake.dbs[testDB] = true },
			want:      "database newmill_test already exists",
			connected: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var dir string
			if tc.name == "missing go.mod" {
				dir = t.TempDir()
			} else {
				dir = seedRepo(t)
			}
			fake := newFakeDB()
			tc.seed(t, dir, fake)
			devBefore := folderExists(t, dir, "dev")
			envBefore := folderExists(t, dir, ".env")

			out, err := runIn(t, dir, "postgres\n", fake)
			if err == nil {
				t.Fatal("run did not stop")
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("output %q does not name %q", out, tc.want)
			}
			if strings.Contains(out, synthSuperPW) {
				t.Error("output holds the superuser password")
			}
			if len(fake.statements) != 0 {
				t.Errorf("run reached CREATE anyway: %d statements", len(fake.statements))
			}
			if fake.migrateUser != "" {
				t.Error("run reached migrations")
			}
			if !tc.connected && fake.connectUser != "" {
				t.Error("run connected before the refusal")
			}
			if tc.connected && fake.connectUser != "postgres" {
				t.Errorf("connected as %q, want postgres", fake.connectUser)
			}
			if folderExists(t, dir, "dev") != devBefore {
				t.Error("the dev folder appeared during the run")
			}
			if folderExists(t, dir, ".env") != envBefore {
				t.Error(".env was written during the run")
			}
		})
	}
}

// folderExists reports whether rel exists inside dir.
func folderExists(t *testing.T, dir, rel string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, rel))
	if err == nil {
		return true
	}
	if !os.IsNotExist(err) {
		t.Fatalf("stat %s: %v", rel, err)
	}
	return false
}

// seedFile returns a seeder that creates rel inside dir before the run.
func seedFile(rel string) func(t *testing.T, dir string, fake *fakeDB) {
	return func(t *testing.T, dir string, _ *fakeDB) {
		t.Helper()
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("seed dir: %v", err)
		}
		if err := os.WriteFile(path, []byte("SYNTH existing\n"), 0o600); err != nil {
			t.Fatalf("seed file: %v", err)
		}
	}
}

func TestRunStep5FailurePrintsUndo(t *testing.T) {
	dir := seedRepo(t)
	fake := newFakeDB()
	// The fourth statement, CREATE DATABASE newmill_dev, fails, so two
	// roles are already behind it.
	fake.execFailOn = 3

	out, err := runIn(t, dir, "postgres\n", fake)
	if err == nil {
		t.Fatal("run did not stop at the failing statement")
	}
	if len(fake.statements) != 3 {
		t.Errorf("only the statements before the failure ran: got %d, want 3", len(fake.statements))
	}
	want := "failed: create roles and databases\n" + undoStatements
	if out != want {
		t.Errorf("printed exactly:\n%s\nwant:\n%s", out, want)
	}

	ownerPW := extractPW(t, fake.statements[0])
	appPW := extractPW(t, fake.statements[1])
	for _, secret := range []string{ownerPW, appPW, synthSuperPW} {
		if strings.Contains(out, secret) {
			t.Error("output holds a secret value")
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
		t.Error(".env was written after the failure")
	}
}

func TestRunLateFailurePrintsUndo(t *testing.T) {
	dir := seedRepo(t)
	fake := newFakeDB()
	fake.migrateErr = errors.New("fake: migrations failed")

	out, err := runIn(t, dir, "postgres\n", fake)
	if err == nil {
		t.Fatal("run did not stop at migrations")
	}
	if !strings.Contains(out, "failed: apply migrations") {
		t.Errorf("output %q does not name the failing step", out)
	}
	if !strings.Contains(out, undoStatements) {
		t.Errorf("output misses the undo statements:\n%s", out)
	}
	for _, line := range strings.Split(strings.TrimSuffix(undoStatements, "\n"), "\n") {
		if !strings.Contains(out, line) {
			t.Errorf("undo line %q missing from output", line)
		}
	}
	if strings.Contains(out, synthSuperPW) {
		t.Error("output holds the superuser password")
	}
	if _, err := os.Stat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
		t.Error(".env was written after the failure")
	}
}
