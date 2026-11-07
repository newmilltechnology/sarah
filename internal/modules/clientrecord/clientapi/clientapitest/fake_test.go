package clientapitest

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
	"newmill-platform/internal/modules/clientrecord/clientapi"
	"newmill-platform/internal/phiguard"
)

var _ clientapi.Reader = (*Fake)(nil)

var _ clientapi.Reader = NewFake()

var _ clientapi.Lister = (*Fake)(nil)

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
	if code := phiguard.ClientOf(clientapi.ErrNotFound).Code; code != phiguard.ErrNotFound {
		t.Errorf("phiguard code of ErrNotFound = %q, want %q", code, phiguard.ErrNotFound)
	}
	text := clientapi.ErrNotFound.Error()
	if strings.ContainsAny(text, "0123456789") {
		t.Errorf("ErrNotFound text carries digits, so it may carry an id: %q", text)
	}
	if strings.Contains(strings.ToLower(text), "synth") {
		t.Errorf("ErrNotFound text carries a name: %q", text)
	}
	if !errors.Is(clientapi.ErrNotFound, clientapi.ErrNotFound) {
		t.Error("errors.Is does not match ErrNotFound itself")
	}
}

func TestUnknownClientReturnsErrNotFound(t *testing.T) {
	f, actor := seededVisibleReader(t)

	got, err := f.GetClientSummary(context.Background(), SeedTenantID, actor, "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b9999")
	if !errors.Is(err, clientapi.ErrNotFound) {
		t.Errorf("GetClientSummary(unknown) error = %v, want clientapi.ErrNotFound", err)
	}
	if got != (clientapi.ClientSummary{}) {
		t.Errorf("GetClientSummary(unknown) = %+v, want the zero ClientSummary", got)
	}
	if _, err := f.ReminderChannels(context.Background(), SeedTenantID, actor, "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b9999"); !errors.Is(err, clientapi.ErrNotFound) {
		t.Errorf("ReminderChannels(unknown) error = %v, want clientapi.ErrNotFound", err)
	}
	if _, err := f.IsOnCareTeam(context.Background(), SeedTenantID, actor, "SYNTH-clin-1", "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b9999"); !errors.Is(err, clientapi.ErrNotFound) {
		t.Errorf("IsOnCareTeam(unknown) error = %v, want clientapi.ErrNotFound", err)
	}
}

func TestClientTheActorMayNotSeeReturnsErrNotFound(t *testing.T) {
	f := NewFake()
	if err := f.Seed(); err != nil {
		t.Fatalf("Seed: %v", err)
	}

	// No GrantVisibility call, so nobody sees the client although it exists.
	_, err := f.GetClientSummary(context.Background(), SeedTenantID, testActor(), SeedClientAveryID)
	if !errors.Is(err, clientapi.ErrNotFound) {
		t.Errorf("GetClientSummary(not granted) error = %v, want clientapi.ErrNotFound", err)
	}

	// The same error text and code as an unknown client: no way to tell them
	// apart.
	unknown := err.Error()
	_, err = f.GetClientSummary(context.Background(), SeedTenantID, testActor(), "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b9999")
	if err == nil || err.Error() != unknown {
		t.Errorf("invisible and unknown clients returned different errors: %q vs %v", unknown, err)
	}

	// An actor with no user id is refused too.
	if _, err := f.GetClientSummary(context.Background(), SeedTenantID, authz.Actor{}, SeedClientAveryID); !errors.Is(err, clientapi.ErrNotFound) {
		t.Errorf("GetClientSummary(empty actor) error = %v, want clientapi.ErrNotFound", err)
	}
}

