package pgcareteam

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/careteam"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/tenancy"
)

// fakePool has no database: Begin counts calls and refuses, so a test can
// tell whether a method checked its input before opening a transaction.
var _ tenancy.Pool = (*fakePool)(nil)

type fakePool struct{ began int }

var errNoDatabase = errors.New("pgcareteam test: no database")

func (f *fakePool) Begin(context.Context) (pgx.Tx, error) {
	f.began++
	return nil, errNoDatabase
}

const (
	synthTenant    = "6b6b6b6b-0000-4000-8000-000000000001"
	synthClinician = "6b6b6b6b-0000-4000-8000-0000000000c1"
	synthClient    = "6b6b6b6b-0000-4000-8000-0000000000d1"
	synthMember    = "6b6b6b6b-0000-4000-8000-0000000000e1"
)

func TestBadInputRefusedBeforeAnyQuery(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	bad := "6B6B6B6B-0000-4000-8000-000000000001"
	cases := []struct {
		name string
		call func(*Store) error
		want error
	}{
		{"add bad tenant", func(s *Store) error {
			_, err := s.Add(ctx, newMemberID(t), bad, synthClinician, synthClient, at, synthEvent(bad, careteam.AuditAdd, at))
			return err
		}, careteam.ErrInvalidID},
		{"add bad clinician", func(s *Store) error {
			_, err := s.Add(ctx, newMemberID(t), synthTenant, "SYNTH", synthClient, at, synthEvent(synthTenant, careteam.AuditAdd, at))
			return err
		}, careteam.ErrInvalidID},
		{"add text client", func(s *Store) error {
			_, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, "SYNTH-client-1", at, synthEvent(synthTenant, careteam.AuditAdd, at))
			return err
		}, careteam.ErrInvalidID},
		{"add zero time", func(s *Store) error {
			_, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, time.Time{}, synthEvent(synthTenant, careteam.AuditAdd, at))
			return err
		}, careteam.ErrNoTime},
		{"end bad member", func(s *Store) error {
			return s.End(ctx, synthTenant, bad, at, synthEvent(synthTenant, careteam.AuditEnd, at))
		}, careteam.ErrInvalidID},
		{"end zero time", func(s *Store) error {
			return s.End(ctx, synthTenant, synthMember, time.Time{}, synthEvent(synthTenant, careteam.AuditEnd, at))
		}, careteam.ErrNoTime},
		{"list bad client", func(s *Store) error { _, err := s.ListActiveForClient(ctx, synthTenant, ""); return err }, careteam.ErrInvalidID},
	}
	for _, c := range cases {
		pool := &fakePool{}
		if err := c.call(New(pool)); !errors.Is(err, c.want) {
			t.Errorf("%s = %v; want %v", c.name, err, c.want)
		}
		if pool.began != 0 {
			t.Errorf("%s opened %d transactions; want none", c.name, pool.began)
		}
	}
}

func TestValidInputReachesThePool(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	pool := &fakePool{}
	s := New(pool)
	if _, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, at, synthEvent(synthTenant, careteam.AuditAdd, at)); !errors.Is(err, errNoDatabase) {
		t.Errorf("Add = %v; want the pool's error", err)
	}
	if err := s.End(ctx, synthTenant, synthMember, at, synthEvent(synthTenant, careteam.AuditEnd, at)); !errors.Is(err, errNoDatabase) {
		t.Errorf("End = %v; want the pool's error", err)
	}
	if _, err := s.ListActiveForClient(ctx, synthTenant, synthClient); !errors.Is(err, errNoDatabase) {
		t.Errorf("ListActiveForClient = %v; want the pool's error", err)
	}
	if pool.began != 3 {
		t.Errorf("valid calls opened %d transactions; want 3", pool.began)
	}
}

// newMemberID returns a fresh synthetic membership id.
func newMemberID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new uuid: %v", err)
	}
	return id
}

// synthEvent is a synthetic care-team audit event for tenantID at at.
func synthEvent(tenantID, action string, at time.Time) audit.Event {
	return audit.Event{
		TenantID:   tenantID,
		Action:     action,
		ObjectType: careteam.ObjectType,
		ObjectID:   "SYNTH-member",
		Outcome:    careteam.OutcomeAllowed,
		Source:     "SYNTH-test",
		At:         at.UTC().Truncate(time.Microsecond),
	}
}

func TestBadEventRefusedBeforeAnyQuery(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	other := "6b6b6b6b-0000-4000-8000-000000000002"
	cases := map[string]audit.Event{
		"another clinic": synthEvent(other, careteam.AuditAdd, at),
		"no action":      synthEvent(synthTenant, "", at),
		"zero time":      {TenantID: synthTenant, Action: careteam.AuditAdd, ObjectType: careteam.ObjectType, Outcome: careteam.OutcomeAllowed},
		"nanoseconds":    func() audit.Event { e := synthEvent(synthTenant, careteam.AuditAdd, at); e.At = at.Add(7); return e }(),
		"bad actor": func() audit.Event {
			e := synthEvent(synthTenant, careteam.AuditAdd, at)
			e.ActorUserID = "SYNTH"
			return e
		}(),
	}
	for name, e := range cases {
		pool := &fakePool{}
		s := New(pool)
		if _, err := s.Add(ctx, newMemberID(t), synthTenant, synthClinician, synthClient, at, e); !errors.Is(err, careteam.ErrBadEvent) {
			t.Errorf("Add with %s = %v; want ErrBadEvent", name, err)
		}
		if err := s.End(ctx, synthTenant, synthMember, at, e); !errors.Is(err, careteam.ErrBadEvent) {
			t.Errorf("End with %s = %v; want ErrBadEvent", name, err)
		}
		if pool.began != 0 {
			t.Errorf("%s opened %d transactions; want none", name, pool.began)
		}
	}
}
