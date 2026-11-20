package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/allmigrations"
	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/backup"
	"newmill-platform/internal/config"
	"newmill-platform/internal/devcert"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/seeddemo"
)

const (
	defaultPort  = 54329
	serviceName  = "BedstoneDB"
	databaseName = "bedstone"
	ownerRole    = "newmill_owner"
	appRole      = "newmill_app"
	backupRole   = "newmill_backup"
	superRole    = "postgres"

	envFile    = "bedstone.env"
	loginsFile = "synthetic-logins.txt"
	windowFile = "window.json"

	// ServerAddr is where the installed server listens: not 8443, which a
	// development server on the same machine uses.
	ServerAddr = "127.0.0.1:47443"

	// EnvOwnerDSN, EnvClinicID and EnvCerts are the keys bedstone.env adds
	// to the server's own.
	EnvOwnerDSN  = "NEWMILL_OWNER_DB_DSN"
	EnvClinicID  = "NEWMILL_CLINIC_ID"
	EnvCerts     = "NEWMILL_CERTS"
	EnvBackupKey = "NEWMILL_BACKUP_KEY"
	EnvPgBin     = "NEWMILL_PG_BIN"
	EnvDataDir   = "NEWMILL_DATA_DIR"
	EnvBackupDSN = "NEWMILL_BACKUP_DB_DSN"
	// EnvLocked lists the security switches a clinic build locks ("all", or
	// names joined by commas); empty in the core, where every setting stays
	// open (Nicky, 2026-11-20).
	EnvLocked = "NEWMILL_LOCKED_SETTINGS"

	// SIDs, so the ACLs hold on any Windows language.
	sidNetworkService = "*S-1-5-20"
	sidAdministrators = "*S-1-5-32-544"
	sidSystem         = "*S-1-5-18"
)

// runner runs one program. Its output is never printed: the caller names
// the step on failure, and no command here carries a secret in its
// arguments (passwords go through files).
type runner interface {
	Run(name string, args ...string) error
}

// execRunner runs programs. With log set, their output is appended to that
// file (no command here prints a secret); a file, unlike a pipe, is not held
// open by a postgres the command starts. Without it, output goes to NUL.
type execRunner struct{ log string }

func (r execRunner) Run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = nil, nil
	if r.log != "" {
		if f, err := os.OpenFile(r.log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			defer f.Close()
			fmt.Fprintf(f, "\n> %s\n", filepath.Base(name))
			cmd.Stdout, cmd.Stderr = f, f
		}
	}
	return cmd.Run()
}

type setup struct {
	pgDir, dataDir string
	service        bool
	serverExe      string // the installed bedstone-server.exe; empty skips its service (tests)
	hipaa          bool   // a clinic build: the synthetic clinic is HIPAA-covered
	locked         string // EnvLocked for a clinic build
	port           int
	run            runner
	out            io.Writer
	now            func() time.Time
}

func (s *setup) bin(name string) string { return filepath.Join(s.pgDir, "bin", name) }
func (s *setup) pgData() string         { return filepath.Join(s.dataDir, "pgdata") }
func (s *setup) adminDir() string       { return filepath.Join(s.dataDir, "admin") }
func (s *setup) superFile() string      { return filepath.Join(s.adminDir(), "postgres-superuser.txt") }
func (s *setup) envPath() string        { return filepath.Join(s.dataDir, envFile) }

