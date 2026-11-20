package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/backup"
	"newmill-platform/internal/identity/session"
)

func TestBackupRoutes(t *testing.T) {
	f := newFixture(t)
	dir := t.TempDir()
	m, err := backup.NewManager(backup.Config{PgBin: t.TempDir(), OwnerDSN: "postgres://SYNTH@127.0.0.1:1/x", Key: make([]byte, 32)},
		filepath.Join(dir, "backup.json"), filepath.Join(dir, "backups"))
	if err != nil {
		t.Fatal(err)
	}
	f.handler = New(Deps{Users: f.users, Sessions: session.NewManager(f.sessions, f.clock.Now), Audit: audit.NewWriter(f.auditStore),
		Tenants: f.tenants, FieldKey: f.fieldKey, Clock: f.clock.Now, Log: slog.New(slog.NewTextHandler(f.logBuf, nil)), Backup: m})
	admin := loginVerified(t, f, tenantID, adminEmail)
	f.clock.Add(31 * 1e9)
	clin := loginVerified(t, f, tenantID, email)

	assertStatus(t, call(t, f, http.MethodGet, "/v1/admin/backup", clin, nil), http.StatusForbidden)
	rec := call(t, f, http.MethodGet, "/v1/admin/backup", admin, nil)
	assertStatus(t, rec, http.StatusOK)
	var st backupStatusJSON
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if !st.IsDefault || st.Last != nil {
		t.Fatalf("status = %+v", st)
	}
	chosen := filepath.Join(t.TempDir(), "SYNTH-drive")
	rec = call(t, f, http.MethodPost, "/v1/admin/backup/folder", admin, map[string]string{"dir": chosen})
	assertStatus(t, rec, http.StatusOK)
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if st.IsDefault || st.Dir != chosen {
		t.Fatalf("after choosing = %+v", st)
	}
	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/backup/folder", admin, map[string]string{"dir": "relative/path"}), http.StatusBadRequest)
	// No pg_dump here: the run fails, is answered 500 and audited as error.
	assertStatus(t, call(t, f, http.MethodPost, "/v1/admin/backup/now", admin, nil), http.StatusInternalServerError)
	events := auditOf(t, f)
	if !hasEvent(events, "backup.run", "error") || !hasEvent(events, "backup.folder", "allow") || !hasEvent(events, "backup.folder", "deny") {
		t.Fatalf("audit = %v", actions(events))
	}
	rec = call(t, f, http.MethodGet, "/v1/admin/backup", admin, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if st.Last == nil || st.Last.OK {
		t.Fatalf("last = %+v", st.Last)
	}
}
