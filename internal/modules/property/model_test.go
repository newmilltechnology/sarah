package property

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/payments"
	"newmill-platform/internal/phiguard"
)

const (
	synthTenant   = "7e7e7e7e-0000-4000-8000-000000000001"
	synthProperty = "7e7e7e7e-0000-4000-8000-0000000000a1"
	synthUnit     = "7e7e7e7e-0000-4000-8000-0000000000b1"
	synthRes1     = "7e7e7e7e-0000-4000-8000-0000000000c1"
	synthRes2     = "7e7e7e7e-0000-4000-8000-0000000000c2"
	synthLease    = "7e7e7e7e-0000-4000-8000-0000000000d1"
	synthID       = "7e7e7e7e-0000-4000-8000-0000000000e1"
)

var synthNow = time.Date(2026, 11, 20, 16, 0, 0, 0, time.UTC)

func date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func field(t *testing.T, err error) string {
	t.Helper()
	f, ok := IsFieldError(err)
	if !ok {
		t.Fatalf("err %v is not a field error", err)
	}
	return f
}

func goodProperty() Property {
	return Property{ID: synthProperty, TenantID: synthTenant, Name: "SYNTH Mill Court", Street: "1 Example Way",
		City: "Testville", Region: "ZZ", PostalCode: "00000", Kind: Residential, Synthetic: true, CreatedAt: synthNow}
}

func goodUnit() Unit {
	return Unit{ID: synthUnit, TenantID: synthTenant, PropertyID: synthProperty, Label: "2B", Bedrooms: 2,
		Bathrooms: 1, HalfBaths: 1, SquareFeet: 900, MarketRent: payments.Dollars(150000), Status: Vacant,
		Synthetic: true, CreatedAt: synthNow}
}

func goodResident() Resident {
	return Resident{ID: synthRes1, TenantID: synthTenant, FirstName: "SYNTH Ada", LastName: "Example",
		Email: "synth-ada@example.com", Phone: "+12025550101", EmailOK: true, SMSOK: true, Synthetic: true, CreatedAt: synthNow}
}

func goodLease() Lease {
	return Lease{ID: synthLease, TenantID: synthTenant, UnitID: synthUnit, ResidentIDs: []string{synthRes1, synthRes2},
		Start: date(2026, 9, 15), Rent: payments.Dollars(150000), Deposit: payments.Dollars(150000), DueDay: 1,
		Status: Active, Synthetic: true, CreatedAt: synthNow}
}

func TestPropertyValidate(t *testing.T) {
	if err := goodProperty().Validate(); err != nil {
		t.Fatal(err)
	}
	for want, mut := range map[string]func(*Property){
		"id":          func(p *Property) { p.ID = "SYNTH" },
		"name":        func(p *Property) { p.Name = "" },
		"street":      func(p *Property) { p.Street = "a\tb" },
		"city":        func(p *Property) { p.City = " x" },
		"region":      func(p *Property) { p.Region = strings.Repeat("r", 51) },
		"postal_code": func(p *Property) { p.PostalCode = strings.Repeat("9", 21) },
		"kind":        func(p *Property) { p.Kind = "castle" },
		"synthetic":   func(p *Property) { p.Synthetic = false },
		"created_at":  func(p *Property) { p.CreatedAt = time.Time{} },
	} {
		p := goodProperty()
		mut(&p)
		if got := field(t, p.Validate()); got != want {
			t.Errorf("want %s, got %s", want, got)
		}
	}
}

