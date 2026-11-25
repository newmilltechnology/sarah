package custsvc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/modules/customers/custperm"
)

// Synthetic uuids for the step 3 behaviour.
const (
	s3Tenant   = "3e3e3e3e-0000-4000-8000-000000000001"
	s3EmailOK  = "3e3e3e3e-0000-4000-8000-0000000000d1" // active, email reminders only
	s3BothOK   = "3e3e3e3e-0000-4000-8000-0000000000d2" // active, email and SMS reminders
	s3NoPrefs  = "3e3e3e3e-0000-4000-8000-0000000000d3" // active, no reminders at all
	s3Inactive = "3e3e3e3e-0000-4000-8000-0000000000d4"
	s3Missing  = "3e3e3e3e-0000-4000-8000-0000000000d9"
	s3Admin    = "3e3e3e3e-0000-4000-8000-0000000000a1"
)

var s3DOB = time.Date(1990, 4, 12, 0, 0, 0, 0, time.UTC)

func s3Customer(id string, status customers.Status, email, phone string, ch ...custapi.Channel) customers.Customer {
	return customers.Customer{ID: id, TenantID: s3Tenant, LegalName: "SYNTH Step " + id[len(id)-2:],
		GivenName: "SYNTH", FamilyName: "Step", DateOfBirth: s3DOB, Email: email, Phone: phone,
		AddressLine1: "1 SYNTH Way", City: "SYNTH City", Region: "HI", PostalCode: "00000",
		ContactPrefs:     customers.ContactPrefs{Channels: ch, AllowVoicemail: true},
		EmergencyContact: customers.EmergencyContact{Name: "SYNTH Contact", Phone: "+1-555-555-0199"},
		Status:           status, Synthetic: true}
}

func s3Service(t *testing.T) (*Service, *MemoryStore, *audit.MemoryStore) {
	t.Helper()
	store := NewMemoryStore()
	for _, c := range []customers.Customer{
		s3Customer(s3EmailOK, customers.StatusActive, "synth.one@example.invalid", "+1-555-555-0101", custapi.ChannelEmail),
		s3Customer(s3BothOK, customers.StatusActive, "Synth.Two@Example.Invalid", "+1-555-555-0102", custapi.ChannelEmail, custapi.ChannelSMS),
		s3Customer(s3NoPrefs, customers.StatusActive, "synth.three@example.invalid", "+1-555-555-0103"),
		s3Customer(s3Inactive, customers.StatusInactive, "synth.four@example.invalid", "+1-555-555-0104", custapi.ChannelEmail, custapi.ChannelSMS),
	} {
		if err := store.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	log := audit.NewMemoryStore()
	svc, err := New(store, fakePolicies{}, audit.NewWriter(log))
	if err != nil {
		t.Fatal(err)
	}
	return svc, store, log
}

var s3Job = authz.SystemJob{Name: "SYNTH-job"}

func TestNoticeAddress(t *testing.T) {
	ctx := context.Background()
	svc, _, log := s3Service(t)
	// Not registered: refused even for a customer with every consent.
	if _, err := svc.NoticeAddress(ctx, s3Job, s3Tenant, s3BothOK, custapi.ChannelEmail, "lease_notice"); !errors.Is(err, custapi.ErrNotFound) {
		t.Fatalf("unregistered purpose = %v", err)
	}
	if err := svc.Registry().AddNoticePurpose("lease_notice"); err != nil {
		t.Fatal(err)
	}
	// Email is served whatever the reminder consent.
	if a, err := svc.NoticeAddress(ctx, s3Job, s3Tenant, s3NoPrefs, custapi.ChannelEmail, "lease_notice"); err != nil || a != "synth.three@example.invalid" {
		t.Fatalf("email without consent = %q, %v", a, err)
	}
	// SMS needs the consent.
	if _, err := svc.NoticeAddress(ctx, s3Job, s3Tenant, s3EmailOK, custapi.ChannelSMS, "lease_notice"); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("SMS without consent = %v, want ErrNotFound", err)
	}
	if a, err := svc.NoticeAddress(ctx, s3Job, s3Tenant, s3BothOK, custapi.ChannelSMS, "lease_notice"); err != nil || a != "+1-555-555-0102" {
		t.Errorf("SMS with consent = %q, %v", a, err)
	}
	// Active customers only.
	if _, err := svc.NoticeAddress(ctx, s3Job, s3Tenant, s3Inactive, custapi.ChannelEmail, "lease_notice"); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("inactive = %v", err)
	}
	events, _ := log.All(ctx, s3Tenant)
	if len(events) != 5 {
		t.Fatalf("events = %d, want 5", len(events))
	}
	for _, e := range events[1:] {
		if e.Action != "customers.notice_address" || e.ObjectType != "lease_notice" || e.Source != "system:SYNTH-job" {
			t.Errorf("event = %+v", e)
		}
		if strings.Contains(e.ObjectID, "@") {
			t.Fatal("an address reached the audit chain")
		}
	}
}

