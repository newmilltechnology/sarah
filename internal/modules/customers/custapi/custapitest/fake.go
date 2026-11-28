// Package custapitest holds the in-memory Fake of custapi.Reader used by
// tests of modules that read customer records.
//
// The Fake touches no database, opens no network connection and calls no core
// package. It holds only synthetic data: every display name added must start
// with "SYNTH", and AddClient refuses a name that does not.
//
// Access is denied by default, the same way the real module denies: a customer
// is visible to an actor only after GrantVisibility is called for that actor
// and that customer, and a clinician is on a care team only after
// AddCareTeamLink is called. A customer that is unknown, in another tenant or
// not granted to the actor yields custapi.ErrNotFound from every method.
//
// A Fake is safe for concurrent use, and the zero value is ready to use.
package custapitest

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers/custapi"
)

// ErrNotSynthetic means a display name did not start with "SYNTH". Only
// synthetic data may enter the Fake.
var ErrNotSynthetic = errors.New(`custapitest: display name must start with "SYNTH"`)

// ErrMissingID means a required tenant, user, clinician or customer id was
// empty.
var ErrMissingID = errors.New("custapitest: required id is empty")

// syntheticPrefix is the prefix every display name in the Fake carries.
const syntheticPrefix = "SYNTH"

// Seeded ids. Seed places three synthetic customers in one synthetic tenant and
// always uses these fixed uuid strings.
const (
	SeedTenantID      = "0b7e1c9a-9d2f-4c6e-8a3b-5f0d1e2c3a40"
	SeedClientAveryID = "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c01"
	SeedClientBriarID = "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c02"
	SeedClientCorinID = "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c03"
	seedClientAvery   = "SYNTH Client Avery"
	seedClientBriar   = "SYNTH Client Briar"
	seedClientCorin   = "SYNTH Client Corin"
)

// customerKey, teamKey and grantKey are the composite keys the Fake indexes by.
type customerKey struct {
	tenantID   string
	customerID string
}

type teamKey struct {
	tenantID    string
	clinicianID string
	customerID  string
}

type grantKey struct {
	tenantID   string
	userID     string
	customerID string
}

// record is what the Fake stores per customer.
type record struct {
	displayName string
	status      custapi.Status
	channels    []custapi.Channel
}

// Fake is an in-memory custapi.Reader for tests.
type Fake struct {
	mu       sync.RWMutex
	clients  map[customerKey]record
	careTeam map[teamKey]bool
	grants   map[grantKey]bool
}

// NewFake returns an empty Fake.
func NewFake() *Fake {
	return &Fake{
		clients:  make(map[customerKey]record),
		careTeam: make(map[teamKey]bool),
		grants:   make(map[grantKey]bool),
	}
}

// ensureLocked allocates the maps on first use. Callers hold the write lock.
func (f *Fake) ensureLocked() {
	if f.clients == nil {
		f.clients = make(map[customerKey]record)
	}
	if f.careTeam == nil {
		f.careTeam = make(map[teamKey]bool)
	}
	if f.grants == nil {
		f.grants = make(map[grantKey]bool)
	}
}

// AddClient stores a customer in tenantID with the given display name, status
// and reminder channels. An empty tenantID or customerID returns ErrMissingID
// and nothing is stored. The display name must start with "SYNTH" or
// ErrNotSynthetic is returned and nothing is stored. Adding a customer that is
// already there replaces it. Adding grants nobody visibility: call
// GrantVisibility for that.
func (f *Fake) AddClient(tenantID, customerID, displayName string, status custapi.Status, channels ...custapi.Channel) error {
	if tenantID == "" || customerID == "" {
		return ErrMissingID
	}
	if !strings.HasPrefix(displayName, syntheticPrefix) {
		return ErrNotSynthetic
	}
	stored := make([]custapi.Channel, len(channels))
	copy(stored, channels)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureLocked()
	f.clients[customerKey{tenantID: tenantID, customerID: customerID}] = record{
		displayName: displayName,
		status:      status,
		channels:    stored,
	}
	return nil
}

