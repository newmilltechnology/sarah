package pgstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/tenancy"
)

// fakePool is a tenancy.Pool with no database behind it: Begin counts calls
// and refuses, so a test can tell whether Append checked an event before
// opening a transaction.
var _ tenancy.Pool = (*fakePool)(nil)

type fakePool struct{ began int }

var errNoDatabase = errors.New("pgstore test: no database")

func (f *fakePool) Begin(context.Context) (pgx.Tx, error) {
	f.began++
	return nil, errNoDatabase
}

// validEvent returns a synthetic event that passes every check Append makes
// before its first query. Its field values are hex-shaped junk, not real
// ids.
func validEvent() audit.Event {
	return audit.Event{
		TenantID:   "1a1b1c1d-2e2f-4333-8444-5a5b5c5d5e5f",
		Action:     "SYNTH-action.view",
		ObjectType: "SYNTH-record",
		ObjectID:   "SYNTH-object-1",
		Outcome:    "SYNTH-allow",
		Source:     "SYNTH-desktop",
		At:         time.Date(2026, 11, 1, 9, 0, 0, 123456000, time.UTC),
		PrevHash:   audit.GenesisPrevHash,
		Hash:       strings.Repeat("ab", 32),
	}
}

func TestHexHashRoundTrip(t *testing.T) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("generate hash: %v", err)
	}
	s := hex.EncodeToString(raw)
	if len(s) != 64 {
		t.Fatalf("hex of 32 bytes has length %d; want 64", len(s))
	}
	back, err := hexToHashBytes(s)
	if err != nil {
		t.Fatalf("hexToHashBytes: %v", err)
	}
	if hex.EncodeToString(back) != s {
		t.Errorf("round trip changed the hash bytes")
	}

	genesis, err := hexToHashBytes(audit.GenesisPrevHash)
	if err != nil {
		t.Fatalf("hexToHashBytes(GenesisPrevHash): %v", err)
	}
	if len(genesis) != 32 {
		t.Fatalf("genesis decoded to %d bytes; want 32", len(genesis))
	}
	for i, b := range genesis {
		if b != 0 {
			t.Fatalf("genesis byte %d is %d; want 0", i, b)
		}
	}
	again, err := hashBytesToHex(genesis)
	if err != nil {
		t.Fatalf("hashBytesToHex: %v", err)
	}
	if again != audit.GenesisPrevHash {
		t.Errorf("genesis round trip = %q; want GenesisPrevHash", again)
	}
}

func TestHexToHashBytesRefusesBadInput(t *testing.T) {
	cases := map[string]string{
		"empty":        "",
		"short":        "abc",
		"63 hex":       strings.Repeat("0", 63),
		"65 hex":       strings.Repeat("0", 65),
		"upper case":   strings.Repeat("ABCDEF0123456789", 4),
		"non-hex char": strings.Repeat("g", 64),
		"hyphens":      strings.Repeat("-", 64),
	}
	for name, s := range cases {
		if _, err := hexToHashBytes(s); err == nil {
			t.Errorf("%s: hexToHashBytes accepted it; want refusal", name)
		}
	}
}

