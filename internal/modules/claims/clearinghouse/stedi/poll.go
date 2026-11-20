package stedi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"newmill-platform/internal/ids"
	"newmill-platform/internal/modules/claims/ack"
	"newmill-platform/internal/modules/claims/claimstore"
	"newmill-platform/internal/modules/claims/clearinghouse"
	"newmill-platform/internal/modules/claims/x835"
)

// Query parameter names on the polling endpoint. startDateTime is from the
// brief; the name of the page-token parameter is unverified (the brief names
// only the response's nextPageToken).
const (
	paramStart     = "startDateTime"
	paramPageToken = "pageToken"
)

// pollPage is the part of a polling page the adapter reads. Field names are
// from the brief (unverified against a live answer), except "items", the
// array's name, which is inferred.
type pollPage struct {
	Items         []pollItem `json:"items"`
	NextPageToken string     `json:"nextPageToken"`
}

type pollItem struct {
	Direction       string `json:"direction"`
	FileExecutionID string `json:"fileExecutionId"`
	X12             struct {
		TransactionSetIdentifier string `json:"transactionSetIdentifier"`
	} `json:"x12"`
	// ProcessedAt orders files in the inbox when present; the field name
	// is inferred and unverified. Without it the poll's start time is used.
	ProcessedAt string `json:"processedAt"`
}

// FetchResult counts what one Fetch did. It holds no file content.
type FetchResult struct {
	Pages    int // polling pages read
	New      int // files new to the inbox
	Statuses int // claim statuses read from the new 277s
	Payments int // claim payments read from the new 835s
}

// Fetch pages through the tenant's transactions from the stored cursor less
// Overlap (or FirstPoll back, on a first poll), keeps the INBOUND 277 and 835
// items, fetches each new file's X12, checks it with the module's 277CA or
// 835 parser, and records the new files and the new cursor in the durable
// inbox in one write. A file the inbox already holds is not fetched again, so
// each file is applied once.
//
// Any failure stops the fetch before the inbox is written: nothing is
// recorded and the cursor does not move, so the next poll tries the same
// window again. A file the parser refuses stops it with CodeInvalidFile.
func (p *Provider) Fetch(ctx context.Context, tenantID string) (FetchResult, error) {
	var res FetchResult
	if !ids.IsUUID(tenantID) {
		return res, clearinghouse.ErrInvalidTenant
	}
	started := p.cfg.Now().UTC()
	cursor, ok, err := p.cfg.Inbox.InboxCursor(ctx, tenantID, ProviderName)
	if err != nil {
		return res, err
	}
	from := started.Add(-p.cfg.FirstPoll)
	if ok {
		from = cursor.Add(-p.cfg.Overlap)
	}

	type want struct {
		id   string
		kind clearinghouse.Kind
		at   time.Time
	}
	var wants []want
	seen := map[string]bool{}
	token := ""
	for {
		if res.Pages >= p.cfg.MaxPages {
			// Stop short of the end: record nothing, so the next poll
			// starts from the same cursor. A backlog this deep needs a
			// larger MaxPages.
			return res, errc(CodeBadResponse)
		}
		q := url.Values{}
		q.Set(paramStart, from.Format(time.RFC3339))
		if token != "" {
			q.Set(paramPageToken, token)
		}
		resp, err := p.send(ctx, tenantID, request{method: http.MethodGet, url: p.cfg.PollURL + "?" + q.Encode()})
		if err != nil {
			return res, err
		}
		res.Pages++
		var page pollPage
		if err := json.Unmarshal(resp.body, &page); err != nil {
			return res, &Error{Code: CodeBadResponse, Status: resp.status}
		}
		for _, it := range page.Items {
			if it.Direction != "INBOUND" {
				continue
			}
			var kind clearinghouse.Kind
			switch it.X12.TransactionSetIdentifier {
			case "277":
				kind = clearinghouse.Kind277CA
			case "835":
				kind = clearinghouse.Kind835
			default:
				continue
			}
			if !externalID(it.FileExecutionID) {
				return res, &Error{Code: CodeBadResponse, Status: resp.status}
			}
			if seen[it.FileExecutionID] {
				continue // several transactions of one file
			}
			seen[it.FileExecutionID] = true
			at, err := time.Parse(time.RFC3339Nano, it.ProcessedAt)
			if err != nil {
				at = started
			}
			wants = append(wants, want{id: it.FileExecutionID, kind: kind, at: at.UTC()})
		}
		if page.NextPageToken == "" || page.NextPageToken == token {
			break
		}
		token = page.NextPageToken
	}

	// The inbox has no lookup by id, so a file seen in an earlier poll (in
	// the overlap window) is fetched again and InboxAdd skips it: it is
	// still applied once, at the cost of one GET.
	var files []claimstore.InboxFile
	for _, w := range wants {
		data, err := p.file(ctx, tenantID, w.id)
		if err != nil {
			return res, err
		}
		switch w.kind {
		case clearinghouse.Kind277CA:
			st, err := ack.Parse277CA(data)
			if err != nil {
				return res, errc(CodeInvalidFile)
			}
			res.Statuses += len(st)
		case clearinghouse.Kind835:
			pay, err := x835.Parse(data)
			if err != nil {
				return res, errc(CodeInvalidFile)
			}
			for _, py := range pay {
				res.Payments += len(py.Claims)
			}
		}
		// Test mode only: every file is a test transaction.
		files = append(files, claimstore.InboxFile{ExternalID: w.id, Kind: string(w.kind), Data: data, ReceivedAt: w.at, Synthetic: true})
	}
	n, err := p.cfg.Inbox.InboxAdd(ctx, tenantID, ProviderName, files, started)
	if err != nil {
		return res, err
	}
	res.New = n
	return res, nil
}

