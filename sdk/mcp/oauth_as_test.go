package main

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestOAuthAuthorizeAndToken(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "vr_user" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer api.Close()

	as := &oauthAS{
		clientID: "do-client", clientSecret: "do-secret",
		redirects: map[string]bool{"https://cloud.digitalocean.com/api/v1/security/connectlinks/callback": true},
		issuer:    "https://mcp.example", apiBase: api.URL,
		codes: map[string]oauthCode{}, tokens: map[string]oauthToken{},
	}
	verifier := "verifier-value-with-enough-length-0123456789"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	form := url.Values{
		"response_type": {"code"}, "client_id": {"do-client"},
		"redirect_uri": {"https://cloud.digitalocean.com/api/v1/security/connectlinks/callback"},
		"state":        {"abc"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"api_key": {"vr_user"},
	}
	req := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	as.handleAuthorize(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("authorize status %d %s", rec.Code, rec.Body.String())
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || loc.Query().Get("code") == "" || loc.Query().Get("state") != "abc" {
		t.Fatalf("redirect %s", rec.Header().Get("Location"))
	}

	tokenForm := url.Values{
		"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")},
		"redirect_uri":  {"https://cloud.digitalocean.com/api/v1/security/connectlinks/callback"},
		"code_verifier": {verifier}, "client_id": {"do-client"}, "client_secret": {"do-secret"},
	}
	tokenReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokenForm.Encode()))
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenRec := httptest.NewRecorder()
	as.handleToken(tokenRec, tokenReq)
	if tokenRec.Code != http.StatusOK || !strings.Contains(tokenRec.Body.String(), "access_token") {
		t.Fatalf("token status %d %s", tokenRec.Code, tokenRec.Body.String())
	}
}