func TestVerifyBirthDate(t *testing.T) {
	ctx := context.Background()
	svc, store, log := s3Service(t)
	// The date matches by calendar day, whatever the time of day.
	if ok, err := svc.VerifyBirthDate(ctx, s3Job, s3Tenant, s3EmailOK, s3DOB.Add(15*time.Hour)); err != nil || !ok {
		t.Fatalf("right date = %v, %v", ok, err)
	}
	if ok, err := svc.VerifyBirthDate(ctx, s3Job, s3Tenant, s3EmailOK, s3DOB.AddDate(0, 0, 1)); err != nil || ok {
		t.Errorf("wrong date = %v, %v", ok, err)
	}
	if ok, err := svc.VerifyBirthDate(ctx, s3Job, s3Tenant, s3EmailOK, time.Time{}); err != nil || ok {
		t.Errorf("no date given = %v, %v", ok, err)
	}
	if _, err := svc.VerifyBirthDate(ctx, s3Job, s3Tenant, s3Missing, s3DOB); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("unknown customer = %v", err)
	}
	noDOB := s3Customer(s3Missing, customers.StatusActive, "", "")
	noDOB.DateOfBirth = time.Time{}
	_ = store.Put(noDOB)
	if _, err := svc.VerifyBirthDate(ctx, s3Job, s3Tenant, s3Missing, s3DOB); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("no date on file = %v", err)
	}
	if _, err := svc.VerifyBirthDate(ctx, authz.SystemJob{}, s3Tenant, s3EmailOK, s3DOB); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("no job = %v", err)
	}
	events, _ := log.All(ctx, s3Tenant)
	if len(events) != 5 {
		t.Fatalf("events = %d, want one per call with a job", len(events))
	}
	for _, e := range events {
		if e.Action != "customers.verify_birth_date" || strings.Contains(e.ObjectID, "1990") {
			t.Errorf("event = %+v", e)
		}
	}
}

