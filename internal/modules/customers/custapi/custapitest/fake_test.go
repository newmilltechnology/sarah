package custapitest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/customers/custapi"
	"newmill-platform/internal/phiguard"
)

var _ custapi.Reader = (*Fake)(nil)

var _ custapi.Reader = NewFake()

var _ custapi.Lister = (*Fake)(nil)

const (
	testTenant  = "SYNTH-tenant-a"
	otherTenant = "SYNTH-tenant-b"
)

func testActor() authz.Actor {
	return authz.Actor{UserID: "SYNTH-user-1", Role: "clinician"}
}

func seededVisibleReader(t *testing.T) (*Fake, authz.Actor) {
	t.Helper()
	f := NewFake()
	if err := f.Seed(); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	actor := testActor()
	if err := f.GrantVisibility(SeedTenantID, actor, SeedClientAveryID); err != nil {
		t.Fatalf("GrantVisibility: %v", err)
	}
	return f, actor
}

func TestErrNotFoundCarriesNotFoundCodeAndNoData(t *testing.T) {
	if code := phiguard.ClientOf(custapi.ErrNotFound).Code; code != phiguard.ErrNotFound {
		t.Errorf("phiguard code of ErrNotFound = %q, want %q", code, phiguard.ErrNotFound)
	}
	text := custapi.ErrNotFound.Error()
	if strings.ContainsAny(text, "0123456789") {
		t.Errorf("ErrNotFound text carries digits, so it may carry an id: %q", text)
	}
	if strings.Contains(strings.ToLower(text), "synth") {
		t.Errorf("ErrNotFound text carries a name: %q", text)
	}
	if !errors.Is(custapi.ErrNotFound, custapi.ErrNotFound) {
		t.Error("errors.Is does not match ErrNotFound itself")
	}
}

func TestUnknownClientReturnsErrNotFound(t *testing.T) {
	f, actor := seededVisibleReader(t)

	got, err := f.GetSummary(context.Background(), SeedTenantID, actor, "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b9999")
	if !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("GetSummary(unknown) error = %v, want custapi.ErrNotFound", err)
	}
	if got != (custapi.Summary{}) {
		t.Errorf("GetSummary(unknown) = %+v, want the zero Summary", got)
	}
	if _, err := f.Channels(context.Background(), SeedTenantID, actor, "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b9999"); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("Channels(unknown) error = %v, want custapi.ErrNotFound", err)
	}
	if _, err := f.IsOnCareTeam(context.Background(), SeedTenantID, actor, "SYNTH-clin-1", "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b9999"); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("IsOnCareTeam(unknown) error = %v, want custapi.ErrNotFound", err)
	}
}

func TestClientTheActorMayNotSeeReturnsErrNotFound(t *testing.T) {
	f := NewFake()
	if err := f.Seed(); err != nil {
		t.Fatalf("Seed: %v", err)
	}

	// No GrantVisibility call, so nobody sees the client although it exists.
	_, err := f.GetSummary(context.Background(), SeedTenantID, testActor(), SeedClientAveryID)
	if !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("GetSummary(not granted) error = %v, want custapi.ErrNotFound", err)
	}

	// The same error text and code as an unknown client: no way to tell them
	// apart.
	unknown := err.Error()
	_, err = f.GetSummary(context.Background(), SeedTenantID, testActor(), "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b9999")
	if err == nil || err.Error() != unknown {
		t.Errorf("invisible and unknown clients returned different errors: %q vs %v", unknown, err)
	}

	// An actor with no user id is refused too.
	if _, err := f.GetSummary(context.Background(), SeedTenantID, authz.Actor{}, SeedClientAveryID); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("GetSummary(empty actor) error = %v, want custapi.ErrNotFound", err)
	}
}