// AddCareTeamLink records that clinicianID is on the care team of customerID in
// tenantID.
func (f *Fake) AddCareTeamLink(tenantID, clinicianID, customerID string) error {
	if tenantID == "" || clinicianID == "" || customerID == "" {
		return ErrMissingID
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureLocked()
	f.careTeam[teamKey{tenantID: tenantID, clinicianID: clinicianID, customerID: customerID}] = true
	return nil
}

// GrantVisibility lets actor see customerID in tenantID. Granting is by user id:
// an actor with an empty UserID sees nothing, and Role is not consulted.
func (f *Fake) GrantVisibility(tenantID string, actor authz.Actor, customerID string) error {
	if tenantID == "" || actor.UserID == "" || customerID == "" {
		return ErrMissingID
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureLocked()
	f.grants[grantKey{tenantID: tenantID, userID: actor.UserID, customerID: customerID}] = true
	return nil
}

// Seed adds the three synthetic customers below to one synthetic tenant,
// SeedTenantID, under the fixed uuids SeedClientAveryID,
// SeedClientBriarID and SeedClientCorinID:
//
//	"SYNTH Client Avery" - active, email and sms
//	"SYNTH Client Briar" - inactive, email
//	"SYNTH Client Corin" - archived, no channels
//
// Seed grants no visibility and links no care team, so every read of a seeded
// customer is refused until a test grants it.
func (f *Fake) Seed() error {
	seeded := []struct {
		id          string
		displayName string
		status      custapi.Status
		channels    []custapi.Channel
	}{
		{SeedClientAveryID, seedClientAvery, custapi.StatusActive, []custapi.Channel{custapi.ChannelEmail, custapi.ChannelSMS}},
		{SeedClientBriarID, seedClientBriar, custapi.StatusInactive, []custapi.Channel{custapi.ChannelEmail}},
		{SeedClientCorinID, seedClientCorin, custapi.StatusArchived, nil},
	}
	for _, c := range seeded {
		if err := f.AddClient(SeedTenantID, c.id, c.displayName, c.status, c.channels...); err != nil {
			return err
		}
	}
	return nil
}

// visibleLocked reports whether the customer exists in the tenant and the actor
// may see it. Callers hold at least the read lock. A nil map reads as empty,
// so the zero value denies.
func (f *Fake) visibleLocked(tenantID string, actor authz.Actor, customerID string) bool {
	if actor.UserID == "" {
		return false
	}
	if _, ok := f.clients[customerKey{tenantID: tenantID, customerID: customerID}]; !ok {
		return false
	}
	return f.grants[grantKey{tenantID: tenantID, userID: actor.UserID, customerID: customerID}]
}

// GetSummary returns the summary of a visible customer. An unknown customer
// and a customer the actor may not see both return custapi.ErrNotFound.
func (f *Fake) GetSummary(ctx context.Context, tenantID string, actor authz.Actor, customerID string) (custapi.Summary, error) {
	_ = ctx
	f.mu.RLock()
	defer f.mu.RUnlock()
	if !f.visibleLocked(tenantID, actor, customerID) {
		return custapi.Summary{}, custapi.ErrNotFound
	}
	c := f.clients[customerKey{tenantID: tenantID, customerID: customerID}]
	return custapi.Summary{ID: customerID, DisplayName: c.displayName, Status: c.status}, nil
}

// ListSummaries returns the summaries of the customers in tenantID that the
// actor may see, sorted by display name and then id. It applies the same
// visibility rules as GetSummary: an actor with no user id sees nothing,
// a customer without an explicit grant is left out, and a customer in another tenant
// is not returned. An empty result is an empty slice, not a nil one.
func (f *Fake) ListSummaries(ctx context.Context, tenantID string, actor authz.Actor) ([]custapi.Summary, error) {
	_ = ctx
	f.mu.RLock()
	defer f.mu.RUnlock()

	out := make([]custapi.Summary, 0)
	for key, c := range f.clients {
		if key.tenantID != tenantID {
			continue
		}
		if !f.visibleLocked(tenantID, actor, key.customerID) {
			continue
		}
		out = append(out, custapi.Summary{ID: key.customerID, DisplayName: c.displayName, Status: c.status})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DisplayName != out[j].DisplayName {
			return out[i].DisplayName < out[j].DisplayName
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Channels returns the channels of a visible customer. The result holds
// channel kinds only, never an address, and is empty when the customer has no
// reminders.
func (f *Fake) Channels(ctx context.Context, tenantID string, actor authz.Actor, customerID string) ([]custapi.Channel, error) {
	_ = ctx
	f.mu.RLock()
	defer f.mu.RUnlock()
	if !f.visibleLocked(tenantID, actor, customerID) {
		return nil, custapi.ErrNotFound
	}
	c := f.clients[customerKey{tenantID: tenantID, customerID: customerID}]
	out := make([]custapi.Channel, len(c.channels))
	copy(out, c.channels)
	return out, nil
}

// IsOnCareTeam is not part of custapi.Reader (the clinical layer owns the
// care team); the Fake keeps it so it also stands in for clinicalapi.CareTeam.
// It reports whether clinicianID is on the care team of a customer the
// actor may see. An unknown customer and a customer the actor may not see both
// return custapi.ErrNotFound.
func (f *Fake) IsOnCareTeam(ctx context.Context, tenantID string, actor authz.Actor, clinicianID, customerID string) (bool, error) {
	_ = ctx
	f.mu.RLock()
	defer f.mu.RUnlock()
	if !f.visibleLocked(tenantID, actor, customerID) {
		return false, custapi.ErrNotFound
	}
	return f.careTeam[teamKey{tenantID: tenantID, clinicianID: clinicianID, customerID: customerID}], nil
}

// Exists returns nil for a visible customer and custapi.ErrNotFound for an
// unknown customer or one the actor may not see.
func (f *Fake) Exists(ctx context.Context, tenantID string, actor authz.Actor, customerID string) error {
	_ = ctx
	f.mu.RLock()
	defer f.mu.RUnlock()
	if !f.visibleLocked(tenantID, actor, customerID) {
		return custapi.ErrNotFound
	}
	return nil
}
