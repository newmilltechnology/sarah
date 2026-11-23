package formsvc

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"newmill-platform/internal/audit"
	"newmill-platform/internal/modules/forms"
)

// MemoryStore is a Store in memory, for tests. It keeps the audit events
// each write saves in Events, as the PostgreSQL store's outbox would.
type MemoryStore struct {
	mu         sync.Mutex
	templates  map[string]forms.Template
	versions   map[string]forms.Version
	responses  map[string]forms.Response
	answers    map[string][]byte
	signatures map[string]forms.Signature // by response id
	marks      map[string][]byte          // by response id
	Events     []audit.Event
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{templates: map[string]forms.Template{}, versions: map[string]forms.Version{},
		responses: map[string]forms.Response{}, answers: map[string][]byte{},
		signatures: map[string]forms.Signature{}, marks: map[string][]byte{}}
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	return append([]byte(nil), b...)
}

// CreateTemplate implements Store.
func (m *MemoryStore) CreateTemplate(ctx context.Context, t forms.Template, events []audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.templates[t.ID]; dup {
		return forms.ErrConflict
	}
	m.templates[t.ID] = t
	m.Events = append(m.Events, events...)
	return nil
}

// Templates implements Store.
func (m *MemoryStore) Templates(ctx context.Context, tenantID string) ([]forms.Template, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []forms.Template
	for _, t := range m.templates {
		if t.TenantID == tenantID {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name || (out[i].Name == out[j].Name && out[i].ID < out[j].ID)
	})
	return out, nil
}

// Template implements Store.
func (m *MemoryStore) Template(ctx context.Context, tenantID, id string) (forms.Template, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.templates[id]
	if !ok || t.TenantID != tenantID {
		return forms.Template{}, forms.ErrNotFound
	}
	return t, nil
}

// SaveDraft implements Store.
func (m *MemoryStore) SaveDraft(ctx context.Context, tenantID, id string, d forms.Definition, by string, at time.Time, events []audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.templates[id]
	if !ok || t.TenantID != tenantID {
		return forms.ErrNotFound
	}
	if t.Status != forms.TemplateActive {
		return forms.ErrConflict
	}
	t.Draft, t.DraftBy, t.DraftAt = &d, by, &at
	m.templates[id] = t
	m.Events = append(m.Events, events...)
	return nil
}

// Publish implements Store.
func (m *MemoryStore) Publish(ctx context.Context, v forms.Version, events []audit.Event) (forms.Version, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.templates[v.TemplateID]
	if !ok || t.TenantID != v.TenantID {
		return forms.Version{}, forms.ErrNotFound
	}
	if t.Status != forms.TemplateActive || t.Draft == nil {
		return forms.Version{}, forms.ErrConflict
	}
	n := 0
	for _, x := range m.versions {
		if x.TemplateID == v.TemplateID && x.Version > n {
			n = x.Version
		}
	}
	v.Version = n + 1
	v.TemplateName = t.Name
	m.versions[v.ID] = v
	t.Draft, t.DraftBy, t.DraftAt = nil, "", nil
	m.templates[t.ID] = t
	m.Events = append(m.Events, events...)
	return v, nil
}

// Retire implements Store.
func (m *MemoryStore) Retire(ctx context.Context, tenantID, id string, events []audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.templates[id]
	if !ok || t.TenantID != tenantID {
		return forms.ErrNotFound
	}
	if t.Status != forms.TemplateActive {
		return forms.ErrConflict
	}
	t.Status = forms.TemplateRetired
	m.templates[id] = t
	m.Events = append(m.Events, events...)
	return nil
}