func (s *setup) step(name string) { fmt.Fprintln(s.out, name) }

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func hexSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func writeNewFile(path, content string, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// dsn builds a connection string to the private cluster on 127.0.0.1.
func dsn(role, password, database string, port int) string {
	return "postgres://" + role + ":" + password + "@127.0.0.1:" + strconv.Itoa(port) + "/" + database + "?sslmode=disable"
}

// confText is appended to postgresql.conf: loopback only, Bedstone's port.
func confText(port int) string {
	return "\n# Bedstone: private to this machine.\nlisten_addresses = '127.0.0.1'\nport = " + strconv.Itoa(port) + "\n"
}

// envText is bedstone.env.
func envText(appDSN, ownerDSN string, fieldKey []byte, clinicID, certs string, backupKey []byte, pgBin, dataDir, backupDSN, locked string) string {
	return strings.Join([]string{
		config.EnvDBDSN + "=" + appDSN,
		EnvOwnerDSN + "=" + ownerDSN,
		config.EnvFieldKey + "=" + base64.StdEncoding.EncodeToString(fieldKey),
		EnvClinicID + "=" + clinicID,
		EnvCerts + "=" + certs,
		EnvBackupKey + "=" + base64.StdEncoding.EncodeToString(backupKey),
		EnvPgBin + "=" + pgBin,
		EnvDataDir + "=" + dataDir,
		EnvBackupDSN + "=" + backupDSN,
		EnvLocked + "=" + locked,
	}, "\n") + "\n"
}

// install prepares the machine; see the package comment.
func (s *setup) install(ctx context.Context) error {
	if s.now == nil {
		s.now = time.Now
	}
	for _, p := range []string{s.bin("initdb.exe"), s.bin("pg_ctl.exe"), s.bin("postgres.exe")} {
		if !exists(p) && !exists(strings.TrimSuffix(p, ".exe")) {
			return errors.New("bundled PostgreSQL not found")
		}
	}
	if exists(s.envPath()) {
		return s.upgrade(ctx)
	}
	if err := os.MkdirAll(s.adminDir(), 0o700); err != nil {
		return errors.New("create data directory")
	}
	if s.service {
		// Only administrators and SYSTEM may open the admin folder.
		if err := s.run.Run("icacls", s.adminDir(), "/inheritance:r", "/grant:r", sidAdministrators+":(OI)(CI)F", sidSystem+":(OI)(CI)F"); err != nil {
			return errors.New("protect the admin folder")
		}
	}

	superPW, err := s.cluster()
	if err != nil {
		return err
	}
	if err := s.start(); err != nil {
		return err
	}
	s.step("database started")

	ownerPW, err := hexSecret()
	if err != nil {
		return errors.New("generate passwords")
	}
	appPW, err := hexSecret()
	if err != nil {
		return errors.New("generate passwords")
	}
	fieldKey := make([]byte, 32)
	if _, err := rand.Read(fieldKey); err != nil {
		return errors.New("generate field key")
	}
	backupKey := make([]byte, 32)
	if _, err := rand.Read(backupKey); err != nil {
		return errors.New("generate backup key")
	}
	backupPW, err := hexSecret()
	if err != nil {
		return errors.New("generate passwords")
	}
	if err := s.roles(ctx, superPW, ownerPW, appPW, backupPW); err != nil {
		return err
	}
	ownerDSN := dsn(ownerRole, ownerPW, databaseName, s.port)
	appDSN := dsn(appRole, appPW, databaseName, s.port)
	if err := migrateAll(ctx, ownerDSN); err != nil {
		return err
	}
	s.step("database ready")

	certs := filepath.Join(s.dataDir, "certs")
	if !exists(filepath.Join(certs, "cert.pem")) {
		if err := os.MkdirAll(certs, 0o755); err != nil {
			return errors.New("create certs folder")
		}
		if err := devcert.Generate(certs); err != nil {
			return errors.New("make the local certificate")
		}
	}

	pool, err := pgxpool.New(ctx, appDSN)
	if err != nil {
		return errors.New("open app pool")
	}
	defer pool.Close()
	clinicID, logins, err := seeddemo.ClinicWith(ctx, pool, fieldKey, time.Local, s.now(), s.hipaa)
	if err != nil {
		return errors.New("make the synthetic clinic: " + err.Error())
	}
	_ = os.Remove(filepath.Join(s.dataDir, loginsFile))
	if err := writeNewFile(filepath.Join(s.dataDir, loginsFile), logins, 0o644); err != nil {
		return errors.New("write the synthetic logins")
	}
	s.step("synthetic clinic made")

	// What the window needs, none of it secret: where the server is, the
	// certificate to trust, and the clinic to prefill.
	_ = os.Remove(filepath.Join(s.dataDir, windowFile))
	if err := writeNewFile(filepath.Join(s.dataDir, windowFile), windowJSON(clinicID, certs), 0o644); err != nil {
		return errors.New("write the window settings")
	}

	if err := s.createServerService(); err != nil {
		return err
	}
	if err := s.recoverySheet(clinicID, fieldKey, backupKey); err != nil {
		return err
	}

	// The configuration is written last: its presence means a finished
	// install.
	if err := writeNewFile(s.envPath(), envText(appDSN, ownerDSN, fieldKey, clinicID, certs, backupKey, s.bin(""), s.dataDir, dsn(backupRole, backupPW, databaseName, s.port), s.locked), 0o644); err != nil {
		return errors.New("write the configuration")
	}
	if err := s.serverService(); err != nil {
		return err
	}
	s.step("installed")
	return nil
}

// cluster makes the database cluster, or reuses one a failed install left,
// and returns the superuser password.
func (s *setup) cluster() (string, error) {
	if exists(filepath.Join(s.pgData(), "PG_VERSION")) {
		b, err := os.ReadFile(s.superFile())
		if err != nil {
			return "", errors.New("a database folder exists without its superuser file; remove the data folder and install again")
		}
		return strings.TrimSpace(string(b)), nil
	}
	superPW, err := hexSecret()
	if err != nil {
		return "", errors.New("generate passwords")
	}
	// initdb drops administrator rights before it starts (PostgreSQL will
	// not run as an administrator), so it cannot open the admin folder: the
	// password file goes in a private temp folder of the user running
	// setup, and the data folder is made first with that user given full
	// control.
	tmpDir, err := os.MkdirTemp("", "bedstone-initdb-")
	if err != nil {
		return "", errors.New("make a temp folder")
	}
	defer os.RemoveAll(tmpDir)
	pwFile := filepath.Join(tmpDir, "pw.tmp")
	if err := writeNewFile(pwFile, superPW+"\n", 0o600); err != nil {
		return "", errors.New("write the initdb password file")
	}
	if err := os.MkdirAll(s.pgData(), 0o700); err != nil {
		return "", errors.New("create the database folder")
	}
	if s.service {
		if sid := currentSID(); sid != "" {
			if err := s.run.Run("icacls", s.pgData(), "/grant", "*"+sid+":(OI)(CI)F"); err != nil {
				return "", errors.New("let setup write the database folder")
			}
		}
	}
	err = s.run.Run(s.bin("initdb.exe"), "-D", s.pgData(), "-U", superRole, "--pwfile="+pwFile,
		"-A", "scram-sha-256", "-E", "UTF8", "--no-locale")
	_ = os.Remove(pwFile)
	if err != nil {
		return "", errors.New("initdb")
	}
	if err := writeNewFile(s.superFile(), superPW+"\n", 0o600); err != nil {
		return "", errors.New("keep the superuser password")
	}
	f, err := os.OpenFile(filepath.Join(s.pgData(), "postgresql.conf"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return "", errors.New("open postgresql.conf")
	}
	_, werr := f.WriteString(confText(s.port))
	cerr := f.Close()
	if werr != nil || cerr != nil {
		return "", errors.New("write postgresql.conf")
	}
	if s.service {
		if err := s.run.Run("icacls", s.pgData(), "/grant", sidNetworkService+":(OI)(CI)M", "/T"); err != nil {
			return "", errors.New("let the database service write its folder")
		}
	}
	s.step("database cluster made")
	return superPW, nil
}

// start starts the cluster: as the BedstoneDB service, registered first if
// needed, or with pg_ctl.
func (s *setup) start() error {
	if !s.service {
		if s.run.Run(s.bin("pg_ctl.exe"), "status", "-D", s.pgData()) == nil {
			return nil // already running
		}
		if err := s.run.Run(s.bin("pg_ctl.exe"), "start", "-D", s.pgData(), "-w", "-l", filepath.Join(s.dataDir, "pg.log")); err != nil {
			return errors.New("start the database")
		}
		return nil
	}
	if err := s.run.Run("sc.exe", "query", serviceName); err != nil {
		if err := s.run.Run(s.bin("pg_ctl.exe"), "register", "-N", serviceName, "-D", s.pgData(), "-S", "auto",
			"-U", `NT AUTHORITY\NetworkService`, "-w"); err != nil {
			return errors.New("register the database service")
		}
	}
	// Starting a running service fails harmlessly; readiness is checked by
	// connecting.
	_ = s.run.Run("sc.exe", "start", serviceName)
	return nil
}

// connectRetry connects, waiting up to a minute for the database to start.
func connectRetry(ctx context.Context, url string) (*pgx.Conn, error) {
	deadline := time.Now().Add(time.Minute)
	for {
		conn, err := pgx.Connect(ctx, url)
		if err == nil {
			return conn, nil
		}
		if time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(time.Second)
	}
}

// roles creates (or resets the passwords of) Bedstone's two roles and its
// database.
func (s *setup) roles(ctx context.Context, superPW, ownerPW, appPW, backupPW string) error {
	conn, err := connectRetry(ctx, dsn(superRole, superPW, "postgres", s.port))
	if err != nil {
		return errors.New("connect as the database superuser")
	}
	defer conn.Close(ctx)
	for _, r := range []struct{ name, pw string }{{ownerRole, ownerPW}, {appRole, appPW}} {
		var found bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, r.name).Scan(&found); err != nil {
			return errors.New("check roles")
		}
		verb := "CREATE"
		if found {
			verb = "ALTER"
		}
		// The passwords are 64 hex characters from crypto/rand: nothing in
		// them can break out of the quotes.
		if _, err := conn.Exec(ctx, verb+` ROLE `+r.name+` LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD '`+r.pw+`'`); err != nil {
			return errors.New("create roles")
		}
	}
	_, _ = conn.Exec(ctx, `GRANT `+appRole+` TO `+ownerRole)
	// The backup role reads everything and writes nothing: pg_dump must see
	// every clinic's rows, which forced row security hides from the owner.
	var backupFound bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, backupRole).Scan(&backupFound); err != nil {
		return errors.New("check roles")
	}
	verb := "CREATE"
	if backupFound {
		verb = "ALTER"
	}
	if _, err := conn.Exec(ctx, verb+` ROLE `+backupRole+` LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE BYPASSRLS PASSWORD '`+backupPW+`'`); err != nil {
		return errors.New("create the backup role")
	}
	if _, err := conn.Exec(ctx, `GRANT pg_read_all_data TO `+backupRole); err != nil {
		return errors.New("grant the backup role")
	}
	var dbFound bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, databaseName).Scan(&dbFound); err != nil {
		return errors.New("check database")
	}
	if dbFound {
		// roles runs only on a fresh install (no configuration yet), so a
		// database already here was left by an install that stopped part
		// way, whose keys were never saved. It is rebuilt from empty, but
		// only when every clinic in it is synthetic: real records are never
		// dropped by setup.
		real, err := hasRealClinic(ctx, dsn(superRole, superPW, databaseName, s.port))
		if err != nil {
			return errors.New("check the unfinished database")
		}
		if real {
			return errors.New("an unfinished database holds a non-synthetic clinic; setup stops and changes nothing")
		}
		if _, err := conn.Exec(ctx, `DROP DATABASE `+databaseName+` WITH (FORCE)`); err != nil {
			return errors.New("clear the unfinished database")
		}
		s.step("unfinished database cleared (synthetic only)")
	}
	if _, err := conn.Exec(ctx, `CREATE DATABASE `+databaseName+` OWNER `+ownerRole); err != nil {
		return errors.New("create database")
	}
	return nil
}

