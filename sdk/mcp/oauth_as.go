package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// oauthAS is a small authorization server so each Action Gateway user can
// authorize with their own VaultRun API key. Tokens stay in memory.
type oauthAS struct {
	clientID     string
	clientSecret string
	redirects    map[string]bool
	issuer       string
	apiBase      string

	mu     sync.Mutex
	codes  map[string]oauthCode
	tokens map[string]oauthToken
}

type oauthCode struct {
	apiKey    string
	challenge string
	redirect  string
	expires   time.Time
}

type oauthToken struct {
	apiKey  string
	expires time.Time
}

type apiKeyCtxKey struct{}

func oauthASFromEnv(apiBase, publicBase string) *oauthAS {
	id := strings.TrimSpace(os.Getenv("MCP_OAUTH_CLIENT_ID"))
	secret := strings.TrimSpace(os.Getenv("MCP_OAUTH_CLIENT_SECRET"))
	if id == "" || secret == "" {
		return nil
	}
	redirects := map[string]bool{
		"https://cloud.digitalocean.com/api/v1/security/connectlinks/callback": true,
	}
	for _, r := range strings.Split(os.Getenv("MCP_OAUTH_REDIRECT_URIS"), ",") {
		if r = strings.TrimSpace(r); r != "" {
			redirects[r] = true
		}
	}
	issuer := strings.TrimRight(publicBase, "/")
	if issuer == "" {
		issuer = "http://localhost:8090"
	}
	return &oauthAS{
		clientID: id, clientSecret: secret, redirects: redirects,
		issuer: issuer, apiBase: strings.TrimRight(apiBase, "/"),
		codes: map[string]oauthCode{}, tokens: map[string]oauthToken{},
	}
}

func (a *oauthAS) metadata() map[string]any {
	return map[string]any{
		"issuer":                                a.issuer,
		"authorization_endpoint":                a.issuer + "/oauth/authorize",
		"token_endpoint":                        a.issuer + "/oauth/token",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		"scopes_supported":                      []string{"mcp"},
	}
}

func (a *oauthAS) lookup(token string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.tokens[hashToken(token)]
	if !ok || time.Now().After(rec.expires) {
		return "", false
	}
	return rec.apiKey, true
}

func (a *oauthAS) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		q = r.Form
	}
	if q.Get("response_type") != "code" || q.Get("client_id") != a.clientID {
		http.Error(w, "invalid authorize request", http.StatusBadRequest)
		return
	}
	redirect := q.Get("redirect_uri")
	if !a.redirects[redirect] {
		http.Error(w, "redirect_uri is not allowed", http.StatusBadRequest)
		return
	}
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "PKCE S256 is required", http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><title>VaultRun</title>
<form method="post">
<p>Authorize this client with your VaultRun API key.</p>
<input type="hidden" name="response_type" value="code">
<input type="hidden" name="client_id" value="%s">
<input type="hidden" name="redirect_uri" value="%s">
<input type="hidden" name="state" value="%s">
<input type="hidden" name="code_challenge" value="%s">
<input type="hidden" name="code_challenge_method" value="S256">
<label>API key <input name="api_key" type="password" autocomplete="off"></label>
<button type="submit">Authorize</button>
</form>`, html.EscapeString(a.clientID), html.EscapeString(redirect), html.EscapeString(q.Get("state")), html.EscapeString(q.Get("code_challenge")))
		return
	}
	apiKey := strings.TrimSpace(q.Get("api_key"))
	if !a.keyWorks(apiKey) {
		http.Error(w, "API key was not accepted", http.StatusForbidden)
		return
	}
	code := randomToken()
	a.mu.Lock()
	a.codes[hashToken(code)] = oauthCode{
		apiKey: apiKey, challenge: q.Get("code_challenge"), redirect: redirect,
		expires: time.Now().Add(5 * time.Minute),
	}
	a.mu.Unlock()
	next, _ := url.Parse(redirect)
	vals := next.Query()
	vals.Set("code", code)
	if state := q.Get("state"); state != "" {
		vals.Set("state", state)
	}
	next.RawQuery = vals.Encode()
	http.Redirect(w, r, next.String(), http.StatusFound)
}

func (a *oauthAS) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.Form.Get("client_id"), r.Form.Get("client_secret")
	}
	if subtle.ConstantTimeCompare([]byte(id), []byte(a.clientID)) != 1 ||
		subtle.ConstantTimeCompare([]byte(secret), []byte(a.clientSecret)) != 1 {
		http.Error(w, "invalid client", http.StatusUnauthorized)
		return
	}
	switch r.Form.Get("grant_type") {
	case "authorization_code":
		a.exchangeCode(w, r)
	case "refresh_token":
		a.refresh(w, r)
	default:
		http.Error(w, "unsupported grant", http.StatusBadRequest)
	}
}

func (a *oauthAS) exchangeCode(w http.ResponseWriter, r *http.Request) {
	code := r.Form.Get("code")
	verifier := r.Form.Get("code_verifier")
	redirect := r.Form.Get("redirect_uri")
	a.mu.Lock()
	rec, ok := a.codes[hashToken(code)]
	delete(a.codes, hashToken(code))
	a.mu.Unlock()
	if !ok || time.Now().After(rec.expires) || rec.redirect != redirect || !pkceOK(verifier, rec.challenge) {
		http.Error(w, "invalid grant", http.StatusBadRequest)
		return
	}
	a.issue(w, rec.apiKey)
}

func (a *oauthAS) refresh(w http.ResponseWriter, r *http.Request) {
	apiKey, ok := a.lookup(r.Form.Get("refresh_token"))
	if !ok {
		http.Error(w, "invalid grant", http.StatusBadRequest)
		return
	}
	a.issue(w, apiKey)
}

func (a *oauthAS) issue(w http.ResponseWriter, apiKey string) {
	access := randomToken()
	refresh := randomToken()
	exp := time.Now().Add(time.Hour)
	a.mu.Lock()
	a.tokens[hashToken(access)] = oauthToken{apiKey: apiKey, expires: exp}
	a.tokens[hashToken(refresh)] = oauthToken{apiKey: apiKey, expires: time.Now().Add(24 * time.Hour)}
	a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token":  access,
		"refresh_token": refresh,
		"token_type":    "Bearer",
		"expires_in":    3600,
		"scope":         "mcp",
	})
}

func (a *oauthAS) keyWorks(apiKey string) bool {
	if apiKey == "" || a.apiBase == "" {
		return false
	}
	req, err := http.NewRequest(http.MethodGet, a.apiBase+"/api/v1/sessions", nil)
	if err != nil {
		return false
	}
	req.Header.Set("X-API-Key", apiKey)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func pkceOK(verifier, challenge string) bool {
	if verifier == "" || challenge == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

func randomToken() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
