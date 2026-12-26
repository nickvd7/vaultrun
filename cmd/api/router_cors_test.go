package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/nickvd7/vaultrun/internal/audit"
	"github.com/nickvd7/vaultrun/internal/config"
	"github.com/nickvd7/vaultrun/internal/jobqueue"
	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/runner"
	"github.com/nickvd7/vaultrun/internal/workspace"
)

// newCORSTestRouter builds the production router with empty CORS_ALLOWED_ORIGINS
// and a stub SAML ACS handler so CORS behaviour can be asserted without SSO.
func newCORSTestRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		Auth:      config.AuthConfig{MasterKey: "cors-test-master-key"},
		Docker:    config.DockerConfig{DefaultImage: "python:3.12-slim"},
		Server:    config.ServerConfig{CORSOrigins: nil, RateLimit: 0},
		Workspace: config.WorkspaceConfig{BaseDir: t.TempDir(), MaxFileMB: 100},
	}
	ws := workspace.New(cfg.Workspace.BaseDir)
	al := audit.New(nil, "")
	rnr := runner.New(nil, nil, al, policy.AllowAll{})
	queue := jobqueue.New(rnr, 1, 8, "")

	ent := enterpriseHooks{
		registerAuthRoutes: func(r *gin.Engine) {
			r.POST("/auth/saml/acs", func(c *gin.Context) {
				c.String(http.StatusOK, "acs-ok")
			})
		},
	}

	return newRouter(cfg, nil, nil, ws, rnr, al, policy.AllowAll{}, queue,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, ent)
}

func TestSAMLACSExemptFromCORSOriginRejection(t *testing.T) {
	r := newCORSTestRouter(t)

	req := httptest.NewRequest(http.MethodPost, "/auth/saml/acs", nil)
	req.Header.Set("Origin", "https://idp.example.com")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code == http.StatusForbidden {
		t.Fatalf("POST /auth/saml/acs with unlisted IdP Origin must not be CORS-rejected with 403; got %d body=%q",
			w.Code, w.Body.String())
	}
	if w.Code != http.StatusOK {
		t.Fatalf("POST /auth/saml/acs: want 200 from stub ACS, got %d body=%q", w.Code, w.Body.String())
	}
	if got := w.Body.String(); got != "acs-ok" {
		t.Fatalf("POST /auth/saml/acs body: want acs-ok, got %q", got)
	}
}

func TestAPIV1StillRejectedByCORSForUnlistedOrigin(t *testing.T) {
	r := newCORSTestRouter(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("X-API-Key", "cors-test-master-key")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("GET /api/v1/sessions with unlisted Origin must be CORS-rejected with 403; got %d body=%q",
			w.Code, w.Body.String())
	}
}
