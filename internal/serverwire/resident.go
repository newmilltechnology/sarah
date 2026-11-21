package serverwire

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/modules/property/propresident"
	"newmill-platform/internal/modules/property/propsvc"
	"newmill-platform/internal/residentweb"
	"newmill-platform/internal/residentweb/residentpg"
)

// ResidentDirectory is who may sign in as a resident: the property
// module's current residents with an active lease, found by their email or
// mobile number. nil (no pool) means the resident portal is off.
func ResidentDirectory(pool *pgxpool.Pool, fieldKey []byte) residentweb.Directory {
	if pool == nil {
		return nil
	}
	svc, err := propertyPortalService(pool, fieldKey)
	if err != nil {
		return nil
	}
	return residentDirectory{svc: svc}
}

type residentDirectory struct{ svc *propsvc.Service }

func (d residentDirectory) Find(ctx context.Context, tenantID, channel, address string) (string, bool, error) {
	return d.svc.FindResident(ctx, tenantID, channel, address)
}

func (d residentDirectory) Active(ctx context.Context, tenantID, residentID string) (bool, error) {
	return d.svc.ResidentActive(ctx, tenantID, residentID)
}

// ResidentPages adds the property module's resident pages to p and makes
// the lease page home.
func ResidentPages(pool *pgxpool.Pool, fieldKey []byte, p *residentweb.Portal) error {
	if p == nil {
		return errors.New("property: resident layer is required")
	}
	svc, err := propertyPortalService(pool, fieldKey)
	if err != nil {
		return err
	}
	for _, rt := range propresident.Routes(svc) {
		h := rt.Handler
		if err := p.Handle(rt.Pattern, func(w http.ResponseWriter, r *http.Request, who residentweb.Resident) {
			h(w, r, propsvc.ResidentRef{TenantID: who.TenantID, ResidentID: who.ResidentID})
		}); err != nil {
			return errors.New("property resident page")
		}
	}
	if err := p.SetHome(propresident.Prefix + "home"); err != nil {
		return errors.New("property resident home")
	}
	return nil
}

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