func TestUnitValidate(t *testing.T) {
	if err := goodUnit().Validate(); err != nil {
		t.Fatal(err)
	}
	for want, mut := range map[string]func(*Unit){
		"property_id": func(u *Unit) { u.PropertyID = "" },
		"label":       func(u *Unit) { u.Label = "" },
		"bedrooms":    func(u *Unit) { u.Bedrooms = 21 },
		"bathrooms":   func(u *Unit) { u.Bathrooms = -1 },
		"half_baths":  func(u *Unit) { u.HalfBaths = 11 },
		"square_feet": func(u *Unit) { u.SquareFeet = -1 },
		"market_rent": func(u *Unit) { u.MarketRent = payments.Money{Cents: 1, Currency: "EUR"} },
		"status":      func(u *Unit) { u.Status = "lost" },
		"synthetic":   func(u *Unit) { u.Synthetic = false },
	} {
		u := goodUnit()
		mut(&u)
		if got := field(t, u.Validate()); got != want {
			t.Errorf("want %s, got %s", want, got)
		}
	}
}

func TestResidentValidate(t *testing.T) {
	if err := goodResident().Validate(); err != nil {
		t.Fatal(err)
	}
	for want, mut := range map[string]func(*Resident){
		"first_name": func(r *Resident) { r.FirstName = "" },
		"last_name":  func(r *Resident) { r.LastName = strings.Repeat("x", 81) },
		"email":      func(r *Resident) { r.Email = "two@@example.com" },
		"phone":      func(r *Resident) { r.Phone = "555-0101" },
		"email_ok":   func(r *Resident) { r.Email = "" },
		"sms_ok":     func(r *Resident) { r.Phone = "" },
		"synthetic":  func(r *Resident) { r.Synthetic = false },
	} {
		r := goodResident()
		mut(&r)
		if got := field(t, r.Validate()); got != want {
			t.Errorf("want %s, got %s", want, got)
		}
	}
	// FieldError never repeats the value.
	r := goodResident()
	r.Email = "SYNTH-secret@@example.com"
	if strings.Contains(r.Validate().Error(), "SYNTH") {
		t.Error("error repeats the value")
	}
}

func TestLeaseValidateAndTransitions(t *testing.T) {
	if err := goodLease().Validate(); err != nil {
		t.Fatal(err)
	}
	end := date(2027, 9, 14)
	before := date(2026, 9, 1)
	notDate := synthNow
	for want, mut := range map[string]func(*Lease){
		"unit_id":      func(l *Lease) { l.UnitID = "x" },
		"resident_ids": func(l *Lease) { l.ResidentIDs = []string{synthRes1, synthRes1} },
		"start":        func(l *Lease) { l.Start = notDate },
		"end":          func(l *Lease) { l.End = &before },
		"rent":         func(l *Lease) { l.Rent = payments.Dollars(0) },
		"deposit":      func(l *Lease) { l.Deposit = payments.Dollars(-1) },
		"due_day":      func(l *Lease) { l.DueDay = 29 },
		"ended_on":     func(l *Lease) { l.Status = Ended },
		"synthetic":    func(l *Lease) { l.Synthetic = false },
	} {
		l := goodLease()
		mut(&l)
		if got := field(t, l.Validate()); got != want {
			t.Errorf("want %s, got %s", want, got)
		}
	}
	l := goodLease()
	l.End = &end
	if err := l.Validate(); err != nil {
		t.Errorf("fixed term: %v", err)
	}
	if l.ResidentIDs = nil; field(t, l.Validate()) != "resident_ids" {
		t.Error("no residents accepted")
	}
	for _, ok := range [][2]LeaseStatus{{Draft, Active}, {Draft, Ended}, {Active, Ended}} {
		if LeaseTransition(ok[0], ok[1]) != nil {
			t.Errorf("%v refused", ok)
		}
	}
	for _, bad := range [][2]LeaseStatus{{Ended, Active}, {Active, Draft}, {Ended, Ended}, {"x", Active}} {
		if !errors.Is(LeaseTransition(bad[0], bad[1]), ErrInvalidLeaseTransition) {
			t.Errorf("%v allowed", bad)
		}
	}
}

