package propapi

import (
	"net/http"
	"time"

	"newmill-platform/internal/authz"
	"newmill-platform/internal/modules/property"
	"newmill-platform/internal/modules/property/propsvc"
)

// --- photos and videos of a request. The bytes go through the core's
// /v1/uploads path with the media id as the ref; these routes make the
// media row first and list the finished ones.

// MediaJSON is one photo or video on the wire. The file is read at
// /v1/uploads/{upload_id}.
type MediaJSON struct {
	ID          string    `json:"id"`
	RequestID   string    `json:"request_id"`
	Kind        string    `json:"kind"`
	Phase       string    `json:"phase"`
	Latitude    *float64  `json:"latitude,omitempty"`
	Longitude   *float64  `json:"longitude,omitempty"`
	AccuracyM   *float64  `json:"accuracy_m,omitempty"`
	UploadID    string    `json:"upload_id,omitempty"`
	UploadKind  string    `json:"upload_kind"`
	SHA256      string    `json:"sha256,omitempty"`
	Size        int64     `json:"size,omitempty"`
	ContentType string    `json:"content_type,omitempty"`
	ReceivedAt  string    `json:"received_at,omitempty"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}

func mediaJSON(m property.Media) MediaJSON {
	out := MediaJSON{ID: m.ID, RequestID: m.RequestID, Kind: string(m.Kind), Phase: string(m.Phase), UploadID: m.UploadID,
		UploadKind: propsvc.KindRequestPhoto, SHA256: m.SHA256, Size: m.Size, ContentType: m.ContentType, CreatedBy: m.CreatedBy, CreatedAt: m.CreatedAt}
	if m.Kind == property.Video {
		out.UploadKind = propsvc.KindRequestVideo
	}
	if m.Location != nil {
		lat, lon, acc := m.Location.Latitude, m.Location.Longitude, m.Location.AccuracyM
		out.Latitude, out.Longitude, out.AccuracyM = &lat, &lon, &acc
	}
	if m.ReceivedAt != nil {
		out.ReceivedAt = m.ReceivedAt.UTC().Format(time.RFC3339)
	}
	return out
}

type mediaBody struct {
	Kind      string   `json:"kind"`
	Phase     string   `json:"phase"`
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
	AccuracyM *float64 `json:"accuracy_m"`
}

func (b mediaBody) input() (propsvc.MediaInput, bool) {
	in := propsvc.MediaInput{Kind: property.MediaKind(b.Kind), Phase: property.Phase(b.Phase)}
	if (b.Latitude == nil) != (b.Longitude == nil) || b.Latitude == nil && b.AccuracyM != nil {
		return in, false
	}
	if b.Latitude != nil {
		in.Location = &property.Location{Latitude: *b.Latitude, Longitude: *b.Longitude}
		if b.AccuracyM != nil {
			in.Location.AccuracyM = *b.AccuracyM
		}
	}
	return in, true
}

// mediaStart serves both POST /requests/{id}/media (the administrator) and
// POST /jobs/{id}/media (a field worker's own job); the service decides.
func (a *api) mediaStart(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body mediaBody
	if !readJSON(w, r, smallBody, &body) {
		return
	}
	in, ok := body.input()
	if !ok {
		badRequest(w)
		return
	}
	m, err := a.svc.StartMedia(r.Context(), actor, id, in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, mediaJSON(m))
}

func (a *api) mediaList(w http.ResponseWriter, r *http.Request, actor authz.Actor) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	list, err := a.svc.RequestMedia(r.Context(), actor, id)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]MediaJSON, 0, len(list))
	for _, m := range list {
		out = append(out, mediaJSON(m))
	}
	writeJSON(w, http.StatusOK, out)
}
