//go:build integration

package handlers_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/nickvd7/vaultrun/cmd/api/handlers"
	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/audit"
	"github.com/nickvd7/vaultrun/internal/config"
	"github.com/nickvd7/vaultrun/internal/evidence"
	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/steps"
	"github.com/nickvd7/vaultrun/internal/workspace"
)

// The hub has no Docker client: a steps-only session must never need one.
func TestStepsOnlySession(t *testing.T) {
	truncateStepTables(t)
	t.Setenv("MAX_SESSIONS_PER_ACTOR", "1")
	t.Setenv("MAX_STEPS_ONLY_SESSIONS_PER_ACTOR", "2")
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{Auth: config.AuthConfig{MasterKey: testMasterKey},
		Workspace: config.WorkspaceConfig{BaseDir: t.TempDir(), MaxFileMB: 1}}
	hub := handlers.NewHub(testDB, nil, workspace.New(cfg.Workspace.BaseDir), nil, audit.New(testDB, testHMACKey), cfg,
		policy.AllowAll{}, nil, nil, nil, nil)
	hub.SetEvidenceSigner(newSignerT(t))
	r := gin.New()
	api := r.Group("/api/v1", middleware.APIKeyAuth(testDB, testMasterKey, nil))
	api.POST("/keys", handlers.NewKeyHandler(hub).Create)
	orgs := handlers.NewOrgHandler(hub)
	api.POST("/orgs", orgs.Create)
	api.POST("/orgs/:id/members", orgs.AddMember)
	sess := handlers.NewSessionHandler(hub)
	api.POST("/sessions", sess.Create)
	api.DELETE("/sessions/:id", sess.Delete)
	api.POST("/sessions/:id/run", handlers.NewRunHandler(hub).Execute)
	api.GET("/sessions/:id/evidence", handlers.NewEvidenceHandler(hub).Export)
	stepsH := handlers.NewStepsHandler(hub, steps.NewService(steps.NewPGRepo(testDB), nil))
	api.POST("/sessions/:id/steps", stepsH.Declare)

	call := func(method, path, key, body string, want int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("X-API-Key", key)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	a := call("POST", "/keys", testMasterKey, `{"name":"agent-a"}`, http.StatusCreated)
	b := call("POST", "/keys", testMasterKey, `{"name":"agent-b"}`, http.StatusCreated)
	outsider := call("POST", "/keys", testMasterKey, `{"name":"outsider"}`, http.StatusCreated)
	org := call("POST", "/orgs", testMasterKey, `{"name":"claims"}`, http.StatusCreated)["id"].(string)
	// Default membership is executor. Session delete requires org admin, and
	// creators are no longer exempt from that role on org-scoped sessions.
	call("POST", "/orgs/"+org+"/members", testMasterKey, `{"principal":"`+a["id"].(string)+`","role":"admin"}`, http.StatusCreated)
	call("POST", "/orgs/"+org+"/members", testMasterKey, `{"principal":"`+b["id"].(string)+`"}`, http.StatusCreated)
	keyA, keyB, keyO := a["key"].(string), b["key"].(string), outsider["key"].(string)

	for _, extra := range []string{`"image":"alpine"`, `"network_enabled":true`, `"timeout_seconds":60`, `"memory_limit_mb":64`,
		`"snapshot_id":"x"`, `"gpu_enabled":true`, `"replay_enabled":true`} {
		call("POST", "/sessions", keyA, `{"steps_only":true,`+extra+`}`, http.StatusBadRequest)
	}
	call("POST", "/sessions", keyO, `{"steps_only":true,"org_id":"`+org+`"}`, http.StatusForbidden)

	s := call("POST", "/sessions", keyA, `{"steps_only":true,"name":"claim 1","org_id":"`+org+`"}`, http.StatusCreated)
	id := s["id"].(string)
	if s["steps_only"] != true || s["container_id"] != nil {
		t.Fatalf("unexpected session: %v", s)
	}
	// Not in the sandbox quota (1), but in its own (2).
	strict := call("POST", "/sessions", keyA, `{"steps_only":true,"step_enforce":true}`, http.StatusCreated)
	if s["step_enforce"] != false || strict["step_enforce"] != true {
		t.Errorf("step_enforce: %v by default, %v when asked", s["step_enforce"], strict["step_enforce"])
	}
	call("POST", "/sessions", keyA, `{"steps_only":true}`, http.StatusTooManyRequests)

	call("POST", "/sessions/"+id+"/run", keyA, `{"command":"ls"}`, http.StatusConflict)
	call("POST", "/sessions/"+id+"/steps", keyA, `{"case_id":"c1","activity":"register"}`, http.StatusOK)
	call("POST", "/sessions/"+id+"/steps", keyO, `{"case_id":"c1","activity":"pay"}`, http.StatusNotFound)
	second := call("POST", "/sessions/"+id+"/steps", keyB, `{"case_id":"c1","activity":"assess"}`, http.StatusOK)
	if h := second["history"].([]any); len(h) != 2 {
		t.Fatalf("both agents work on one history, got %v", h)
	}

	env := call("GET", "/sessions/"+id+"/evidence", testMasterKey, "", http.StatusOK)
	raw, err := base64.StdEncoding.DecodeString(env["pack"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var pack evidence.Pack
	if err := json.Unmarshal(raw, &pack); err != nil {
		t.Fatal(err)
	}
	if !pack.Session.StepsOnly {
		t.Error("the pack does not say that the session had no container")
	}
	who := map[any]string{}
	for _, e := range pack.Audit.Entries {
		if e.Action == "step.allowed" {
			who[e.Metadata["activity"]] = e.ActorName
		}
	}
	if who["register"] != "agent-a" || who["assess"] != "agent-b" {
		t.Errorf("each step must name its agent, got %v", who)
	}
	call("DELETE", "/sessions/"+id, keyA, "", http.StatusOK)
	call("POST", "/sessions/"+id+"/steps", keyA, `{"case_id":"c1","activity":"pay"}`, http.StatusConflict)
}