func TestClientOfTenantAIsNotFoundFromTenantB(t *testing.T) {
	f := NewFake()
	actor := testActor()
	if err := f.AddClient(testTenant, "SYNTH-client-1", "SYNTH Client Avery", clientapi.StatusActive, clientapi.ChannelEmail); err != nil {
		t.Fatalf("AddClient: %v", err)
	}
	if err := f.GrantVisibility(testTenant, actor, "SYNTH-client-1"); err != nil {
		t.Fatalf("GrantVisibility: %v", err)
	}

	if _, err := f.GetClientSummary(context.Background(), testTenant, actor, "SYNTH-client-1"); err != nil {
		t.Errorf("GetClientSummary(own tenant) error = %v, want nil", err)
	}
	if _, err := f.GetClientSummary(context.Background(), otherTenant, actor, "SYNTH-client-1"); !errors.Is(err, clientapi.ErrNotFound) {
		t.Errorf("GetClientSummary(other tenant) error = %v, want clientapi.ErrNotFound", err)
	}
	if _, err := f.ReminderChannels(context.Background(), otherTenant, actor, "SYNTH-client-1"); !errors.Is(err, clientapi.ErrNotFound) {
		t.Errorf("ReminderChannels(other tenant) error = %v, want clientapi.ErrNotFound", err)
	}
	if _, err := f.IsOnCareTeam(context.Background(), otherTenant, actor, "SYNTH-clin-1", "SYNTH-client-1"); !errors.Is(err, clientapi.ErrNotFound) {
		t.Errorf("IsOnCareTeam(other tenant) error = %v, want clientapi.ErrNotFound", err)
	}

	// A grant in tenant B does not open the client in tenant A, and vice versa.
	if err := f.GrantVisibility(otherTenant, actor, "SYNTH-client-1"); err != nil {
		t.Fatalf("GrantVisibility: %v", err)
	}
	if _, err := f.GetClientSummary(context.Background(), otherTenant, actor, "SYNTH-client-1"); !errors.Is(err, clientapi.ErrNotFound) {
		t.Errorf("GetClientSummary(other tenant after grant) error = %v, want clientapi.ErrNotFound", err)
	}
}