// Versions implements Store.
func (m *MemoryStore) Versions(ctx context.Context, tenantID, templateID string) ([]forms.Version, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []forms.Version
	for _, v := range m.versions {
		if v.TenantID == tenantID && v.TemplateID == templateID {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// Version implements Store.
func (m *MemoryStore) Version(ctx context.Context, tenantID, id string) (forms.Version, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.versions[id]
	if !ok || v.TenantID != tenantID {
		return forms.Version{}, forms.ErrNotFound
	}
	return v, nil
}

// CreateResponse implements Store.
func (m *MemoryStore) CreateResponse(ctx context.Context, r forms.Response, events []audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.responses[r.ID]; dup {
		return forms.ErrConflict
	}
	v, ok := m.versions[r.VersionID]
	if !ok || v.TenantID != r.TenantID || v.TemplateID != r.TemplateID {
		return forms.ErrNotFound
	}
	m.responses[r.ID] = r
	m.Events = append(m.Events, events...)
	return nil
}

func (m *MemoryStore) amendedBy(r forms.Response) string {
	var best forms.Response
	for _, x := range m.responses {
		if x.TenantID == r.TenantID && x.Amends == r.ID && x.Status != forms.StatusVoided &&
			(best.ID == "" || x.CreatedAt.After(best.CreatedAt)) {
			best = x
		}
	}
	return best.ID
}

// Response implements Store.
func (m *MemoryStore) Response(ctx context.Context, tenantID, id string) (forms.Response, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.responses[id]
	if !ok || r.TenantID != tenantID {
		return forms.Response{}, nil, forms.ErrNotFound
	}
	r.AmendedBy = m.amendedBy(r)
	return r, cloneBytes(m.answers[id]), nil
}

// Responses implements Store.
func (m *MemoryStore) Responses(ctx context.Context, tenantID, ownerType, ownerID string) ([]forms.Response, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []forms.Response
	for _, r := range m.responses {
		if r.TenantID == tenantID && r.OwnerType == ownerType && r.OwnerID == ownerID {
			r.AmendedBy = m.amendedBy(r)
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

func (m *MemoryStore) inState(tenantID, id, status string) (forms.Response, error) {
	r, ok := m.responses[id]
	if !ok || r.TenantID != tenantID {
		return forms.Response{}, forms.ErrNotFound
	}
	if r.Status != status {
		return forms.Response{}, forms.ErrConflict
	}
	return r, nil
}

// SaveAnswers implements Store.
func (m *MemoryStore) SaveAnswers(ctx context.Context, tenantID, id string, sealed []byte, events []audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.inState(tenantID, id, forms.StatusDraft); err != nil {
		return err
	}
	m.answers[id] = cloneBytes(sealed)
	m.Events = append(m.Events, events...)
	return nil
}

// Submit implements Store.
func (m *MemoryStore) Submit(ctx context.Context, tenantID, id string, sealed []byte, at time.Time, events []audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, err := m.inState(tenantID, id, forms.StatusDraft)
	if err != nil {
		return err
	}
	r.Status, r.SubmittedAt = forms.StatusSubmitted, &at
	m.responses[id] = r
	m.answers[id] = cloneBytes(sealed)
	m.Events = append(m.Events, events...)
	return nil
}

// Sign implements Store.
func (m *MemoryStore) Sign(ctx context.Context, s forms.Signature, markSealed []byte, events []audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, err := m.inState(s.TenantID, s.ResponseID, forms.StatusSubmitted)
	if err != nil {
		return err
	}
	if _, dup := m.signatures[s.ResponseID]; dup {
		return forms.ErrConflict
	}
	at := s.SignedAt
	r.Status, r.SignedAt = forms.StatusSigned, &at
	m.responses[r.ID] = r
	m.signatures[s.ResponseID] = s
	m.marks[s.ResponseID] = cloneBytes(markSealed)
	m.Events = append(m.Events, events...)
	return nil
}

// SignInTx implements Store. tx is ignored: the memory store applies the
// submit and the signature together, or neither.
func (m *MemoryStore) SignInTx(ctx context.Context, tx pgx.Tx, in LinkSign) error {
	s := in.Signature
	m.mu.Lock()
	defer m.mu.Unlock()
	want := forms.StatusSubmitted
	if in.AnswersSealed != nil {
		want = forms.StatusDraft
	}
	r, err := m.inState(s.TenantID, s.ResponseID, want)
	if err != nil {
		return err
	}
	if _, dup := m.signatures[s.ResponseID]; dup {
		return forms.ErrConflict
	}
	for _, other := range m.signatures {
		if other.TenantID == s.TenantID && s.PortalLinkID != "" && other.PortalLinkID == s.PortalLinkID {
			return forms.ErrConflict
		}
	}
	if in.AnswersSealed != nil {
		sub := in.SubmittedAt
		r.SubmittedAt = &sub
		m.answers[r.ID] = cloneBytes(in.AnswersSealed)
	}
	at := s.SignedAt
	r.Status, r.SignedAt = forms.StatusSigned, &at
	m.responses[r.ID] = r
	m.signatures[s.ResponseID] = s
	m.marks[s.ResponseID] = cloneBytes(in.MarkSealed)
	m.Events = append(m.Events, in.Events...)
	return nil
}

// Signature implements Store.
func (m *MemoryStore) Signature(ctx context.Context, tenantID, responseID string) (forms.Signature, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.signatures[responseID]
	if !ok || s.TenantID != tenantID {
		return forms.Signature{}, nil, forms.ErrNotFound
	}
	return s, cloneBytes(m.marks[responseID]), nil
}

// SetPDF implements Store.
func (m *MemoryStore) SetPDF(ctx context.Context, tenantID, signatureID, documentID, sha256 string, events []audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for rid, s := range m.signatures {
		if s.ID == signatureID && s.TenantID == tenantID {
			if s.PDFDocumentID != "" {
				return forms.ErrConflict
			}
			s.PDFDocumentID, s.PDFSHA256 = documentID, sha256
			m.signatures[rid] = s
			m.Events = append(m.Events, events...)
			return nil
		}
	}
	return forms.ErrNotFound
}

// Void implements Store.
func (m *MemoryStore) Void(ctx context.Context, tenantID, id, by, reason string, at time.Time, events []audit.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.responses[id]
	if !ok || r.TenantID != tenantID {
		return forms.ErrNotFound
	}
	if r.Status == forms.StatusVoided {
		return forms.ErrConflict
	}
	r.Status, r.VoidedBy, r.VoidedAt, r.VoidReason = forms.StatusVoided, by, &at, reason
	m.responses[id] = r
	m.Events = append(m.Events, events...)
	return nil
}

// TamperAnswers replaces a response's sealed answers whatever its state, so a
// test can show Verify catching a changed record.
func (m *MemoryStore) TamperAnswers(id string, sealed []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.answers[id] = cloneBytes(sealed)
}
