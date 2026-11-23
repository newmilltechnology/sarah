package formspg

import (
	"context"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/migrate"
	"newmill-platform/internal/modules/forms"
	"newmill-platform/internal/modules/forms/formsvc"
	formsmigrations "newmill-platform/internal/modules/forms/migrations"
	"newmill-platform/internal/phiguard"
	"newmill-platform/internal/settings"
	"newmill-platform/internal/tenancy"
	"newmill-platform/internal/testdb"
	coremigrations "newmill-platform/server/migrations"
)

// TestPortalSigningOverPostgres signs through a portal link on a
// transaction the test opens as the portal does (tenancy.WithTenant), with
// synthetic data only.
func TestPortalSigningOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool := testPool(ctx, t)
	lockTestDB(ctx, t, pool)
	requireRoles(ctx, t, pool)
	if err := testdb.Reset(ctx, pool); err != nil {
		t.Fatalf("reset test database: %v", err)
	}
	t.Cleanup(func() { _ = testdb.Reset(context.WithoutCancel(ctx), pool) })
	merged, err := migrate.Merge(coremigrations.FS, formsmigrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Up(ctx, pool, merged); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	tenantA, tenantB := newID(t), newID(t)
	for i, tenant := range []string{tenantA, tenantB} {
		if err := inTenant(ctx, pool, tenant, `INSERT INTO tenants (id, name, switches, synthetic) VALUES ($1, $2, '{}'::jsonb, true)`,
			tenant, []string{"SYNTH-forms-a", "SYNTH-forms-b"}[i]); err != nil {
			t.Fatalf("synthetic tenant: %v", err)
		}
	}
	reg := settings.NewRegistry()
	if err := reg.Register(forms.Settings()...); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	ok := func(ctx context.Context, a authz.Actor, id string) error { return nil }
	owners := func(typ string) (formsvc.Owner, bool) {
		return formsvc.Owner{Class: phiguard.P1, Exists: func(ctx context.Context, tenantID, id string) error { return nil },
			MayRead: ok, MayWrite: ok}, typ == "customer"
	}
	store := New(pool)
	svc, err := formsvc.New(formsvc.Config{Store: store, Owners: owners, Settings: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()},
		Writer: audit.NewWriter(audit.NewMemoryStore()), FieldKey: key, Source: "test", Synthetic: true, LinkOwnerType: "customer"})
	if err != nil {
		t.Fatal(err)
	}
	admin := authz.Actor{TenantID: tenantA, UserID: newID(t), Role: authz.RoleAdmin, MFAVerified: true}
	tp, err := svc.CreateTemplate(ctx, admin, "SYNTH Consent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveDraft(ctx, admin, tp.ID, forms.Definition{Fields: []forms.Field{
		{Key: "full_name", Label: "Full name", Kind: forms.KindText, Required: true},
	}, Signature: forms.SignatureOneSigner, Statement: "SYNTH I agree."}); err != nil {
		t.Fatal(err)
	}
	v, err := svc.Publish(ctx, admin, tp.ID)
	if err != nil {
		t.Fatal(err)
	}
	const subject = "4f1c2a8e-0000-4000-8000-00000000c001"
	draft := func() forms.Response {
		r, err := svc.StartResponse(ctx, admin, formsvc.StartInput{VersionID: v.ID, OwnerType: "customer", OwnerID: subject})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// portal opens the transaction the portal's Complete would, for tenant.
	portal := func(tenant string, after error) formsvc.Complete {
		return func(ctx context.Context, write func(tx pgx.Tx) error) error {
			return tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
				if err := write(tx); err != nil {
					return err
				}
				return after
			})
		}
	}
	in := formsvc.LinkSignInput{Answers: forms.Answers{"full_name": "SYNTH Avery"},
		Mark: forms.Mark{Kind: forms.MarkTyped, TypedName: "SYNTH Avery"}, Consent: true}

	r := draft()
	l := formsvc.Link{ID: newID(t), TenantID: tenantA, SubjectID: subject, RefID: r.ID, BirthDateChecked: true}
	sig, err := svc.SignOnLink(ctx, l, in, portal(tenantA, nil))
	if err != nil {
		t.Fatalf("SignOnLink: %v", err)
	}
	f, err := svc.Get(ctx, admin, r.ID)
	if err != nil || f.Response.Status != forms.StatusSigned || f.Response.SubmittedAt == nil || f.Answers["full_name"] != "SYNTH Avery" ||
		f.Signature == nil || f.Signature.PortalLinkID != l.ID || f.Signature.SignerUserID != "" ||
		f.Signature.IdentityCheck != forms.IdentityPortalLinkBirthDate || f.Signature.DocumentSHA256 != sig.DocumentSHA256 {
		t.Fatalf("Get after portal signing: %v", err)
	}
	if c, err := svc.Verify(ctx, admin, r.ID); err != nil || !c.Match {
		t.Fatalf("Verify: %v", err)
	}
	var signs int
	_ = tenancy.WithTenant(ctx, pool, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_outbox WHERE object_type = 'forms.sign' AND object_id = $1
			AND action = 'forms.sign.sign' AND outcome = 'allowed'`, l.ID).Scan(&signs)
	})
	if signs != 1 {
		t.Fatalf("outbox sign events = %d, want 1", signs)
	}

	// The same link again on another response: one signature per link.
	r2 := draft()
	l2 := l
	l2.RefID = r2.ID
	if _, err := svc.SignOnLink(ctx, l2, in, portal(tenantA, nil)); err == nil {
		t.Fatal("a link signed twice")
	}

	// A transaction of another tenant is refused before any write.
	r3 := draft()
	l3 := formsvc.Link{ID: newID(t), TenantID: tenantA, SubjectID: subject, RefID: r3.ID}
	if _, err := svc.SignOnLink(ctx, l3, in, portal(tenantB, nil)); err == nil {
		t.Fatal("signed on another tenant's transaction")
	}
	// A portal step that fails after the write rolls the write back.
	if _, err := svc.SignOnLink(ctx, l3, in, portal(tenantA, errors.New("link used meanwhile"))); err == nil {
		t.Fatal("rolled-back signing reported success")
	}
	for _, id := range []string{r2.ID, r3.ID} {
		got, _, err := store.Response(ctx, tenantA, id)
		if err != nil || got.Status != forms.StatusDraft {
			t.Fatalf("response %s after refused signing: %v", got.Status, err)
		}
		if _, _, err := store.Signature(ctx, tenantA, id); !errors.Is(err, forms.ErrNotFound) {
			t.Fatalf("signature left behind: %v", err)
		}
	}
	if _, err := svc.SignOnLink(ctx, l3, in, portal(tenantA, nil)); err != nil {
		t.Fatalf("signing after the rollback: %v", err)
	}

	// The database holds each signer kind to its own identity.
	for name, sql := range map[string]string{
		"portal signature with a user": `INSERT INTO forms_signatures (id, tenant_id, response_id, kind, signer_kind, signer_user_id,
			portal_link_id, identity_check, consent_given, consent_text, mark_sealed, document_sha256, signed_at, synthetic)
			VALUES (gen_random_uuid(), $1, $2, 'typed', 'portal', gen_random_uuid(), gen_random_uuid(), 'portal_link', true, 'c', '\x01',
			repeat('a', 64), now(), true)`,
		"staff signature without a user": `INSERT INTO forms_signatures (id, tenant_id, response_id, kind, signer_kind, signer_user_id,
			portal_link_id, identity_check, consent_given, consent_text, mark_sealed, document_sha256, signed_at, synthetic)
			VALUES (gen_random_uuid(), $1, $2, 'typed', 'staff', NULL, NULL, 'staff_session', true, 'c', '\x01',
			repeat('a', 64), now(), true)`,
		"staff signature with a portal check": `INSERT INTO forms_signatures (id, tenant_id, response_id, kind, signer_kind, signer_user_id,
			portal_link_id, identity_check, consent_given, consent_text, mark_sealed, document_sha256, signed_at, synthetic)
			VALUES (gen_random_uuid(), $1, $2, 'typed', 'staff', gen_random_uuid(), NULL, 'portal_link', true, 'c', '\x01',
			repeat('a', 64), now(), true)`,
		"change the link": `UPDATE forms_signatures SET portal_link_id = gen_random_uuid() WHERE tenant_id = $1 AND response_id <> $2`,
	} {
		if err := inTenant(ctx, pool, tenantA, sql, tenantA, r2.ID); err == nil {
			t.Errorf("%s: the database allowed it", name)
		}
	}
}
