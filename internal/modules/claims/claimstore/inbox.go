package claimstore

import (
	"context"
	"regexp"
	"sort"
	"time"

	"newmill-platform/internal/modules/claims"
)

// InboxFile is one file a clearinghouse returned, kept in the durable inbox
// until it is handed to the service, so that each file is applied once even
// when the clearinghouse is polled again. Data is X12 and holds PHI: never
// log it.
type InboxFile struct {
	// ExternalID is the clearinghouse's own id for the file. A tenant's
	// inbox holds one file per provider and external id.
	ExternalID string
	// Kind is "999", "277CA" or "835".
	Kind string
	// Data is the file's X12.
	Data []byte
	// ReceivedAt is when the clearinghouse reports it arrived.
	ReceivedAt time.Time
	// Synthetic must be true (Synthetic-Data Rule v1).
	Synthetic bool
}

var (
	inboxProviderPattern = regexp.MustCompile(`^[a-z]{1,20}$`)
	inboxIDPattern       = regexp.MustCompile(`^[0-9A-Za-z-]{1,128}$`)
)

// ValidInboxProvider reports whether p has the shape of a provider name.
func ValidInboxProvider(p string) bool { return inboxProviderPattern.MatchString(p) }

// ValidateInboxFile checks what a store requires of an inbox file before it
// writes one. It never reports a value.
func ValidateInboxFile(f InboxFile) error {
	switch f.Kind {
	case "999", "277CA", "835":
	default:
		return claims.ErrInvalid
	}
	if !inboxIDPattern.MatchString(f.ExternalID) || len(f.Data) == 0 || f.ReceivedAt.IsZero() || !f.Synthetic {
		return claims.ErrInvalid
	}
	return nil
}

// Inbox is the durable clearinghouse inbox: the poll cursor and the files
// fetched but not yet handed over. Every method is scoped to one tenant and
// one provider.
type Inbox interface {
	// InboxCursor returns the time the next poll starts from, and false when
	// the provider was never polled for the tenant.
	InboxCursor(ctx context.Context, tenantID, provider string) (time.Time, bool, error)
	// InboxAdd records files and the new cursor in one transaction. A file
	// whose external id is already recorded is skipped, delivered or not. The
	// cursor never moves back. It returns how many files were new.
	InboxAdd(ctx context.Context, tenantID, provider string, files []InboxFile, cursor time.Time) (int, error)
	// InboxTake returns the files of the given kinds not handed over before,
	// oldest first, and marks them handed over at at, in one transaction.
	InboxTake(ctx context.Context, tenantID, provider string, kinds []string, at time.Time) ([]InboxFile, error)
}

type inboxKey struct{ tenant, provider string }

type inboxRow struct {
	f         InboxFile
	delivered bool
}

func (m *MemoryStore) inboxInit() {
	if m.inbox == nil {
		m.inbox = map[inboxKey][]*inboxRow{}
		m.cursors = map[inboxKey]time.Time{}
	}
}

// InboxCursor implements Inbox.
func (m *MemoryStore) InboxCursor(ctx context.Context, tenantID, provider string) (time.Time, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inboxInit()
	t, ok := m.cursors[inboxKey{tenantID, provider}]
	return t, ok, nil
}

// InboxAdd implements Inbox.
func (m *MemoryStore) InboxAdd(ctx context.Context, tenantID, provider string, files []InboxFile, cursor time.Time) (int, error) {
	if !ValidInboxProvider(provider) || cursor.IsZero() {
		return 0, claims.ErrInvalid
	}
	for _, f := range files {
		if err := ValidateInboxFile(f); err != nil {
			return 0, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inboxInit()
	k := inboxKey{tenantID, provider}
	seen := map[string]bool{}
	for _, r := range m.inbox[k] {
		seen[r.f.ExternalID] = true
	}
	added := 0
	for _, f := range files {
		if seen[f.ExternalID] {
			continue
		}
		seen[f.ExternalID] = true
		f.Data = append([]byte(nil), f.Data...)
		f.ReceivedAt = f.ReceivedAt.UTC()
		m.inbox[k] = append(m.inbox[k], &inboxRow{f: f})
		added++
	}
	if old, ok := m.cursors[k]; !ok || cursor.After(old) {
		m.cursors[k] = cursor.UTC()
	}
	return added, nil
}

// InboxTake implements Inbox.
func (m *MemoryStore) InboxTake(ctx context.Context, tenantID, provider string, kinds []string, at time.Time) ([]InboxFile, error) {
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inboxInit()
	var out []InboxFile
	for _, r := range m.inbox[inboxKey{tenantID, provider}] {
		if r.delivered || !want[r.f.Kind] {
			continue
		}
		r.delivered = true
		f := r.f
		f.Data = append([]byte(nil), f.Data...)
		out = append(out, f)
	}
	SortInbox(out)
	return out, nil
}

// SortInbox orders files oldest first, then by external id.
func SortInbox(files []InboxFile) {
	sort.SliceStable(files, func(i, j int) bool {
		if !files[i].ReceivedAt.Equal(files[j].ReceivedAt) {
			return files[i].ReceivedAt.Before(files[j].ReceivedAt)
		}
		return files[i].ExternalID < files[j].ExternalID
	})
}
