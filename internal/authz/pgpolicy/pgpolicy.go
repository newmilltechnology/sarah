package pgpolicy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/switches"
	"newmill-platform/internal/tenancy"
)

var (
	ErrInvalidTenantID = errors.New("pgpolicy: tenant id is not a lower-case canonical uuid")
	ErrTenantNotFound  = errors.New("pgpolicy: tenant not found")
	ErrBadSwitches     = errors.New("pgpolicy: switches are not a valid object")
	// ErrInvalidClinicianID is returned by PolicyFor, before any query, when
	// the clinician id is not a lower-case canonical uuid.
	ErrInvalidClinicianID = errors.New("pgpolicy: clinician id is not a lower-case canonical uuid")
)

type Source struct {
	pool tenancy.Pool
}

func New(pool tenancy.Pool) *Source {
	return &Source{pool: pool}
}

const tenantSQL = `SELECT id::text, hipaa_covered, switches FROM tenants WHERE id = $1`

// careTeamSQL reads the clinic's active memberships only: an ended one
// (migration 0009) grants nothing, and neither does one whose addition is
// not yet in the audit chain (activated_at NULL, migration 0012).
const careTeamSQL = `SELECT clinician_id::text, client_ref::text FROM care_team WHERE tenant_id = $1 AND activated_at IS NOT NULL AND ended_at IS NULL`

// clinicianCareTeamSQL reads one clinician's active memberships, over the
// care_team_by_clinician index.
const clinicianCareTeamSQL = `SELECT clinician_id::text, client_ref::text FROM care_team
	WHERE tenant_id = $1 AND clinician_id = $2 AND activated_at IS NOT NULL AND ended_at IS NULL`

// Policy loads the clinic's switches and every active care-team membership.
func (s *Source) Policy(ctx context.Context, tenantID string) (authz.Policy, error) {
	tenant, ok := canonicalUUID(tenantID)
	if !ok {
		return authz.Policy{}, ErrInvalidTenantID
	}
	return s.load(ctx, tenantID, tenant, careTeamSQL, tenant)
}

// PolicyFor loads the clinic's switches and only clinicianID's active
// care-team memberships, so its CareTeam answers for that clinician alone.
func (s *Source) PolicyFor(ctx context.Context, tenantID, clinicianID string) (authz.Policy, error) {
	tenant, ok := canonicalUUID(tenantID)
	if !ok {
		return authz.Policy{}, ErrInvalidTenantID
	}
	clinician, ok := canonicalUUID(clinicianID)
	if !ok {
		return authz.Policy{}, ErrInvalidClinicianID
	}
	return s.load(ctx, tenantID, tenant, clinicianCareTeamSQL, tenant, clinician)
}

// load reads the tenant row and the care-team rows teamSQL selects with args.
func (s *Source) load(ctx context.Context, tenantID string, tenant [16]byte, teamSQL string, args ...any) (authz.Policy, error) {

	var out authz.Policy
	err := tenancy.WithTenant(ctx, s.pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var (
			idText string
			hipaa  bool
			raw    []byte
		)
		err := tx.QueryRow(ctx, tenantSQL, tenant).Scan(&idText, &hipaa, &raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("pgpolicy: read tenant: %w", ErrTenantNotFound)
		}
		if err != nil {
			return fmt.Errorf("pgpolicy: read tenant: %w", err)
		}

		var set switches.Set
		if err := json.Unmarshal(raw, &set); err != nil {
			return fmt.Errorf("pgpolicy: decode switches: %w", ErrBadSwitches)
		}

		rows, err := tx.Query(ctx, teamSQL, args...)
		if err != nil {
			return fmt.Errorf("pgpolicy: read care team: %w", err)
		}
		defer rows.Close()

		team := newCareTeam(idText)
		for rows.Next() {
			var clinicianID, clientRef string
			if err := rows.Scan(&clinicianID, &clientRef); err != nil {
				return fmt.Errorf("pgpolicy: read care team: %w", err)
			}
			team.add(clinicianID, clientRef)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("pgpolicy: read care team: %w", err)
		}

		out = authz.Policy{
			Tenant: switches.Tenant{
				ID:           idText,
				HIPAACovered: hipaa,
				Switches:     set,
			},
			CareTeam: team,
		}
		return nil
	})
	if err != nil {
		return authz.Policy{}, err
	}
	return out, nil
}

type careTeam struct {
	tenantID string
	pairs    map[string]bool
}

func newCareTeam(tenantID string) *careTeam {
	return &careTeam{tenantID: tenantID, pairs: make(map[string]bool)}
}

func (c *careTeam) add(clinicianUserID, clientRef string) {
	c.pairs[clinicianUserID+"|"+clientRef] = true
}

func (c *careTeam) OnCareTeam(tenantID, clinicianUserID, clientRef string) bool {
	if tenantID != c.tenantID {
		return false
	}
	return c.pairs[clinicianUserID+"|"+clientRef]
}

func canonicalUUID(s string) ([16]byte, bool) {
	var b [16]byte
	if len(s) != 36 {
		return b, false
	}
	digits := 0
	var high byte
	for i := 0; i < len(s); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return [16]byte{}, false
			}
			continue
		}
		v, ok := lowerHexDigit(s[i])
		if !ok {
			return [16]byte{}, false
		}
		if digits%2 == 0 {
			high = v << 4
		} else {
			b[digits/2] = high | v
		}
		digits++
	}
	return b, true
}

func lowerHexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	}
	return 0, false
}
