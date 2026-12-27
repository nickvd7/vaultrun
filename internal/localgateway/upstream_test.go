package localgateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPUpstreamDoesNotFollowRedirects(t *testing.T) {
	redirected := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			w.Header().Set("Location", "http://evil.example/steal")
			w.WriteHeader(http.StatusFound)
			return
		}
		redirected = true
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	up := NewHTTPUpstream(ts.URL, 5*time.Second, "")
	_, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model:    "m",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("expected error when upstream redirects")
	}
	if redirected {
		t.Fatal("client followed a redirect")
	}
}

func TestHTTPUpstreamChatOK(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer ts.Close()

	up := NewHTTPUpstream(ts.URL, 5*time.Second, "")
	resp, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model:    "m",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices: %+v", resp.Choices)
	}
}

func TestHTTPUpstreamSendsBearerWhenConfigured(t *testing.T) {
	const secret = "sk-test-upstream-secret-key"
	var gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer ts.Close()

	up := NewHTTPUpstream(ts.URL, 5*time.Second, secret)
	if _, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model:    "m",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer "+secret {
		t.Fatalf("Authorization=%q, want Bearer <key>", gotAuth)
	}

	gotAuth = ""
	if _, err := up.ListModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer "+secret {
		t.Fatalf("ListModels Authorization=%q, want Bearer <key>", gotAuth)
	}
}

func TestHTTPUpstreamOmitsAuthorizationWhenEmpty(t *testing.T) {
	for _, key := range []string{"", "   "} {
		t.Run("key="+key, func(t *testing.T) {
			var sawAuth bool
			var headers http.Header
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				headers = r.Header.Clone()
				if _, ok := r.Header["Authorization"]; ok {
					sawAuth = true
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[]}`))
			}))
			defer ts.Close()

			up := NewHTTPUpstream(ts.URL, 5*time.Second, key)
			if _, err := up.ListModels(context.Background()); err != nil {
				t.Fatal(err)
			}
			if sawAuth {
				t.Fatalf("unexpected Authorization header: %q", headers.Get("Authorization"))
			}
		})
	}
}

func TestJoinUpstreamPath(t *testing.T) {
	cases := []struct {
		base, rel, want string
	}{
		{"http://127.0.0.1:11434", "chat/completions", "http://127.0.0.1:11434/v1/chat/completions"},
		{"http://127.0.0.1:11434/", "models", "http://127.0.0.1:11434/v1/models"},
		{"https://example.com/compatible-mode", "chat/completions", "https://example.com/compatible-mode/v1/chat/completions"},
		{"https://dashscope-intl.aliyuncs.com/compatible-mode", "models", "https://dashscope-intl.aliyuncs.com/compatible-mode/v1/models"},
		{"https://api.moonshot.ai/v1", "chat/completions", "https://api.moonshot.ai/v1/chat/completions"},
		{"https://api.moonshot.ai/v1/", "models", "https://api.moonshot.ai/v1/models"},
		{"https://openrouter.ai/api/v1", "chat/completions", "https://openrouter.ai/api/v1/chat/completions"},
	}
	for _, tc := range cases {
		got := joinUpstreamPath(tc.base, tc.rel)
		if got != tc.want {
			t.Errorf("joinUpstreamPath(%q, %q)=%q want %q", tc.base, tc.rel, got, tc.want)
		}
	}
}

func TestHTTPUpstreamPathPrefixedBaseURL(t *testing.T) {
	var gotPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer ts.Close()

	up := NewHTTPUpstream(ts.URL+"/compatible-mode", 5*time.Second, "")
	if _, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model:    "m",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/compatible-mode/v1/chat/completions" {
		t.Fatalf("path=%q, want /compatible-mode/v1/chat/completions", gotPath)
	}
}

func TestHTTPUpstreamBaseURLEndingInV1(t *testing.T) {
	var gotPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer ts.Close()

	up := NewHTTPUpstream(ts.URL+"/v1", 5*time.Second, "sk-cloud")
	if _, err := up.ListModels(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/models" {
		t.Fatalf("path=%q, want /v1/models (no /v1/v1)", gotPath)
	}
}

func TestIsToolsUnsupported(t *testing.T) {
	if !IsToolsUnsupported(&UpstreamError{Status: 400, Body: `gemma2 does not support tools`}) {
		t.Fatal("expected tools-unsupported match")
	}
	if IsToolsUnsupported(&UpstreamError{Status: 400, Body: `context length exceeded`}) {
		t.Fatal("unrelated 400 must not match")
	}
	if IsToolsUnsupported(&UpstreamError{Status: 500, Body: `does not support tools`}) {
		t.Fatal("non-400 must not match")
	}
	if IsToolsUnsupported(fmt.Errorf("upstream status 400: does not support tools")) {
		t.Fatal("plain errors must not match (need typed UpstreamError)")
	}
}

func TestHTTPUpstreamToolsUnsupportedTypedError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"gemma2:2b does not support tools"}`))
	}))
	defer ts.Close()

	up := NewHTTPUpstream(ts.URL, 5*time.Second, "")
	_, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model:    "gemma2",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
		Tools:    vaultRunToolDefs(),
	})
	if !IsToolsUnsupported(err) {
		t.Fatalf("expected IsToolsUnsupported, got %v", err)
	}
}

func TestHTTPUpstreamErrorDoesNotLeakAPIKey(t *testing.T) {
	const secret = "sk-leaky-secret-should-never-appear"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_api_key"}`))
	}))
	defer ts.Close()

	up := NewHTTPUpstream(ts.URL, 5*time.Second, secret)
	_, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model:    "m",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("expected upstream error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked API key: %v", err)
	}

	raw, err := json.Marshal(Config{UpstreamAPIKey: secret, UpstreamURL: "https://api.example/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("Config JSON leaked UpstreamAPIKey: %s", raw)
	}
}
