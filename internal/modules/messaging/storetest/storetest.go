// Package storetest checks a messaging.Store against the contract, so the
// memory store and the PostgreSQL store behave alike. Every record it writes
// is synthetic, and the sealed fields hold made-up bytes, not ciphertext.
package storetest

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/messaging"
)

// fake stands in for a sealed value: long enough to pass the stores'
// length checks (nonce, tag and one byte), and plainly not ciphertext.
func fake(s string) []byte { return []byte(s + strings.Repeat(".", 32)) }

func uuid(t *testing.T) string {
	t.Helper()
	v, err := ids.NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Run checks s with two tenants that already exist wherever s needs them.
func Run(t *testing.T, s messaging.Store, tenantA, tenantB string) {
	ctx := context.Background()
	t0 := time.Date(2027, 3, 1, 15, 0, 0, 0, time.UTC)
	staff, cust := uuid(t), uuid(t)

	newConv := func(tenant, kind, by string, at time.Time) (messaging.ConvRow, messaging.MsgRow) {
		c := messaging.ConvRow{ID: uuid(t), TenantID: tenant, CustomerID: cust, SubjectEnc: fake("synth-subject"),
			Status: messaging.StatusOpen, CreatedByKind: kind, CreatedBy: by, CreatedAt: at, LastMessageAt: at, Synthetic: true}
		m := messaging.MsgRow{ID: uuid(t), TenantID: tenant, ConversationID: c.ID, AuthorKind: kind, AuthorID: by,
			BodyEnc: fake("synth-body-1"), CreatedAt: at, Synthetic: true}
		return c, m
	}
	msg := func(c messaging.ConvRow, kind, by string, at time.Time, body string) messaging.MsgRow {
		return messaging.MsgRow{ID: uuid(t), TenantID: c.TenantID, ConversationID: c.ID, AuthorKind: kind, AuthorID: by,
			BodyEnc: fake(body), CreatedAt: at, Synthetic: true}
	}

	c, m := newConv(tenantA, messaging.KindStaff, staff, t0)
	att := messaging.AttRow{ID: uuid(t), TenantID: tenantA, MessageID: m.ID, ConversationID: c.ID, NameEnc: fake("synth-name"),
		ContentType: "application/pdf", SHA256: strings.Repeat("a", 64), Size: 10, Status: messaging.AttachmentPending,
		CreatedBy: staff, CreatedAt: t0, Synthetic: true}
	if err := s.Create(ctx, c, m, []messaging.AttRow{att}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := s.Create(ctx, c, m, nil); err == nil {
		t.Fatal("Create twice succeeded")
	}

	got, err := s.Get(ctx, tenantA, c.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.LastSeq != 1 || got.LastStaffSeq != 1 || got.LastStaffAt == nil || got.LastCustomerSeq != 0 ||
		got.Status != messaging.StatusOpen || !bytes.Equal(got.SubjectEnc, c.SubjectEnc) || got.CustomerID != cust || !got.Synthetic {
		t.Fatalf("Get = %+v", got)
	}
	if _, err := s.Get(ctx, tenantB, c.ID); !errors.Is(err, messaging.ErrStoreNotFound) {
		t.Fatalf("Get from another tenant: %v", err)
	}

	// Append assigns the next seq and moves the side marks.
	seq, err := s.Append(ctx, tenantA, c.ID, msg(c, messaging.KindCustomer, cust, t0.Add(time.Minute), "synth-body-2"), nil, false)
	if err != nil || seq != 2 {
		t.Fatalf("Append = %d, %v", seq, err)
	}
	cross := msg(c, messaging.KindStaff, staff, t0, "x")
	cross.TenantID = tenantB
	if _, err := s.Append(ctx, tenantB, c.ID, cross, nil, false); !errors.Is(err, messaging.ErrStoreNotFound) {
		t.Fatalf("Append from another tenant: %v", err)
	}
	got, _ = s.Get(ctx, tenantA, c.ID)
	if got.LastSeq != 2 || got.LastCustomerSeq != 2 || got.LastStaffSeq != 1 || !got.LastMessageAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("after Append = %+v", got)
	}
	msgs, atts, err := s.Messages(ctx, tenantA, c.ID)
	if err != nil || len(msgs) != 2 || msgs[0].Seq != 1 || msgs[1].Seq != 2 || !bytes.Equal(msgs[1].BodyEnc, fake("synth-body-2")) || len(atts) != 1 {
		t.Fatalf("Messages = %d %d, %v", len(msgs), len(atts), err)
	}

	// Close refuses an append without reopen; reopen opens it.
	if err := s.SetStatus(ctx, tenantA, c.ID, messaging.StatusClosed, staff, t0.Add(2*time.Minute)); err != nil {
		t.Fatalf("close: %v", err)
	}
	got, _ = s.Get(ctx, tenantA, c.ID)
	if got.Status != messaging.StatusClosed || got.ClosedBy != staff || got.ClosedAt == nil {
		t.Fatalf("closed = %+v", got)
	}
	if _, err := s.Append(ctx, tenantA, c.ID, msg(c, messaging.KindCustomer, cust, t0, "x"), nil, false); !errors.Is(err, messaging.ErrStoreConflict) {
		t.Fatalf("append to closed: %v", err)
	}
	seq, err = s.Append(ctx, tenantA, c.ID, msg(c, messaging.KindStaff, staff, t0.Add(3*time.Minute), "synth-body-3"), nil, true)
	if err != nil || seq != 3 {
		t.Fatalf("reopen append = %d, %v", seq, err)
	}
	got, _ = s.Get(ctx, tenantA, c.ID)
	if got.Status != messaging.StatusOpen || got.ClosedAt != nil || got.ClosedBy != "" || got.LastStaffSeq != 3 {
		t.Fatalf("reopened = %+v", got)
	}

	// List: filters and tenant scope.
	c2, m2 := newConv(tenantA, messaging.KindCustomer, cust, t0.Add(5*time.Minute))
	c2.CustomerID = cust
	if err := s.Create(ctx, c2, m2, nil); err != nil {
		t.Fatalf("Create by customer: %v", err)
	}
	cb, mb := newConv(tenantB, messaging.KindStaff, staff, t0)
	if err := s.Create(ctx, cb, mb, nil); err != nil {
		t.Fatalf("Create in tenant B: %v", err)
	}
	l, err := s.List(ctx, tenantA, messaging.Filter{})
	if err != nil || len(l) != 2 || l[0].ID != c2.ID {
		t.Fatalf("List = %d, %v (newest first?)", len(l), err)
	}
	if err := s.SetStatus(ctx, tenantA, c2.ID, messaging.StatusClosed, staff, t0); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.List(ctx, tenantA, messaging.Filter{Status: messaging.StatusOpen}); len(l) != 1 || l[0].ID != c.ID {
		t.Fatalf("List open = %d", len(l))
	}
	if l, _ := s.List(ctx, tenantA, messaging.Filter{CustomerID: uuid(t)}); len(l) != 0 {
		t.Fatalf("List other customer = %d", len(l))
	}

	// Read marks move forward only.
	if err := s.MarkRead(ctx, tenantA, c.ID, messaging.KindStaff, staff, 2, t0); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	if err := s.MarkRead(ctx, tenantA, c.ID, messaging.KindStaff, staff, 1, t0); err != nil {
		t.Fatalf("MarkRead back: %v", err)
	}
	r, err := s.Reads(ctx, tenantA, messaging.KindStaff, staff, []string{c.ID, c2.ID})
	if err != nil || r[c.ID] != 2 || r[c2.ID] != 0 {
		t.Fatalf("Reads = %v, %v", r, err)
	}
	if r, _ := s.Reads(ctx, tenantB, messaging.KindStaff, staff, []string{c.ID}); r[c.ID] != 0 {
		t.Fatal("Reads crosses tenants")
	}

	// Attachments: pending to ready once.
	a, err := s.Attachment(ctx, tenantA, att.ID)
	if err != nil || a.Status != messaging.AttachmentPending || a.UploadID != "" || !bytes.Equal(a.NameEnc, att.NameEnc) {
		t.Fatalf("Attachment = %+v, %v", a, err)
	}
	if _, err := s.Attachment(ctx, tenantB, att.ID); !errors.Is(err, messaging.ErrStoreNotFound) {
		t.Fatalf("Attachment from another tenant: %v", err)
	}
	up := uuid(t)
	if err := s.AttachUpload(ctx, tenantA, att.ID, up); err != nil {
		t.Fatalf("AttachUpload: %v", err)
	}
	if err := s.AttachUpload(ctx, tenantA, att.ID, uuid(t)); !errors.Is(err, messaging.ErrStoreConflict) {
		t.Fatalf("AttachUpload twice: %v", err)
	}
	if a, _ := s.Attachment(ctx, tenantA, att.ID); a.Status != messaging.AttachmentReady || a.UploadID != up {
		t.Fatalf("ready = %+v", a)
	}

	// Alerts: due after the staff message, once.
	due, err := s.DueAlerts(ctx, tenantA, t0.Add(10*time.Minute))
	if err != nil || len(due) != 1 || due[0].ID != c.ID {
		t.Fatalf("DueAlerts = %d, %v", len(due), err)
	}
	if due, _ := s.DueAlerts(ctx, tenantA, t0.Add(time.Minute)); len(due) != 0 {
		t.Fatal("due before the quiet period ended")
	}
	if err := s.SetAlerted(ctx, tenantA, c.ID, 3); err != nil {
		t.Fatalf("SetAlerted: %v", err)
	}
	if err := s.SetAlerted(ctx, tenantA, c.ID, 1); err != nil {
		t.Fatalf("SetAlerted back: %v", err)
	}
	if got, _ := s.Get(ctx, tenantA, c.ID); got.LastAlertSeq != 3 {
		t.Fatalf("alert mark = %d", got.LastAlertSeq)
	}
	if due, _ := s.DueAlerts(ctx, tenantA, t0.Add(time.Hour)); len(due) != 0 {
		t.Fatal("still due after SetAlerted")
	}
}
