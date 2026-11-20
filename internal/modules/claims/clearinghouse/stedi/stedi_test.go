package stedi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"newmill-platform/internal/modules/claims"
	"newmill-platform/internal/modules/claims/ack"
	"newmill-platform/internal/modules/claims/claimfixtures"
	"newmill-platform/internal/modules/claims/claimstore"
	"newmill-platform/internal/modules/claims/clearinghouse"
	"newmill-platform/internal/modules/claims/clearinghouse/fakech"
	"newmill-platform/internal/modules/claims/x12"
	"newmill-platform/internal/modules/claims/x835"
	"newmill-platform/internal/modules/claims/x837"
)

const (
	tenant      = claimfixtures.TenantID
	submitPath  = "/2024-04-01/change/medicalnetwork/professionalclaims/v3/raw-x12-submission"
	pollPath    = "/2023-08-01/polling/transactions"
	filePrefix  = "/synth-files/"
	fileSuffix  = "/input"
	synthPHI    = "SYNTHCLIENT JORDAN"
	synthDetail = "TA1 SYNTH interchange usage indicator"
)

var ctx = context.Background()

// testKey is generated per run; it is never a real key.
var testKey = func() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "SYNTH_TEST_KEY_" + hex.EncodeToString(b)
}()

// standIn is the local stand-in for Stedi. It records what it was sent and
// answers from a plan.
type standIn struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	plan       []int // statuses for the next submissions; 200 when empty
	submits    []string
	idemKeys   []string
	polls      []string // startDateTime of each poll
	pageTokens []string
	pages      []string // JSON pages; page i is answered for token "p<i>"
	files      map[string]string
	fileGets   int
	badAuth    int
	errorsIn2x bool
}

