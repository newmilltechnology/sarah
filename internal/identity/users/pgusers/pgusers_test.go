package pgusers

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/identity/users"
	"newmill-platform/internal/tenancy"
)

const (
	validTenant = "1a1b1c1d-2e2f-4a3b-8c4d-5e5f6a7b8c9d"
	validUser   = "0a1b2c3d-0e4f-4567-89ab-cdef01234567"
)

var _ tenancy.Pool = (*fakePool)(nil)

type fakePool struct{ began int }

var errNoDatabase = errors.New("pgusers test: no database")

func (f *fakePool) Begin(context.Context) (pgx.Tx, error) {
	f.began++
	return nil, errNoDatabase
}

func validUserRecord() users.User {
	return users.User{
		ID:            validUser,
		TenantID:      validTenant,
		Email:         "SYNTH-user@example.invalid",
		DisplayName:   "SYNTH User",
		Role:          authz.RoleClinician,
		PasswordHash:  "SYNTH-not-a-real-password-hash",
		TOTPSecretEnc: []byte("SYNTH-totp-secret-for-tests"),
		MFAEnabled:    true,
		Synthetic:     true,
	}
}

func TestInvalidInputsRefusedBeforeAnyQuery(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		call func(*Store) error
		want error
	}{
		{"Create upper-case tenant", func(s *Store) error {
			u := validUserRecord()
			u.TenantID = strings.ToUpper(validTenant)
			return s.Create(ctx, u)
		}, users.ErrInvalidID},
		{"Create non-uuid tenant", func(s *Store) error {
			u := validUserRecord()
			u.TenantID = "SYNTH-tenant-1"
			return s.Create(ctx, u)
		}, users.ErrInvalidID},
		{"Create upper-case user", func(s *Store) error {
			u := validUserRecord()
			u.ID = strings.ToUpper(validUser)
			return s.Create(ctx, u)
		}, users.ErrInvalidID},
		{"Create empty user id", func(s *Store) error {
			u := validUserRecord()
			u.ID = ""
			return s.Create(ctx, u)
		}, users.ErrInvalidID},
		{"Create empty email", func(s *Store) error {
			u := validUserRecord()
			u.Email = "   "
			return s.Create(ctx, u)
		}, users.ErrInvalidUser},
		{"Create empty display name", func(s *Store) error {
			u := validUserRecord()
			u.DisplayName = ""
			return s.Create(ctx, u)
		}, users.ErrInvalidUser},
		{"Create whitespace display name", func(s *Store) error {
			u := validUserRecord()
			u.DisplayName = "   "
			return s.Create(ctx, u)
		}, users.ErrInvalidUser},
		{"Create empty password hash", func(s *Store) error {
			u := validUserRecord()
			u.PasswordHash = ""
			return s.Create(ctx, u)
		}, users.ErrInvalidUser},
		{"Create unknown role", func(s *Store) error {
			u := validUserRecord()
			u.Role = authz.Role("owner")
			return s.Create(ctx, u)
		}, users.ErrInvalidUser},
		{"FindByEmail upper-case tenant", func(s *Store) error {
			_, err := s.FindByEmail(ctx, strings.ToUpper(validTenant), validUserRecord().Email)
			return err
		}, users.ErrInvalidID},
		{"FindByEmail non-uuid tenant", func(s *Store) error {
			_, err := s.FindByEmail(ctx, "SYNTH-tenant-1", validUserRecord().Email)
			return err
		}, users.ErrInvalidID},
		{"FindByEmail empty email", func(s *Store) error {
			_, err := s.FindByEmail(ctx, validTenant, "   ")
			return err
		}, users.ErrInvalidUser},
		{"Get upper-case tenant", func(s *Store) error {
			_, err := s.Get(ctx, strings.ToUpper(validTenant), validUser)
			return err
		}, users.ErrInvalidID},
		{"Get empty user id", func(s *Store) error {
			_, err := s.Get(ctx, validTenant, "")
			return err
		}, users.ErrInvalidID},
		{"Get upper-case user id", func(s *Store) error {
			_, err := s.Get(ctx, validTenant, strings.ToUpper(validUser))
			return err
		}, users.ErrInvalidID},
		{"Get non-uuid user id", func(s *Store) error {
			_, err := s.Get(ctx, validTenant, "SYNTH-user-1")
			return err
		}, users.ErrInvalidID},
		{"AdvanceTOTPStep upper-case tenant", func(s *Store) error {
			_, err := s.AdvanceTOTPStep(ctx, strings.ToUpper(validTenant), validUser, 10)
			return err
		}, users.ErrInvalidID},
		{"AdvanceTOTPStep non-uuid tenant", func(s *Store) error {
			_, err := s.AdvanceTOTPStep(ctx, "SYNTH-tenant-1", validUser, 10)
			return err
		}, users.ErrInvalidID},
		{"AdvanceTOTPStep upper-case user", func(s *Store) error {
			_, err := s.AdvanceTOTPStep(ctx, validTenant, strings.ToUpper(validUser), 10)
			return err
		}, users.ErrInvalidID},
		{"AdvanceTOTPStep empty user id", func(s *Store) error {
			_, err := s.AdvanceTOTPStep(ctx, validTenant, "", 10)
			return err
		}, users.ErrInvalidID},
		{"AdvanceTOTPStep non-uuid user id", func(s *Store) error {
			_, err := s.AdvanceTOTPStep(ctx, validTenant, "SYNTH-user-1", 10)
			return err
		}, users.ErrInvalidID},
	}
	for _, tc := range cases {
		pool := &fakePool{}
		err := tc.call(New(pool))
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: error = %v; want %v", tc.name, err, tc.want)
		}
		if pool.began != 0 {
			t.Errorf("%s: opened a transaction (%d begins); want refusal before any query", tc.name, pool.began)
		}
	}
}