func TestClientOfTenantAIsNotFoundFromTenantB(t *testing.T) {
	f := NewFake()
	actor := testActor()
	if err := f.AddClient(testTenant, "SYNTH-client-1", "SYNTH Client Avery", custapi.StatusActive, custapi.ChannelEmail); err != nil {
		t.Fatalf("AddClient: %v", err)
	}
	if err := f.GrantVisibility(testTenant, actor, "SYNTH-client-1"); err != nil {
		t.Fatalf("GrantVisibility: %v", err)
	}

	if _, err := f.GetSummary(context.Background(), testTenant, actor, "SYNTH-client-1"); err != nil {
		t.Errorf("GetSummary(own tenant) error = %v, want nil", err)
	}
	if _, err := f.GetSummary(context.Background(), otherTenant, actor, "SYNTH-client-1"); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("GetSummary(other tenant) error = %v, want custapi.ErrNotFound", err)
	}
	if _, err := f.Channels(context.Background(), otherTenant, actor, "SYNTH-client-1"); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("Channels(other tenant) error = %v, want custapi.ErrNotFound", err)
	}
	if _, err := f.IsOnCareTeam(context.Background(), otherTenant, actor, "SYNTH-clin-1", "SYNTH-client-1"); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("IsOnCareTeam(other tenant) error = %v, want custapi.ErrNotFound", err)
	}

	// A grant in tenant B does not open the client in tenant A, and vice versa.
	if err := f.GrantVisibility(otherTenant, actor, "SYNTH-client-1"); err != nil {
		t.Fatalf("GrantVisibility: %v", err)
	}
	if _, err := f.GetSummary(context.Background(), otherTenant, actor, "SYNTH-client-1"); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("GetSummary(other tenant after grant) error = %v, want custapi.ErrNotFound", err)
	}
}

func TestReminderChannelsCarryNoAddress(t *testing.T) {
	f, actor := seededVisibleReader(t)

	channels, err := f.Channels(context.Background(), SeedTenantID, actor, SeedClientAveryID)
	if err != nil {
		t.Fatalf("Channels: %v", err)
	}
	if len(channels) != 2 {
		t.Fatalf("Channels len = %d, want 2", len(channels))
	}
	for _, ch := range channels {
		if strings.Contains(string(ch), "@") {
			t.Errorf("channel %q looks like an address: it holds @", ch)
		}
		if strings.ContainsAny(string(ch), "0123456789") {
			t.Errorf("channel %q looks like an address: it holds digits", ch)
		}
		if ch != custapi.ChannelEmail && ch != custapi.ChannelSMS {
			t.Errorf("channel %q is not a known channel", ch)
		}
	}
	if fmt.Sprint(channels) == "" {
		t.Error("channels printed empty")
	}

	// An archived client with no channels yields an empty slice, not an error.
	if err := f.GrantVisibility(SeedTenantID, actor, SeedClientCorinID); err != nil {
		t.Fatalf("GrantVisibility: %v", err)
	}
	channels, err = f.Channels(context.Background(), SeedTenantID, actor, SeedClientCorinID)
	if err != nil {
		t.Fatalf("Channels(archived): %v", err)
	}
	if len(channels) != 0 {
		t.Errorf("Channels(archived) = %v, want no channels", channels)
	}
}

func TestIsOnCareTeamTrueOnlyForLinkedClinician(t *testing.T) {
	f, actor := seededVisibleReader(t)

	if err := f.AddCareTeamLink(SeedTenantID, "SYNTH-clin-1", SeedClientAveryID); err != nil {
		t.Fatalf("AddCareTeamLink: %v", err)
	}
	linked, err := f.IsOnCareTeam(context.Background(), SeedTenantID, actor, "SYNTH-clin-1", SeedClientAveryID)
	if err != nil {
		t.Fatalf("IsOnCareTeam(linked): %v", err)
	}
	if !linked {
		t.Error("IsOnCareTeam(linked clinician) = false, want true")
	}

	for _, clinicianID := range []string{"SYNTH-clin-2", "SYNTH-clin-3", ""} {
		on, err := f.IsOnCareTeam(context.Background(), SeedTenantID, actor, clinicianID, SeedClientAveryID)
		if err != nil {
			t.Fatalf("IsOnCareTeam(%q): %v", clinicianID, err)
		}
		if on {
			t.Errorf("IsOnCareTeam(unlinked clinician %q) = true, want false", clinicianID)
		}
	}

	// The link is per client: clinician 1 is not on Briar's team.
	if err := f.GrantVisibility(SeedTenantID, actor, SeedClientBriarID); err != nil {
		t.Fatalf("GrantVisibility: %v", err)
	}
	on, err := f.IsOnCareTeam(context.Background(), SeedTenantID, actor, "SYNTH-clin-1", SeedClientBriarID)
	if err != nil {
		t.Fatalf("IsOnCareTeam(briar): %v", err)
	}
	if on {
		t.Error("IsOnCareTeam(linked clinician, other client) = true, want false")
	}
}

