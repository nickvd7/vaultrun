//go:build integration

package handlers_test

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/cmd/api/handlers"
	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/audit"
	"github.com/nickvd7/vaultrun/internal/config"
	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/secrets"
	"github.com/nickvd7/vaultrun/internal/workspace"
)

func newBrokerRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	cfg := &config.Config{
		Auth:      config.AuthConfig{MasterKey: testMasterKey},
		Workspace: config.WorkspaceConfig{BaseDir: t.TempDir(), MaxFileMB: 100},
	}
	hub := handlers.NewHub(testDB, nil, workspace.New(cfg.Workspace.BaseDir), nil, audit.New(testDB, ""), cfg, policy.AllowAll{}, nil, secrets.New(), nil, nil)
	api := r.Group("/api/v1", middleware.APIKeyAuth(testDB, testMasterKey, nil))
	bh := handlers.NewBrokerHandler(hub)
	api.POST("/sessions/:id/query", bh.Query)
	api.POST("/sessions/:id/github", bh.GitHub)
	api.POST("/sessions/:id/s3", bh.S3)
	return r
}

func insertBrokerSession(t *testing.T, hosts string) string {
	t.Helper()
	id := uuid.NewString()
	_, err := testDB.Exec(`
		INSERT INTO sessions (id, name, image, status, network_enabled, cpu_limit,
		    memory_limit_mb, timeout_seconds, workspace_path, labels, allowed_hosts,
		    created_by, created_at, updated_at)
		VALUES ($1, 'broker', 'python:3.12-slim', 'running', true, 1.0,
		    512, 300, '/tmp/ws', '{}', $2, 'master', NOW(), NOW())`, id, hosts)
	if err != nil {
		t.Fatalf("insert session: %v", err)
	}
	return id
}

func TestBrokerQueryUsesSecretAndAllowlist(t *testing.T) {
	truncateAll(t)
	dsn := os.Getenv("INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("INTEGRATION_DSN is required")
	}
	t.Setenv("VAULTRUN_SECRET_PG_DSN", dsn)
	r := newBrokerRouter(t)

	denied := insertBrokerSession(t, "{example.com}")
	w := rec(r, http.MethodPost, "/api/v1/sessions/"+denied+"/query",
		`{"secret":"PG_DSN","mode":"query","sql":"SELECT 1"}`, masterHdr())
	if w.Code != http.StatusForbidden {
		t.Fatalf("deny status %d %s", w.Code, w.Body.String())
	}

	allowed := insertBrokerSession(t, "{127.0.0.1,localhost}")
	w = rec(r, http.MethodPost, "/api/v1/sessions/"+allowed+"/query",
		`{"secret":"PG_DSN","mode":"query","sql":"SELECT 1 AS n"}`, masterHdr())
	if w.Code != http.StatusOK {
		t.Fatalf("query status %d %s", w.Code, w.Body.String())
	}
	var out struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Body == "" || strings.Contains(out.Body, "testpassword") {
		t.Fatalf("response leaked or empty: %q", out.Body)
	}
}

func TestBrokerGitHubRequiresAllowlist(t *testing.T) {
	truncateAll(t)
	t.Setenv("VAULTRUN_SECRET_GITHUB_TOKEN", "ghp_not_a_real_token")
	r := newBrokerRouter(t)
	id := insertBrokerSession(t, "{example.com}")
	w := rec(r, http.MethodPost, "/api/v1/sessions/"+id+"/github",
		`{"secret":"GITHUB_TOKEN","action":"default_branch","owner":"nickvd7","repo":"vaultrun"}`, masterHdr())
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
}