// hasRealClinic reports whether the database holds any clinic not marked
// synthetic. A database with no tenants table yet holds none.
func hasRealClinic(ctx context.Context, superDSN string) (bool, error) {
	conn, err := connectRetry(ctx, superDSN)
	if err != nil {
		return false, err
	}
	defer conn.Close(ctx)
	var hasTable bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('public.tenants') IS NOT NULL`).Scan(&hasTable); err != nil {
		return false, err
	}
	if !hasTable {
		return false, nil
	}
	var real bool
	err = conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenants WHERE NOT synthetic)`).Scan(&real)
	return real, err
}

func migrateAll(ctx context.Context, ownerDSN string) error {
	conn, err := connectRetry(ctx, ownerDSN)
	if err != nil {
		return errors.New("connect as the database owner")
	}
	defer conn.Close(ctx)
	all, err := allmigrations.FS()
	if err != nil {
		return errors.New("merge migrations")
	}
	if err := migrate.Up(ctx, conn, all); err != nil {
		return errors.New("apply migrations")
	}
	return nil
}

// upgrade starts the database and applies any new migrations.
func (s *setup) upgrade(ctx context.Context) error {
	if err := s.start(); err != nil {
		return err
	}
	env, err := config.Load(s.envPath())
	if err != nil || env[EnvOwnerDSN] == "" {
		return errors.New("read the configuration")
	}
	if err := migrateAll(ctx, env[EnvOwnerDSN]); err != nil {
		return err
	}
	if err := s.serverService(); err != nil {
		return err
	}
	s.step("upgraded; records kept")
	return nil
}