func TestAddClientRejectsNameWithoutSynthPrefix(t *testing.T) {
	f := NewFake()
	actor := testActor()

	for _, name := range []string{"", "Client Avery", "Client SYNTH", "synth client avery", " SYNTH Client Avery"} {
		if err := f.AddClient(testTenant, "SYNTH-client-1", name, custapi.StatusActive); !errors.Is(err, ErrNotSynthetic) {
			t.Errorf("AddClient(name %q) error = %v, want ErrNotSynthetic", name, err)
		}
	}
	if _, err := f.GetSummary(context.Background(), testTenant, actor, "SYNTH-client-1"); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("client was stored despite a rejected name: %v", err)
	}
	if err := f.AddClient(testTenant, "SYNTH-client-1", "SYNTH Client Avery", custapi.StatusActive); err != nil {
		t.Errorf("AddClient(synthetic name) = %v, want nil", err)
	}
	if err := f.AddCareTeamLink("", "SYNTH-clin-1", "SYNTH-client-1"); !errors.Is(err, ErrMissingID) {
		t.Errorf("AddCareTeamLink(empty tenant) error = %v, want ErrMissingID", err)
	}
	if err := f.GrantVisibility(testTenant, authz.Actor{}, "SYNTH-client-1"); !errors.Is(err, ErrMissingID) {
		t.Errorf("GrantVisibility(empty user) error = %v, want ErrMissingID", err)
	}
}

func TestAddClientRejectsMissingIDs(t *testing.T) {
	f := NewFake()
	actor := testActor()

	if err := f.AddClient("", "SYNTH-client-1", "SYNTH Client Avery", custapi.StatusActive); !errors.Is(err, ErrMissingID) {
		t.Errorf("AddClient(empty tenant) error = %v, want ErrMissingID", err)
	}
	if err := f.AddClient(testTenant, "", "SYNTH Client Avery", custapi.StatusActive); !errors.Is(err, ErrMissingID) {
		t.Errorf("AddClient(empty client) error = %v, want ErrMissingID", err)
	}
	if err := f.AddClient("", "", "SYNTH Client Avery", custapi.StatusActive); !errors.Is(err, ErrMissingID) {
		t.Errorf("AddClient(empty tenant and client) error = %v, want ErrMissingID", err)
	}
	// Nothing was stored under the rejected ids.
	if _, err := f.GetSummary(context.Background(), "", actor, "SYNTH-client-1"); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("client stored under empty tenant: %v", err)
	}
	if _, err := f.GetSummary(context.Background(), testTenant, actor, ""); !errors.Is(err, custapi.ErrNotFound) {
		t.Errorf("client stored under empty client id: %v", err)
	}
}

func TestSeedAddsThreeSyntheticClients(t *testing.T) {
	f := NewFake()
	if err := f.Seed(); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	actor := testActor()

	want := []struct {
		id          string
		displayName string
		status      custapi.Status
		channels    []custapi.Channel
	}{
		{SeedClientAveryID, "SYNTH Client Avery", custapi.StatusActive, []custapi.Channel{custapi.ChannelEmail, custapi.ChannelSMS}},
		{SeedClientBriarID, "SYNTH Client Briar", custapi.StatusDischarged, []custapi.Channel{custapi.ChannelEmail}},
		{SeedClientCorinID, "SYNTH Client Corin", custapi.StatusArchived, nil},
	}
	seen := make(map[string]bool, len(want))
	for _, w := range want {
		if seen[w.id] {
			t.Fatalf("seeded id %q is used twice", w.id)
		}
		seen[w.id] = true

		if err := f.GrantVisibility(SeedTenantID, actor, w.id); err != nil {
			t.Fatalf("GrantVisibility: %v", err)
		}
		got, err := f.GetSummary(context.Background(), SeedTenantID, actor, w.id)
		if err != nil {
			t.Fatalf("GetSummary(%s): %v", w.id, err)
		}
		if got.ID != w.id {
			t.Errorf("ID = %q, want %q", got.ID, w.id)
		}
		if got.DisplayName != w.displayName {
			t.Errorf("DisplayName = %q, want %q", got.DisplayName, w.displayName)
		}
		if !strings.HasPrefix(got.DisplayName, "SYNTH") {
			t.Errorf("seeded DisplayName %q does not start with SYNTH", got.DisplayName)
		}
		if got.Status != w.status {
			t.Errorf("Status of %s = %q, want %q", w.id, got.Status, w.status)
		}
		channels, err := f.Channels(context.Background(), SeedTenantID, actor, w.id)
		if err != nil {
			t.Fatalf("Channels(%s): %v", w.id, err)
		}
		if len(channels) != len(w.channels) {
			t.Errorf("channels of %s = %v, want %v", w.id, channels, w.channels)
		}
		for i, ch := range w.channels {
			if i >= len(channels) || channels[i] != ch {
				t.Errorf("channels of %s = %v, want %v", w.id, channels, w.channels)
				break
			}
		}
	}
}

