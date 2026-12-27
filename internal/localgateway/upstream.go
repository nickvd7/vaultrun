package localgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// UpstreamError is a non-2xx response from an inference upstream.
// Body is truncated and must never contain operator secrets (keys are only
// sent in headers, never echoed into this error).
type UpstreamError struct {
	Status int
	Body   string
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("upstream status %d: %s", e.Status, e.Body)
}

// IsToolsUnsupported reports whether err is an HTTP 400 indicating the model
// cannot use tools (e.g. Ollama: "does not support tools").
func IsToolsUnsupported(err error) bool {
	var ue *UpstreamError
	if !errors.As(err, &ue) {
		return false
	}
	if ue.Status != http.StatusBadRequest {
		return false
	}
	return strings.Contains(strings.ToLower(ue.Body), "does not support tools")
}

// ChatUpstream talks to an OpenAI-compatible inference server.
type ChatUpstream interface {
	ChatCompletions(ctx context.Context, req ChatRequest) (*ChatResponse, error)
	ListModels(ctx context.Context) (*ModelsResponse, error)
}

// HTTPUpstream is the default HTTP client for Ollama / LM Studio / vLLM and
// OpenAI-compatible cloud APIs (OpenRouter, Moonshot, DashScope, …).
type HTTPUpstream struct {
	baseURL    string
	apiKey     string // optional Bearer; never logged
	httpClient *http.Client
}

// NewHTTPUpstream builds an upstream client. The baseURL is operator-configured
// only (validated at config load). Private/loopback destinations are allowed.
// apiKey, when non-empty, is sent as Authorization: Bearer on every request.
func NewHTTPUpstream(baseURL string, timeout time.Duration, apiKey string) *HTTPUpstream {
	return &HTTPUpstream{
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     strings.TrimSpace(apiKey),
		httpClient: newUpstreamHTTPClient(timeout),
	}
}

func newUpstreamHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// Never follow redirects — prevents credential/tool leakage to
			// an unexpected host if the upstream misbehaves.
			return http.ErrUseLastResponse
		},
	}
}

// joinUpstreamPath builds an OpenAI-compat endpoint under baseURL.
//
//	http://127.0.0.1:11434              + chat/completions → …/v1/chat/completions
//	https://example.com/compatible-mode + chat/completions → …/compatible-mode/v1/chat/completions
//	https://api.moonshot.ai/v1          + chat/completions → …/v1/chat/completions  (no /v1/v1)
func joinUpstreamPath(baseURL, rel string) string {
	base := strings.TrimRight(baseURL, "/")
	rel = strings.TrimLeft(rel, "/")
	if strings.HasSuffix(base, "/v1") {
		return base + "/" + rel
	}
	return base + "/v1/" + rel
}

func (u *HTTPUpstream) setAuth(req *http.Request) {
	if u.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+u.apiKey)
	}
}

// ChatCompletions POSTs /v1/chat/completions on the upstream.
func (u *HTTPUpstream) ChatCompletions(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal upstream request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamPath(u.baseURL, "chat/completions"), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	u.setAuth(httpReq)

	resp, err := u.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("upstream request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("read upstream response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, &UpstreamError{Status: resp.StatusCode, Body: truncate(string(raw), 512)}
	}
	var out ChatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode upstream response: %w", err)
	}
	return &out, nil
}

// ListModels GETs /v1/models when the upstream supports it.
func (u *HTTPUpstream) ListModels(ctx context.Context) (*ModelsResponse, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, joinUpstreamPath(u.baseURL, "models"), nil)
	if err != nil {
		return nil, err
	}
	u.setAuth(httpReq)
	resp, err := u.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("upstream models request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("upstream models status %d: %s", resp.StatusCode, truncate(string(raw), 256))
	}
	var out ModelsResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
