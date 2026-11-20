package pgkeys

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/identity/keys"
)

type fakePool struct{ began int }

var errNoDatabase = errors.New("pgkeys test: no database")

func (f *fakePool) Begin(context.Context) (pgx.Tx, error) {
	f.began++
	return nil, errNoDatabase
}

func TestBadInputRefusedBeforeAnyQuery(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	s := New(pool)
	at := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	good := "9f9f9f9f-0000-4000-8000-000000000001"
	if err := s.Add(ctx, keys.Key{ID: good, TenantID: good, UserID: good, Name: "SYNTH"}); !errors.Is(err, keys.ErrInvalidKey) {
		t.Errorf("Add without credential = %v; want ErrInvalidKey", err)
	}
	if _, err := s.ListActive(ctx, "SYNTH", good); !errors.Is(err, keys.ErrInvalidID) {
		t.Errorf("ListActive bad tenant = %v; want ErrInvalidID", err)
	}
	if err := s.MarkUsed(ctx, good, "SYNTH", 1, at); !errors.Is(err, keys.ErrInvalidID) {
		t.Errorf("MarkUsed bad key = %v; want ErrInvalidID", err)
	}
	if err := s.Remove(ctx, good, good, good, time.Time{}); !errors.Is(err, keys.ErrInvalidKey) {
		t.Errorf("Remove zero time = %v; want ErrInvalidKey", err)
	}
	if pool.began != 0 {
		t.Errorf("refused calls opened %d transactions; want none", pool.began)
	}
	if _, err := s.ListActive(ctx, good, good); !errors.Is(err, errNoDatabase) {
		t.Errorf("valid ListActive = %v; want the pool's error", err)
	}
}