func TestClientEventHasExactlyFourFields(t *testing.T) {
	want := []string{"Name", "TenantID", "ClientID", "At"}
	typ := reflect.TypeOf(custapi.Event{})
	if typ.Kind() != reflect.Struct {
		t.Fatalf("Event is a %s, want a struct", typ.Kind())
	}
	if typ.NumField() != len(want) {
		t.Fatalf("Event has %d fields, want exactly %d", typ.NumField(), len(want))
	}
	for i, name := range want {
		field := typ.Field(i)
		if field.Name != name {
			t.Errorf("Event field %d = %q, want %q", i, field.Name, name)
		}
	}
	if at, ok := typ.FieldByName("At"); !ok || at.Type != reflect.TypeOf(time.Time{}) {
		t.Errorf("Event.At type = %v, want time.Time", at.Type)
	}

	names := []string{custapi.EventCustomerArchived, custapi.EventCustomerDischarged, custapi.EventCustomerReactivated}
	for _, n := range names {
		if !strings.HasPrefix(n, "customer.") {
			t.Errorf("event name %q does not start with %q", n, "customer.")
		}
	}
	if names[0] != "customer.archived" || names[1] != "customer.discharged" || names[2] != "customer.reactivated" {
		t.Errorf("event names = %v", names)
	}
}