// uninstall stops the database and removes its service; the data stays.
func (s *setup) uninstall() error {
	if !s.service {
		if !exists(s.pgData()) {
			return nil
		}
		_ = s.run.Run(s.bin("pg_ctl.exe"), "stop", "-D", s.pgData(), "-m", "fast", "-w")
		return nil
	}
	_ = s.run.Run("sc.exe", "stop", serverServiceName)
	_ = s.run.Run("sc.exe", "delete", serverServiceName)
	_ = s.run.Run("sc.exe", "stop", serviceName)
	time.Sleep(3 * time.Second)
	if err := s.run.Run(s.bin("pg_ctl.exe"), "unregister", "-N", serviceName); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return errors.New("bundled PostgreSQL not found")
		}
	}
	s.step("database service removed; data kept in " + s.dataDir)
	return nil
}

// windowJSON is window.json: the server's address, its certificate and the
// clinic, for the window. No secret.
func windowJSON(clinicID, certs string) string {
	b, _ := json.Marshal(map[string]string{
		"server_url": "https://" + ServerAddr,
		"cert":       filepath.Join(certs, "cert.pem"),
		"clinic_id":  clinicID,
	})
	return string(b) + "\n"
}

// serverServiceName is the Windows service of the installed server, run
// under its own virtual account so ordinary users cannot read its secrets.
const (
	serverServiceName = "BedstoneServer"
	serverAccount     = `NT SERVICE\BedstoneServer`
)