func TestHashBytesToHexLengths(t *testing.T) {
	if s, err := hashBytesToHex(nil); err != nil || s != "" {
		t.Errorf("nil bytes gave %q, %v; want empty string, nil", s, err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("generate hash: %v", err)
	}
	s, err := hashBytesToHex(raw)
	if err != nil {
		t.Fatalf("hashBytesToHex: %v", err)
	}
	if s != hex.EncodeToString(raw) {
		t.Errorf("hashBytesToHex = %q; want %q", s, hex.EncodeToString(raw))
	}
	if s != strings.ToLower(s) {
		t.Errorf("hashBytesToHex returned upper-case hex %q", s)
	}
	if _, err := hashBytesToHex(make([]byte, 31)); err == nil {
		t.Error("31 bytes accepted; want refusal")
	}
	if _, err := hashBytesToHex(make([]byte, 33)); err == nil {
		t.Error("33 bytes accepted; want refusal")
	}
}

func TestNilIfEmptyAndTextFromNull(t *testing.T) {
	if got := nilIfEmpty(""); got != nil {
		t.Errorf(`nilIfEmpty("") = %v; want nil`, got)
	}
	if got := nilIfEmpty("SYNTH-object-1"); got != any("SYNTH-object-1") {
		t.Errorf(`nilIfEmpty("SYNTH-object-1") = %v; want the same string`, got)
	}
	if got := textFromNull(nil); got != "" {
		t.Errorf("textFromNull(nil) = %q; want empty string", got)
	}
	value := "SYNTH-desktop"
	if got := textFromNull(&value); got != value {
		t.Errorf("textFromNull(&%q) = %q; want %q", value, got, value)
	}
	empty := ""
	if got := textFromNull(&empty); got != "" {
		t.Errorf(`textFromNull(&"") = %q; want empty string`, got)
	}
}

func TestParseCanonicalUUID(t *testing.T) {
	good := "0a1b2c3d-0e4f-4567-89ab-cdef01234567"
	b, ok := parseCanonicalUUID(good)
	if !ok {
		t.Fatalf("parseCanonicalUUID refused %q", good)
	}
	if hex.EncodeToString(b[:]) != "0a1b2c3d0e4f456789abcdef01234567" {
		t.Errorf("parsed bytes = %s; want %s", hex.EncodeToString(b[:]), "0a1b2c3d0e4f456789abcdef01234567")
	}
	cases := []string{
		"",
		strings.ToUpper(good),
		strings.ReplaceAll(good, "-", ""),
		good[:35],
		good + "0",
		"0a1b2c3d-0e4f-4567-89ab-cdef0123456g",
		"{0a1b2c3d-0e4f-4567-89ab-cdef0123456}",
		"SYNTH-tenant-1",
	}
	for _, s := range cases {
		if _, ok := parseCanonicalUUID(s); ok {
			t.Errorf("parseCanonicalUUID accepted %q; want refusal", s)
		}
	}
}

func TestHasSubMicroseconds(t *testing.T) {
	if hasSubMicroseconds(time.Date(2026, 11, 1, 9, 0, 0, 123456000, time.UTC)) {
		t.Error("a whole-microsecond time reported as sub-microsecond")
	}
	if !hasSubMicroseconds(time.Date(2026, 11, 1, 9, 0, 0, 123456001, time.UTC)) {
		t.Error("a time with a nanosecond digit not reported as sub-microsecond")
	}
	zone := time.FixedZone("SYNTH-zone", 2*60*60)
	if hasSubMicroseconds(time.Date(2026, 11, 1, 11, 0, 0, 123456000, zone)) {
		t.Error("a whole-microsecond time in a fixed zone reported as sub-microsecond")
	}
	if !hasSubMicroseconds(time.Date(2026, 11, 1, 11, 0, 0, 123456789, zone)) {
		t.Error("a sub-microsecond time in a fixed zone not reported as sub-microsecond")
	}
}

func TestAppendRefusesBadEventsBeforeAnyQuery(t *testing.T) {
	cases := []struct {
		name  string
		want  error
		guard func(*audit.Event)
	}{
		{"sub-microsecond At", ErrInvalidAt, func(e *audit.Event) { e.At = e.At.Add(time.Nanosecond) }},
		{
			"sub-microsecond At in a fixed zone",
			ErrInvalidAt,
			func(e *audit.Event) {
				e.At = time.Date(2026, 11, 1, 11, 0, 0, 123456789, time.FixedZone("SYNTH-zone", 2*60*60))
			},
		},
		{"upper-case TenantID", ErrInvalidTenantID, func(e *audit.Event) { e.TenantID = strings.ToUpper(e.TenantID) }},
		{"empty TenantID", ErrInvalidTenantID, func(e *audit.Event) { e.TenantID = "" }},
		{"non-uuid TenantID", ErrInvalidTenantID, func(e *audit.Event) { e.TenantID = "SYNTH-tenant-1" }},
		{"upper-case ActorUserID", ErrInvalidActorUserID, func(e *audit.Event) {
			e.ActorUserID = strings.ToUpper("0a1b2c3d-0e4f-4567-89ab-cdef01234567")
		}},
		{"non-uuid ActorUserID", ErrInvalidActorUserID, func(e *audit.Event) { e.ActorUserID = "SYNTH-user-1" }},
		{"empty PrevHash", ErrInvalidPrevHash, func(e *audit.Event) { e.PrevHash = "" }},
		{"upper-case PrevHash", ErrInvalidPrevHash, func(e *audit.Event) { e.PrevHash = strings.ToUpper(strings.Repeat("cd", 32)) }},
		{"short Hash", ErrInvalidHash, func(e *audit.Event) { e.Hash = e.Hash[:63] }},
		{"upper-case Hash", ErrInvalidHash, func(e *audit.Event) { e.Hash = strings.ToUpper(e.Hash) }},
		{"non-hex Hash", ErrInvalidHash, func(e *audit.Event) { e.Hash = strings.Repeat("z", 64) }},
	}
	ctx := context.Background()
	for _, tc := range cases {
		pool := &fakePool{}
		e := validEvent()
		tc.guard(&e)
		err := New(pool).Append(ctx, e)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: Append error = %v; want %v", tc.name, err, tc.want)
		}
		if pool.began != 0 {
			t.Errorf("%s: Append opened a transaction (%d begins); want refusal before any query", tc.name, pool.began)
		}
	}
}