func newStandIn(t *testing.T) *standIn {
	s := &standIn{t: t, files: map[string]string{}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *standIn) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != testKey {
		s.badAuth++
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case r.URL.Path == submitPath:
		s.submit(w, r)
	case r.URL.Path == pollPath:
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		start := r.URL.Query().Get("startDateTime")
		if _, err := time.Parse(time.RFC3339, start); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.polls = append(s.polls, start)
		tok := r.URL.Query().Get("pageToken")
		s.pageTokens = append(s.pageTokens, tok)
		i := 0
		if tok != "" {
			if _, err := fmtSscan(tok, &i); err != nil || i >= len(s.pages) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		if len(s.pages) == 0 {
			io.WriteString(w, `{"items":[]}`)
			return
		}
		io.WriteString(w, s.pages[i])
	case strings.HasPrefix(r.URL.Path, filePrefix) && strings.HasSuffix(r.URL.Path, fileSuffix):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, filePrefix), fileSuffix)
		s.fileGets++
		data, ok := s.files[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		io.WriteString(w, data)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func fmtSscan(tok string, i *int) (int, error) {
	if !strings.HasPrefix(tok, "p") {
		return 0, io.EOF
	}
	n := 0
	for _, c := range tok[1:] {
		if c < '0' || c > '9' {
			return 0, io.EOF
		}
		n = n*10 + int(c-'0')
	}
	*i = n
	return 1, nil
}

func (s *standIn) submit(w http.ResponseWriter, r *http.Request) {
	t := s.t
	if r.Method != http.MethodPost {
		t.Errorf("submit method %s", r.Method)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("submit Content-Type %q", ct)
	}
	idem := r.Header.Get("Idempotency-Key")
	if len(idem) < 1 || len(idem) > 255 {
		t.Errorf("Idempotency-Key length %d", len(idem))
	}
	s.idemKeys = append(s.idemKeys, idem)
	var body map[string]any
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&body); err != nil {
		t.Errorf("submit body is not JSON")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	x, ok := body["x12"].(string)
	if !ok || len(body) != 1 || !strings.HasPrefix(x, "ISA") {
		t.Errorf("submit body shape: %d members, x12 string %v", len(body), ok)
	}
	s.submits = append(s.submits, x)
	ic, err := x12.Parse([]byte(x))
	if err != nil || ic.ISA.El(15) != "T" {
		// Stedi's documented answer to a test key without ISA15 "T".
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"message":"`+synthDetail+`","meta":{"traceId":"synth-trace-400"}}`)
		return
	}
	status := http.StatusOK
	if len(s.plan) > 0 {
		status, s.plan = s.plan[0], s.plan[1:]
	}
	switch status {
	case http.StatusOK:
		errs := `[]`
		if s.errorsIn2x {
			errs = `[{"description":"` + synthPHI + ` member not found"}]`
		}
		io.WriteString(w, `{"status":"SUCCESS","httpStatusCode":"200 OK","controlNumber":"000000001","errors":`+errs+
			`,"meta":{"traceId":"synth-trace-1"},"payer":{"payerName":"`+synthPHI+`"},"x12":"ISA*SYNTH"}`)
	case http.StatusTooManyRequests:
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(status)
	case http.StatusBadRequest:
		w.WriteHeader(status)
		io.WriteString(w, `{"message":"`+synthDetail+` `+synthPHI+`"}`)
	default:
		w.WriteHeader(status)
		io.WriteString(w, `{"message":"`+synthPHI+`"}`)
	}
}

type env struct {
	si     *standIn
	p      *Provider
	inbox  *claimstore.MemoryStore
	now    time.Time
	sleeps []time.Duration
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{si: newStandIn(t), inbox: claimstore.NewMemoryStore(), now: time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)}
	p, err := New(Config{
		SubmitURL: e.si.srv.URL + submitPath,
		PollURL:   e.si.srv.URL + pollPath,
		FileURL:   e.si.srv.URL + filePrefix + "{id}" + fileSuffix,
		Mode:      ModeTest,
		Client:    &http.Client{Timeout: 5 * time.Second},
		Keys:      TestKeySource(testKey),
		Inbox:     e.inbox,
		Now:       func() time.Time { return e.now },
		Sleep: func(ctx context.Context, d time.Duration) error {
			e.sleeps = append(e.sleeps, d)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.p = p
	return e
}

// interchange writes the fixtures' claim as an 837P; production sets ISA15.
func interchange(t *testing.T, control int, production bool) []byte {
	t.Helper()
	c := claimfixtures.Claim()
	b := x837.Batch{
		Envelope: x12.Envelope{Separators: x12.DefaultSeparators, SenderQualifier: "ZZ", SenderID: "SYNTHCLINIC",
			ReceiverQualifier: "ZZ", ReceiverID: "SYNTHSTEDI", AppSenderCode: "SYNTHCLINIC", AppReceiverCode: "SYNTHSTEDI",
			InterchangeControl: control, GroupControl: control, At: time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC),
			Production: production},
		Submitter:       x837.Submitter{Name: "SYNTH COUNSELING LLC", ID: "SYNTHCLINIC", ContactName: "SYNTH", Phone: "5555550100"},
		Receiver:        x837.Receiver{Name: "SYNTH STEDI", ID: "SYNTHSTEDI"},
		FirstSetControl: 1,
		Items: []x837.Item{{
			Claim:         c,
			Billing:       x837.BillingProvider{OrgName: "SYNTH COUNSELING LLC", TaxID: "000000001", Address: x837.Address{Line1: "1 SYNTH WAY", City: "SYNTHVILLE", State: "MN", Zip: "55401"}},
			RenderingName: x837.Name{Last: "SYNTHCLINICIAN", First: "ALEX"},
			Subscriber:    x837.Person{Last: "SYNTHCLIENT", First: "JORDAN", DateOfBirth: claimfixtures.Date(1990, 1, 1), Sex: "U"},
			Payer:         x837.Payer{Name: claimfixtures.PayerName},
		}},
	}
	data, err := x837.Generate(b)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// returned runs the module's fake clearinghouse on an 837 to get its own
// synthetic 277CA and 835 for that claim.
func returned(t *testing.T) (a277, a835 []byte) {
	t.Helper()
	f := fakech.New(fakech.Options{})
	if _, err := f.Submit(ctx, tenant, interchange(t, 7, false)); err != nil {
		t.Fatal(err)
	}
	acks, _ := f.Acknowledgements(ctx, tenant)
	for _, a := range acks {
		if a.Kind == clearinghouse.Kind277CA {
			a277 = a.Data
		}
	}
	remits, _ := f.Remittances(ctx, tenant)
	if a277 == nil || len(remits) != 1 {
		t.Fatal("fake returned no 277CA or 835")
	}
	return a277, remits[0].Data
}

// captureLogs sends the standard and slog default loggers to a buffer for
// the test, so it can check the key never reaches a log.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	oldOut, oldSlog := log.Writer(), slog.Default()
	log.SetOutput(&buf)
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { log.SetOutput(oldOut); slog.SetDefault(oldSlog) })
	return &buf
}

// clean checks an error holds neither the key nor content of a body.
func clean(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	for _, s := range []string{testKey, "SYNTH", "TA1", "ISA"} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("error %q holds %q", err.Error(), s)
		}
	}
}

func TestNewRefusesProductionAndUnsafeConfig(t *testing.T) {
	good := Config{SubmitURL: "https://synth.invalid/a", PollURL: "https://synth.invalid/b", FileURL: "https://synth.invalid/c/{id}",
		Mode: ModeTest, Client: &http.Client{Timeout: time.Second}, Keys: TestKeySource(testKey), Inbox: claimstore.NewMemoryStore()}
	if _, err := New(good); err != nil {
		t.Fatalf("good config: %v", err)
	}
	prod := good
	prod.Mode = ModeProduction
	if _, err := New(prod); CodeOf(err) != CodeProductionRefused {
		t.Fatalf("production mode: %v", err)
	}
	for name, mut := range map[string]func(*Config){
		"no mode":           func(c *Config) { c.Mode = "" },
		"plain http remote": func(c *Config) { c.SubmitURL = "http://synth.invalid/a" },
		"query in poll url": func(c *Config) { c.PollURL = "https://synth.invalid/b?x=1" },
		"user info":         func(c *Config) { c.PollURL = "https://u:p@synth.invalid/b" },
		"no id placeholder": func(c *Config) { c.FileURL = "https://synth.invalid/c" },
		"no client timeout": func(c *Config) { c.Client = &http.Client{} },
		"no keys":           func(c *Config) { c.Keys = nil },
		"no inbox":          func(c *Config) { c.Inbox = nil },
	} {
		c := good
		mut(&c)
		if _, err := New(c); CodeOf(err) != CodeConfig {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSubmitSendsTheDocumentedRequest(t *testing.T) {
	logs := captureLogs(t)
	e := newEnv(t)
	data := interchange(t, 1, false)
	sub, err := e.p.Submit(ctx, tenant, data)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if want := IdempotencyKey(tenant, "000000001"); sub != want || len(e.si.idemKeys) != 1 || e.si.idemKeys[0] != want {
		t.Fatalf("submission id %q, keys sent %v", sub, e.si.idemKeys)
	}
	if len(e.si.submits) != 1 || e.si.submits[0] != string(data) {
		t.Fatal("the 837 was not sent as the x12 member, byte for byte")
	}
	if e.si.badAuth != 0 {
		t.Fatal("a request lacked the key")
	}
	// Same tenant and ISA13: same key. Another tenant: another key.
	if IdempotencyKey(tenant, "000000001") != sub || IdempotencyKey(claimfixtures.OtherTenant, "000000001") == sub ||
		strings.Contains(sub, tenant) {
		t.Fatal("idempotency key is not per tenant and interchange, or holds the tenant id")
	}
	if strings.Contains(logs.String(), testKey) {
		t.Fatal("the key reached a log")
	}
	if logs.Len() != 0 {
		t.Fatal("the adapter logged")
	}
}

func TestSubmitRefusesBeforeSending(t *testing.T) {
	e := newEnv(t)
	if _, err := e.p.Submit(ctx, tenant, interchange(t, 2, true)); CodeOf(err) != CodeNotTestInterchange {
		t.Fatalf("ISA15 P in test mode: %v", err)
	}
	if _, err := e.p.Submit(ctx, "SYNTH-not-a-uuid", interchange(t, 2, false)); err != clearinghouse.ErrInvalidTenant {
		t.Fatalf("bad tenant: %v", err)
	}
	if _, err := e.p.Submit(ctx, tenant, []byte("SYNTH not x12")); x12.CodeOf(err) == "" {
		t.Fatalf("unreadable file: %v", err)
	}
	// A 277 is not an 837P.
	a277, _ := returned(t)
	if _, err := e.p.Submit(ctx, tenant, a277); CodeOf(err) != CodeUnsupported {
		t.Fatalf("not an 837P: %v", err)
	}
	if len(e.si.submits) != 0 {
		t.Fatalf("%d requests sent for refused files", len(e.si.submits))
	}
}

func TestSubmitStandInAnswers400WithTA1(t *testing.T) {
	// The adapter refuses ISA15 "P" itself, so the stand-in's documented
	// 400 is reached by sending around that check: a raw send of the
	// production interchange, then the adapter's mapping of the same answer.
	e := newEnv(t)
	body, _ := json.Marshal(map[string]string{"x12": string(interchange(t, 3, true))})
	req, _ := http.NewRequest(http.MethodPost, e.si.srv.URL+submitPath, bytes.NewReader(body))
	req.Header.Set("Authorization", testKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "SYNTH-raw")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "TA1") {
		t.Fatalf("stand-in answered %d", resp.StatusCode)
	}

	e.si.plan = []int{http.StatusBadRequest}
	_, err = e.p.Submit(ctx, tenant, interchange(t, 3, false))
	var se *Error
	if CodeOf(err) != CodeRejected || !errorsAs(err, &se) || se.Status != 400 {
		t.Fatalf("400: %v", err)
	}
	clean(t, err)
	if len(e.si.submits) != 2 {
		t.Fatalf("a 400 was retried: %d submissions", len(e.si.submits))
	}
}

func errorsAs(err error, se **Error) bool {
	e, ok := err.(*Error)
	*se = e
	return ok
}

func TestSubmitMapsAndDoesNotRetry4xx(t *testing.T) {
	for _, c := range []struct {
		status int
		code   Code
	}{
		{http.StatusForbidden, CodeForbidden},
		{http.StatusNotFound, CodeNotFound},
		{http.StatusUnprocessableEntity, CodeRejected},
	} {
		e := newEnv(t)
		e.si.plan = []int{c.status}
		_, err := e.p.Submit(ctx, tenant, interchange(t, 4, false))
		if CodeOf(err) != c.code {
			t.Errorf("%d: %v", c.status, err)
		}
		clean(t, err)
		if len(e.si.submits) != 1 {
			t.Errorf("%d was retried: %d submissions", c.status, len(e.si.submits))
		}
	}
	// A wrong key is a 401, not retried.
	e := newEnv(t)
	e.p.cfg.Keys = TestKeySource("SYNTH_WRONG_KEY")
	if _, err := e.p.Submit(ctx, tenant, interchange(t, 4, false)); CodeOf(err) != CodeUnauthorized || e.si.badAuth != 1 {
		t.Fatalf("wrong key: %v, %d tries", err, e.si.badAuth)
	} else {
		clean(t, err)
	}
	// No key: nothing is sent.
	e.p.cfg.Keys = TestKeySource("")
	if _, err := e.p.Submit(ctx, tenant, interchange(t, 4, false)); CodeOf(err) != CodeKeyUnavailable || e.si.badAuth != 1 {
		t.Fatalf("no key: %v", err)
	}
}

func TestSubmitRetriesWithTheSameKey(t *testing.T) {
	for _, first := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		e := newEnv(t)
		e.si.plan = []int{first, http.StatusOK}
		sub, err := e.p.Submit(ctx, tenant, interchange(t, 5, false))
		if err != nil {
			t.Fatalf("%d then 200: %v", first, err)
		}
		if len(e.si.idemKeys) != 2 || e.si.idemKeys[0] != e.si.idemKeys[1] || e.si.idemKeys[0] != sub {
			t.Fatalf("%d then 200: keys %v", first, e.si.idemKeys)
		}
		if len(e.sleeps) != 1 {
			t.Fatalf("%d then 200: %d waits", first, len(e.sleeps))
		}
		if first == http.StatusTooManyRequests && e.sleeps[0] < time.Second {
			t.Fatalf("Retry-After ignored: waited %v", e.sleeps[0])
		}
	}
	// Every try fails: four tries, then the code.
	e := newEnv(t)
	e.si.plan = []int{502, 503, 500, 504, 200}
	_, err := e.p.Submit(ctx, tenant, interchange(t, 6, false))
	if CodeOf(err) != CodeUnavailable || len(e.si.submits) != 4 {
		t.Fatalf("5xx exhausted: %v after %d tries", err, len(e.si.submits))
	}
	clean(t, err)
	e = newEnv(t)
	e.si.plan = []int{429, 429, 429, 429}
	if _, err := e.p.Submit(ctx, tenant, interchange(t, 6, false)); CodeOf(err) != CodeRateLimited {
		t.Fatalf("429 exhausted: %v", err)
	}
}

func TestSubmitErrorsInA2xxAreARejection(t *testing.T) {
	e := newEnv(t)
	e.si.errorsIn2x = true
	_, err := e.p.Submit(ctx, tenant, interchange(t, 8, false))
	if CodeOf(err) != CodeRejected {
		t.Fatalf("errors in a 200: %v", err)
	}
	clean(t, err)
	var se *Error
	if errorsAs(err, &se); se.TraceID != "synth-trace-1" {
		t.Fatalf("trace id %q", se.TraceID)
	}
}

func item(dir, set, id string) string {
	return `{"direction":"` + dir + `","fileExecutionId":"` + id + `","x12":{"transactionSetIdentifier":"` + set +
		`"},"processedAt":"2026-11-20T11:00:00Z","patient":"` + synthPHI + `"}`
}

func TestPollPagesFetchesAndAppliesEachFileOnce(t *testing.T) {
	logs := captureLogs(t)
	e := newEnv(t)
	a277, a835 := returned(t)
	e.si.files["SYNTH-f277"] = string(a277)
	e.si.files["SYNTH-f835"] = `{"x12":` + mustJSON(string(a835)) + `}`
	e.si.pages = []string{
		`{"items":[` + item("OUTBOUND", "837", "SYNTH-f837") + `,` + item("INBOUND", "999", "SYNTH-f999") + `,` +
			item("INBOUND", "277", "SYNTH-f277") + `],"nextPageToken":"p1"}`,
		`{"items":[` + item("INBOUND", "835", "SYNTH-f835") + `,` + item("INBOUND", "277", "SYNTH-f277") + `]}`,
	}

	acks, err := e.p.Acknowledgements(ctx, tenant)
	if err != nil {
		t.Fatalf("Acknowledgements: %v", err)
	}
	if len(e.si.pageTokens) != 2 || e.si.pageTokens[0] != "" || e.si.pageTokens[1] != "p1" {
		t.Fatalf("paging: tokens %v", e.si.pageTokens)
	}
	if want := e.now.Add(-24 * time.Hour).Format(time.RFC3339); e.si.polls[0] != want {
		t.Fatalf("first poll from %s, want %s", e.si.polls[0], want)
	}
	if e.si.fileGets != 2 {
		t.Fatalf("%d file fetches, want 2 (the 837, the 999 and the repeat are skipped)", e.si.fileGets)
	}
	if len(acks) != 1 || acks[0].Kind != clearinghouse.Kind277CA {
		t.Fatalf("acks = %d", len(acks))
	}
	st, err := ack.Parse277CA(acks[0].Data)
	pcn := claims.PatientControlNumber(claimfixtures.ClaimID)
	if err != nil || len(st) != 1 || st[0].PatientControlNumber != pcn || st[0].Outcome != ack.OutcomeAccepted {
		t.Fatalf("277CA round trip: %+v, %v", st, err)
	}

	e.now = e.now.Add(time.Hour)
	remits, err := e.p.Remittances(ctx, tenant)
	if err != nil || len(remits) != 1 || remits[0].Kind != clearinghouse.Kind835 {
		t.Fatalf("Remittances = %d, %v", len(remits), err)
	}
	pays, err := x835.Parse(remits[0].Data)
	if err != nil || len(pays) != 1 || len(pays[0].Claims) != 1 || pays[0].Claims[0].PatientControlNumber != pcn ||
		pays[0].Claims[0].Remit.PaidCents != 14040 {
		t.Fatalf("835 round trip: %+v, %v", pays, err)
	}
	// The second poll starts from the cursor less the overlap.
	if want := e.now.Add(-time.Hour - 10*time.Minute).Format(time.RFC3339); e.si.polls[2] != want {
		t.Fatalf("second poll from %s, want %s", e.si.polls[2], want)
	}

	// The stand-in lists the same files again: nothing is handed over twice.
	acks, err = e.p.Acknowledgements(ctx, tenant)
	remits, err2 := e.p.Remittances(ctx, tenant)
	if err != nil || err2 != nil || len(acks) != 0 || len(remits) != 0 {
		t.Fatalf("second round: %d acks, %d remits, %v %v", len(acks), len(remits), err, err2)
	}
	if strings.Contains(logs.String(), testKey) || logs.Len() != 0 {
		t.Fatal("the adapter logged, or the key reached a log")
	}
	// Another tenant's inbox is empty.
	if got, _ := e.inbox.InboxTake(ctx, claimfixtures.OtherTenant, ProviderName, []string{"277CA", "835"}, e.now); len(got) != 0 {
		t.Fatal("files visible to another tenant")
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestFetchFailureRecordsNothing(t *testing.T) {
	e := newEnv(t)
	a277, _ := returned(t)
	e.si.files["SYNTH-f277"] = string(a277)
	e.si.files["SYNTH-f835"] = string(a277) // a 277 where an 835 is listed: the 835 parser refuses it
	e.si.pages = []string{`{"items":[` + item("INBOUND", "277", "SYNTH-f277") + `,` + item("INBOUND", "835", "SYNTH-f835") + `]}`}
	_, err := e.p.Fetch(ctx, tenant)
	if CodeOf(err) != CodeInvalidFile {
		t.Fatalf("bad 835: %v", err)
	}
	clean(t, err)
	if _, ok, _ := e.inbox.InboxCursor(ctx, tenant, ProviderName); ok {
		t.Fatal("cursor moved after a failed fetch")
	}
	if got, _ := e.inbox.InboxTake(ctx, tenant, ProviderName, []string{"277CA", "835"}, e.now); len(got) != 0 {
		t.Fatal("files recorded after a failed fetch")
	}
	// A missing file is a 404, a body that is not X12 is a bad response,
	// and a bad id is refused.
	delete(e.si.files, "SYNTH-f835")
	if _, err := e.p.Fetch(ctx, tenant); CodeOf(err) != CodeNotFound {
		t.Fatalf("missing file: %v", err)
	}
	e.si.files["SYNTH-f835"] = `{"note":"` + synthPHI + `"}`
	if _, err := e.p.Fetch(ctx, tenant); CodeOf(err) != CodeBadResponse {
		t.Fatalf("not x12: %v", err)
	} else {
		clean(t, err)
	}
	e.si.pages = []string{`{"items":[` + item("INBOUND", "835", "SYNTH/../x") + `]}`}
	if _, err := e.p.Fetch(ctx, tenant); CodeOf(err) != CodeBadResponse {
		t.Fatalf("bad id: %v", err)
	}
	e.si.pages = []string{`not json ` + synthPHI}
	if _, err := e.p.Fetch(ctx, tenant); CodeOf(err) != CodeBadResponse {
		t.Fatalf("bad page: %v", err)
	} else {
		clean(t, err)
	}
	// A wrong key on the poll is a 401, not retried.
	e.p.cfg.Keys = TestKeySource("SYNTH_WRONG_KEY")
	before := e.si.badAuth
	if _, err := e.p.Fetch(ctx, tenant); CodeOf(err) != CodeUnauthorized || e.si.badAuth != before+1 {
		t.Fatalf("wrong key on poll: %v", err)
	}
}

func TestEmptyPollMovesTheCursor(t *testing.T) {
	e := newEnv(t)
	res, err := e.p.Fetch(ctx, tenant)
	if err != nil || res.Pages != 1 || res.New != 0 {
		t.Fatalf("empty poll = %+v, %v", res, err)
	}
	if at, ok, _ := e.inbox.InboxCursor(ctx, tenant, ProviderName); !ok || !at.Equal(e.now) {
		t.Fatalf("cursor %v %v", at, ok)
	}
	if _, err := e.p.Fetch(ctx, "SYNTH-bad"); err != clearinghouse.ErrInvalidTenant {
		t.Fatalf("bad tenant: %v", err)
	}
}

// TestUnreachable checks Stedi is not a choice of the claims.clearinghouse
// setting: it stays unreachable until Nicky approves going live.
func TestUnreachable(t *testing.T) {
	for _, s := range claims.Settings() {
		if s.Key != claims.SettingClearinghouse {
			continue
		}
		for _, c := range s.Choices {
			if strings.EqualFold(c, ProviderName) {
				t.Fatal("stedi is offered in claims.clearinghouse")
			}
		}
		return
	}
	t.Fatal("claims.clearinghouse setting not found")
}
