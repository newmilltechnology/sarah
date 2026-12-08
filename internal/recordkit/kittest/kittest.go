// Package kittest helps record modules test their specs: a service over a
// memory store, one synthetic business with one actor per role, a clock
// the test moves, and references that exist when the test says so. For
// tests only; it holds no data but what a test makes.
package kittest

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
	"newmill-platform/internal/recordkit"
)

// Kit is one test's service and its business.
type Kit struct {
	T     *testing.T
	Svc   *recordkit.Service
	Store *recordkit.MemoryStore
	Now   time.Time
	// Refs are the references that exist, by "<type>:<id>".
	Refs   map[string]bool
	tenant string
	actors map[authz.Role]authz.Actor
}

// New returns a Kit for spec, its clock at 2026-12-07 18:00 UTC.
func New(t *testing.T, spec recordkit.Spec) *Kit {
	t.Helper()
	k := &Kit{T: t, Store: recordkit.NewMemoryStore(), Now: time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC), Refs: map[string]bool{},
		actors: map[authz.Role]authz.Actor{}}
	k.tenant = k.ID()
	svc, err := recordkit.New(recordkit.Deps{Spec: spec, Store: k.Store, Writer: audit.NewWriter(audit.NewMemoryStore()),
		FieldKey: bytes.Repeat([]byte{5}, 32), Now: func() time.Time { return k.Now },
		RefOK: func(_ context.Context, _ authz.Actor, typ, id string) error {
			if k.Refs[typ+":"+id] {
				return nil
			}
			return errors.New("kittest: no such record")
		}})
	if err != nil {
		t.Fatalf("service: %v", err)
	}
	k.Svc = svc
	return k
}

// ID is a new uuid.
func (k *Kit) ID() string {
	k.T.Helper()
	id, err := ids.NewUUID()
	if err != nil {
		k.T.Fatal(err)
	}
	return id
}

// As is the business's actor in role r, the same one each time.
func (k *Kit) As(r authz.Role) authz.Actor {
	if a, ok := k.actors[r]; ok {
		return a
	}
	a := authz.Actor{TenantID: k.tenant, UserID: k.ID(), Role: r, MFAVerified: true}
	k.actors[r] = a
	return a
}

// Ref makes a reference of typ exist and returns its id.
func (k *Kit) Ref(typ string) string {
	id := k.ID()
	k.Refs[typ+":"+id] = true
	return id
}

// Tick moves the clock on a second, so records sort in the order made.
func (k *Kit) Tick() { k.Now = k.Now.Add(time.Second) }

// Create makes a record as r and fails the test on an error.
func (k *Kit) Create(r authz.Role, kind, parent string, fields map[string]string) recordkit.Record {
	k.T.Helper()
	k.Tick()
	rec, err := k.Svc.Create(context.Background(), k.As(r), kind, parent, fields)
	if err != nil {
		k.T.Fatalf("create %s %v: %v", kind, fields, err)
	}
	return rec
}

// Try makes a record as r and returns the error.
func (k *Kit) Try(r authz.Role, kind, parent string, fields map[string]string) error {
	k.Tick()
	_, err := k.Svc.Create(context.Background(), k.As(r), kind, parent, fields)
	return err
}

// Move changes a record's status as r and fails the test on an error.
func (k *Kit) Move(r authz.Role, rec recordkit.Record, status string) recordkit.Record {
	k.T.Helper()
	k.Tick()
	out, err := k.Svc.Move(context.Background(), k.As(r), rec.ID, rec.Version, status)
	if err != nil {
		k.T.Fatalf("move %s to %s: %v", rec.Kind, status, err)
	}
	return out
}

// Report builds a view as r and fails the test on an error.
func (k *Kit) Report(r authz.Role, key string) recordkit.Table {
	k.T.Helper()
	t, err := k.Svc.Report(context.Background(), k.As(r), key)
	if err != nil {
		k.T.Fatalf("report %s: %v", key, err)
	}
	return t
}

// Is reports whether err is want.
func Is(err, want error) bool { return errors.Is(err, want) }
