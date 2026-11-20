package serverwire

import (
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/fieldweb"
	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/identity/session/pgsession"
	"newmill-platform/internal/identity/users/pgusers"
	"newmill-platform/internal/uploads"
)

// Field builds the field workers' sign-in and pages for the portal listener
// of clinicID. files is the server's upload path (nil: no uploads from the
// phone). A module adds its phone pages here, one line each.
func Field(pool *pgxpool.Pool, fieldKey []byte, files *uploads.Service, clinicID string) (*fieldweb.Field, error) {
	f, err := fieldweb.New(fieldweb.Deps{
		Users:    pgusers.New(pool),
		Sessions: session.NewManager(pgsession.New(pool), time.Now),
		Audit:    audit.NewWriter(pgstore.New(pool)),
		FieldKey: fieldKey,
		Files:    files,
		ClinicID: clinicID,
		Clock:    time.Now,
	})
	if err != nil {
		return nil, errors.New("field pages")
	}
	if err := PropertyField(pool, fieldKey, f); err != nil {
		return nil, errors.New("field pages")
	}
	return f, nil
}