func TestDirectory(t *testing.T) {
	ctx := context.Background()
	svc, _, log := s3Service(t)
	var dir custapi.Directory = svc
	if id, ok, err := dir.Find(ctx, s3Tenant, "email", "synth.two@example.invalid"); err != nil || !ok || id != s3BothOK {
		t.Fatalf("Find email either case = %q, %v, %v", id, ok, err)
	}
	if id, ok, err := dir.Find(ctx, s3Tenant, "sms", "+1-555-555-0101"); err != nil || !ok || id != s3EmailOK {
		t.Fatalf("Find phone = %q, %v, %v", id, ok, err)
	}
	for name, c := range map[string][2]string{
		"inactive":        {"email", "synth.four@example.invalid"},
		"unknown":         {"email", "synth.none@example.invalid"},
		"unknown channel": {"fax", "synth.one@example.invalid"},
		"empty address":   {"email", " "},
	} {
		if _, ok, err := dir.Find(ctx, s3Tenant, c[0], c[1]); ok || err != nil {
			t.Errorf("Find %s = %v, %v", name, ok, err)
		}
	}
	if ok, err := dir.Active(ctx, s3Tenant, s3EmailOK); err != nil || !ok {
		t.Fatalf("Active = %v, %v", ok, err)
	}
	if ok, _ := dir.Active(ctx, s3Tenant, s3Inactive); ok {
		t.Error("inactive customer active")
	}
	// An Eligibility refuses one customer; another that errors refuses all.
	if err := svc.Registry().AddEligibility("SYNTH-lease", func(_ context.Context, _, id string) (bool, error) {
		return id != s3EmailOK, nil
	}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := dir.Active(ctx, s3Tenant, s3EmailOK); ok {
		t.Error("Eligibility false ignored")
	}
	if ok, _ := dir.Active(ctx, s3Tenant, s3BothOK); !ok {
		t.Error("Eligibility true refused")
	}
	if err := svc.Registry().AddEligibility("SYNTH-down", func(context.Context, string, string) (bool, error) {
		return true, errors.New("SYNTH down")
	}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := dir.Active(ctx, s3Tenant, s3BothOK); ok {
		t.Error("Eligibility error ignored")
	}
	events, _ := log.All(ctx, s3Tenant)
	for _, e := range events {
		if e.Source != "customers.directory" || strings.Contains(e.ObjectID, "@") {
			t.Errorf("event = %+v", e)
		}
	}
}

func TestEraseAllowed(t *testing.T) {
	ctx := context.Background()
	svc, store, log := s3Service(t)
	docs := &docEraser{}
	svc.SetDocumentEraser(docs)
	if err := svc.Registry().SetWords(custapi.Words{One: "tenant", Many: "tenants", Former: "SYNTH Former tenant", InactiveLabel: "Moved out"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Erase(ctx, s3Job, s3Tenant, s3BothOK); err != nil {
		t.Fatalf("Erase: %v", err)
	}
	c, _, _ := store.Get(ctx, s3Tenant, s3BothOK)
	if c.ErasedAt == nil || c.ArchivedAt == nil || c.Status != customers.StatusArchived || !c.Synthetic {
		t.Fatalf("erased record = %+v", c)
	}
	blank := customers.Customer{ID: c.ID, TenantID: c.TenantID, Status: c.Status, CreatedAt: c.CreatedAt,
		UpdatedAt: c.UpdatedAt, ArchivedAt: c.ArchivedAt, ErasedAt: c.ErasedAt, Synthetic: true}
	if c.LegalName != "" || c.Email != "" || c.Phone != "" || !c.DateOfBirth.IsZero() || c.EmergencyContact != (customers.EmergencyContact{}) ||
		len(c.ContactPrefs.Channels) != 0 || c.ContactPrefs.AllowVoicemail || c.AddressLine1 != "" || c.GivenName != "" {
		t.Fatalf("personal data left: %+v, want %+v", c, blank)
	}
	if len(docs.calls) != 1 || docs.calls[0] != "customer/"+s3BothOK {
		t.Errorf("documents erased = %v", docs.calls)
	}
	admin := authz.Actor{TenantID: s3Tenant, UserID: s3Admin, Role: authz.RoleAdmin, MFAVerified: true}
	sum, err := svc.GetSummary(ctx, s3Tenant, admin, s3BothOK)
	if err != nil || sum.DisplayName != "SYNTH Former tenant" || sum.LegalName != "" || !sum.DateOfBirth.IsZero() {
		t.Fatalf("summary after erase = %+v, %v", sum, err)
	}
	// Erased stays erased: no second erase, no reactivation, no lookups.
	if err := svc.Erase(ctx, s3Job, s3Tenant, s3BothOK); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("second erase = %v", err)
	}
	if err := svc.SetStatus(ctx, s3Tenant, admin, s3BothOK, customers.StatusActive); !errors.Is(err, customers.ErrInvalidTransition) {
		t.Errorf("reactivate erased = %v", err)
	}
	if ok, _ := svc.Active(ctx, s3Tenant, s3BothOK); ok {
		t.Error("erased customer active")
	}
	if ok, _ := svc.RecordExists(ctx, s3Tenant, s3BothOK); ok {
		t.Error("erased record exists for documents")
	}
	events, _ := log.All(ctx, s3Tenant)
	if events[0].Action != "customers.erase" || events[0].Outcome != "allowed" {
		t.Errorf("first event = %+v", events[0])
	}
}

func TestEraseForbidden(t *testing.T) {
	ctx := context.Background()
	svc, store, log := s3Service(t)
	if err := svc.Registry().ForbidErase("SYNTH records are kept"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Erase(ctx, s3Job, s3Tenant, s3BothOK); !errors.Is(err, custapi.ErrEraseNotAllowed) {
		t.Fatalf("Erase = %v, want ErrEraseNotAllowed", err)
	}
	if c, _, _ := store.Get(ctx, s3Tenant, s3BothOK); c.ErasedAt != nil || c.LegalName == "" {
		t.Fatal("forbidden erase changed the record")
	}
	events, _ := log.All(ctx, s3Tenant)
	if len(events) != 1 || events[0].Action != "customers.erase" || events[0].Outcome != "denied" {
		t.Fatalf("events = %+v", events)
	}
	if err := svc.Erase(ctx, authz.SystemJob{}, s3Tenant, s3BothOK); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("no job = %v", err)
	}
}

type docEraser struct{ calls []string }

func (d *docEraser) EraseOwned(_ context.Context, job authz.SystemJob, _, ownerType, ownerID string) error {
	if job.Check() != nil {
		return errors.New("SYNTH no job")
	}
	d.calls = append(d.calls, ownerType+"/"+ownerID)
	return nil
}

func TestGetDetails(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := s3Service(t)
	admin := authz.Actor{TenantID: s3Tenant, UserID: s3Admin, Role: authz.RoleAdmin, MFAVerified: true}
	d, err := svc.GetDetails(ctx, s3Tenant, admin, s3EmailOK)
	if err != nil || d.GivenName != "SYNTH" || d.FamilyName != "Step" || !d.DateOfBirth.Equal(s3DOB) ||
		d.Address.Region != "HI" || d.Address.PostalCode != "00000" || d.Address.Line1 != "1 SYNTH Way" {
		t.Fatalf("GetDetails = %+v, %v", d, err)
	}
	clin := authz.Actor{TenantID: s3Tenant, UserID: s3Admin, Role: authz.RoleClinician, MFAVerified: true}
	if _, err := svc.GetDetails(ctx, s3Tenant, clin, s3EmailOK); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("clinician with no layer = %v", err)
	}
	if _, err := svc.GetDetailsForJob(ctx, s3Job, s3Tenant, s3EmailOK); err != nil {
		t.Errorf("GetDetailsForJob = %v", err)
	}
	if _, err := svc.GetDetailsForJob(ctx, s3Job, s3Tenant, s3Missing); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("GetDetailsForJob(missing) = %v", err)
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	if r.Words() != DefaultWords || DefaultWords.One != "customer" || DefaultWords.Former != "Former customer" || DefaultWords.InactiveLabel != "Inactive" {
		t.Fatalf("default words = %+v", r.Words())
	}
	w := custapi.Words{One: "client", Many: "clients", Former: "Former client", InactiveLabel: "Discharged"}
	if err := r.SetWords(w); err != nil {
		t.Fatal(err)
	}
	if err := r.SetWords(w); !errors.Is(err, ErrWordsSet) {
		t.Errorf("SetWords twice = %v", err)
	}
	if r.Words() != w {
		t.Errorf("words = %+v", r.Words())
	}
	if err := r.SetWords(custapi.Words{One: "x"}); err == nil {
		t.Error("partial words accepted")
	}
	grant := []custperm.Grant{{Role: authz.RoleClinician, Group: custperm.GroupContact, Action: custperm.ActionRead, NeedsAssignment: true}}
	if err := r.AddPermissions(grant); err != nil {
		t.Fatal(err)
	}
	clin := authz.Actor{TenantID: s3Tenant, UserID: s3Admin, Role: authz.RoleClinician}
	if r.Allowed(clin, s3Tenant, s3EmailOK, custperm.GroupContact, custperm.ActionRead) {
		t.Error("a grant that needs assignment held with no assignment rule")
	}
	if err := r.SetAssignment(func(_, _, id string) bool { return id == s3EmailOK }); err != nil {
		t.Fatal(err)
	}
	if !r.Allowed(clin, s3Tenant, s3EmailOK, custperm.GroupContact, custperm.ActionRead) ||
		r.Allowed(clin, s3Tenant, s3BothOK, custperm.GroupContact, custperm.ActionRead) {
		t.Error("assignment rule not applied")
	}
	r.Freeze()
	for name, err := range map[string]error{
		"SetWords":         r.SetWords(w),
		"AddEligibility":   r.AddEligibility("SYNTH", func(context.Context, string, string) (bool, error) { return true, nil }),
		"ForbidErase":      r.ForbidErase("SYNTH"),
		"AddPermissions":   r.AddPermissions(grant),
		"SetAssignment":    r.SetAssignment(func(string, string, string) bool { return true }),
		"AddNoticePurpose": r.AddNoticePurpose("SYNTH"),
	} {
		if !errors.Is(err, ErrRegistryFrozen) {
			t.Errorf("%s after freeze = %v, want ErrRegistryFrozen", name, err)
		}
	}
}
