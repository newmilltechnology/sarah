package server

import (
	"context"
	"net/http"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/backup"
	"newmill-platform/internal/phiguard"
)

// Backup routes, for an enabled admin after MFA (adminSession): the status,
// Back up now, and the folder. Every run and every folder change is audited
// (object type "backup"). Mounted only when Deps.Backup is set.

const backupObjectType = "backup"

func (s *server) backupRoutes(mux *http.ServeMux) {
	if s.deps.Backup == nil {
		return
	}
	mux.HandleFunc("GET /v1/admin/backup", s.handleBackupStatus)
	mux.HandleFunc("POST /v1/admin/backup/now", s.handleBackupNow)
	mux.HandleFunc("POST /v1/admin/backup/folder", s.handleBackupFolder)
}

type backupResultJSON struct {
	At   time.Time `json:"at"`
	File string    `json:"file"`
	OK   bool      `json:"ok"`
}

type backupStatusJSON struct {
	Dir       string            `json:"dir"`
	IsDefault bool              `json:"is_default"`
	Last      *backupResultJSON `json:"last"`
	Copies    []string          `json:"copies"`
}

func backupStatus(st backup.Status) backupStatusJSON {
	out := backupStatusJSON{Dir: st.Dir, IsDefault: st.IsDefault, Copies: st.Copies}
	if out.Copies == nil {
		out.Copies = []string{}
	}
	if st.Last != nil {
		out.Last = &backupResultJSON{At: st.Last.At, File: st.Last.File, OK: st.Last.OK}
	}
	return out
}

// auditBackup records one backup action in tenantID's chain; actor may be
// "" for the nightly run.
func (s *server) auditBackup(ctx context.Context, tenantID, actor, action, object, outcome string) error {
	return s.deps.Audit.Record(ctx, audit.Event{
		TenantID: tenantID, ActorUserID: actor, Action: action,
		ObjectType: backupObjectType, ObjectID: object, Outcome: outcome, Source: "server",
	})
}

func (s *server) handleBackupStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.adminSession(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, backupStatus(s.deps.Backup.Status()))
}

func (s *server) handleBackupNow(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.adminSession(w, r)
	if !ok {
		return
	}
	res, err := s.deps.Backup.RunNow(r.Context(), s.now())
	outcome := "allow"
	if err != nil {
		outcome = "error"
	}
	if aerr := s.auditBackup(r.Context(), sess.TenantID, sess.UserID, "backup.run", res.File, outcome); aerr != nil {
		s.logAttr("backup.run", outcome, phiguard.ErrInternal)
	}
	if err != nil {
		s.logAttr("backup.run", "error", phiguard.ErrInternal)
		writeError(w, http.StatusInternalServerError, phiguard.ErrInternal)
		return
	}
	writeJSON(w, http.StatusOK, backupStatus(s.deps.Backup.Status()))
}

type backupFolderBody struct {
	Dir string `json:"dir"`
}

func (s *server) handleBackupFolder(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.adminSession(w, r)
	if !ok {
		return
	}
	var body backupFolderBody
	if !decodeJSON(w, r, &body) {
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if err := s.deps.Backup.SetDir(body.Dir); err != nil {
		_ = s.auditBackup(r.Context(), sess.TenantID, sess.UserID, "backup.folder", "", "deny")
		writeError(w, http.StatusBadRequest, phiguard.ErrInvalid)
		return
	}
	if aerr := s.auditBackup(r.Context(), sess.TenantID, sess.UserID, "backup.folder", "", "allow"); aerr != nil {
		s.logAttr("backup.folder", "allow", phiguard.ErrInternal)
	}
	writeJSON(w, http.StatusOK, backupStatus(s.deps.Backup.Status()))
}

// NightlyBackup runs the copy at 02:00 local time each night until ctx
// ends, auditing each run in tenantID's chain with no actor.
func NightlyBackup(ctx context.Context, d Deps, tenantID string) {
	if d.Backup == nil || tenantID == "" {
		return
	}
	s := &server{deps: d}
	d.Backup.Nightly(ctx, 2, time.Local, s.now, func(r backup.Result, err error) {
		outcome := "allow"
		if err != nil {
			outcome = "error"
		}
		_ = s.auditBackup(context.Background(), tenantID, "", "backup.run", r.File, outcome)
	})
}