func TestReminderChannelsCarryNoAddress(t *testing.T) {
	f, actor := seededVisibleReader(t)

	channels, err := f.ReminderChannels(context.Background(), SeedTenantID, actor, SeedClientAveryID)
	if err != nil {
		t.Fatalf("ReminderChannels: %v", err)
	}
	if len(channels) != 2 {
		t.Fatalf("ReminderChannels len = %d, want 2", len(channels))
	}
	for _, ch := range channels {
		if strings.Contains(string(ch), "@") {
			t.Errorf("channel %q looks like an address: it holds @", ch)
		}
		if strings.ContainsAny(string(ch), "0123456789") {
			t.Errorf("channel %q looks like an address: it holds digits", ch)
		}
		if ch != clientapi.ChannelEmail && ch != clientapi.ChannelSMS {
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
	channels, err = f.ReminderChannels(context.Background(), SeedTenantID, actor, SeedClientCorinID)
	if err != nil {
		t.Fatalf("ReminderChannels(archived): %v", err)
	}
	if len(channels) != 0 {
		t.Errorf("ReminderChannels(archived) = %v, want no channels", channels)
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
		if err := f.AddClient(testTenant, "SYNTH-client-1", name, clientapi.StatusActive); !errors.Is(err, ErrNotSynthetic) {
			t.Errorf("AddClient(name %q) error = %v, want ErrNotSynthetic", name, err)
		}
	}
	if _, err := f.GetClientSummary(context.Background(), testTenant, actor, "SYNTH-client-1"); !errors.Is(err, clientapi.ErrNotFound) {
		t.Errorf("client was stored despite a rejected name: %v", err)
	}
	if err := f.AddClient(testTenant, "SYNTH-client-1", "SYNTH Client Avery", clientapi.StatusActive); err != nil {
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

	if err := f.AddClient("", "SYNTH-client-1", "SYNTH Client Avery", clientapi.StatusActive); !errors.Is(err, ErrMissingID) {
		t.Errorf("AddClient(empty tenant) error = %v, want ErrMissingID", err)
	}
	if err := f.AddClient(testTenant, "", "SYNTH Client Avery", clientapi.StatusActive); !errors.Is(err, ErrMissingID) {
		t.Errorf("AddClient(empty client) error = %v, want ErrMissingID", err)
	}
	if err := f.AddClient("", "", "SYNTH Client Avery", clientapi.StatusActive); !errors.Is(err, ErrMissingID) {
		t.Errorf("AddClient(empty tenant and client) error = %v, want ErrMissingID", err)
	}
	// Nothing was stored under the rejected ids.
	if _, err := f.GetClientSummary(context.Background(), "", actor, "SYNTH-client-1"); !errors.Is(err, clientapi.ErrNotFound) {
		t.Errorf("client stored under empty tenant: %v", err)
	}
	if _, err := f.GetClientSummary(context.Background(), testTenant, actor, ""); !errors.Is(err, clientapi.ErrNotFound) {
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
		status      clientapi.Status
		channels    []clientapi.Channel
	}{
		{SeedClientAveryID, "SYNTH Client Avery", clientapi.StatusActive, []clientapi.Channel{clientapi.ChannelEmail, clientapi.ChannelSMS}},
		{SeedClientBriarID, "SYNTH Client Briar", clientapi.StatusDischarged, []clientapi.Channel{clientapi.ChannelEmail}},
		{SeedClientCorinID, "SYNTH Client Corin", clientapi.StatusArchived, nil},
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
		got, err := f.GetClientSummary(context.Background(), SeedTenantID, actor, w.id)
		if err != nil {
			t.Fatalf("GetClientSummary(%s): %v", w.id, err)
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
		channels, err := f.ReminderChannels(context.Background(), SeedTenantID, actor, w.id)
		if err != nil {
			t.Fatalf("ReminderChannels(%s): %v", w.id, err)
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
	typ := reflect.TypeOf(clientapi.ClientEvent{})
	if typ.Kind() != reflect.Struct {
		t.Fatalf("ClientEvent is a %s, want a struct", typ.Kind())
	}
	if typ.NumField() != len(want) {
		t.Fatalf("ClientEvent has %d fields, want exactly %d", typ.NumField(), len(want))
	}
	for i, name := range want {
		field := typ.Field(i)
		if field.Name != name {
			t.Errorf("ClientEvent field %d = %q, want %q", i, field.Name, name)
		}
	}
	if at, ok := typ.FieldByName("At"); !ok || at.Type != reflect.TypeOf(time.Time{}) {
		t.Errorf("ClientEvent.At type = %v, want time.Time", at.Type)
	}

	names := []string{clientapi.EventClientArchived, clientapi.EventClientDischarged, clientapi.EventClientReactivated}
	for _, n := range names {
		if !strings.HasPrefix(n, "client.") {
			t.Errorf("event name %q does not start with %q", n, "client.")
		}
	}
	if names[0] != "client.archived" || names[1] != "client.discharged" || names[2] != "client.reactivated" {
		t.Errorf("event names = %v", names)
	}
}

func TestListClientSummariesGrantedSorted(t *testing.T) {
	f := NewFake()
	actor := testActor()

	clients := []struct {
		id          string
		displayName string
		status      clientapi.Status
	}{
		{"5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c11", "SYNTH Client Delta", clientapi.StatusActive},
		{"5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c12", "SYNTH Client Alpha", clientapi.StatusDischarged},
		{"5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c13", "SYNTH Client Beta", clientapi.StatusArchived},
		{"5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c14", "SYNTH Client Beta", clientapi.StatusActive},
	}
	for _, c := range clients {
		if err := f.AddClient(SeedTenantID, c.id, c.displayName, c.status); err != nil {
			t.Fatalf("AddClient(%s): %v", c.id, err)
		}
		if err := f.GrantVisibility(SeedTenantID, actor, c.id); err != nil {
			t.Fatalf("GrantVisibility(%s): %v", c.id, err)
		}
	}

	got, err := f.ListClientSummaries(context.Background(), SeedTenantID, actor)
	if err != nil {
		t.Fatalf("ListClientSummaries: %v", err)
	}
	want := []clientapi.ClientSummary{
		{ID: "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c12", DisplayName: "SYNTH Client Alpha", Status: clientapi.StatusDischarged},
		{ID: "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c13", DisplayName: "SYNTH Client Beta", Status: clientapi.StatusArchived},
		{ID: "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c14", DisplayName: "SYNTH Client Beta", Status: clientapi.StatusActive},
		{ID: "5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c11", DisplayName: "SYNTH Client Delta", Status: clientapi.StatusActive},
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

	if err := f.AddClient(testTenant, "SYNTH-client-list-1", "SYNTH Client Visible", clientapi.StatusActive); err != nil {
		t.Fatalf("AddClient(visible): %v", err)
	}
	if err := f.GrantVisibility(testTenant, actor, "SYNTH-client-list-1"); err != nil {
		t.Fatalf("GrantVisibility(visible): %v", err)
	}
	if err := f.AddClient(testTenant, "SYNTH-client-list-2", "SYNTH Client Hidden", clientapi.StatusActive); err != nil {
		t.Fatalf("AddClient(hidden): %v", err)
	}
	if err := f.AddClient(otherTenant, "SYNTH-client-list-3", "SYNTH Client Other", clientapi.StatusActive); err != nil {
		t.Fatalf("AddClient(other): %v", err)
	}
	if err := f.GrantVisibility(otherTenant, actor, "SYNTH-client-list-3"); err != nil {
		t.Fatalf("GrantVisibility(other): %v", err)
	}

	got, err := f.ListClientSummaries(context.Background(), testTenant, actor)
	if err != nil {
		t.Fatalf("ListClientSummaries: %v", err)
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

	got, err := f.ListClientSummaries(context.Background(), testTenant, actor)
	if err != nil {
		t.Fatalf("ListClientSummaries(empty fake): %v", err)
	}
	if got == nil {
		t.Error("empty result is a nil slice, want an empty slice")
	}
	if len(got) != 0 {
		t.Errorf("summaries = %d, want 0", len(got))
	}

	if err := f.AddClient(testTenant, "SYNTH-client-empty", "SYNTH Client Empty", clientapi.StatusActive); err != nil {
		t.Fatalf("AddClient: %v", err)
	}
	got, err = f.ListClientSummaries(context.Background(), testTenant, actor)
	if err != nil {
		t.Fatalf("ListClientSummaries(ungranted client): %v", err)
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
			clientID := fmt.Sprintf("5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c%02d", i)
			name := fmt.Sprintf("SYNTH Client Worker %02d", i)

			if err := f.AddClient(SeedTenantID, clientID, name, clientapi.StatusActive, clientapi.ChannelEmail); err != nil {
				t.Errorf("AddClient: %v", err)
				return
			}
			if err := f.AddCareTeamLink(SeedTenantID, "SYNTH-clin-1", clientID); err != nil {
				t.Errorf("AddCareTeamLink: %v", err)
				return
			}
			if err := f.GrantVisibility(SeedTenantID, actor, clientID); err != nil {
				t.Errorf("GrantVisibility: %v", err)
				return
			}
			for _, id := range []string{clientID, SeedClientAveryID, SeedClientCorinID} {
				if _, err := f.GetClientSummary(ctx, SeedTenantID, actor, id); err != nil && !errors.Is(err, clientapi.ErrNotFound) {
					t.Errorf("GetClientSummary(%s): %v", id, err)
				}
				if _, err := f.ReminderChannels(ctx, SeedTenantID, actor, id); err != nil && !errors.Is(err, clientapi.ErrNotFound) {
					t.Errorf("ReminderChannels(%s): %v", id, err)
				}
				if _, err := f.IsOnCareTeam(ctx, SeedTenantID, actor, "SYNTH-clin-1", id); err != nil && !errors.Is(err, clientapi.ErrNotFound) {
					t.Errorf("IsOnCareTeam(%s): %v", id, err)
				}
			}
		}(i)
	}
	wg.Wait()

	// Every client added by a worker is present exactly once.
	for i := 0; i < workers; i++ {
		actor := authz.Actor{UserID: fmt.Sprintf("SYNTH-user-%d", i), Role: "clinician"}
		clientID := fmt.Sprintf("5a6b7c8d-1e2f-4a3b-9c8d-7e6f5a4b3c%02d", i)
		got, err := f.GetClientSummary(context.Background(), SeedTenantID, actor, clientID)
		if err != nil {
			t.Errorf("GetClientSummary(client of worker %d): %v", i, err)
			continue
		}
		if want := fmt.Sprintf("SYNTH Client Worker %02d", i); got.DisplayName != want {
			t.Errorf("DisplayName = %q, want %q", got.DisplayName, want)
		}
	}
}