// serverService creates (once) and starts the BedstoneServer service, and
// locks the configuration and the certificate's key to administrators,
// SYSTEM and the service's own account. Ordinary users of the machine can
// then reach the data only through the window's sign-in.
func (s *setup) serverService() error {
	if !s.service || s.serverExe == "" {
		return nil
	}
	if err := s.createServerService(); err != nil {
		return err
	}
	for _, secret := range []string{s.envPath(), filepath.Join(s.dataDir, "certs", "key.pem")} {
		if err := s.run.Run("icacls", secret, "/inheritance:r", "/grant:r",
			sidAdministrators+":F", sidSystem+":F", serverAccount+":R"); err != nil {
			return errors.New("lock the server's secrets")
		}
	}
	_ = s.run.Run("sc.exe", "start", serverServiceName)
	s.step("server service running")
	return nil
}

const recoveryFile = "recovery-sheet.txt"

// recoverySheet writes the one-page sheet with the two keys a restore on a
// new machine needs, in the admin folder (administrators and SYSTEM only).
// Print it, lock it away, then delete the file.
func (s *setup) recoverySheet(clinicID string, fieldKey, backupKey []byte) error {
	text := strings.Join([]string{
		"BEDSTONE RECOVERY SHEET (synthetic-data build)",
		"Print this page, keep it locked away, then delete this file.",
		"Without both keys a backup cannot be restored and session notes cannot be read.",
		"",
		"clinic: " + clinicID,
		"backup key: " + base64.StdEncoding.EncodeToString(backupKey),
		"field key: " + base64.StdEncoding.EncodeToString(fieldKey),
		"made: " + s.now().UTC().Format("2006-01-02 15:04") + " UTC",
		"",
		"Restore on this or a new machine (as an administrator, after installing Bedstone):",
		`  "C:\Program Files\Bedstone\bedstone-setup.exe" restore -pg "C:\Program Files\Bedstone\pgsql" -data "C:\ProgramData\Bedstone" -file <copy.bsbk> -recovery <this sheet as a text file>`,
		"",
	}, "\r\n")
	path := filepath.Join(s.adminDir(), recoveryFile)
	_ = os.Remove(path)
	if err := writeNewFile(path, text, 0o600); err != nil {
		return errors.New("write the recovery sheet")
	}
	// The backup folder and its settings: the server's own account writes
	// them; ordinary users cannot open them.
	backups := filepath.Join(s.dataDir, "backups")
	if err := os.MkdirAll(backups, 0o700); err != nil {
		return errors.New("create the backup folder")
	}
	if s.service && s.serverExe != "" {
		if err := s.run.Run("icacls", backups, "/inheritance:r", "/grant:r",
			sidAdministrators+":(OI)(CI)F", sidSystem+":(OI)(CI)F", serverAccount+":(OI)(CI)M"); err != nil {
			return errors.New("protect the backup folder")
		}
	}
	return nil
}

