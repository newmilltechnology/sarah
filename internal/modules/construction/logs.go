package construction

import (
	"context"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/ids"
)

// LogInput is a site log's fields. SiteID and Date are fixed once the log
// exists.
type LogInput struct {
	SiteID  string   `json:"site_id"`
	Date    string   `json:"date"`
	Status  string   `json:"status"`
	Weather []string `json:"weather"`
	Text    LogText  `json:"text"`
}

// cleanLog checks a log's status, weather and text, and returns the weather
// without repeats.
func cleanLog(in LogInput) ([]string, bool) {
	if !oneOf(in.Status, []string{LogDraft, LogSaved}) || len(in.Weather) > len(Weather) {
		return nil, false
	}
	seen := map[string]bool{}
	weather := []string{}
	for _, w := range in.Weather {
		if !oneOf(w, Weather) {
			return nil, false
		}
		if !seen[w] {
			seen[w] = true
			weather = append(weather, w)
		}
	}
	t := in.Text
	if len(t.Tools) > MaxTools {
		return nil, false
	}
	for _, x := range t.Tools {
		if !text(x, MaxShort, true) {
			return nil, false
		}
	}
	// Work done is required once the log is saved, as in the crew portal.
	ok := text(t.OnSite, MaxLong, false) && text(t.Work, MaxLong, in.Status == LogSaved) &&
		text(t.Materials, MaxLong, false) && text(t.Visitors, MaxLong, false) && text(t.Delays, MaxLong, false) &&
		text(t.Tomorrow, MaxLong, false) && text(t.CrewNote, MaxLong, false)
	return weather, ok
}