func TestPeriodsAndRent(t *testing.T) {
	for _, p := range []string{"2026-12", "2000-01", "2199-12"} {
		if !ValidPeriod(p) {
			t.Errorf("%s refused", p)
		}
	}
	for _, p := range []string{"", "2026-13", "2026-00", "1999-12", "2026-1", "26-12-", "2026/12", "+026-12"} {
		if ValidPeriod(p) {
			t.Errorf("%s accepted", p)
		}
	}
	if got := PeriodOf(date(2026, 2, 28)); got != "2026-02" {
		t.Errorf("PeriodOf = %s", got)
	}
	due, err := DueOn("2026-12", 5)
	if err != nil || !due.Equal(date(2026, 12, 5)) {
		t.Errorf("DueOn = %v %v", due, err)
	}
	if _, err := DueOn("2026-12", 29); err == nil {
		t.Error("due day 29 accepted")
	}
	l := goodLease() // starts 2026-09-15
	end := date(2027, 1, 31)
	l.End = &end
	for p, want := range map[string]bool{"2026-08": false, "2026-09": true, "2026-12": true, "2027-01": true, "2027-02": false} {
		if l.Covers(p) != want {
			t.Errorf("Covers(%s) = %v", p, !want)
		}
	}
	c, ok := RentFor(l, "2026-12", synthNow)
	if !ok || c.Kind != RentCharge || c.Amount != l.Rent || !c.DueOn.Equal(date(2026, 12, 1)) || c.Period != "2026-12" || c.LeaseID != synthLease {
		t.Errorf("RentFor = %+v %v", c, ok)
	}
	c.ID = synthID
	if err := c.Validate(); err != nil {
		t.Errorf("rent charge invalid: %v", err)
	}
	if _, ok := RentFor(l, "2027-02", synthNow); ok {
		t.Error("rent after the end")
	}
	l.Status = Draft
	if _, ok := RentFor(l, "2026-12", synthNow); ok {
		t.Error("rent on a draft")
	}
}

func TestLateFee(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled, cfg.LateFee, cfg.GraceDays = true, payments.Dollars(5000), 5
	l := goodLease()
	owed := payments.Dollars(150000)
	if _, ok := LateFeeFor(cfg, l, "2026-12", owed, date(2026, 12, 6), synthNow); ok {
		t.Error("late fee on the last grace day")
	}
	c, ok := LateFeeFor(cfg, l, "2026-12", owed, date(2026, 12, 7), synthNow)
	if !ok || c.Kind != LateFee || c.Amount != payments.Dollars(5000) || c.Period != "2026-12" {
		t.Errorf("LateFeeFor = %+v %v", c, ok)
	}
	if _, ok := LateFeeFor(cfg, l, "2026-12", payments.Dollars(0), date(2026, 12, 20), synthNow); ok {
		t.Error("late fee with nothing owed")
	}
	cfg.LateFee = payments.Dollars(0)
	if _, ok := LateFeeFor(cfg, l, "2026-12", owed, date(2026, 12, 20), synthNow); ok {
		t.Error("late fee of zero")
	}
}

