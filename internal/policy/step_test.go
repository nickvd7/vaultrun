package policy_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/internal/policy"
)

func stepInput() policy.StepInput {
	return policy.StepInput{
		SessionID: uuid.New(),
		CaseID:    "claim-1",
		Activity:  "pay out",
		History:   []string{"register claim", "assess claim"},
		Args:      map[string]any{"amount": 1200},
		Actor:     "agent-1",
	}
}

func TestAllowAllSteps(t *testing.T) {
	if d := (policy.AllowAllSteps{}).EvalStep(context.Background(), stepInput()); !d.Allowed {
		t.Fatalf("AllowAllSteps denied: %+v", d)
	}
}

func TestNewWebhookStepHookRejectsBadURL(t *testing.T) {
	for _, u := range []string{"", "ftp://x", "localhost:9000", "/relative", "http://"} {
		if _, err := policy.NewWebhookStepHook(u, policy.WebhookOptions{Timeout: 0}); err == nil {
			t.Errorf("url %q: expected error", u)
		}
	}
}

func TestWebhookAllowsAndPassesInput(t *testing.T) {
	var got policy.StepInput
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request %s %s", r.Method, r.Header.Get("Content-Type"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"allowed": true, "details": {"allowedNext": ["close claim"]}}`)
	}))
	defer srv.Close()

	h, err := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	in := stepInput()
	d := h.EvalStep(context.Background(), in)
	if !d.Allowed {
		t.Fatalf("expected allowed, got %+v", d)
	}
	if got.Activity != in.Activity || got.CaseID != in.CaseID || len(got.History) != 2 || got.SessionID != in.SessionID {
		t.Fatalf("input not passed through: %+v", got)
	}
	if !strings.Contains(string(d.Details), "close claim") {
		t.Fatalf("details not passed back: %s", d.Details)
	}
}

func TestWebhookSendsEmptyHistoryAsArray(t *testing.T) {
	var raw map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&raw)
		_, _ = io.WriteString(w, `{"allowed": true}`)
	}))
	defer srv.Close()
	h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	in := stepInput()
	in.History = nil
	h.EvalStep(context.Background(), in)
	if _, ok := raw["history"].([]any); !ok {
		t.Fatalf("history should be a JSON array, got %#v", raw["history"])
	}
}

func TestWebhookDenyCarriesReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"allowed": false, "reason": "pay out needs approval first"}`)
	}))
	defer srv.Close()
	h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	d := h.EvalStep(context.Background(), stepInput())
	if d.Allowed || d.Reason != "pay out needs approval first" {
		t.Fatalf("unexpected decision %+v", d)
	}
}

func TestWebhookDenyWithoutReasonGetsDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"allowed": false}`)
	}))
	defer srv.Close()
	h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	if d := h.EvalStep(context.Background(), stepInput()); d.Allowed || d.Reason == "" {
		t.Fatalf("unexpected decision %+v", d)
	}
}

// Every failure mode must deny: the step policy is fail-closed.
func TestWebhookFailClosed(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"server error": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"allowed": true}`)
		},
		"not json":        func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `ok`) },
		"missing allowed": func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"reason":"x"}`) },
		"allowed not bool": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"allowed":"true"}`)
		},
		"too large": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"allowed": true, "reason": "`+strings.Repeat("x", 70*1024)+`"}`)
		},
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://example.invalid/allow", http.StatusFound)
		},
		"timeout": func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(300 * time.Millisecond)
			_, _ = io.WriteString(w, `{"allowed": true}`)
		},
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(fn)
			defer srv.Close()
			h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: 100 * time.Millisecond})
			d := h.EvalStep(context.Background(), stepInput())
			if d.Allowed {
				t.Fatalf("%s: expected deny, got allow", name)
			}
			if d.Reason == "" {
				t.Fatalf("%s: deny without reason", name)
			}
		})
	}
}

func TestWebhookUnreachableDenies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()
	h, _ := policy.NewWebhookStepHook(url, policy.WebhookOptions{Timeout: 200 * time.Millisecond})
	if d := h.EvalStep(context.Background(), stepInput()); d.Allowed {
		t.Fatal("unreachable endpoint must deny")
	}
}

func TestWebhookSignsRequests(t *testing.T) {
	secret := "s3cret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ts := r.Header.Get(policy.StepTimestampHeader)
		if ts == "" {
			t.Error("missing timestamp header")
		}
		want := policy.SignStepBody([]byte(secret), ts, body)
		if r.Header.Get(policy.StepSignatureHeader) != want {
			_, _ = io.WriteString(w, `{"allowed": false, "reason": "bad signature"}`)
			return
		}
		_, _ = io.WriteString(w, `{"allowed": true}`)
	}))
	defer srv.Close()
	h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Secret: secret, Timeout: time.Second})
	if d := h.EvalStep(context.Background(), stepInput()); !d.Allowed {
		t.Fatalf("signed request rejected: %+v", d)
	}
}

func TestWebhookUnsignedWithoutSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(policy.StepSignatureHeader) != "" {
			t.Error("signature sent without secret")
		}
		_, _ = io.WriteString(w, `{"allowed": true}`)
	}))
	defer srv.Close()
	h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	h.EvalStep(context.Background(), stepInput())
}

func TestWebhookSendsBearerToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer pk_test_123" {
			_, _ = io.WriteString(w, `{"allowed": false, "reason": "no token"}`)
			return
		}
		_, _ = io.WriteString(w, `{"allowed": true}`)
	}))
	defer srv.Close()
	h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Token: "pk_test_123", Timeout: time.Second})
	if d := h.EvalStep(context.Background(), stepInput()); !d.Allowed {
		t.Fatalf("token not sent: %+v", d)
	}
}

func TestWebhookRejectsTokenWithNewline(t *testing.T) {
	if _, err := policy.NewWebhookStepHook("http://localhost:1", policy.WebhookOptions{Token: "a\nb"}); err == nil {
		t.Fatal("expected error for token with newline")
	}
}

// A long reason is cut on a rune boundary (valid UTF-8 for Postgres); NUL
// characters in reason or details never reach the database.
func TestWebhookSanitizesReasonAndDetails(t *testing.T) {
	long := strings.Repeat("a", 499) + "€€€"
	cases := []struct {
		name, body, wantReason string
		wantDetails            bool
	}{
		{"utf8 cut", `{"allowed":false,"reason":"` + long + `"}`, strings.Repeat("a", 499), false},
		{"nul in reason", `{"allowed":false,"reason":"no\u0000pe"}`, "nope", false},
		{"nul in details", `{"allowed":true,"details":{"x":"a\u0000"}}`, "", false},
		{"clean details", `{"allowed":true,"details":{"x":"a"}}`, "", true},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, tc.body)
		}))
		h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
		d := h.EvalStep(context.Background(), stepInput())
		srv.Close()
		if d.Reason != tc.wantReason || !utf8.ValidString(d.Reason) {
			t.Errorf("%s: reason %q, want %q", tc.name, d.Reason, tc.wantReason)
		}
		if (len(d.Details) > 0) != tc.wantDetails {
			t.Errorf("%s: details %s", tc.name, d.Details)
		}
	}
}

func TestWebhookSignedRequestsCarryAFreshNonce(t *testing.T) {
	var nonces []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in policy.StepInput
		_ = json.NewDecoder(r.Body).Decode(&in)
		nonces = append(nonces, in.Nonce)
		_, _ = io.WriteString(w, `{"allowed": true}`)
	}))
	defer srv.Close()
	h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Secret: "s", Timeout: time.Second})
	in := stepInput()
	in.Nonce = "caller-chosen"
	h.EvalStep(context.Background(), in)
	h.EvalStep(context.Background(), in)
	if len(nonces) != 2 || len(nonces[0]) != 32 || nonces[0] == nonces[1] || nonces[0] == "caller-chosen" {
		t.Fatalf("want two fresh 128-bit nonces, got %q", nonces)
	}

	unsigned, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	nonces = nil
	unsigned.EvalStep(context.Background(), in)
	if nonces[0] != "" {
		t.Fatalf("unsigned request carried a nonce: %q", nonces[0])
	}
}

// signedPolicy answers like a receiver that signs its answers; tamper lets a
// test break the signature or the body after signing.
func signedPolicy(t *testing.T, secret string, answer string, tamper func(sig, body string) (string, string)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := answer
		sig := policy.SignStepResponse([]byte(secret), r.Header.Get(policy.StepSignatureHeader), []byte(body))
		if tamper != nil {
			sig, body = tamper(sig, body)
		}
		if sig != "" {
			w.Header().Set(policy.StepResponseSignatureHeader, sig)
		}
		_, _ = io.WriteString(w, body)
	}))
}

func TestWebhookVerifiesSignedAnswers(t *testing.T) {
	srv := signedPolicy(t, "s", `{"allowed": true}`, nil)
	defer srv.Close()
	h, err := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Secret: "s", VerifyResponse: true, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if d := h.EvalStep(context.Background(), stepInput()); !d.Allowed {
		t.Fatalf("signed answer refused: %+v", d)
	}
}

