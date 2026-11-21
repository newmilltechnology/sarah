package serverwire

import (
	"errors"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/residentweb"
	"newmill-platform/internal/residentweb/residentpg"
)

// ResidentDirectory is who may sign in as a resident. It is the property
// module's to fill in (its residents and their addresses); nil means the
// resident portal is off.
func ResidentDirectory(pool *pgxpool.Pool, fieldKey []byte) residentweb.Directory { return nil }

// ResidentPages adds the property module's resident pages to p. Property
// fills it in; until then there are none.
func ResidentPages(pool *pgxpool.Pool, fieldKey []byte, p *residentweb.Portal) error { return nil }

// Resident builds the residents' sign-in and pages for the portal listener
// of clinicID, or nil when no module supplies a directory. Codes go to the
// local dev outbox under dataDir until a sending vendor is chosen.
func Resident(pool *pgxpool.Pool, fieldKey []byte, clinicID, dataDir string) (*residentweb.Portal, error) {
	dir := ResidentDirectory(pool, fieldKey)
	if dir == nil {
		return nil, nil
	}
	if dataDir == "" {
		return nil, errors.New("resident portal needs a data folder")
	}
	sender, err := residentweb.NewDevSender(filepath.Join(dataDir, "dev-outbox"), time.Now)
	if err != nil {
		return nil, errors.New("resident portal")
	}
	p, err := residentweb.New(residentweb.Deps{Store: residentpg.New(pool), Directory: dir, Sender: sender,
		Audit: audit.NewWriter(pgstore.New(pool)), FieldKey: fieldKey, ClinicID: clinicID, Clock: time.Now})
	if err != nil {
		return nil, errors.New("resident portal")
	}
	if err := ResidentPages(pool, fieldKey, p); err != nil {
		return nil, errors.New("resident pages")
	}
	return p, nil
}
