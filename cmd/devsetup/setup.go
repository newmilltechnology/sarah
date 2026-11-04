package main

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"newmill-platform/internal/config"
	"newmill-platform/internal/devcert"
)

const (
	ownerRole = "newmill_owner"
	appRole   = "newmill_app"
	devDB     = "newmill_dev"
	testDB    = "newmill_test"
	superDB   = "postgres"

	envOwnerDSNKey   = "NEWMILL_OWNER_DB_DSN"
	envTestAppDSNKey = "NEWMILL_TEST_APP_DB_DSN"

	certFileName = "cert.pem"
	keyFileName  = "key.pem"

	hexPasswordLen = 64
	fieldKeyLen    = 32
)

// undoStatements are the statements Nicky can run as the superuser to undo
// step 5 and later. They hold no secret and are safe because every one of
// them is IF EXISTS.
const undoStatements = "DROP DATABASE IF EXISTS newmill_test;\n" +
	"DROP DATABASE IF EXISTS newmill_dev;\n" +
	"DROP ROLE IF EXISTS newmill_app;\n" +
	"DROP ROLE IF EXISTS newmill_owner;\n"

// hexPasswordRE matches exactly 64 characters of 0-9 a-f and nothing else.
var hexPasswordRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// db is the small database side of run. The real one talks to PostgreSQL
// through pgx; tests use a fake and never need a database.
type db interface {
	// Connect connects to the postgres database as the superuser. The
	// password is held only in the connection config, never in a string.
	Connect(user, password string) error
	// RoleExists reports whether the role exists in pg_roles.
	RoleExists(name string) (bool, error)
	// DatabaseExists reports whether the database exists in pg_database.
	DatabaseExists(name string) (bool, error)
	// Exec runs one statement of step 5 as the superuser.
	Exec(statement string) error
	// MigrateAs connects to newmill_dev as owner and applies the core
	// migrations there.
	MigrateAs(owner, password string) error
	// Close releases every connection.
	Close() error
}

// passReader reads a hidden password and returns it as bytes.
type passReader func() ([]byte, error)

// run performs the whole setup against root and database. On any failure it
// writes one short line naming the step, never a value, to out and returns an
// error. From step 5 on the line is followed by undoStatements. On success it
// writes exactly the three closing lines.
func run(in io.Reader, out io.Writer, readPass passReader, root string, database db) error {
	fail := func(step string, undo bool) error {
		msg := "failed: " + step
		fmt.Fprintln(out, msg)
		if undo {
			fmt.Fprint(out, undoStatements)
		}
		return errors.New(msg)
	}

	defer func() { _ = database.Close() }()

	// 1. Refuse unless this is the repo folder, and refuse if any file we
	// would write already exists. Both checks happen before any prompt.
	if err := checkFolder(root); err != nil {
		return fail(err.Error(), false)
	}

	// 2. Ask for the superuser name and password.
	superuser, superPW, err := readSuperuser(in, readPass)
	if err != nil {
		return fail(err.Error(), false)
	}

	// 3. Refuse if any role or database we would create already exists.
	if err := database.Connect(superuser, superPW); err != nil {
		return fail("connect as superuser", false)
	}
	for _, role := range []string{ownerRole, appRole} {
		exists, err := database.RoleExists(role)
		if err != nil {
			return fail("check existing roles", false)
		}
		if exists {
			return fail("role "+role+" already exists", false)
		}
	}
	for _, name := range []string{devDB, testDB} {
		exists, err := database.DatabaseExists(name)
		if err != nil {
			return fail("check existing databases", false)
		}
		if exists {
			return fail("database "+name+" already exists", false)
		}
	}

	// 4. Generate the two role passwords and the field key.
	ownerPW, appPW, fieldKey, err := generateSecrets()
	if err != nil {
		return fail("generate passwords", false)
	}

	// 5. Create the roles and databases, one statement at a time. Any
	// failure here can leave earlier statements behind, so offer the undo.
	statements, err := setupStatements(ownerPW, appPW)
	if err != nil {
		return fail("build role statements", true)
	}
	for _, statement := range statements {
		if err := database.Exec(statement); err != nil {
			return fail("create roles and databases", true)
		}
	}

	// 6. Apply the core migrations to newmill_dev as the owner.
	// newmill_test stays empty on purpose.
	if err := database.MigrateAs(ownerRole, ownerPW); err != nil {
		return fail("apply migrations", true)
	}

	// 7. Write .env, refusing to touch an existing file.
	if err := writeNewFile(filepath.Join(root, ".env"), envText(ownerPW, appPW, fieldKey)); err != nil {
		return fail("write .env", true)
	}

	// 8. Generate the development certificate.
	certsDir := filepath.Join(root, "dev", "certs")
	if err := os.MkdirAll(certsDir, 0o755); err != nil {
		return fail("create dev/certs", true)
	}
	if err := devcert.Generate(certsDir); err != nil {
		return fail("generate dev certs", true)
	}

	// 9. Exactly three closing lines.
	fmt.Fprint(out, "roles and databases created\nwrote .env\nwrote dev/certs\n")
	return nil
}