func TestWebhookDeniesUnboundAnswers(t *testing.T) {
	recorded := ""
	cases := map[string]func(sig, body string) (string, string){
		"missing": func(_, body string) (string, string) { return "", body },
		"wrong secret": func(_, body string) (string, string) {
			return policy.SignStepResponse([]byte("other"), "x", []byte(body)), body
		},
		"body changed":   func(sig, _ string) (string, string) { return sig, `{"allowed": true }` },
		"garbage header": func(_, body string) (string, string) { return "sha256=00", body },
		// An answer recorded for an earlier request, replayed for this one.
		"replayed": func(sig, body string) (string, string) {
			if recorded == "" {
				recorded = sig
			}
			return recorded, body
		},
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			srv := signedPolicy(t, "s", `{"allowed": true}`, tamper)
			defer srv.Close()
			h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Secret: "s", VerifyResponse: true, Timeout: time.Second})
			if name == "replayed" {
				recorded = ""
				if d := h.EvalStep(context.Background(), stepInput()); !d.Allowed {
					t.Fatalf("first answer should verify: %+v", d)
				}
			}
			d := h.EvalStep(context.Background(), stepInput())
			if d.Allowed || !strings.Contains(d.Reason, "not signed for this request") {
				t.Fatalf("want deny, got %+v", d)
			}
		})
	}
}

func TestWebhookIgnoresAnswerSignatureUnlessAsked(t *testing.T) {
	srv := signedPolicy(t, "s", `{"allowed": true}`, func(_, body string) (string, string) { return "", body })
	defer srv.Close()
	h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Secret: "s", Timeout: time.Second})
	if d := h.EvalStep(context.Background(), stepInput()); !d.Allowed {
		t.Fatalf("unsigned answer refused without VerifyResponse: %+v", d)
	}
	if _, err := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{VerifyResponse: true}); err == nil {
		t.Fatal("VerifyResponse without a secret must be refused")
	}
}

func TestWebhookApprovalRequiredIsNotAllowed(t *testing.T) {
	cases := map[string]struct {
		body         string
		wantAllowed  bool
		wantApproval bool
		wantReason   string
	}{
		"pending":          {`{"allowed": false, "approval_required": true, "reason": "needs approval #4"}`, false, true, "needs approval #4"},
		"pending default":  {`{"allowed": false, "approval_required": true}`, false, true, "waiting for approval by a person"},
		"allowed ignores":  {`{"allowed": true, "approval_required": true}`, true, false, ""},
		"plain deny":       {`{"allowed": false, "reason": "no"}`, false, false, "no"},
		"not a bool: deny": {`{"allowed": false, "approval_required": "yes"}`, false, false, "step policy: invalid decision"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			h, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
			d := h.EvalStep(context.Background(), stepInput())
			if d.Allowed != tc.wantAllowed || d.ApprovalRequired != tc.wantApproval || d.Reason != tc.wantReason {
				t.Fatalf("decision %+v, want allowed=%v approval=%v reason=%q", d, tc.wantAllowed, tc.wantApproval, tc.wantReason)
			}
		})
	}
}

func TestApprovalFromDetails(t *testing.T) {
	a := policy.ApprovalFromDetails(json.RawMessage(`{"status":"allowed","approval":{"id":7,"status":"approved",
		"by":"controller@example.com","at":"2026-12-09T10:00:00+00:00","note":"checked","requestedBy":"agent","extra":1}}`))
	if a == nil || a.ID != 7 || a.Status != "approved" || a.By != "controller@example.com" || a.Note != "checked" {
		t.Fatalf("approved: %+v", a)
	}
	m := a.Meta()
	if len(m) != 5 || m["at"] != "2026-12-09T10:00:00+00:00" {
		t.Fatalf("meta: %v", m)
	}
	p := policy.ApprovalFromDetails(json.RawMessage(`{"approval":{"id":8,"status":"pending","expiresAt":"2026-12-10T10:00:00+00:00"}}`))
	if p == nil || p.ExpiresAt != "2026-12-10T10:00:00+00:00" || len(p.Meta()) != 3 {
		t.Fatalf("pending: %+v", p)
	}
	for _, bad := range []string{``, `null`, `{}`, `{"approval":null}`, `{"approval":{"id":0,"status":"approved"}}`,
		`{"approval":{"id":3,"status":"maybe"}}`, `{"approval":{"id":"x","status":"approved"}}`, `[1]`} {
		if got := policy.ApprovalFromDetails(json.RawMessage(bad)); got != nil {
			t.Errorf("%s: want nil, got %+v", bad, got)
		}
	}
	long := policy.ApprovalFromDetails(json.RawMessage(`{"approval":{"id":1,"status":"rejected","by":5,"note":"` +
		strings.Repeat("é", 400) + `"}}`))
	if long == nil || long.By != "" || len(long.Note) > 500 || !utf8.ValidString(long.Note) {
		t.Fatalf("clipped: %d %q", len(long.Note), long.By)
	}
}
