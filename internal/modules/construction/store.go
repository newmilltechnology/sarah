package construction

import (
	"context"
	"time"

	"newmill-platform/internal/audit"
)

// The rows a Store keeps. Sealed fields hold fieldcrypt output only: the
// store never sees free text.
type (
	SiteRow struct {
		ID, TenantID, Name, Status, CustomerID string
		Sealed                                 []byte // SiteInfo as JSON
		Leads                                  []Lead
		CreatedBy                              string
		CreatedAt, UpdatedAt                   time.Time
	}
	LogRow struct {
		ID, TenantID, SiteID, Date, AuthorID, Status string
		Weather                                      []string
		Sealed                                       []byte // LogText as JSON
		Version                                      int
		CreatedAt, UpdatedAt                         time.Time
	}
	RevisionRow struct {
		TenantID, LogID string
		Version         int
		Weather         []string
		Sealed          []byte
		EditedBy        string
		EditedAt        time.Time
	}
	CheckRow struct {
		ID, TenantID, SiteID, Date, ByID string
		TalkHeld                         bool
		Incident                         string
		Sealed                           []byte // CheckText as JSON
		CreatedAt                        time.Time
	}
	HazardRow struct {
		ID, TenantID, CheckID, SiteID, Kind string
		Custom                              bool
		Position                            int // order on its check
		Severity                            string
		Sealed                              []byte // the action taken; nil when none
		Status, ByID                        string
		CreatedAt                           time.Time
		ClearedBy                           string
		ClearedAt                           *time.Time
	}
	NoteRow struct {
		ID, TenantID, SiteID string
		Sealed               []byte
		PostedBy             string
		PostedAt             time.Time
		RemovedBy            string
		RemovedAt            *time.Time
	}
)

// LogFilter narrows a list of logs. Empty fields match everything; From and
// To are inclusive YYYY-MM-DD dates.
type LogFilter struct {
	SiteID, AuthorID, Status, From, To string
	Limit                              int
}

// Store keeps the module's records. Every write saves its audit event with
// it, in one transaction. Methods return ErrNotFound or ErrConflict as
// documented, or another error. Nothing is deleted: a site is closed, a
// hazard cleared, a note removed (kept with who removed it), and a log's
// earlier text kept as a revision.
type Store interface {
	// InsertSite returns ErrConflict when the name is taken in the tenant.
	InsertSite(ctx context.Context, r SiteRow, e audit.Event) error
	// UpdateSite saves name, status, customer, sealed info and leads;
	// ErrConflict when the new name is taken.
	UpdateSite(ctx context.Context, r SiteRow, e audit.Event) error
	GetSite(ctx context.Context, tenantID, id string) (SiteRow, error)
	// Sites are every site of the tenant, by name.
	Sites(ctx context.Context, tenantID string) ([]SiteRow, error)

	// InsertLog returns ErrConflict when the author already has a log for
	// that site and date.
	InsertLog(ctx context.Context, r LogRow, e audit.Event) error
	// UpdateLog saves r when the stored version is r.Version-1; otherwise
	// ErrConflict. When rev is not nil it is kept first.
	UpdateLog(ctx context.Context, r LogRow, rev *RevisionRow, e audit.Event) error
	GetLog(ctx context.Context, tenantID, id string) (LogRow, error)
	// Logs are newest date first, then newest update.
	Logs(ctx context.Context, tenantID string, f LogFilter) ([]LogRow, error)
	// Revisions are oldest first.
	Revisions(ctx context.Context, tenantID, logID string) ([]RevisionRow, error)

	// InsertCheck saves a check and its hazards together.
	InsertCheck(ctx context.Context, r CheckRow, hz []HazardRow, e audit.Event) error
	GetCheck(ctx context.Context, tenantID, id string) (CheckRow, []HazardRow, error)
	// Checks are newest date first; siteID "" means every site.
	Checks(ctx context.Context, tenantID, siteID, from, to string, limit int) ([]CheckRow, error)
	GetHazard(ctx context.Context, tenantID, id string) (HazardRow, error)
	// PresentHazards are hazards not cleared, oldest first; siteID "" means
	// every site.
	PresentHazards(ctx context.Context, tenantID, siteID string) ([]HazardRow, error)
	// ClearHazard returns ErrConflict when it is already cleared.
	ClearHazard(ctx context.Context, tenantID, id, by string, at time.Time, e audit.Event) error

	InsertNote(ctx context.Context, r NoteRow, e audit.Event) error
	GetNote(ctx context.Context, tenantID, id string) (NoteRow, error)
	// ActiveNotes are notes not removed, newest first. A siteID matches its
	// own notes and the every-site notes; "" matches all notes.
	ActiveNotes(ctx context.Context, tenantID, siteID string) ([]NoteRow, error)
	// RemoveNote returns ErrConflict when it is already removed.
	RemoveNote(ctx context.Context, tenantID, id, by string, at time.Time, e audit.Event) error
}