// readRecovery reads the backup and field keys from a recovery sheet.
func readRecovery(path string) (backupKey, fieldKey []byte, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, errors.New("read the recovery sheet")
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "backup key: "):
			backupKey, _ = base64.StdEncoding.DecodeString(strings.TrimPrefix(line, "backup key: "))
		case strings.HasPrefix(line, "field key: "):
			fieldKey, _ = base64.StdEncoding.DecodeString(strings.TrimPrefix(line, "field key: "))
		}
	}
	if len(backupKey) != 32 || len(fieldKey) != 32 {
		return nil, nil, errors.New("the recovery sheet does not hold both keys")
	}
	return backupKey, fieldKey, nil
}

// restore puts a copy back: the server service is stopped, the copy is
// restored in one transaction, the configuration takes the sheet's keys
// when one is given (a new machine), the clinic is read back from the
// restored database, the restore is audited, and the server starts again.
func (s *setup) restore(ctx context.Context, file, recovery string) error {
	if s.now == nil {
		s.now = time.Now
	}
	env, err := config.Load(s.envPath())
	if err != nil || env[EnvOwnerDSN] == "" {
		return errors.New("Bedstone is not installed here; install it first")
	}
	backupKey, _ := base64.StdEncoding.DecodeString(env[EnvBackupKey])
	fieldKey, _ := base64.StdEncoding.DecodeString(env[config.EnvFieldKey])
	if recovery != "" {
		if backupKey, fieldKey, err = readRecovery(recovery); err != nil {
			return err
		}
	}
	if len(backupKey) != 32 {
		return errors.New("no backup key; pass -recovery with the recovery sheet")
	}
	if s.service {
		_ = s.run.Run("sc.exe", "stop", serverServiceName)
		time.Sleep(2 * time.Second)
	}
	if err := s.start(); err != nil {
		return err
	}
	// A restore writes into tables under forced row security and sets their
	// owners, so it runs as the database superuser (administrators only).
	superPW, err := os.ReadFile(s.superFile())
	if err != nil {
		return errors.New("read the superuser file (run as an administrator)")
	}
	cfg := backup.Config{PgBin: s.bin(""), OwnerDSN: dsn(superRole, strings.TrimSpace(string(superPW)), databaseName, s.port), Dir: s.dataDir, Key: backupKey}
	if err := backup.Restore(ctx, cfg, file); err != nil {
		if s.service {
			_ = s.run.Run("sc.exe", "start", serverServiceName)
		}
		return errors.New("restore the copy: " + err.Error())
	}
	s.step("copy restored")
	if err := migrateAll(ctx, env[EnvOwnerDSN]); err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, env[config.EnvDBDSN])
	if err != nil {
		return errors.New("open app pool")
	}
	defer pool.Close()
	clinicID, err := restoredClinic(ctx, env[EnvOwnerDSN])
	if err != nil {
		return err
	}
	env[config.EnvFieldKey] = base64.StdEncoding.EncodeToString(fieldKey)
	env[EnvBackupKey] = base64.StdEncoding.EncodeToString(backupKey)
	env[EnvClinicID] = clinicID
	if err := rewriteEnv(s.envPath(), env); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(s.dataDir, windowFile))
	if err := writeNewFile(filepath.Join(s.dataDir, windowFile), windowJSON(clinicID, env[EnvCerts]), 0o644); err != nil {
		return errors.New("write the window settings")
	}
	if err := audit.NewWriter(pgstore.New(pool)).Record(ctx, audit.Event{
		TenantID: clinicID, Action: "backup.restore", ObjectType: "backup", ObjectID: filepath.Base(file),
		Outcome: "allow", Source: "bedstone-setup",
	}); err != nil {
		return errors.New("audit the restore")
	}
	if err := s.serverService(); err != nil {
		return err
	}
	s.step("restored")
	return nil
}

