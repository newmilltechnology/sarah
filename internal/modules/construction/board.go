package construction

import (
	"context"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

func (s *Service) noteOf(r NoteRow) (Note, error) {
	out := Note{ID: r.ID, TenantID: r.TenantID, SiteID: r.SiteID, PostedBy: r.PostedBy, PostedAt: r.PostedAt,
		RemovedBy: r.RemovedBy, RemovedAt: r.RemovedAt}
	if err := s.open("note", r.TenantID, r.ID, r.Sealed, &out.Text); err != nil {
		return Note{}, err
	}
	return out, nil
}

// PostNote posts a note on the crew board, for one site or (siteID "")
// every site. Crew. It stays until the office removes it.
func (s *Service) PostNote(ctx context.Context, a authz.Actor, siteID, body string) (Note, error) {
	if !s.crew(a) {
		return Note{}, s.refuse(ctx, a, ObjectNote, "", ErrForbidden)
	}
	if !validOptionalID(siteID) || !text(body, MaxNote, true) {
		return Note{}, ErrInvalid
	}
	if siteID != "" {
		if err := s.activeSite(ctx, a.TenantID, siteID); err != nil {
			return Note{}, err
		}
	}
	id, err := newID()
	if err != nil {
		return Note{}, err
	}
	sealed, err := s.seal("note", a.TenantID, id, body)
	if err != nil {
		return Note{}, err
	}
	r := NoteRow{ID: id, TenantID: a.TenantID, SiteID: siteID, Sealed: sealed, PostedBy: a.UserID, PostedAt: s.now()}
	if err := s.write(ctx, a, ObjectNote, ActPost, id, func(e auditEvent) error { return s.d.Store.InsertNote(ctx, r, e) }); err != nil {
		return Note{}, err
	}
	return s.noteOf(r)
}

// RemoveNote takes a note off the board. Office only; the note is kept
// with who removed it.
func (s *Service) RemoveNote(ctx context.Context, a authz.Actor, id string) error {
	if !s.office(a) {
		return s.refuse(ctx, a, ObjectNote, idOrEmpty(id), ErrForbidden)
	}
	if !ids.IsUUID(id) {
		return ErrNotFound
	}
	if _, err := s.d.Store.GetNote(ctx, a.TenantID, id); err != nil {
		if err == ErrNotFound {
			return ErrNotFound
		}
		return ErrInternal
	}
	at := s.now()
	return s.write(ctx, a, ObjectNote, ActRemove, id, func(e auditEvent) error {
		return s.d.Store.RemoveNote(ctx, a.TenantID, id, a.UserID, at, e)
	})
}

// Board is the crew board for one site, or every site when siteID is "".
// For each site it shows the plan for tomorrow and the crew note of the
// saved logs of that site's latest logged day within BoardDays, every
// hazard still present, and the notes posted. Crew.
func (s *Service) Board(ctx context.Context, a authz.Actor, siteID string) (Board, error) {
	if !s.crew(a) {
		return Board{}, s.refuse(ctx, a, ObjectBoard, "", ErrForbidden)
	}
	if !validOptionalID(siteID) {
		return Board{}, ErrInvalid
	}
	today, err := s.today(ctx, a.TenantID)
	if err != nil {
		return Board{}, err
	}
	t, _ := time.Parse(dateLayout, today)
	rows, err := s.d.Store.Logs(ctx, a.TenantID, LogFilter{SiteID: siteID, Status: LogSaved,
		From: t.AddDate(0, 0, -BoardDays).Format(dateLayout), Limit: MaxListLimit})
	if err != nil {
		return Board{}, ErrInternal
	}
	out := Board{Logs: []BoardLog{}, Hazards: []Hazard{}, Notes: []Note{}}
	latest := map[string]string{} // site -> latest date; rows come newest date first
	for _, r := range rows {
		if d, ok := latest[r.SiteID]; ok && d != r.Date {
			continue
		}
		latest[r.SiteID] = r.Date
		l, err := s.logOf(r)
		if err != nil {
			return Board{}, err
		}
		if l.Text.Tomorrow == "" && l.Text.CrewNote == "" {
			continue
		}
		out.Logs = append(out.Logs, BoardLog{LogID: l.ID, SiteID: l.SiteID, Date: l.Date, AuthorID: l.AuthorID,
			Tomorrow: l.Text.Tomorrow, CrewNote: l.Text.CrewNote})
	}
	hz, err := s.d.Store.PresentHazards(ctx, a.TenantID, siteID)
	if err != nil {
		return Board{}, ErrInternal
	}
	for _, h := range hz {
		x, err := s.hazardOf(h)
		if err != nil {
			return Board{}, err
		}
		out.Hazards = append(out.Hazards, x)
	}
	notes, err := s.d.Store.ActiveNotes(ctx, a.TenantID, siteID)
	if err != nil {
		return Board{}, ErrInternal
	}
	for _, n := range notes {
		x, err := s.noteOf(n)
		if err != nil {
			return Board{}, err
		}
		out.Notes = append(out.Notes, x)
	}
	if err := s.record(ctx, a, ObjectBoard, ActView, idOrEmpty(siteID), OutcomeAllowed); err != nil {
		return Board{}, err
	}
	return out, nil
}