func TestListClientSummariesGrantedSorted(t *testing.T) {
	f := NewFake()
	actor := testActor()

	clients := []struct {
		id          string
		displayName string
		status      custapi.Status
	}{
		{"5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c11", "SYNTH Client Delta", custapi.StatusActive},
		{"5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c12", "SYNTH Client Alpha", custapi.StatusDischarged},
		{"5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c13", "SYNTH Client Beta", custapi.StatusArchived},
		{"5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c14", "SYNTH Client Beta", custapi.StatusActive},
	}
	for _, c := range clients {
		if err := f.AddClient(SeedTenantID, c.id, c.displayName, c.status); err != nil {
			t.Fatalf("AddClient(%s): %v", c.id, err)
		}
		if err := f.GrantVisibility(SeedTenantID, actor, c.id); err != nil {
			t.Fatalf("GrantVisibility(%s): %v", c.id, err)
		}
	}

	got, err := f.ListSummaries(context.Background(), SeedTenantID, actor)
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	want := []custapi.Summary{
		{ID: "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c12", DisplayName: "SYNTH Client Alpha", Status: custapi.StatusDischarged},
		{ID: "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c13", DisplayName: "SYNTH Client Beta", Status: custapi.StatusArchived},
		{ID: "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c14", DisplayName: "SYNTH Client Beta", Status: custapi.StatusActive},
		{ID: "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c11", DisplayName: "SYNTH Client Delta", Status: custapi.StatusActive},
	}
	if len(got) != len(want) {
		t.Fatalf("summaries = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("summary %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestListClientSummariesUngrantedAndOtherTenantExcluded(t *testing.T) {
	f := NewFake()
	actor := testActor()

	if err := f.AddClient(testTenant, "SYNTH-client-list-1", "SYNTH Client Visible", custapi.StatusActive); err != nil {
		t.Fatalf("AddClient(visible): %v", err)
	}
	if err := f.GrantVisibility(testTenant, actor, "SYNTH-client-list-1"); err != nil {
		t.Fatalf("GrantVisibility(visible): %v", err)
	}
	if err := f.AddClient(testTenant, "SYNTH-client-list-2", "SYNTH Client Hidden", custapi.StatusActive); err != nil {
		t.Fatalf("AddClient(hidden): %v", err)
	}
	if err := f.AddClient(otherTenant, "SYNTH-client-list-3", "SYNTH Client Other", custapi.StatusActive); err != nil {
		t.Fatalf("AddClient(other): %v", err)
	}
	if err := f.GrantVisibility(otherTenant, actor, "SYNTH-client-list-3"); err != nil {
		t.Fatalf("GrantVisibility(other): %v", err)
	}

	got, err := f.ListSummaries(context.Background(), testTenant, actor)
	if err != nil {
		t.Fatalf("ListSummaries: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("summaries = %d, want 1", len(got))
	}
	if got[0].ID != "SYNTH-client-list-1" || got[0].DisplayName != "SYNTH Client Visible" {
		t.Errorf("summary = %+v, want the visible client only", got[0])
	}
	for _, s := range got {
		if s.ID == "SYNTH-client-list-2" {
			t.Errorf("ungranted client %q was listed", s.ID)
		}
		if s.ID == "SYNTH-client-list-3" {
			t.Errorf("other-tenant client %q was listed", s.ID)
		}
	}
}

func TestListClientSummariesEmptyIsEmptySlice(t *testing.T) {
	f := NewFake()
	actor := testActor()

	got, err := f.ListSummaries(context.Background(), testTenant, actor)
	if err != nil {
		t.Fatalf("ListSummaries(empty fake): %v", err)
	}
	if got == nil {
		t.Error("empty result is a nil slice, want an empty slice")
	}
	if len(got) != 0 {
		t.Errorf("summaries = %d, want 0", len(got))
	}

	if err := f.AddClient(testTenant, "SYNTH-client-empty", "SYNTH Client Empty", custapi.StatusActive); err != nil {
		t.Fatalf("AddClient: %v", err)
	}
	got, err = f.ListSummaries(context.Background(), testTenant, actor)
	if err != nil {
		t.Fatalf("ListSummaries(ungranted client): %v", err)
	}
	if got == nil {
		t.Error("empty result for an ungranted client is a nil slice, want an empty slice")
	}
	if len(got) != 0 {
		t.Errorf("summaries = %d, want 0", len(got))
	}
}

func TestConcurrentReadsAndAdds(t *testing.T) {
	const workers = 20
	f := NewFake()
	if err := f.Seed(); err != nil {
		t.Fatalf("Seed: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := context.Background()
			actor := authz.Actor{UserID: fmt.Sprintf("SYNTH-user-%d", i), Role: "clinician"}
			customerID := fmt.Sprintf("5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c%02d", i)
			name := fmt.Sprintf("SYNTH Client Worker %02d", i)

			if err := f.AddClient(SeedTenantID, customerID, name, custapi.StatusActive, custapi.ChannelEmail); err != nil {
				t.Errorf("AddClient: %v", err)
				return
			}
			if err := f.AddCareTeamLink(SeedTenantID, "SYNTH-clin-1", customerID); err != nil {
				t.Errorf("AddCareTeamLink: %v", err)
				return
			}
			if err := f.GrantVisibility(SeedTenantID, actor, customerID); err != nil {
				t.Errorf("GrantVisibility: %v", err)
				return
			}
			for _, id := range []string{customerID, SeedClientAveryID, SeedClientCorinID} {
				if _, err := f.GetSummary(ctx, SeedTenantID, actor, id); err != nil && !errors.Is(err, custapi.ErrNotFound) {
					t.Errorf("GetSummary(%s): %v", id, err)
				}
				if _, err := f.Channels(ctx, SeedTenantID, actor, id); err != nil && !errors.Is(err, custapi.ErrNotFound) {
					t.Errorf("Channels(%s): %v", id, err)
				}
				if _, err := f.IsOnCareTeam(ctx, SeedTenantID, actor, "SYNTH-clin-1", id); err != nil && !errors.Is(err, custapi.ErrNotFound) {
					t.Errorf("IsOnCareTeam(%s): %v", id, err)
				}
			}
		}(i)
	}
	wg.Wait()

	// Every client added by a worker is present exactly once.
	for i := 0; i < workers; i++ {
		actor := authz.Actor{UserID: fmt.Sprintf("SYNTH-user-%d", i), Role: "clinician"}
		customerID := fmt.Sprintf("5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c%02d", i)
		got, err := f.GetSummary(context.Background(), SeedTenantID, actor, customerID)
		if err != nil {
			t.Errorf("GetSummary(client of worker %d): %v", i, err)
			continue
		}
		if want := fmt.Sprintf("SYNTH Client Worker %02d", i); got.DisplayName != want {
			t.Errorf("DisplayName = %q, want %q", got.DisplayName, want)
		}
	}
}