func TestAcceptedFormsReachThePool(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		call func(*Store) error
	}{
		{"Create", func(s *Store) error {
			return s.Create(ctx, validUserRecord())
		}},
		{"FindByEmail", func(s *Store) error {
			_, err := s.FindByEmail(ctx, validTenant, "  SYNTH-USER@EXAMPLE.INVALID ")
			return err
		}},
		{"Get", func(s *Store) error {
			_, err := s.Get(ctx, validTenant, validUser)
			return err
		}},
		{"AdvanceTOTPStep", func(s *Store) error {
			_, err := s.AdvanceTOTPStep(ctx, validTenant, validUser, 10)
			return err
		}},
	}
	for _, tc := range cases {
		pool := &fakePool{}
		err := tc.call(New(pool))
		if !errors.Is(err, errNoDatabase) {
			t.Errorf("%s: error = %v; want it to reach Begin and fail there", tc.name, err)
		}
		if pool.began != 1 {
			t.Errorf("%s: made %d Begin calls; want exactly 1", tc.name, pool.began)
		}
	}
}

func TestStoreSatisfiesUsersStore(t *testing.T) {
	var store users.Store = New(&fakePool{})
	ctx := context.Background()
	if _, err := store.Get(ctx, "not-a-uuid", "SYNTH-id"); !errors.Is(err, users.ErrInvalidID) {
		t.Errorf("Get with an invalid tenant = %v; want ErrInvalidID", err)
	}
	if err := store.Create(ctx, users.User{}); !errors.Is(err, users.ErrInvalidID) {
		t.Errorf("Create with an empty user = %v; want ErrInvalidID", err)
	}
	if _, err := store.AdvanceTOTPStep(ctx, "not-a-uuid", "SYNTH-id", 1); !errors.Is(err, users.ErrInvalidID) {
		t.Errorf("AdvanceTOTPStep with an invalid tenant = %v; want ErrInvalidID", err)
	}
}
