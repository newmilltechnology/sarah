package formspg

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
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

func testPool(ctx context.Context, t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("NEWMILL_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("NEWMILL_TEST_DB_DSN is not set; skipping PostgreSQL integration test")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("NEWMILL_TEST_DB_DSN could not be parsed as a connection string")
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping test database: %v", err)
	}
	return pool
}

func lockTestDB(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection for test lock: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, testdb.LockKey); err != nil {
		conn.Release()
		t.Fatalf("acquire test lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, testdb.LockKey)
		conn.Release()
	})
}

func requireRoles(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var ownerOK, appOK bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_owner'), EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'newmill_app')`,
	).Scan(&ownerOK, &appOK)
	if err != nil {
		t.Fatalf("check roles: %v", err)
	}
	if !ownerOK || !appOK {
		t.Skip("roles newmill_owner and newmill_app are missing; run the dev setup before running integration tests")
	}
}

func newID(t *testing.T) string {
	t.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		t.Fatalf("new uuid: %v", err)
	}
	return id
}

func inTenant(ctx context.Context, pool *pgxpool.Pool, tenantID, sql string, args ...any) error {
	return tenancy.WithTenant(ctx, pool, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
}

func TestFormsOverPostgres(t *testing.T) {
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
		t.Fatalf("merge migrations: %v", err)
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

	store := New(pool)
	chain := audit.NewMemoryStore()
	reg := settings.NewRegistry()
	if err := reg.Register(forms.Settings()...); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	owners := func(typ string) (formsvc.Owner, bool) {
		ok := func(ctx context.Context, a authz.Actor, id string) error { return nil }
		return formsvc.Owner{Class: phiguard.P1, Exists: func(ctx context.Context, tenantID, id string) error { return nil },
			MayRead: ok, MayWrite: ok}, typ == "customer"
	}
	svc, err := formsvc.New(formsvc.Config{Store: store, Owners: owners, Settings: &settings.Settings{Registry: reg, Store: settings.NewMemoryStore()},
		Writer: audit.NewWriter(chain), FieldKey: key, Source: "test", Synthetic: true})
	if err != nil {
		t.Fatal(err)
	}
	admin := authz.Actor{TenantID: tenantA, UserID: newID(t), Role: authz.RoleAdmin, MFAVerified: true}
	other := authz.Actor{TenantID: tenantB, UserID: newID(t), Role: authz.RoleAdmin, MFAVerified: true}

	tp, err := svc.CreateTemplate(ctx, admin, "SYNTH Intake")
	if err != nil {
		t.Fatalf("CreateTemplate: %v", err)
	}
	d := forms.Definition{Fields: []forms.Field{
		{Key: "intro", Label: "Intro", Kind: forms.KindInfo, Text: "SYNTH text"},
		{Key: "full_name", Label: "Full name", Kind: forms.KindText, Required: true},
		{Key: "colour", Label: "Colour", Kind: forms.KindChoice, Options: []string{"Red", "Blue"}, Class: phiguard.P2},
	}, Signature: forms.SignatureOneSigner, Statement: "SYNTH I agree."}
	if _, err := svc.SaveDraft(ctx, admin, tp.ID, d); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	got, _, err := svc.Template(ctx, admin, tp.ID)
	if err != nil || got.Draft == nil || got.DraftBy != admin.UserID {
		t.Fatalf("draft not read back: %v", err)
	}
	v1, err := svc.Publish(ctx, admin, tp.ID)
	if err != nil || v1.Version != 1 || v1.TemplateName != "SYNTH Intake" {
		t.Fatalf("Publish: %+v %v", v1, err)
	}
	if _, err := svc.SaveDraft(ctx, admin, tp.ID, d); err != nil {
		t.Fatal(err)
	}
	v2, err := svc.Publish(ctx, admin, tp.ID)
	if err != nil || v2.Version != 2 {
		t.Fatalf("second Publish: %v", err)
	}
	back, err := store.Version(ctx, tenantA, v1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sum, _ := back.Definition.SHA256(); sum != v1.DefinitionSHA256 || back.Definition.Class() != phiguard.P2 {
		t.Fatal("stored definition does not hash to its published hash")
	}
	if _, err := store.Template(ctx, tenantB, tp.ID); !errors.Is(err, forms.ErrNotFound) {
		t.Fatalf("another tenant read the template: %v", err)
	}
	if _, _, err := svc.Template(ctx, other, tp.ID); err == nil {
		t.Fatal("another tenant reached the template")
	}

	r, err := svc.StartResponse(ctx, admin, formsvc.StartInput{VersionID: v1.ID, OwnerType: "customer", OwnerID: "SYNTH-cust-1"})
	if err != nil {
		t.Fatalf("StartResponse: %v", err)
	}
	if err := svc.SaveAnswers(ctx, admin, r.ID, forms.Answers{"colour": "Red"}); err != nil {
		t.Fatalf("SaveAnswers: %v", err)
	}
	if err := svc.SaveAnswers(ctx, admin, r.ID, forms.Answers{"colour": "Blue", "full_name": "SYNTH Avery"}); err != nil {
		t.Fatalf("SaveAnswers again: %v", err)
	}
	if err := svc.Submit(ctx, admin, r.ID); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	sig, err := svc.Sign(ctx, admin, r.ID, formsvc.SignInput{Mark: forms.Mark{Kind: forms.MarkDrawn,
		Strokes: [][]forms.Point{{{1, 2}, {300, 400}}}}, SignerKind: forms.SignerStaff, Consent: true})
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	f, err := svc.Get(ctx, admin, r.ID)
	if err != nil || f.Response.Status != forms.StatusSigned || f.Response.Class != phiguard.P2 || f.Answers["colour"] != "Blue" ||
		f.Signature == nil || f.Signature.DocumentSHA256 != sig.DocumentSHA256 || f.Mark.Strokes[0][1] != (forms.Point{300, 400}) {
		t.Fatalf("Get: %v", err)
	}
	if !f.Response.SignedAt.Equal(sig.SignedAt) || !f.Signature.SignedAt.Equal(sig.SignedAt) {
		t.Fatal("signed_at changed in the database")
	}
	if c, err := svc.Verify(ctx, admin, r.ID); err != nil || !c.Match {
		t.Fatalf("Verify over PostgreSQL: %+v %v", c, err)
	}
	if err := store.SetPDF(ctx, tenantA, sig.ID, newID(t), sig.DocumentSHA256, nil); err != nil {
		t.Fatalf("SetPDF: %v", err)
	}
	if err := store.SetPDF(ctx, tenantA, sig.ID, newID(t), sig.DocumentSHA256, nil); !errors.Is(err, forms.ErrConflict) {
		t.Fatalf("SetPDF twice: %v", err)
	}

	am, err := svc.StartResponse(ctx, admin, formsvc.StartInput{VersionID: v2.ID, OwnerType: "customer", OwnerID: "SYNTH-cust-1", Amends: r.ID})
	if err != nil {
		t.Fatalf("amend: %v", err)
	}
	list, err := svc.List(ctx, admin, "customer", "SYNTH-cust-1")
	if err != nil || len(list) != 2 || list[0].ID != am.ID || list[1].AmendedBy != am.ID {
		t.Fatalf("List: %d %v", len(list), err)
	}
	if err := svc.Void(ctx, admin, r.ID, forms.VoidWithdrawn); err != nil {
		t.Fatalf("Void: %v", err)
	}
	if err := store.Void(ctx, tenantA, r.ID, admin.UserID, forms.VoidWithdrawn, time.Now(), nil); !errors.Is(err, forms.ErrConflict) {
		t.Fatalf("void twice: %v", err)
	}
	if err := store.SaveAnswers(ctx, tenantA, r.ID, []byte{1}, nil); !errors.Is(err, forms.ErrConflict) {
		t.Fatalf("answers on a void response: %v", err)
	}
	if err := store.Retire(ctx, tenantA, newID(t), nil); !errors.Is(err, forms.ErrNotFound) {
		t.Fatalf("retire a missing template: %v", err)
	}

	// The guards refuse what the store never asks for.
	for name, sql := range map[string]string{
		"change signed answers": `UPDATE forms_responses SET answers_sealed = '\x01' WHERE id = $1`,
		"unvoid":                `UPDATE forms_responses SET status = 'signed', voided_at = NULL, voided_by = NULL, void_reason = NULL WHERE id = $1`,
		"move owner":            `UPDATE forms_responses SET owner_id = 'SYNTH-other' WHERE id = $1`,
		"change signature":      `UPDATE forms_signatures SET document_sha256 = repeat('0', 64) WHERE response_id = $1`,
		"replace the pdf":       `UPDATE forms_signatures SET pdf_sha256 = repeat('1', 64) WHERE response_id = $1`,
	} {
		if err := inTenant(ctx, pool, tenantA, sql, r.ID); err == nil {
			t.Errorf("%s: the database allowed it", name)
		}
	}
	if err := inTenant(ctx, pool, tenantA, `UPDATE forms_versions SET definition_sha256 = repeat('0', 64) WHERE id = $1`, v1.ID); err != nil {
		// The owner may update; the app role has no UPDATE grant on
		// versions, which the migrations test checks.
		t.Logf("versions update as owner: %v", err)
	}

	var pending int
	_ = tenancy.WithTenant(ctx, pool, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_outbox WHERE delivered_at IS NULL AND object_type LIKE 'forms.%'`).Scan(&pending)
	})
	// create, draft x2, publish x2, start x2, answers x2, submit, sign, void.
	if pending != 12 {
		t.Fatalf("pending audit records = %d, want 12", pending)
	}
}
