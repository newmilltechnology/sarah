package pgnotify

import (
	"context"
	"errors"
	"testing"

	"newmill-platform/internal/notify"
)

const synthTenant = "00000000-0000-4000-8000-000000000001"

func TestRefusesBadInputBeforeAnyQuery(t *testing.T) {
	s := New(nil) // a query would panic on the nil pool
	ctx := context.Background()
	for _, tc := range []struct{ tenant, key string }{
		{"not-a-uuid", "k1"},
		{synthTenant, ""},
		{synthTenant, "has space"},
		{synthTenant, "x'; DROP TABLE notify_send_log; --"},
		{synthTenant, string(make([]byte, 65))},
	} {
		if _, err := s.Claim(ctx, tc.tenant, tc.key); !errors.Is(err, ErrInvalid) {
			t.Errorf("Claim(%q): err = %v", tc.key, err)
		}
		if err := s.Finish(ctx, tc.tenant, tc.key, notify.OutcomeSent, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("Finish(%q): err = %v", tc.key, err)
		}
	}
	for _, o := range []notify.Outcome{"", notify.OutcomeDuplicate, "other"} {
		if err := s.Finish(ctx, synthTenant, "k1", o, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("Finish outcome %q: err = %v", o, err)
		}
	}
	long := make([]byte, 201)
	for i := range long {
		long[i] = 'a'
	}
	if err := s.Finish(ctx, synthTenant, "k1", notify.OutcomeSent, string(long)); !errors.Is(err, ErrInvalid) {
		t.Errorf("long provider id: err = %v", err)
	}
}