func TestChargePaymentBalance(t *testing.T) {
	rent := Charge{ID: synthID, TenantID: synthTenant, LeaseID: synthLease, Kind: RentCharge, Period: "2026-12",
		Amount: payments.Dollars(150000), DueOn: date(2026, 12, 1), Synthetic: true, CreatedAt: synthNow}
	if err := rent.Validate(); err != nil {
		t.Fatal(err)
	}
	for want, mut := range map[string]func(*Charge){
		"period":    func(c *Charge) { c.Period = "" },
		"amount":    func(c *Charge) { c.Amount = payments.Dollars(-5) },
		"due_on":    func(c *Charge) { c.DueOn = synthNow },
		"voided_at": func(c *Charge) { c.Voided = true },
		"kind":      func(c *Charge) { c.Kind = "bribe" },
		"lease_id":  func(c *Charge) { c.LeaseID = "" },
	} {
		c := rent
		mut(&c)
		if got := field(t, c.Validate()); got != want {
			t.Errorf("want %s, got %s", want, got)
		}
	}
	fee := rent
	fee.Kind, fee.Period = OtherFee, "2026-12"
	if field(t, fee.Validate()) != "period" {
		t.Error("period on a fee accepted")
	}
	credit := rent
	credit.ID, credit.Kind, credit.Period, credit.Amount = "7e7e7e7e-0000-4000-8000-0000000000e2", Adjustment, "", payments.Dollars(-2500)
	if err := credit.Validate(); err != nil {
		t.Errorf("credit: %v", err)
	}
	pay := Payment{ID: "7e7e7e7e-0000-4000-8000-0000000000f1", TenantID: synthTenant, LeaseID: synthLease, ResidentID: synthRes1,
		Amount: payments.Dollars(100000), Method: payments.Cash, Status: payments.Succeeded, IdempotencyKey: "k1",
		Refunded: payments.Dollars(0), Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
	if err := pay.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := pay
	bad.ProcessorRef = "SYNTH-ref"
	if field(t, bad.Validate()) != "processor_ref" {
		t.Error("payments rule not applied")
	}
	bal, err := Balance([]Charge{rent, credit}, []Payment{pay})
	if err != nil || bal != payments.Dollars(150000-2500-100000) {
		t.Errorf("Balance = %v %v", bal, err)
	}
	other := pay
	other.LeaseID = synthUnit
	if _, err := Balance([]Charge{rent}, []Payment{other}); err == nil {
		t.Error("two leases added together")
	}
}

func TestRequestValidateAndTransitions(t *testing.T) {
	r := Request{ID: synthID, TenantID: synthTenant, UnitID: synthUnit, ResidentID: synthRes1, Category: Plumbing,
		Priority: Urgent, Summary: "SYNTH leak under the sink", Details: "Line one\nline two", Status: Open,
		Synthetic: true, CreatedAt: synthNow, UpdatedAt: synthNow}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	at := synthNow
	for want, mut := range map[string]func(*Request){
		"category":      func(r *Request) { r.Category = "x" },
		"priority":      func(r *Request) { r.Priority = "x" },
		"summary":       func(r *Request) { r.Summary = "" },
		"details":       func(r *Request) { r.Details = "a\x00" },
		"scheduled_for": func(r *Request) { r.Status = Scheduled },
		"closed_at":     func(r *Request) { r.ClosedAt = &at },
	} {
		c := r
		mut(&c)
		if got := field(t, c.Validate()); got != want {
			t.Errorf("want %s, got %s", want, got)
		}
	}
	if RequestTransition(Open, Done) != nil || RequestTransition(InProgress, Scheduled) != nil {
		t.Error("allowed move refused")
	}
	for _, bad := range [][2]RequestStatus{{Done, Open}, {Cancelled, Open}, {InProgress, Cancelled}, {Open, Open}} {
		if RequestTransition(bad[0], bad[1]) == nil {
			t.Errorf("%v allowed", bad)
		}
	}
}

func TestDocumentValidate(t *testing.T) {
	d := Document{ID: synthID, TenantID: synthTenant, OwnerType: OwnerLease, OwnerID: synthLease, Title: "SYNTH lease",
		Kind: LeaseDoc, ContentType: "application/pdf", Size: 10,
		SHA256: strings.Repeat("ab", 32), Synthetic: true, CreatedAt: synthNow}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	for want, mut := range map[string]func(*Document){
		"owner_type":   func(d *Document) { d.OwnerType = "x" },
		"content_type": func(d *Document) { d.ContentType = "application/x-msdownload" },
		"size":         func(d *Document) { d.Size = MaxDocumentBytes + 1 },
		"sha256":       func(d *Document) { d.SHA256 = strings.Repeat("AB", 32) },
		"upload_id":    func(d *Document) { d.UploadID = synthID },
	} {
		c := d
		mut(&c)
		if got := field(t, c.Validate()); got != want {
			t.Errorf("want %s, got %s", want, got)
		}
	}
	// A document sent over the upload path may be larger, of the upload
	// types only, and is pending until its upload is attached.
	u := d
	u.ByUpload, u.Size = true, MaxDocumentBytes+1
	if err := u.Validate(); err != nil || !u.Pending() {
		t.Errorf("pending upload: %v %v", err, u.Pending())
	}
	u.UploadID = synthID
	if err := u.Validate(); err != nil || u.Pending() {
		t.Errorf("attached upload: %v", err)
	}
	for want, mut := range map[string]func(*Document){
		"size":         func(d *Document) { d.Size = MaxUploadedDocumentBytes + 1 },
		"content_type": func(d *Document) { d.ContentType = "text/plain" },
		"upload_id":    func(d *Document) { d.UploadID = "x" },
	} {
		c := u
		mut(&c)
		if got := field(t, c.Validate()); got != want {
			t.Errorf("upload: want %s, got %s", want, got)
		}
	}
}

// snake turns a Go field name into its registered snake_case form.
func snake(s string) string {
	for _, r := range [][2]string{{"SHA256", "Sha256"}, {"SMSOK", "SmsOk"}, {"OK", "Ok"}, {"IDs", "Ids"}, {"ID", "Id"}} {
		s = strings.ReplaceAll(s, r[0], r[1])
	}
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func TestFieldTablesMatchStructs(t *testing.T) {
	for _, tc := range []struct {
		typ    reflect.Type
		fields []string
	}{
		{reflect.TypeOf(Property{}), propertyFields},
		{reflect.TypeOf(Unit{}), unitFields},
		{reflect.TypeOf(Resident{}), residentFields},
		{reflect.TypeOf(Lease{}), leaseFields},
		{reflect.TypeOf(Charge{}), chargeFields},
		{reflect.TypeOf(Payment{}), paymentFields},
		{reflect.TypeOf(Request{}), requestFields},
		{reflect.TypeOf(Document{}), documentFields},
		{reflect.TypeOf(Vendor{}), vendorFields},
		{reflect.TypeOf(Media{}), mediaFields},
		{reflect.TypeOf(DepositItem{}), depositFields},
		{reflect.TypeOf(DepositSettlement{}), settleFields},
		{reflect.TypeOf(Config{}), settingsFields},
	} {
		if tc.typ.NumField() != len(tc.fields) {
			t.Errorf("%s has %d fields, table has %d", tc.typ, tc.typ.NumField(), len(tc.fields))
			continue
		}
		for i := 0; i < tc.typ.NumField(); i++ {
			if got := snake(tc.typ.Field(i).Name); got != tc.fields[i] {
				t.Errorf("%s field %d: %s, table %s", tc.typ, i, got, tc.fields[i])
			}
		}
	}
}

// No type of this module may hold card data.
func TestNoCardFields(t *testing.T) {
	for _, n := range FieldNames() {
		for _, bad := range []string{"card_number", "pan", "cvv", "cvc", "expiry", "security_code"} {
			if strings.HasSuffix(n, "."+bad) {
				t.Errorf("field %s looks like card data", n)
			}
		}
	}
}

func TestRegisterFieldsAndManifest(t *testing.T) {
	RegisterFields()
	RegisterFields()
	for _, n := range FieldNames() {
		c, ok := phiguard.ClassOf(n)
		want := phiguard.P1
		for _, p0 := range []string{propertyPrefix, unitPrefix, settingsPrefix, vendorPrefix} {
			if strings.HasPrefix(n, p0) {
				want = phiguard.P0
			}
		}
		if !ok || c != want {
			t.Errorf("%s: class %v %v, want %v", n, c, ok, want)
		}
	}
	m := Manifest()
	if m.Name != "property" || m.Version == "" || m.Owner != "New Mill Technology" || len(m.Fields) != len(FieldNames()) {
		t.Errorf("manifest %+v", m)
	}
	m.Events[0] = "SYNTH"
	if Manifest().Events[0] != EventLeaseActivated {
		t.Error("Manifest returned a shared slice")
	}
}
