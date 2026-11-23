// Package llamacpp is the ai module's backend for a llama.cpp server
// (llama-server) on this machine, through its OpenAI-style chat route.
//
// It talks only to a loopback address: New refuses any other endpoint, the
// transport uses no proxy, dials only loopback addresses and follows no
// redirect. Each request posts to /v1/chat/completions with cache_prompt
// false (nothing of one request stays in the server's cache for the next),
// max_tokens, and for a choice or fields action a json_schema that
// constrains the answer. The model gets no tools and no history.
//
// The model is pinned by its sha256 (NEWMILL_M_AI_MODEL_SHA256). The server
// reports its model through GET /v1/models; start llama-server with
// --alias sha256:<hex> so the id it reports carries the hash. A mismatch
// stops start-up when the server answers then, and otherwise refuses every
// request until it matches.
//
// The API key, when one is set, is read from the variable that
// NEWMILL_M_AI_KEY_ENV names, at each call, and is never kept or logged.
package llamacpp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"newmill-platform/internal/modules/ai"
	"newmill-platform/internal/phiguard"
)

// Configuration keys, read through the module's Env.
const (
	EnvEndpoint = "NEWMILL_M_AI_ENDPOINT"
	EnvModelSHA = "NEWMILL_M_AI_MODEL_SHA256"
	EnvKeyEnv   = "NEWMILL_M_AI_KEY_ENV"
)

// Name is the backend's kind.
const Name = "llamacpp"

// Ceiling is the highest class this backend may be sent: P1.
const Ceiling = phiguard.P1

const (
	maxResponseBytes = 1 << 20
	checkTimeout     = 3 * time.Second
)

var (
	// ErrNotLoopback is returned by New for an endpoint that is not a
	// loopback address.
	ErrNotLoopback = errors.New("llamacpp: endpoint is not a loopback address")
	// ErrConfig is returned by New for a configuration it cannot use.
	ErrConfig = errors.New("llamacpp: bad configuration")
	// ErrModelMismatch is returned when the server's model is not the
	// pinned one.
	ErrModelMismatch = errors.New("llamacpp: model does not match its pinned sha256")
	// ErrUnreachable is returned when the server does not answer.
	ErrUnreachable = errors.New("llamacpp: server does not answer")
)

var (
	shaRE    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	keyEnvRE = regexp.MustCompile(`^NEWMILL_M_AI_[A-Z0-9_]+$`)
)

// Config is the backend's configuration.
type Config struct {
	Endpoint    string
	ModelSHA256 string
	// KeyEnv is the name of the variable holding the API key, "" for none.
	KeyEnv string
	// Env reads a variable at call time (the module's Env).
	Env func(string) string
	// Transport, when set, replaces the loopback-only transport (tests).
	Transport http.RoundTripper
}

// Backend is an ai.Backend over llama-server.
type Backend struct {
	base   *url.URL
	sha    string
	keyEnv string
	env    func(string) string
	hc     *http.Client

	mu       sync.Mutex
	modelID  string
	verified bool
}

var _ ai.Backend = (*Backend)(nil)

// FromEnv builds the backend from the module's configuration. ok is false
// when no endpoint is set: the module then answers "unavailable".
func FromEnv(env func(string) string) (*Backend, bool, error) {
	if env == nil || env(EnvEndpoint) == "" {
		return nil, false, nil
	}
	b, err := New(Config{Endpoint: env(EnvEndpoint), ModelSHA256: env(EnvModelSHA), KeyEnv: env(EnvKeyEnv), Env: env})
	return b, true, err
}

// LoopbackHost reports whether host (no port) is a loopback IP literal.
// Names, "localhost" included, are refused: a name can be pointed
// anywhere.
func LoopbackHost(host string) bool {
	ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil && ip.Zone() == "" && ip.Unmap().IsLoopback()
}

// New checks cfg and returns a Backend; it does not call the server.
func New(cfg Config) (*Backend, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, ErrConfig
	}
	if !LoopbackHost(u.Hostname()) {
		return nil, ErrNotLoopback
	}
	if !shaRE.MatchString(cfg.ModelSHA256) {
		return nil, ErrConfig
	}
	if cfg.KeyEnv != "" && !keyEnvRE.MatchString(cfg.KeyEnv) {
		return nil, ErrConfig
	}
	u.Path = ""
	rt := cfg.Transport
	if rt == nil {
		rt = loopbackTransport()
	}
	hc := &http.Client{Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Backend{base: u, sha: cfg.ModelSHA256, keyEnv: cfg.KeyEnv, env: cfg.Env, hc: hc}, nil
}

// loopbackTransport uses no proxy and dials only loopback addresses.
func loopbackTransport() *http.Transport {
	d := &net.Dialer{Timeout: checkTimeout}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil || !LoopbackHost(host) {
				return nil, ErrNotLoopback
			}
			return d.DialContext(ctx, network, addr)
		},
		MaxIdleConns:          2,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 15 * time.Minute,
	}
}

// Name implements ai.Backend.
func (b *Backend) Name() string { return Name }

// Ceiling implements ai.Backend.
func (b *Backend) Ceiling() phiguard.Class { return Ceiling }

