package invoicing

import (
	"errors"
	"strings"
	"testing"
	"time"

	"newmill-platform/internal/modules/payments"
)

const (
	synthCustomer = "5c5c5c5c-0000-4000-8000-0000000000d1"
	synthAccount  = "5c5c5c5c-0000-4000-8000-0000000000d2"
)

func TestLineAmountRounds(t *testing.T) {
	for _, c := range []struct {
		q     int64
		price int64
		want  int64
	}{
		{1000, 16000, 16000},
		{1500, 16000, 24000},
		{1, 1, 0},        // 0.001 × 1¢ = 0.001¢
		{500, 1, 1},      // 0.5¢ rounds up
		{499, 1, 0},      // 0.499¢ rounds down
		{333, 100, 33},   // 33.3¢
		{2500, 333, 833}, // 832.5¢ rounds up
		{MaxQuantityMilli, MaxUnitPriceCents, MaxQuantityMilli / 1000 * MaxUnitPriceCents},
		{1000, 0, 0},
	} {
		got, err := LineAmount(c.q, payments.Dollars(c.price))
		if err != nil || got != payments.Dollars(c.want) {
			t.Errorf("LineAmount(%d, %d) = %v, %v; want %d", c.q, c.price, got, err, c.want)
		}
	}
	for _, c := range []struct {
		q     int64
		price payments.Money
	}{
		{0, payments.Dollars(1)}, {-1000, payments.Dollars(1)}, {MaxQuantityMilli + 1, payments.Dollars(1)},
		{1000, payments.Dollars(-1)}, {1000, payments.Dollars(MaxUnitPriceCents + 1)}, {1000, payments.Money{Cents: 1, Currency: "EUR"}},
	} {
		if _, err := LineAmount(c.q, c.price); !errors.Is(err, ErrInvalid) {
			t.Errorf("LineAmount(%d, %v) err = %v, want ErrInvalid", c.q, c.price, err)
		}
	}
}

func goodDraft() Draft {
	return Draft{CustomerRef: synthCustomer, Title: " SYNTH work ", Lines: []Line{
		{Description: " SYNTH consult ", QuantityMilli: 1000, UnitPrice: payments.Dollars(16000)},
		{Description: "SYNTH follow-up", QuantityMilli: 500, UnitPrice: payments.Dollars(8001)},
	}}
}

func TestDraftCheckCleansAndTotals(t *testing.T) {
	d, total, err := goodDraft().Check()
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "SYNTH work" || d.Lines[0].Description != "SYNTH consult" {
		t.Fatalf("text not trimmed: %q %q", d.Title, d.Lines[0].Description)
	}
	if d.Lines[0].Amount != payments.Dollars(16000) || d.Lines[1].Amount != payments.Dollars(4001) {
		t.Fatalf("amounts = %v %v", d.Lines[0].Amount, d.Lines[1].Amount)
	}
	if total != payments.Dollars(20001) {
		t.Fatalf("total = %v", total)
	}
	// A caller's Amount is ignored.
	in := goodDraft()
	in.Lines[0].Amount = payments.Dollars(1)
	if d, _, _ := in.Check(); d.Lines[0].Amount != payments.Dollars(16000) {
		t.Fatal("caller amount kept")
	}
	// Account alone is enough; no lines is a valid draft.
	if _, total, err := (Draft{AccountRef: synthAccount}).Check(); err != nil || total != payments.Dollars(0) {
		t.Fatalf("account-only draft: %v %v", total, err)
	}
}