// checkFolder returns nil when root holds go.mod with module
// newmill-platform and none of .env, dev/certs/cert.pem or dev/certs/key.pem
// exists yet. Every error is a short plain message naming a file, never a
// value.
func checkFolder(root string) error {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil || !hasModuleLine(string(data)) {
		return errors.New("go.mod with module newmill-platform not found")
	}
	for _, rel := range []string{
		".env",
		filepath.Join("dev", "certs", certFileName),
		filepath.Join("dev", "certs", keyFileName),
	} {
		_, err := os.Stat(filepath.Join(root, rel))
		if err == nil {
			return errors.New(filepath.ToSlash(rel) + " already exists")
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return errors.New("check existing files")
		}
	}
	return nil
}

// hasModuleLine reports whether s has a line that is exactly
// "module newmill-platform".
func hasModuleLine(s string) bool {
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) == "module newmill-platform" {
			return true
		}
	}
	return false
}

// readSuperuser reads one line for the superuser name, where empty means
// postgres, then the hidden password. The password never reaches an error.
func readSuperuser(in io.Reader, readPass passReader) (user, password string, err error) {
	line, rerr := bufio.NewReader(in).ReadString('\n')
	if rerr != nil && line == "" {
		return "", "", errors.New("read superuser name")
	}
	user = strings.TrimSpace(line)
	if user == "" {
		user = "postgres"
	}
	pw, err := readPass()
	if err != nil {
		return "", "", errors.New("read superuser password")
	}
	return user, string(pw), nil
}

// generateSecrets returns two hex role passwords of 64 characters and a
// 32-byte field key, all from crypto/rand.
func generateSecrets() (ownerPW, appPW string, fieldKey []byte, err error) {
	if ownerPW, err = hexPassword(); err != nil {
		return "", "", nil, err
	}
	if appPW, err = hexPassword(); err != nil {
		return "", "", nil, err
	}
	fieldKey = make([]byte, fieldKeyLen)
	if _, err := rand.Read(fieldKey); err != nil {
		return "", "", nil, errors.New("field key")
	}
	return ownerPW, appPW, fieldKey, nil
}

// hexPassword returns 32 bytes from crypto/rand hex-encoded to exactly 64
// characters of 0-9 a-f.
func hexPassword() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", errors.New("password")
	}
	return hex.EncodeToString(buf), nil
}

// setupStatements is the only place a password meets SQL. CREATE ROLE cannot
// take a bind parameter, so it refuses any password that is not exactly 64
// characters of 0-9 a-f and otherwise builds the five statements of step 5 in
// order. The error never contains a password.
func setupStatements(ownerPW, appPW string) ([]string, error) {
	if !hexPasswordRE.MatchString(ownerPW) || !hexPasswordRE.MatchString(appPW) {
		return nil, errors.New("devsetup: role passwords must be exactly 64 characters of 0-9 a-f")
	}
	return []string{
		`CREATE ROLE ` + ownerRole + ` LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD '` + ownerPW + `'`,
		`CREATE ROLE ` + appRole + ` LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD '` + appPW + `'`,
		`GRANT ` + appRole + ` TO ` + ownerRole,
		`CREATE DATABASE ` + devDB + ` OWNER ` + ownerRole,
		`CREATE DATABASE ` + testDB + ` OWNER ` + ownerRole,
	}, nil
}

// dsn builds a postgres:// connection string for a role and database.
func dsn(role, password, database string) string {
	return "postgres://" + role + ":" + password + "@localhost:5432/" + database + "?sslmode=disable"
}

// envText returns the .env content: the five keys of the setup, one per line,
// KEY=value.
func envText(ownerPW, appPW string, fieldKey []byte) string {
	return strings.Join([]string{
		config.EnvDBDSN + "=" + dsn(appRole, appPW, devDB),
		envOwnerDSNKey + "=" + dsn(ownerRole, ownerPW, devDB),
		config.EnvTestDBDSN + "=" + dsn(ownerRole, ownerPW, testDB),
		envTestAppDSNKey + "=" + dsn(appRole, appPW, testDB),
		config.EnvFieldKey + "=" + base64.StdEncoding.EncodeToString(fieldKey),
	}, "\n") + "\n"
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