// restoredClinic reads the one clinic in the restored database. A clinic
// table is under row security, so it is read as the owner with no tenant:
// the tenants table itself has no row security.
func restoredClinic(ctx context.Context, ownerDSN string) (string, error) {
	conn, err := connectRetry(ctx, ownerDSN)
	if err != nil {
		return "", errors.New("connect as the database owner")
	}
	defer conn.Close(ctx)
	var id string
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*), coalesce(min(id::text), '') FROM tenants`).Scan(&n, &id); err != nil || n != 1 {
		return "", errors.New("the restored database does not hold exactly one clinic")
	}
	return id, nil
}

// rewriteEnv replaces the configuration in place, keeping its permissions.
func rewriteEnv(path string, env map[string]string) error {
	keys := []string{config.EnvDBDSN, EnvOwnerDSN, config.EnvFieldKey, EnvClinicID, EnvCerts, EnvBackupKey, EnvPgBin, EnvDataDir, EnvBackupDSN, EnvLocked}
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + env[k] + "\n")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return errors.New("rewrite the configuration")
	}
	_, werr := f.WriteString(b.String())
	cerr := f.Close()
	if werr != nil || cerr != nil {
		return errors.New("rewrite the configuration")
	}
	return nil
}

// currentSID is the security id of the user running setup, or "".
func currentSID() string {
	u, err := user.Current()
	if err != nil || !strings.HasPrefix(u.Uid, "S-") {
		return ""
	}
	return u.Uid
}

// createServerService creates the BedstoneServer service once. Its virtual
// account, NT SERVICE\BedstoneServer, exists only once the service does, so
// this runs before any permission names that account.
func (s *setup) createServerService() error {
	if !s.service || s.serverExe == "" {
		return nil
	}
	if s.run.Run("sc.exe", "query", serverServiceName) == nil {
		return nil
	}
	bin := `"` + s.serverExe + `" -env "` + s.envPath() + `" -certs "` + filepath.Join(s.dataDir, "certs") + `" -addr ` + ServerAddr
	if err := s.run.Run("sc.exe", "create", serverServiceName, "binPath=", bin, "start=", "auto",
		"obj=", serverAccount, "depend=", serviceName, "DisplayName=", "Bedstone server"); err != nil {
		return errors.New("create the server service")
	}
	_ = s.run.Run("sc.exe", "failure", serverServiceName, "reset=", "86400", "actions=", "restart/5000/restart/5000/restart/30000")
	return nil
}
