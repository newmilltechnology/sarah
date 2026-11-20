package gfepg

import (
	"context"
	"errors"
	"testing"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/estimates"
)

// A nil pool proves the ids are checked before any query: a query would
// panic.
func TestBadIDsRefusedBeforeQuery(t *testing.T) {
	st := New(nil, true)
	ctx := context.Background()
	good := "5d000000-0000-4000-8000-00000000000a"
	checks := []error{
		st.SaveIssued(ctx, estimates.GFE{TenantID: good, ID: "x", ClientRef: good}, nil, nil),
		st.SaveIssued(ctx, estimates.GFE{TenantID: good, ID: good, ClientRef: good, SupersedesID: "x"}, nil, nil),
		func() error { _, err := st.Get(ctx, good, "x"); return err }(),
		func() error { _, err := st.ListForClient(ctx, "x", good); return err }(),
		func() error { _, err := st.Page(ctx, good, "x"); return err }(),
	}
	for i, err := range checks {
		if !errors.Is(err, ErrBadID) {
			t.Errorf("check %d: %v, want ErrBadID", i, err)
		}
	}
	if err := st.SaveIssued(ctx, estimates.GFE{TenantID: good, ID: good, ClientRef: good}, nil, nil); err == nil {
		t.Error("a draft was accepted for saving")
	}
	if err := st.SaveIssued(ctx, estimates.GFE{TenantID: good, ID: good, ClientRef: good}, nil,
		[]audit.Event{{TenantID: "5d000000-0000-4000-8000-00000000000b"}}); err == nil {
		t.Error("an audit event for another clinic was accepted")
	}
}
