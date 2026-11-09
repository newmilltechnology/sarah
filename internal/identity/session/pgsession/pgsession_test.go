package pgsession

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/identity/session"
	"newmill-platform/internal/tenancy"
)

const (
	validTenant = "1a1b1c1d-2e2f-4a3b-8c4d-5e5f6a7b8c9d"
	validUser   = "0a1b2c3d-0e4f-4567-89ab-cdef01234567"
)

var _ tenancy.Pool = (*fakePool)(nil)

type fakePool struct{ began int }

var errNoDatabase = errors.New("pgsession test: no database")

func (f *fakePool) Begin(context.Context) (pgx.Tx, error) {
	f.began++
	return nil, errNoDatabase
}

func validSession() session.Session {
	return session.Session{
		ID:         session.HashToken("SYNTH-token"),
		TenantID:   validTenant,
		UserID:     validUser,
		CreatedAt:  time.Date(2026, 11, 5, 8, 0, 0, 0, time.UTC),
		LastSeenAt: time.Date(2026, 11, 5, 8, 0, 0, 0, time.UTC),
	}
}

func TestInvalidIDsRefusedBeforeAnyQuery(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		call func(*Store) error
	}{
		{"Create upper-case tenant", func(s *Store) error {
			sess := validSession()
			sess.TenantID = strings.ToUpper(validTenant)
			return s.Create(ctx, sess)
		}},
		{"Create non-uuid tenant", func(s *Store) error {
			sess := validSession()
			sess.TenantID = "SYNTH-tenant-1"
			return s.Create(ctx, sess)
		}},
		{"Create upper-case user", func(s *Store) error {
			sess := validSession()
			sess.UserID = strings.ToUpper(validUser)
			return s.Create(ctx, sess)
		}},
		{"Create empty session id", func(s *Store) error {
			sess := validSession()
			sess.ID = ""
			return s.Create(ctx, sess)
		}},
		{"Get upper-case tenant", func(s *Store) error {
			_, err := s.Get(ctx, strings.ToUpper(validTenant), validSession().ID)
			return err
		}},
		{"Get empty session id", func(s *Store) error {
			_, err := s.Get(ctx, validTenant, "")
			return err
		}},
		{"Touch upper-case tenant", func(s *Store) error {
			return s.Touch(ctx, strings.ToUpper(validTenant), validSession().ID, time.Now())
		}},
		{"Touch empty session id", func(s *Store) error {
			return s.Touch(ctx, validTenant, "", time.Now())
		}},
		{"Revoke upper-case tenant", func(s *Store) error {
			return s.Revoke(ctx, strings.ToUpper(validTenant), validSession().ID, time.Now())
		}},
		{"MarkMFAVerified upper-case tenant", func(s *Store) error {
			return s.MarkMFAVerified(ctx, strings.ToUpper(validTenant), validSession().ID, time.Now())
		}},
		{"MarkMFAVerified empty session id", func(s *Store) error {
			return s.MarkMFAVerified(ctx, validTenant, "", time.Now())
		}},
		{"Revoke empty session id", func(s *Store) error {
			return s.Revoke(ctx, validTenant, "", time.Now())
		}},
		{"RevokeAllForUser non-uuid tenant", func(s *Store) error {
			return s.RevokeAllForUser(ctx, "SYNTH-tenant-1", validUser, time.Now())
		}},
		{"RevokeAllForUser upper-case user", func(s *Store) error {
			return s.RevokeAllForUser(ctx, validTenant, strings.ToUpper(validUser), time.Now())
		}},
		{"AddMFAFailure upper-case tenant", func(s *Store) error {
			_, err := s.AddMFAFailure(ctx, strings.ToUpper(validTenant), validSession().ID)
			return err
		}},
		{"AddMFAFailure non-uuid tenant", func(s *Store) error {
			_, err := s.AddMFAFailure(ctx, "SYNTH-tenant-1", validSession().ID)
			return err
		}},
		{"AddMFAFailure empty session id", func(s *Store) error {
			_, err := s.AddMFAFailure(ctx, validTenant, "")
			return err
		}},
	}
	for _, tc := range cases {
		pool := &fakePool{}
		err := tc.call(New(pool))
		if !errors.Is(err, ErrInvalidID) {
			t.Errorf("%s: error = %v; want ErrInvalidID", tc.name, err)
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
			return s.Create(ctx, validSession())
		}},
		{"Get", func(s *Store) error {
			_, err := s.Get(ctx, validTenant, validSession().ID)
			return err
		}},
		{"Touch", func(s *Store) error {
			return s.Touch(ctx, validTenant, validSession().ID, time.Now())
		}},
		{"Revoke", func(s *Store) error {
			return s.Revoke(ctx, validTenant, validSession().ID, time.Now())
		}},
		{"RevokeAllForUser", func(s *Store) error {
			return s.RevokeAllForUser(ctx, validTenant, validUser, time.Now())
		}},
		{"MarkMFAVerified", func(s *Store) error {
			return s.MarkMFAVerified(ctx, validTenant, validSession().ID, time.Now())
		}},
		{"AddMFAFailure", func(s *Store) error {
			_, err := s.AddMFAFailure(ctx, validTenant, validSession().ID)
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

func TestStoreSatisfiesSessionStore(t *testing.T) {
	var store session.Store = New(&fakePool{})
	ctx := context.Background()
	if _, err := store.Get(ctx, "not-a-uuid", "SYNTH-id"); !errors.Is(err, ErrInvalidID) {
		t.Errorf("Get with an invalid tenant = %v; want ErrInvalidID", err)
	}
	if err := store.Touch(ctx, validTenant, "", time.Now()); !errors.Is(err, ErrInvalidID) {
		t.Errorf("Touch with an empty id = %v; want ErrInvalidID", err)
	}
	if _, err := store.AddMFAFailure(ctx, "not-a-uuid", "SYNTH-id"); !errors.Is(err, ErrInvalidID) {
		t.Errorf("AddMFAFailure with an invalid tenant = %v; want ErrInvalidID", err)
	}
}
