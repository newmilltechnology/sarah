package taskssvc

import (
	"context"
	"testing"

	"newmill-platform/internal/phiguard"
)

func TestAttachmentChecks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	it := open(t, f, unitInput())
	missing := "7e7e7e7e-0000-4000-8000-0000000000ff"

	wantCode(t, "exists", f.svc.ItemExists(ctx, synthTenant, it.ID), "")
	wantCode(t, "missing item", f.svc.ItemExists(ctx, synthTenant, missing), phiguard.ErrNotFound)
	wantCode(t, "other tenant", f.svc.ItemExists(ctx, synthOther, it.ID), phiguard.ErrNotFound)
	wantCode(t, "bad id", f.svc.ItemExists(ctx, synthTenant, "SYNTH-not-a-uuid"), phiguard.ErrNotFound)

	wantCode(t, "admin read", f.svc.MayReadItem(ctx, admin, it.ID), "")
	wantCode(t, "admin write", f.svc.MayWriteItem(ctx, admin, it.ID), "")
	wantCode(t, "front desk write", f.svc.MayWriteItem(ctx, desk, it.ID), "")
	wantCode(t, "stray read", f.svc.MayReadItem(ctx, stray, it.ID), phiguard.ErrNotFound)
	wantCode(t, "field role write", f.svc.MayWriteItem(ctx, tech, it.ID), phiguard.ErrForbidden)
	wantCode(t, "missing read", f.svc.MayReadItem(ctx, admin, missing), phiguard.ErrNotFound)

	f.unitsDenied[synthUnit] = true
	wantCode(t, "owner refuses read", f.svc.MayReadItem(ctx, admin, it.ID), phiguard.ErrNotFound)
	wantCode(t, "owner refuses write", f.svc.MayWriteItem(ctx, admin, it.ID), phiguard.ErrForbidden)

	ev := chain(t, f.log, synthTenant)
	if !has(ev, ActionAttachRead, OutcomeDenied) || !has(ev, ActionAttachWrite, OutcomeDenied) {
		t.Error("refused attachment checks not audited")
	}
}
