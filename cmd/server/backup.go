package main

import (
	"encoding/base64"
	"path/filepath"
	"strings"

	"newmill-platform/internal/backup"
)

// The keys an installed server's configuration adds for backups
// (bedstone-setup writes them). A development .env has none of them, and
// then the server runs without backups.
const (
	envBackupDSN = "NEWMILL_BACKUP_DB_DSN"
	envBackupKey = "NEWMILL_BACKUP_KEY"
	envPgBin     = "NEWMILL_PG_BIN"
	envDataDir   = "NEWMILL_DATA_DIR"
	envClinicID  = "NEWMILL_CLINIC_ID"
	// envCertsDir is handed to serverwire.Wire with the other keys, so the
	// portal module's Start hook can find the certificate folder. It is
	// filled from the -certs flag; a configuration file need not carry it.
	envCertsDir = "NEWMILL_CERTS_DIR"
)

// backupManager builds the backup manager from the configuration, when it
// holds every key it needs. Copies are made as newmill_backup, a role that
// reads past row security and writes nothing.
func backupManager(env map[string]string) (*backup.Manager, bool) {
	key, err := base64.StdEncoding.DecodeString(env[envBackupKey])
	if err != nil || len(key) != 32 || env[envPgBin] == "" || env[envBackupDSN] == "" || env[envDataDir] == "" || env[envClinicID] == "" {
		return nil, false
	}
	m, err := backup.NewManager(backup.Config{PgBin: env[envPgBin], OwnerDSN: env[envBackupDSN], Key: key},
		filepath.Join(env[envDataDir], "backup.json"), filepath.Join(env[envDataDir], "backups"))
	if err != nil {
		return nil, false
	}
	return m, true
}

// lockedSettings splits the configuration's locked-switch list.
func lockedSettings(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
