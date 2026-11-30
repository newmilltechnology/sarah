//go:build !assembly || m_property

package coreclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

// Property documents, such as a signed lease scanned to one PDF. A large
// document goes over the core's upload path (/v1/uploads) in 1 MiB chunks,
// sealed on the server. All of it is P1: never log it.

// PropertyDocument is a document filed under a property, unit, lease or
// resident. UploadID is set on one sent over the upload path; its file is
// read with OpenUpload.
type PropertyDocument struct {
	ID          string `json:"id"`
	OwnerType   string `json:"owner_type"`
	OwnerID     string `json:"owner_id"`
	Title       string `json:"title"`
	Kind        string `json:"kind"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Erased      bool   `json:"erased"`
	CreatedAt   string `json:"created_at"`
	UploadID    string `json:"upload_id,omitempty"`
}

// MaxUploadBytes is the largest document the server takes over the upload
// path: 50 MiB.
const MaxUploadBytes = 50 << 20

// PropertyDocuments lists the documents filed under one record.
func (c *Client) PropertyDocuments(ctx context.Context, ownerType, ownerID string) ([]PropertyDocument, error) {
	var out []PropertyDocument
	q := url.Values{"owner_type": {ownerType}, "owner_id": {ownerID}}
	return out, c.call(ctx, http.MethodGet, "/v1/property/documents?"+q.Encode(), nil, nil, &out)
}

// GetPropertyDocument reads one document's details. The content of a
// document sent over the upload path is not in the reply.
func (c *Client) GetPropertyDocument(ctx context.Context, id string) (PropertyDocument, error) {
	var out PropertyDocument
	return out, c.call(ctx, http.MethodGet, "/v1/property/documents/"+url.PathEscape(id), nil, nil, &out)
}

type documentUpload struct {
	PropertyDocument
	UploadModule string `json:"upload_module"`
	UploadKind   string `json:"upload_kind"`
	Ref          string `json:"ref"`
}

type uploadStart struct {
	ID         string `json:"id"`
	ChunkBytes int    `json:"chunk_bytes"`
}

// UploadPropertyDocument files data under a record over the upload path:
// it starts the document, sends the file in chunks and finishes it. A
// failure part way leaves the document pending, out of every list; the
// server drops the unfinished upload after a day.
func (c *Client) UploadPropertyDocument(ctx context.Context, ownerType, ownerID, title, kind, contentType string, data []byte) (PropertyDocument, error) {
	if len(data) == 0 || len(data) > MaxUploadBytes {
		return PropertyDocument{}, errors.New("coreclient: document size")
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	var d documentUpload
	if err := c.call(ctx, http.MethodPost, "/v1/property/documents/uploads", map[string]any{"owner_type": ownerType,
		"owner_id": ownerID, "title": title, "kind": kind, "content_type": contentType, "size": len(data), "sha256": hash}, nil, &d); err != nil {
		return PropertyDocument{}, err
	}
	var st uploadStart
	if err := c.call(ctx, http.MethodPost, "/v1/uploads", map[string]any{"module": d.UploadModule, "kind": d.UploadKind,
		"ref": d.Ref, "content_type": contentType, "size": len(data), "sha256": hash}, nil, &st); err != nil {
		return PropertyDocument{}, err
	}
	if st.ID == "" || st.ChunkBytes <= 0 {
		return PropertyDocument{}, errors.New("coreclient: upload: invalid response")
	}
	for n, off := 0, 0; off < len(data); n, off = n+1, off+st.ChunkBytes {
		end := min(off+st.ChunkBytes, len(data))
		if err := c.putChunk(ctx, st.ID, n, data[off:end]); err != nil {
			return PropertyDocument{}, err
		}
	}
	if err := c.call(ctx, http.MethodPost, "/v1/uploads/"+url.PathEscape(st.ID)+"/finish", nil, nil, nil); err != nil {
		return PropertyDocument{}, err
	}
	d.PropertyDocument.UploadID = st.ID
	return d.PropertyDocument, nil
}

// putChunk sends chunk n of an upload as raw bytes.
func (c *Client) putChunk(ctx context.Context, id string, n int, chunk []byte) error {
	if c.token == "" {
		return ErrNotSignedIn
	}
	route := "/v1/uploads/" + url.PathEscape(id) + "/chunks/" + strconv.Itoa(n)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.baseURL+route, bytes.NewReader(chunk))
	if err != nil {
		return errors.New("coreclient: upload chunk")
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.hc.Do(req)
	if err != nil {
		return errors.New("coreclient: upload chunk")
	}
	data, err := readBody(resp)
	if err != nil {
		return err
	}
	if !is2xx(resp.StatusCode) {
		return newAPIError(resp, data)
	}
	return nil
}

// OpenUpload reads a finished upload's file. The caller closes the
// reader; it gives at most MaxUploadBytes.
func (c *Client) OpenUpload(ctx context.Context, id string) (contentType string, body io.ReadCloser, err error) {
	if c.token == "" {
		return "", nil, ErrNotSignedIn
	}
	resp, err := c.do(ctx, http.MethodGet, "/v1/uploads/"+url.PathEscape(id), nil, true)
	if err != nil {
		return "", nil, err
	}
	if !is2xx(resp.StatusCode) {
		data, rerr := readBody(resp)
		if rerr != nil {
			return "", nil, rerr
		}
		return "", nil, newAPIError(resp, data)
	}
	return resp.Header.Get("Content-Type"), readCloser{io.LimitReader(resp.Body, MaxUploadBytes), resp.Body}, nil
}

type readCloser struct {
	io.Reader
	io.Closer
}