func TestDraftCheckRefuses(t *testing.T) {
	long := strings.Repeat("x", MaxDescription+1)
	cases := map[string]func(d *Draft){
		"customer_ref":      func(d *Draft) { d.CustomerRef = "" },
		"customer_ref bad":  func(d *Draft) { d.CustomerRef = "SYNTH" },
		"account_ref":       func(d *Draft) { d.AccountRef = "nope" },
		"booking_ref":       func(d *Draft) { d.BookingRef = "nope" },
		"title":             func(d *Draft) { d.Title = strings.Repeat("t", MaxTitle+1) },
		"notes":             func(d *Draft) { d.Notes = strings.Repeat("n", MaxNotes+1) },
		"date":              func(d *Draft) { d.Date = time.Date(2026, 11, 23, 5, 0, 0, 0, time.UTC) },
		"source half":       func(d *Draft) { d.SourceType = "estimates.gfe" },
		"source bad":        func(d *Draft) { d.SourceType, d.SourceRef = "Estimates GFE", "x" },
		"lines count":       func(d *Draft) { d.Lines = make([]Line, MaxLines+1) },
		"description empty": func(d *Draft) { d.Lines[0].Description = "  " },
		"description long":  func(d *Draft) { d.Lines[0].Description = long },
		"description nul":   func(d *Draft) { d.Lines[0].Description = "a\x00b" },
		"quantity":          func(d *Draft) { d.Lines[0].QuantityMilli = 0 },
		"price":             func(d *Draft) { d.Lines[0].UnitPrice = payments.Dollars(-5) },
	}
	for name, mod := range cases {
		d := goodDraft()
		mod(&d)
		_, _, err := d.Check()
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "SYNTH") {
			t.Errorf("%s: error repeats a value: %v", name, err)
		}
	}
	d := goodDraft()
	d.SourceType, d.SourceRef = "estimates.gfe", "5c5c5c5c-0000-4000-8000-0000000000e1"
	if _, _, err := d.Check(); err != nil {
		t.Fatalf("good source refused: %v", err)
	}
}

func TestQuoteState(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC) }
	q := Quote{Header: Header{Status: QuoteSent}, ExpiresOn: day(20)}
	if q.State(day(20)) != QuoteSent || q.State(day(21)) != QuoteExpired {
		t.Fatal("expiry is the last open day")
	}
	q.Status = QuoteAccepted
	if q.State(day(30)) != QuoteAccepted {
		t.Fatal("an accepted quote never expires")
	}
}

func TestNumbersAndPrefixes(t *testing.T) {
	if FormatNumber("INV-", 7) != "INV-000007" || FormatNumber("", 1234567) != "1234567" {
		t.Fatal("format")
	}
	for p, ok := range map[string]bool{"INV-": true, "": true, "Q": true, "ABCDEFGHIJKL": true, "ABCDEFGHIJKLM": false, "IN V": false, "INV/": false} {
		if ValidPrefix(p) != ok {
			t.Errorf("ValidPrefix(%q) = %v", p, !ok)
		}
	}
	if r, err := CheckVoidReason("  SYNTH duplicate "); err != nil || r != "SYNTH duplicate" {
		t.Fatal("void reason")
	}
	if _, err := CheckVoidReason(" "); err == nil {
		t.Fatal("empty void reason taken")
	}
}

func TestDateOf(t *testing.T) {
	loc := time.FixedZone("SYNTH-10", -10*3600)
	at := time.Date(2026, 11, 23, 5, 0, 0, 0, time.UTC) // 22 Nov, 19:00 at -10
	if got := DateOf(at, loc); got != time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC) || !IsDate(got) {
		t.Fatalf("DateOf = %v", got)
	}
}

func TestSettingsDeclared(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Settings() {
		if d.Module() != "invoicing" || seen[d.Key] {
			t.Fatalf("bad key %q", d.Key)
		}
		seen[d.Key] = true
		if _, err := d.Check(d.Default); err != nil {
			t.Fatalf("%s default not allowed", d.Key)
		}
		if strings.HasSuffix(d.Key, ".enabled") || strings.HasSuffix(d.Key, ".on") {
			t.Fatalf("%s: modules have no on/off settings", d.Key)
		}
	}
	for _, p := range []string{"INV-", "Q-"} {
		if !ValidPrefix(p) {
			t.Fatal("default prefix invalid")
		}
	}
}