// file fetches one file's X12 by its fileExecutionId. Unverified: whether
// the endpoint answers the raw X12 or JSON. Both are read: a body that
// starts with "ISA" is the X12; otherwise a JSON object whose "x12" (or
// "content") member is a string.
func (p *Provider) file(ctx context.Context, tenantID, id string) ([]byte, error) {
	u := strings.Replace(p.cfg.FileURL, "{id}", url.PathEscape(id), 1)
	resp, err := p.send(ctx, tenantID, request{method: http.MethodGet, url: u})
	if err != nil {
		return nil, err
	}
	body := bytes.TrimSpace(resp.body)
	if bytes.HasPrefix(body, []byte("ISA")) {
		return body, nil
	}
	var v struct {
		X12     *string `json:"x12"`
		Content *string `json:"content"`
	}
	if json.Unmarshal(body, &v) == nil {
		switch {
		case v.X12 != nil && strings.HasPrefix(*v.X12, "ISA"):
			return []byte(*v.X12), nil
		case v.Content != nil && strings.HasPrefix(*v.Content, "ISA"):
			return []byte(*v.Content), nil
		}
	}
	return nil, &Error{Code: CodeBadResponse, Status: resp.status}
}

// externalID reports whether id can be an inbox external id.
func externalID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-') {
			return false
		}
	}
	return true
}

// Acknowledgements implements clearinghouse.Provider: it fetches, then
// hands over the 277CA files not handed over before, oldest first. It never
// returns a 999 (see the package comment). A 277 carries no submission id;
// the service matches its claims by patient control number.
func (p *Provider) Acknowledgements(ctx context.Context, tenantID string) ([]clearinghouse.File, error) {
	return p.take(ctx, tenantID, clearinghouse.Kind277CA)
}

// Remittances implements clearinghouse.Provider: it fetches, then hands over
// the 835 files not handed over before, oldest first.
func (p *Provider) Remittances(ctx context.Context, tenantID string) ([]clearinghouse.File, error) {
	return p.take(ctx, tenantID, clearinghouse.Kind835)
}

func (p *Provider) take(ctx context.Context, tenantID string, kind clearinghouse.Kind) ([]clearinghouse.File, error) {
	if _, err := p.Fetch(ctx, tenantID); err != nil {
		return nil, err
	}
	got, err := p.cfg.Inbox.InboxTake(ctx, tenantID, ProviderName, []string{string(kind)}, p.cfg.Now())
	if err != nil {
		return nil, err
	}
	out := make([]clearinghouse.File, 0, len(got))
	for _, f := range got {
		out = append(out, clearinghouse.File{Kind: kind, Data: f.Data})
	}
	return out, nil
}