func (s *Service) logOf(r LogRow) (Log, error) {
	out := Log{ID: r.ID, TenantID: r.TenantID, SiteID: r.SiteID, Date: r.Date, AuthorID: r.AuthorID, Status: r.Status,
		Weather: append([]string{}, r.Weather...), Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	if err := s.open("log", r.TenantID, r.ID, r.Sealed, &out.Text); err != nil {
		return Log{}, err
	}
	if out.Text.Tools == nil {
		out.Text.Tools = []string{}
	}
	return out, nil
}

// mayReadLog is the rule on one log: its author always; the office once it
// is saved. A draft is its author's alone.
func (s *Service) mayReadLog(a authz.Actor, r LogRow) bool {
	if !s.crew(a) {
		return false
	}
	return r.AuthorID == a.UserID || (s.office(a) && r.Status == LogSaved)
}

func (s *Service) getLog(ctx context.Context, tenantID, id string) (LogRow, error) {
	if !ids.IsUUID(id) {
		return LogRow{}, ErrNotFound
	}
	r, err := s.d.Store.GetLog(ctx, tenantID, id)
	if err != nil {
		if err == ErrNotFound {
			return LogRow{}, ErrNotFound
		}
		return LogRow{}, ErrInternal
	}
	return r, nil
}

// CreateLog files the caller's log for a site and day, as a draft or
// saved. Crew.
func (s *Service) CreateLog(ctx context.Context, a authz.Actor, in LogInput) (Log, error) {
	if !s.crew(a) {
		return Log{}, s.refuse(ctx, a, ObjectLog, "", ErrForbidden)
	}
	weather, ok := cleanLog(in)
	if !ok || !ids.IsUUID(in.SiteID) {
		return Log{}, ErrInvalid
	}
	if err := s.dateOK(ctx, a.TenantID, in.Date); err != nil {
		return Log{}, err
	}
	if err := s.activeSite(ctx, a.TenantID, in.SiteID); err != nil {
		return Log{}, err
	}
	id, err := newID()
	if err != nil {
		return Log{}, err
	}
	sealed, err := s.seal("log", a.TenantID, id, in.Text)
	if err != nil {
		return Log{}, err
	}
	now := s.now()
	r := LogRow{ID: id, TenantID: a.TenantID, SiteID: in.SiteID, Date: in.Date, AuthorID: a.UserID, Status: in.Status,
		Weather: weather, Sealed: sealed, Version: 1, CreatedAt: now, UpdatedAt: now}
	if err := s.write(ctx, a, ObjectLog, ActCreate, id, func(e auditEvent) error { return s.d.Store.InsertLog(ctx, r, e) }); err != nil {
		return Log{}, err
	}
	return s.logOf(r)
}

// UpdateLog changes the caller's own log. version is the version the
// caller last read; a stale one is a conflict. A saved log stays saved, and
// its text before the edit is kept as a revision. Only the author edits.
func (s *Service) UpdateLog(ctx context.Context, a authz.Actor, id string, version int, in LogInput) (Log, error) {
	if !s.crew(a) {
		return Log{}, s.refuse(ctx, a, ObjectLog, idOrEmpty(id), ErrForbidden)
	}
	r, err := s.getLog(ctx, a.TenantID, id)
	if err != nil {
		return Log{}, err
	}
	if r.AuthorID != a.UserID {
		if s.mayReadLog(a, r) {
			return Log{}, s.refuse(ctx, a, ObjectLog, id, ErrForbidden)
		}
		return Log{}, s.refuse(ctx, a, ObjectLog, id, ErrNotFound)
	}
	if (in.SiteID != "" && in.SiteID != r.SiteID) || (in.Date != "" && in.Date != r.Date) {
		return Log{}, ErrInvalid
	}
	weather, ok := cleanLog(in)
	if !ok || (r.Status == LogSaved && in.Status != LogSaved) {
		return Log{}, ErrInvalid
	}
	if version != r.Version {
		return Log{}, ErrConflict
	}
	var rev *RevisionRow
	if r.Status == LogSaved {
		// The old sealed text is kept as it is: its aad is the log's.
		rev = &RevisionRow{TenantID: r.TenantID, LogID: r.ID, Version: r.Version, Weather: r.Weather, Sealed: r.Sealed,
			EditedBy: a.UserID, EditedAt: s.now()}
	}
	sealed, err := s.seal("log", a.TenantID, id, in.Text)
	if err != nil {
		return Log{}, err
	}
	r.Status, r.Weather, r.Sealed, r.Version, r.UpdatedAt = in.Status, weather, sealed, r.Version+1, s.now()
	if err := s.write(ctx, a, ObjectLog, ActUpdate, id, func(e auditEvent) error { return s.d.Store.UpdateLog(ctx, r, rev, e) }); err != nil {
		return Log{}, err
	}
	return s.logOf(r)
}

// Log returns one log to its author, or to the office once saved.
func (s *Service) Log(ctx context.Context, a authz.Actor, id string) (Log, error) {
	if !s.crew(a) {
		return Log{}, s.refuse(ctx, a, ObjectLog, idOrEmpty(id), ErrForbidden)
	}
	r, err := s.getLog(ctx, a.TenantID, id)
	if err != nil {
		return Log{}, err
	}
	if !s.mayReadLog(a, r) {
		return Log{}, s.refuse(ctx, a, ObjectLog, id, ErrNotFound)
	}
	if err := s.record(ctx, a, ObjectLog, ActView, id, OutcomeAllowed); err != nil {
		return Log{}, err
	}
	return s.logOf(r)
}

// Logs lists logs. A crew member sees their own; the office sees every
// saved log and its own drafts.
func (s *Service) Logs(ctx context.Context, a authz.Actor, f LogFilter) ([]Log, error) {
	if !s.crew(a) {
		return nil, s.refuse(ctx, a, ObjectLog, "", ErrForbidden)
	}
	if !validOptionalID(f.SiteID) || !validOptionalID(f.AuthorID) || !validFilterDate(f.From) || !validFilterDate(f.To) ||
		(f.Status != "" && !oneOf(f.Status, []string{LogDraft, LogSaved})) {
		return nil, ErrInvalid
	}
	if !s.office(a) {
		f.AuthorID = a.UserID
	}
	if f.Limit <= 0 || f.Limit > MaxListLimit {
		f.Limit = MaxListLimit
	}
	rows, err := s.d.Store.Logs(ctx, a.TenantID, f)
	if err != nil {
		return nil, ErrInternal
	}
	out := []Log{}
	for _, r := range rows {
		if !s.mayReadLog(a, r) {
			continue
		}
		l, err := s.logOf(r)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	if err := s.record(ctx, a, ObjectLog, ActList, "", OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}

// Revisions are a log's earlier saved versions, oldest first, for its
// author and the office.
func (s *Service) Revisions(ctx context.Context, a authz.Actor, id string) ([]Revision, error) {
	if !s.crew(a) {
		return nil, s.refuse(ctx, a, ObjectLog, idOrEmpty(id), ErrForbidden)
	}
	r, err := s.getLog(ctx, a.TenantID, id)
	if err != nil {
		return nil, err
	}
	if !s.mayReadLog(a, r) {
		return nil, s.refuse(ctx, a, ObjectLog, id, ErrNotFound)
	}
	rows, err := s.d.Store.Revisions(ctx, a.TenantID, id)
	if err != nil {
		return nil, ErrInternal
	}
	out := []Revision{}
	for _, rv := range rows {
		x := Revision{LogID: rv.LogID, Version: rv.Version, Weather: append([]string{}, rv.Weather...), EditedBy: rv.EditedBy, EditedAt: rv.EditedAt}
		if err := s.open("log", rv.TenantID, rv.LogID, rv.Sealed, &x.Text); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	if err := s.record(ctx, a, ObjectLog, ActHistory, id, OutcomeAllowed); err != nil {
		return nil, err
	}
	return out, nil
}

// LogExists is the documents owner check for a log's photos.
func (s *Service) LogExists(ctx context.Context, tenantID, id string) error {
	_, err := s.getLog(ctx, tenantID, id)
	return err
}

// MayReadLog lets whoever may read a log see its photos.
func (s *Service) MayReadLog(ctx context.Context, a authz.Actor, id string) error {
	r, err := s.getLog(ctx, a.TenantID, id)
	if err != nil {
		return err
	}
	if !s.mayReadLog(a, r) {
		return ErrNotFound
	}
	return nil
}

// MayWriteLog lets a log's author add its photos.
func (s *Service) MayWriteLog(ctx context.Context, a authz.Actor, id string) error {
	r, err := s.getLog(ctx, a.TenantID, id)
	if err != nil {
		return err
	}
	if !s.crew(a) || r.AuthorID != a.UserID {
		return ErrForbidden
	}
	return nil
}
