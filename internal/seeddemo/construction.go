//go:build !assembly || a_construction

package seeddemo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	constructionassembly "newmill-platform/internal/assembly/construction"
	"newmill-platform/internal/audit"
	"newmill-platform/internal/audit/pgstore"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/construction/conforms"
)

// Construction makes one synthetic construction company over pool (the
// construction build's migrations already applied): its admin (the
// office), a crew member and an office staff member, and the
// construction layer's sample form templates (incident report,
// orientation sign-off and the rest), published. It is not
// HIPAA-covered. It returns the company id and the text of its logins,
// which holds passwords and TOTP secrets: write it only to a file the
// caller creates, never to a log.
func Construction(ctx context.Context, pool *pgxpool.Pool, fieldKey []byte) (string, string, error) {
	id, people, err := seedTenant(ctx, pool, fieldKey, "SYNTH Construction Company", false, []seat{
		{authz.RoleAdmin, "SYNTH Admin"}, {authz.RoleMaintenanceTech, "SYNTH Crew Member"}, {authz.RoleFrontDesk, "SYNTH Office"}})
	if err != nil {
		return "", "", err
	}
	admin := authz.Actor{TenantID: id, UserID: people[0].id, Role: authz.RoleAdmin, MFAVerified: true}
	var ts []template
	for _, s := range conforms.Samples() {
		ts = append(ts, template{s.Name, s.Definition})
	}
	if err := publishTemplates(ctx, pool, fieldKey, audit.NewRelay(pgstore.New(pool)), admin, constructionassembly.Modules(), ts); err != nil {
		return "", "", errors.New("sample forms: " + err.Error())
	}
	chainOK, err := verifyChain(ctx, pool, id)
	if err != nil || !chainOK {
		return "", "", errors.New("audit chain check")
	}
	return id, credentialsText("construction company", id, people), nil
}
