package construction

import (
	"context"
	"strings"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// SiteInput is a site's editable fields. The office sets all of them; a
// crew member adding a site gives its name only.
type SiteInput struct {
	Name       string   `json:"name"`
	Status     string   `json:"status"`
	CustomerID string   `json:"customer_id"`
	Info       SiteInfo `json:"info"`
}

func infoOK(i SiteInfo) bool {
	return text(i.Address, MaxShort, false) && text(i.GPS, MaxShort, false) && text(i.Hospital, MaxShort, false) &&
		text(i.HospitalAddress, MaxShort, false) && text(i.HospitalPhone, MaxShort, false) &&
		text(i.Cell, MaxShort, false) && text(i.Notes, MaxLong, false)
}

func (s *Service) siteOf(r SiteRow) (Site, error) {
	out := Site{ID: r.ID, TenantID: r.TenantID, Name: r.Name, Status: r.Status, CustomerID: r.CustomerID,
		Leads: append([]Lead{}, r.Leads...), CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	if err := s.open("site", r.TenantID, r.ID, r.Sealed, &out.Info); err != nil {
		return Site{}, err
	}
	return out, nil
}

func (s *Service) getSite(ctx context.Context, tenantID, id string) (SiteRow, error) {
	if !ids.IsUUID(id) {
		return SiteRow{}, ErrNotFound
	}
	r, err := s.d.Store.GetSite(ctx, tenantID, id)
	if err != nil {
		if err == ErrNotFound {
			return SiteRow{}, ErrNotFound
		}
		return SiteRow{}, ErrInternal
	}
	return r, nil
}

// activeSite is a site records may be filed on.
func (s *Service) activeSite(ctx context.Context, tenantID, id string) error {
	r, err := s.getSite(ctx, tenantID, id)
	if err != nil {
		if err == ErrNotFound {
			return ErrInvalid
		}
		return err
	}
	if r.Status != SiteActive {
		return ErrInvalid
	}
	return nil
}

// CreateSite adds a job site. A crew member may add one by name; only the
// office sets its customer and emergency information.
func (s *Service) CreateSite(ctx context.Context, a authz.Actor, in SiteInput) (Site, error) {
	if !s.crew(a) {
		return Site{}, s.refuse(ctx, a, ObjectSite, "", ErrForbidden)
	}
	in.Name = strings.TrimSpace(in.Name)
	if !text(in.Name, MaxName, true) || !validOptionalID(in.CustomerID) || !infoOK(in.Info) {
		return Site{}, ErrInvalid
	}
	if !s.office(a) && (in.CustomerID != "" || in.Info != (SiteInfo{})) {
		return Site{}, s.refuse(ctx, a, ObjectSite, "", ErrForbidden)
	}
	id, err := newID()
	if err != nil {
		return Site{}, err
	}
	sealed, err := s.seal("site", a.TenantID, id, in.Info)
	if err != nil {
		return Site{}, err
	}
	now := s.now()
	r := SiteRow{ID: id, TenantID: a.TenantID, Name: in.Name, Status: SiteActive, CustomerID: in.CustomerID, Sealed: sealed,
		CreatedBy: a.UserID, CreatedAt: now, UpdatedAt: now}
	if err := s.write(ctx, a, ObjectSite, ActCreate, id, func(e auditEvent) error { return s.d.Store.InsertSite(ctx, r, e) }); err != nil {
		return Site{}, err
	}
	return s.siteOf(r)
}

// UpdateSite changes a site's name, status, customer and emergency
// information. Office only.
func (s *Service) UpdateSite(ctx context.Context, a authz.Actor, id string, in SiteInput) (Site, error) {
	if !s.office(a) {
		return Site{}, s.refuse(ctx, a, ObjectSite, idOrEmpty(id), ErrForbidden)
	}
	in.Name = strings.TrimSpace(in.Name)
	if !text(in.Name, MaxName, true) || !oneOf(in.Status, []string{SiteActive, SiteClosed}) || !validOptionalID(in.CustomerID) || !infoOK(in.Info) {
		return Site{}, ErrInvalid
	}
	r, err := s.getSite(ctx, a.TenantID, id)
	if err != nil {
		return Site{}, err
	}
	sealed, err := s.seal("site", a.TenantID, id, in.Info)
	if err != nil {
		return Site{}, err
	}
	r.Name, r.Status, r.CustomerID, r.Sealed, r.UpdatedAt = in.Name, in.Status, in.CustomerID, sealed, s.now()
	if err := s.write(ctx, a, ObjectSite, ActUpdate, id, func(e auditEvent) error { return s.d.Store.UpdateSite(ctx, r, e) }); err != nil {
		return Site{}, err
	}
	return s.siteOf(r)
}

// SetLeads replaces a site's supervisors and safety representatives.
// Office only.
func (s *Service) SetLeads(ctx context.Context, a authz.Actor, id string, leads []Lead) (Site, error) {
	if !s.office(a) {
		return Site{}, s.refuse(ctx, a, ObjectSite, idOrEmpty(id), ErrForbidden)
	}
	if len(leads) > MaxPeople {
		return Site{}, ErrInvalid
	}
	seen := map[Lead]bool{}
	clean := []Lead{}
	for _, l := range leads {
		if !ids.IsUUID(l.UserID) || !oneOf(l.Position, []string{PositionSupervisor, PositionSafetyRep}) {
			return Site{}, ErrInvalid
		}
		if !seen[l] {
			seen[l] = true
			clean = append(clean, l)
		}
	}
	r, err := s.getSite(ctx, a.TenantID, id)
	if err != nil {
		return Site{}, err
	}
	r.Leads, r.UpdatedAt = clean, s.now()
	if err := s.write(ctx, a, ObjectSite, ActLeads, id, func(e auditEvent) error { return s.d.Store.UpdateSite(ctx, r, e) }); err != nil {
		return Site{}, err
	}
	return s.siteOf(r)
}

// Site returns one site, with its emergency information. Crew.
func (s *Service) Site(ctx context.Context, a authz.Actor, id string) (Site, error) {
	if !s.crew(a) {
		return Site{}, s.refuse(ctx, a, ObjectSite, idOrEmpty(id), ErrForbidden)
	}
	r, err := s.getSite(ctx, a.TenantID, id)
	if err != nil {
		return Site{}, err
	}
	return s.siteOf(r)
}

// Sites lists every site, by name. Crew.
func (s *Service) Sites(ctx context.Context, a authz.Actor) ([]Site, error) {
	if !s.crew(a) {
		return nil, s.refuse(ctx, a, ObjectSite, "", ErrForbidden)
	}
	rows, err := s.d.Store.Sites(ctx, a.TenantID)
	if err != nil {
		return nil, ErrInternal
	}
	out := make([]Site, 0, len(rows))
	for _, r := range rows {
		site, err := s.siteOf(r)
		if err != nil {
			return nil, err
		}
		out = append(out, site)
	}
	return out, nil
}

// isLead reports whether userID holds a position on the site.
func isLead(r SiteRow, userID string) bool {
	for _, l := range r.Leads {
		if l.UserID == userID {
			return true
		}
	}
	return false
}

func idOrEmpty(id string) string {
	if ids.IsUUID(id) {
		return id
	}
	return ""
}

// SiteExists is the documents and forms owner check for a site.
func (s *Service) SiteExists(ctx context.Context, tenantID, id string) error {
	_, err := s.getSite(ctx, tenantID, id)
	return err
}

// MayReadSite lets the crew read a site's files and forms.
func (s *Service) MayReadSite(ctx context.Context, a authz.Actor, id string) error {
	if !s.crew(a) {
		return ErrForbidden
	}
	return s.SiteExists(ctx, a.TenantID, id)
}

// MayWriteSite lets the crew add a site's files and forms (a crew
// member's orientation sign-off is filed on the site).
func (s *Service) MayWriteSite(ctx context.Context, a authz.Actor, id string) error {
	return s.MayReadSite(ctx, a, id)
}