// Model implements ai.Backend: the id the server reported, once checked,
// and the pinned sha256.
func (b *Backend) Model() (string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.modelID, b.sha
}

func (b *Backend) req(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.base.String()+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.keyEnv != "" && b.env != nil {
		if k := b.env(b.keyEnv); k != "" {
			req.Header.Set("Authorization", "Bearer "+k)
		}
	}
	return req, nil
}

func (b *Backend) send(req *http.Request) ([]byte, int, error) {
	resp, err := b.hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes {
		return nil, 0, ErrUnreachable
	}
	return data, resp.StatusCode, nil
}

// Health implements ai.Backend: GET /health answers 200.
func (b *Backend) Health(ctx context.Context) error {
	req, err := b.req(ctx, http.MethodGet, "/health", nil)
	if err != nil {
		return ErrUnreachable
	}
	_, status, err := b.send(req)
	if err != nil || status != http.StatusOK {
		return ErrUnreachable
	}
	return nil
}

// reportedSHA is the sha256 a model id carries: the id itself, or what
// follows "sha256:".
func reportedSHA(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	id = strings.TrimPrefix(id, "sha256:")
	if shaRE.MatchString(id) {
		return id
	}
	return ""
}

// Verify asks the server for its model and checks it against the pinned
// sha256: ErrModelMismatch when it differs, ErrUnreachable when the server
// does not answer. A match is remembered.
func (b *Backend) Verify(ctx context.Context) error {
	req, err := b.req(ctx, http.MethodGet, "/v1/models", nil)
	if err != nil {
		return ErrUnreachable
	}
	data, status, err := b.send(req)
	if err != nil || status != http.StatusOK {
		return ErrUnreachable
	}
	var v struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &v) != nil || len(v.Data) != 1 {
		return ErrModelMismatch
	}
	if reportedSHA(v.Data[0].ID) != b.sha {
		return ErrModelMismatch
	}
	b.mu.Lock()
	b.modelID, b.verified = v.Data[0].ID, true
	b.mu.Unlock()
	return nil
}

// CheckAtStart verifies the model if the server answers within a few
// seconds. Only a mismatch is an error: a server not yet running is
// checked again before the first request.
func (b *Backend) CheckAtStart(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	if err := b.Verify(cctx); errors.Is(err, ErrModelMismatch) {
		return err
	}
	return nil
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model       string         `json:"model"`
	Messages    []message      `json:"messages"`
	MaxTokens   int            `json:"max_tokens"`
	CachePrompt bool           `json:"cache_prompt"`
	Stream      bool           `json:"stream"`
	Temperature float64        `json:"temperature"`
	JSONSchema  map[string]any `json:"json_schema,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func codeErr(c phiguard.Code) error { return &phiguard.ClientError{Code: c} }

// Complete implements ai.Backend. Errors are codes only.
func (b *Backend) Complete(ctx context.Context, p ai.Prompt) (ai.Output, ai.Usage, error) {
	b.mu.Lock()
	verified, model := b.verified, b.modelID
	b.mu.Unlock()
	if !verified {
		if err := b.Verify(ctx); err != nil {
			if ctx.Err() != nil {
				return ai.Output{}, ai.Usage{}, codeErr(ai.CodeTimeout)
			}
			return ai.Output{}, ai.Usage{}, codeErr(ai.CodeUnavailable)
		}
		model, _ = b.Model()
	}
	body, err := json.Marshal(chatRequest{Model: model, MaxTokens: p.MaxTokens, CachePrompt: false, Temperature: 0.2,
		Messages:   []message{{Role: "system", Content: p.System}, {Role: "user", Content: p.User}},
		JSONSchema: ai.Schema(p)})
	if err != nil {
		return ai.Output{}, ai.Usage{}, codeErr(ai.CodeUnavailable)
	}
	req, err := b.req(ctx, http.MethodPost, "/v1/chat/completions", body)
	if err != nil {
		return ai.Output{}, ai.Usage{}, codeErr(ai.CodeUnavailable)
	}
	data, status, err := b.send(req)
	if err != nil {
		if ctx.Err() != nil {
			return ai.Output{}, ai.Usage{}, codeErr(ai.CodeTimeout)
		}
		return ai.Output{}, ai.Usage{}, codeErr(ai.CodeUnavailable)
	}
	if status != http.StatusOK {
		return ai.Output{}, ai.Usage{}, codeErr(ai.CodeUnavailable)
	}
	var v chatResponse
	if json.Unmarshal(data, &v) != nil || len(v.Choices) != 1 {
		return ai.Output{}, ai.Usage{}, codeErr(ai.CodeInvalidOutput)
	}
	u := ai.Usage{TokensIn: v.Usage.PromptTokens, TokensOut: v.Usage.CompletionTokens}
	if u.TokensIn < 0 || u.TokensOut < 0 {
		u = ai.Usage{}
	}
	if v.Choices[0].FinishReason == "length" {
		return ai.Output{}, u, codeErr(ai.CodeInvalidOutput)
	}
	return ai.Output{Content: v.Choices[0].Message.Content}, u, nil
}