func TestAppendAcceptedFormsReachThePool(t *testing.T) {
	zone := time.FixedZone("SYNTH-zone", 2*60*60)
	cases := map[string]func(*audit.Event){
		"empty actor, empty object and source": func(e *audit.Event) {
			e.ActorUserID, e.ObjectID, e.Source = "", "", ""
		},
		"lower-case actor uuid": func(e *audit.Event) {
			e.ActorUserID = "0a1b2c3d-0e4f-4567-89ab-cdef01234567"
		},
		"whole-microsecond At in a fixed zone": func(e *audit.Event) {
			e.At = time.Date(2026, 11, 1, 11, 0, 0, 123456000, zone)
		},
		"non-genesis prev hash": func(e *audit.Event) {
			e.PrevHash = strings.Repeat("f", 64)
		},
	}
	ctx := context.Background()
	for name, mutate := range cases {
		pool := &fakePool{}
		e := validEvent()
		mutate(&e)
		err := New(pool).Append(ctx, e)
		if !errors.Is(err, errNoDatabase) {
			t.Errorf("%s: Append error = %v; want it to reach Begin and fail there", name, err)
		}
		if pool.began != 1 {
			t.Errorf("%s: Append made %d Begin calls; want exactly 1", name, pool.began)
		}
	}
}

func TestStoreSatisfiesAuditStoreAndNewUsesThePool(t *testing.T) {
	var store audit.Store = New(&fakePool{})
	ctx := context.Background()
	if _, _, err := store.Last(ctx, "not-a-uuid"); !errors.Is(err, ErrInvalidTenantID) {
		t.Errorf("Last with a non-uuid tenant = %v; want ErrInvalidTenantID", err)
	}
	if _, err := store.All(ctx, "not-a-uuid"); !errors.Is(err, ErrInvalidTenantID) {
		t.Errorf("All with a non-uuid tenant = %v; want ErrInvalidTenantID", err)
	}
}

func TestAppendChainedRefusesBadEventsBeforeAnyQuery(t *testing.T) {
	ctx := context.Background()
	other := validEvent()
	other.TenantID = "2a2b2c2d-3e3f-4444-8555-6a6b6c6d6e6f"
	badTenant := validEvent()
	badTenant.TenantID = strings.ToUpper(badTenant.TenantID)
	badActor := validEvent()
	badActor.ActorUserID = "SYNTH-not-a-uuid"
	badAt := validEvent()
	badAt.At = badAt.At.Add(time.Nanosecond)
	cases := []struct {
		name   string
		events []audit.Event
		want   error
	}{
		{"mixed tenants", []audit.Event{validEvent(), other}, ErrMixedTenants},
		{"bad tenant", []audit.Event{badTenant}, ErrInvalidTenantID},
		{"bad actor in second event", []audit.Event{validEvent(), badActor}, ErrInvalidActorUserID},
		{"sub-microsecond At", []audit.Event{validEvent(), badAt}, ErrInvalidAt},
	}
	for _, c := range cases {
		pool := &fakePool{}
		if err := New(pool).AppendChained(ctx, c.events); !errors.Is(err, c.want) {
			t.Errorf("%s: AppendChained = %v; want %v", c.name, err, c.want)
		}
		if pool.began != 0 {
			t.Errorf("%s: AppendChained opened %d transactions; want none", c.name, pool.began)
		}
	}

	pool := &fakePool{}
	if err := New(pool).AppendChained(ctx, nil); err != nil || pool.began != 0 {
		t.Errorf("AppendChained(nil) = %v with %d transactions; want a no-op", err, pool.began)
	}

	// PrevHash and Hash are set by AppendChained, so junk in them is not
	// refused: the call reaches the pool.
	junk := validEvent()
	junk.PrevHash, junk.Hash = "SYNTH-junk", "SYNTH-junk"
	pool = &fakePool{}
	if err := New(pool).AppendChained(ctx, []audit.Event{junk}); !errors.Is(err, errNoDatabase) || pool.began != 1 {
		t.Errorf("AppendChained with junk hashes = %v with %d transactions; want it to reach the pool", err, pool.began)
	}
}

func TestErrChainConflictIsAuditsOwn(t *testing.T) {
	if !errors.Is(ErrChainConflict, audit.ErrChainConflict) || !errors.Is(audit.ErrChainConflict, ErrChainConflict) {
		t.Error("pgstore.ErrChainConflict and audit.ErrChainConflict do not match with errors.Is")
	}
	var _ audit.ChainStore = New(&fakePool{})
}
