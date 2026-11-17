package pgpolicy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/tenancy"
)

const validTenant = "0f2e4a5e-1d6c-4a7b-8f3e-2a1b0c9d8e7f"

var errNoDatabase = errors.New("pgpolicy test: no database")

type fakePool struct {
	began int
}

var _ tenancy.Pool = (*fakePool)(nil)

func (f *fakePool) Begin(context.Context) (pgx.Tx, error) {
	f.began++
	return nil, errNoDatabase
}

func TestInvalidTenantIDRefusedBeforeBegin(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		tenantID string
	}{
		{"empty", ""},
		{"upper-case canonical", strings.ToUpper(validTenant)},
		{"non-uuid", "SYNTH-tenant-1"},
		{"upper-case hex digit", "0f2e4a5e-1d6c-4a7b-8f3e-2a1b0c9d8e7F"},
		{"missing dashes", "0f2e4a5e1d6c4a7b8f3e2a1b0c9d8e7f"},
		{"short", "0f2e4a5e-1d6c-4a7b-8f3e-2a1b0c9d8e7"},
		{"long", validTenant + "0"},
		{"space", validTenant + " "},
		{"non-hex letter", "0f2e4a5e-1d6c-4a7b-8f3e-2a1b0c9d8e7g"},
		{"underscore", "0f2e4a5e_1d6c_4a7b_8f3e_2a1b0c9d8e7f"},
	}
	for _, tc := range cases {
		pool := &fakePool{}
		got, err := New(pool).Policy(ctx, tc.tenantID)
		if !errors.Is(err, ErrInvalidTenantID) {
			t.Errorf("%s: error = %v; want ErrInvalidTenantID", tc.name, err)
		}
		if pool.began != 0 {
			t.Errorf("%s: opened %d transactions; want refusal before any query", tc.name, pool.began)
		}
		if got.Tenant.ID != "" || got.CareTeam != nil {
			t.Errorf("%s: returned non-zero policy %+v; want zero policy", tc.name, got)
		}
	}
}

func TestValidTenantReachesBeginAndFailureReturnsZeroPolicy(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	got, err := New(pool).Policy(ctx, validTenant)
	if !errors.Is(err, errNoDatabase) {
		t.Errorf("Policy error = %v; want it to reach Begin and fail there", err)
	}
	if pool.began != 1 {
		t.Errorf("made %d Begin calls; want exactly 1", pool.began)
	}
	if got.Tenant.ID != "" || got.CareTeam != nil {
		t.Errorf("returned non-zero policy after the Begin error: %+v", got)
	}
}

func TestInMemoryCareTeamAnswersOnlyLoadedPairsForOwnTenant(t *testing.T) {
	team := newCareTeam("t1")
	team.add("SYNTH_clinician", "SYNTH_client_a")

	cases := []struct {
		name        string
		tenantID    string
		clinicianID string
		clientRef   string
		want        bool
	}{
		{"loaded pair", "t1", "SYNTH_clinician", "SYNTH_client_a", true},
		{"unlisted client", "t1", "SYNTH_clinician", "SYNTH_client_b", false},
		{"unlisted clinician", "t1", "SYNTH_other", "SYNTH_client_a", false},
		{"other tenant with loaded pair", "t2", "SYNTH_clinician", "SYNTH_client_a", false},
		{"other tenant unlisted", "t2", "SYNTH_clinician", "SYNTH_client_b", false},
	}
	for _, tc := range cases {
		if got := team.OnCareTeam(tc.tenantID, tc.clinicianID, tc.clientRef); got != tc.want {
			t.Errorf("%s: OnCareTeam = %v; want %v", tc.name, got, tc.want)
		}
	}
}

func TestPolicyForRefusesBadIDsBeforeBegin(t *testing.T) {
	ctx := context.Background()
	for _, bad := range []string{"", "SYNTH-clinician-1", strings.ToUpper(validTenant)} {
		pool := &fakePool{}
		got, err := New(pool).PolicyFor(ctx, validTenant, bad)
		if !errors.Is(err, ErrInvalidClinicianID) {
			t.Errorf("clinician %q: error = %v; want ErrInvalidClinicianID", bad, err)
		}
		if pool.began != 0 || got.CareTeam != nil {
			t.Errorf("clinician %q: began %d transactions, policy %+v; want none and zero", bad, pool.began, got)
		}
		pool = &fakePool{}
		if _, err := New(pool).PolicyFor(ctx, bad, validTenant); !errors.Is(err, ErrInvalidTenantID) || pool.began != 0 {
			t.Errorf("tenant %q: error = %v with %d transactions; want ErrInvalidTenantID before Begin", bad, err, pool.began)
		}
	}
	pool := &fakePool{}
	if _, err := New(pool).PolicyFor(ctx, validTenant, validTenant); !errors.Is(err, errNoDatabase) || pool.began != 1 {
		t.Errorf("valid ids: error = %v with %d transactions; want the pool's error after one Begin", err, pool.began)
	}
}
