package notespg

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/modules/clientrecord/notes"
	"newmill-platform/internal/tenancy"
)

func TestDraftCallsRefuseBadInputBeforeAnyQuery(t *testing.T) {
	pool := &fakePool{}
	s, err := New(pool, key(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id := newID(t)
	if _, err := s.Get(ctx, "SYNTH", id, id); !errors.Is(err, notes.ErrInvalid) {
		t.Errorf("Get = %v", err)
	}
	if err := s.UpdateDraft(ctx, notes.Note{ID: "SYNTH"}); !errors.Is(err, notes.ErrInvalid) {
		t.Errorf("UpdateDraft = %v", err)
	}
	if err := s.SignDraft(ctx, id, id, id, "SYNTH", time.Now()); !errors.Is(err, notes.ErrInvalid) {
		t.Errorf("SignDraft = %v", err)
	}
	if err := s.SignDraft(ctx, id, id, id, id, time.Time{}); !errors.Is(err, notes.ErrInvalid) {
		t.Errorf("SignDraft zero time = %v", err)
	}
	if err := s.DeleteDraft(ctx, id, id, "SYNTH", id); !errors.Is(err, notes.ErrInvalid) {
		t.Errorf("DeleteDraft = %v", err)
	}
	if pool.began != 0 {
		t.Errorf("refused calls opened %d transactions", pool.began)
	}
}

func TestDraftsOverPostgres(t *testing.T) {
	ctx := context.Background()
	pool, tenant, other, author, client := liveDB(t)
	colleague := newID(t)
	if err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO users (id, tenant_id, email, display_name, role, password_hash, mfa_enabled, synthetic)
			VALUES ($1, $2, 'SYNTH-colleague@example.invalid', 'SYNTH Colleague', 'clinician', 'SYNTH-not-a-hash', false, true)`, colleague, tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s, err := New(pool, key(t))
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	body, err := notes.EncodeSections(notes.FormatSOAP, map[string]string{"subjective": "SYNTH draft s", "objective": "", "assessment": "", "plan": ""})
	if err != nil {
		t.Fatal(err)
	}
	d := notes.Note{ID: newID(t), TenantID: tenant, ClientID: client, AuthorUserID: author, Kind: notes.KindSession,
		Status: notes.StatusDraft, Format: notes.FormatSOAP, SessionDate: day, Body: body, CreatedAt: day.Add(9 * time.Hour), Synthetic: true}
	if err := s.Insert(ctx, d); err != nil {
		t.Fatalf("Insert draft: %v", err)
	}
	got, err := s.Get(ctx, tenant, client, d.ID)
	if err != nil || got.Status != notes.StatusDraft || got.Format != notes.FormatSOAP || got.Body != body || !got.SignedAt.IsZero() {
		t.Fatalf("Get draft = %+v, %v", got, err)
	}
	if _, err := s.Get(ctx, other, client, d.ID); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("Get from another clinic = %v", err)
	}
	if _, err := s.Get(ctx, tenant, client, newID(t)); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("Get missing = %v", err)
	}

	// The author edits the draft; a colleague cannot.
	appt := newID(t)
	u := d
	u.Format, u.Body, u.AppointmentID, u.UpdatedAt = notes.FormatFree, "SYNTH draft edited", appt, d.CreatedAt.Add(time.Hour)
	if err := s.UpdateDraft(ctx, u); err != nil {
		t.Fatalf("UpdateDraft: %v", err)
	}
	theirs := u
	theirs.AuthorUserID = colleague
	if err := s.UpdateDraft(ctx, theirs); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("colleague UpdateDraft = %v", err)
	}
	if err := s.SignDraft(ctx, tenant, client, d.ID, colleague, day); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("colleague SignDraft = %v", err)
	}
	if err := s.DeleteDraft(ctx, tenant, client, d.ID, colleague); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("colleague DeleteDraft = %v", err)
	}
	got, err = s.Get(ctx, tenant, client, d.ID)
	if err != nil || got.Format != notes.FormatFree || got.Body != "SYNTH draft edited" || got.AppointmentID != appt || !got.UpdatedAt.Equal(u.UpdatedAt) {
		t.Fatalf("after update = %+v, %v", got, err)
	}

	// Signing makes it final.
	at := u.UpdatedAt.Add(time.Hour)
	if err := s.SignDraft(ctx, tenant, client, d.ID, author, at); err != nil {
		t.Fatalf("SignDraft: %v", err)
	}
	if err := s.SignDraft(ctx, tenant, client, d.ID, author, at); !errors.Is(err, notes.ErrSigned) {
		t.Errorf("sign twice = %v", err)
	}
	if err := s.UpdateDraft(ctx, u); !errors.Is(err, notes.ErrSigned) {
		t.Errorf("update signed = %v", err)
	}
	if err := s.DeleteDraft(ctx, tenant, client, d.ID, author); !errors.Is(err, notes.ErrSigned) {
		t.Errorf("delete signed = %v", err)
	}
	list, err := s.ListForClient(ctx, tenant, client)
	if err != nil || len(list) != 1 || list[0].Status != notes.StatusSigned || !list[0].SignedAt.Equal(at) || list[0].AppointmentID != appt {
		t.Fatalf("ListForClient = %+v, %v", list, err)
	}

	// The signed note is sealed in client_notes, and the closed draft keeps
	// no text.
	gone := d
	gone.ID, gone.Format, gone.Body = newID(t), notes.FormatFree, "SYNTH draft to discard"
	if err := s.Insert(ctx, gone); err != nil {
		t.Fatal(err)
	}
	var final, closed, open []byte
	if err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT body_enc FROM client_notes WHERE id = $1`, d.ID).Scan(&final); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT body_enc FROM progress_note_drafts WHERE id = $1`, d.ID).Scan(&closed); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT body_enc FROM progress_note_drafts WHERE id = $1`, gone.ID).Scan(&open)
	}); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(final, []byte("SYNTH draft")) || bytes.Contains(open, []byte("SYNTH draft")) || len(open) == 0 {
		t.Fatal("a note or draft is stored in the clear")
	}
	if len(closed) != 0 {
		t.Errorf("the signed draft kept %d bytes of text", len(closed))
	}
	// A draft's text does not open as a note's: the prefixes differ.
	if bytes.Equal(DraftAAD(tenant, client, d.ID), BodyAAD(tenant, client, d.ID)) {
		t.Error("draft and note texts share a binding")
	}
	// An addendum draft names a signed note only.
	add := d
	add.ID, add.Kind, add.AmendsNoteID, add.Format, add.Body = newID(t), notes.KindAddendum, d.ID, notes.FormatFree, "SYNTH addendum draft"
	add.CreatedAt = d.CreatedAt.Add(3 * time.Hour) // an addendum is written after its note; equal times would order by random id
	if err := s.Insert(ctx, add); err != nil {
		t.Errorf("addendum draft to a signed note: %v", err)
	}
	bad := add
	bad.ID, bad.AmendsNoteID = newID(t), gone.ID
	if err := s.Insert(ctx, bad); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("addendum draft to a draft = %v", err)
	}
	if err := s.SignDraft(ctx, tenant, client, add.ID, author, at.Add(time.Hour)); err != nil {
		t.Errorf("sign addendum: %v", err)
	}
	if err := s.DeleteDraft(ctx, tenant, client, gone.ID, author); err != nil {
		t.Fatalf("DeleteDraft: %v", err)
	}
	if _, err := s.Get(ctx, tenant, client, gone.ID); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("discarded draft still there: %v", err)
	}
	if l, _ := s.ListForClient(ctx, tenant, client); len(l) != 2 || l[1].AmendsNoteID != d.ID || l[1].Status != notes.StatusSigned {
		t.Errorf("list after discarding = %+v, want the note and its addendum", l)
	}
	var discardedLeft []byte
	if err := tenancy.WithTenant(ctx, pool, tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT body_enc FROM progress_note_drafts WHERE id = $1 AND discarded_at IS NOT NULL`, gone.ID).Scan(&discardedLeft)
	}); err != nil || len(discardedLeft) != 0 {
		t.Errorf("discarded draft row = %d bytes, %v", len(discardedLeft), err)
	}
	if err := s.DeleteDraft(ctx, tenant, client, gone.ID, author); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("delete twice = %v", err)
	}
}
