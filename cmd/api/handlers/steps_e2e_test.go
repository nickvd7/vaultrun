//go:build integration

package handlers_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/cmd/api/handlers"
	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/audit"
	"github.com/nickvd7/vaultrun/internal/config"
	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/steps"
	"github.com/nickvd7/vaultrun/internal/workspace"
)

// orderPolicyServer is a stand-in for a process-model service (e.g. Praitos
// guard): it allows activities only in a fixed order and lists the next one.
func orderPolicyServer(t *testing.T, order ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in policy.StepInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		next := ""
		if len(in.History) < len(order) {
			next = order[len(in.History)]
		}
		w.Header().Set("Content-Type", "application/json")
		if in.Activity == next {
			_ = json.NewEncoder(w).Encode(map[string]any{"allowed": true})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"allowed": false,
			"reason":  fmt.Sprintf("%q is not allowed here", in.Activity),
			"details": map[string]any{"allowedNext": []string{next}},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func stepsRouter(t *testing.T, hook policy.StepHook) *gin.Engine {
	return stepsRouterWith(t, hook, config.AuthConfig{})
}

func stepsRouterWith(t *testing.T, hook policy.StepHook, auth config.AuthConfig) *gin.Engine {
	t.Helper()
	auth.MasterKey = testMasterKey
	gin.SetMode(gin.TestMode)
	r := gin.New()
	cfg := &config.Config{
		Auth:      auth,
		Workspace: config.WorkspaceConfig{BaseDir: os.TempDir(), MaxFileMB: 100},
	}
	al := audit.New(testDB, testHMACKey)
	hub := handlers.NewHub(testDB, nil, workspace.New(cfg.Workspace.BaseDir), nil, al, cfg,
		policy.AllowAll{}, nil, nil, nil, nil)
	api := r.Group("/api/v1", middleware.APIKeyAuth(testDB, testMasterKey, nil))
	keysH := handlers.NewKeyHandler(hub)
	api.POST("/keys", keysH.Create)
	svc := steps.NewService(steps.NewPGRepo(testDB), hook)
	hub.SetSteps(svc)
	stepsH := handlers.NewStepsHandler(hub, svc)
	api.POST("/sessions/:id/steps", stepsH.Declare)
	api.GET("/sessions/:id/steps", stepsH.List)
	api.POST("/sessions/:id/steps/use", stepsH.Use)
	filesH := handlers.NewFileHandler(hub)
	api.POST("/sessions/:id/files", filesH.Upload)
	runsH := handlers.NewRunHandler(hub)
	api.POST("/sessions/:id/run", runsH.Execute)
	ah := handlers.NewApprovalsHandler(hub)
	api.GET("/approvals", ah.List)
	api.POST("/approvals/:id/approve", ah.Approve)
	api.POST("/approvals/:id/deny", ah.Deny)
	api.POST("/sessions/:id/abort", ah.Abort)
	r.POST("/api/v1/approval-links/:id/approve", ah.LinkApprove)
	r.POST("/api/v1/approval-links/:id/deny", ah.LinkDeny)
	r.POST("/api/v1/approval-links/:id/abort", ah.LinkAbort)
	return r
}

func truncateStepTables(t *testing.T) {
	t.Helper()
	truncateFeatureTables(t)
	if _, err := testDB.Exec(`TRUNCATE session_steps, step_approvals`); err != nil {
		t.Fatalf("truncate session_steps: %v", err)
	}
}

type stepResp struct {
	Allowed bool            `json:"allowed"`
	Reason  string          `json:"reason"`
	History []string        `json:"history"`
	CaseID  string          `json:"case_id"`
	Details json.RawMessage `json:"details"`
	Step    steps.Record    `json:"step"`
}

func declare(t *testing.T, r *gin.Engine, key string, sid uuid.UUID, body string) (int, stepResp) {
	t.Helper()
	w := rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/steps", body, keyHdr(key))
	var out stepResp
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestStepsOrderEnforcedAndAudited(t *testing.T) {
	truncateStepTables(t)
	srv := orderPolicyServer(t, "register claim", "assess claim", "pay out")
	hook, err := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	r := stepsRouter(t, hook)
	key, principal := issueKey(t, r, "agent")
	sid := seedFeatureSession(t, principal, nil, false)

	code, res := declare(t, r, key, sid, `{"case_id":"claim-42","activity":"register claim"}`)
	if code != http.StatusOK || !res.Allowed || res.Step.Seq != 1 {
		t.Fatalf("register: %d %+v", code, res)
	}

	code, res = declare(t, r, key, sid, `{"case_id":"claim-42","activity":"pay out","args":{"amount":1200}}`)
	if code != http.StatusForbidden || res.Allowed {
		t.Fatalf("pay out before assess must be denied: %d %+v", code, res)
	}
	if res.Reason == "" || string(res.Details) == "" || res.Step.Seq != 2 {
		t.Fatalf("deny must carry reason, details and seq: %+v", res)
	}
	if len(res.History) != 1 || res.History[0] != "register claim" {
		t.Fatalf("denied step leaked into history: %v", res.History)
	}

	for _, a := range []string{"assess claim", "pay out"} {
		code, res = declare(t, r, key, sid, fmt.Sprintf(`{"case_id":"claim-42","activity":%q}`, a))
		if code != http.StatusOK {
			t.Fatalf("%s: %d %+v", a, code, res)
		}
	}
	if len(res.History) != 3 || res.Step.Seq != 4 {
		t.Fatalf("final history/seq: %v %d", res.History, res.Step.Seq)
	}

	// List returns all four declarations, denial included.
	w := rec(r, "GET", "/api/v1/sessions/"+sid.String()+"/steps?case_id=claim-42", "", keyHdr(key))
	var list struct {
		Steps []steps.Record `json:"steps"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Steps) != 4 {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if list.Steps[1].Allowed || string(list.Steps[1].Args) != `{"amount":1200}` {
		t.Fatalf("stored denial: %+v args=%s", list.Steps[1], list.Steps[1].Args)
	}

	// Every decision is in the audit log, chained and signed.
	var counts []struct {
		Action string `db:"action"`
		N      int    `db:"n"`
	}
	if err := testDB.Select(&counts, `
		SELECT action, COUNT(*) AS n FROM audit_logs
		WHERE session_id = $1 AND action LIKE 'step.%' GROUP BY action ORDER BY action`, sid); err != nil {
		t.Fatal(err)
	}
	if len(counts) != 2 || counts[0].Action != "step.allowed" || counts[0].N != 3 ||
		counts[1].Action != "step.denied" || counts[1].N != 1 {
		t.Fatalf("audit counts: %+v", counts)
	}
	var unsigned int
	if err := testDB.Get(&unsigned, `
		SELECT COUNT(*) FROM audit_logs
		WHERE session_id = $1 AND action LIKE 'step.%' AND (seq IS NULL OR sig = '')`, sid); err != nil {
		t.Fatal(err)
	}
	if unsigned != 0 {
		t.Fatalf("%d step audit entries are not chained/signed", unsigned)
	}
}

func TestStepsFailClosedWhenPolicyDown(t *testing.T) {
	truncateStepTables(t)
	srv := orderPolicyServer(t, "register claim")
	url := srv.URL
	srv.Close()
	hook, _ := policy.NewWebhookStepHook(url, policy.WebhookOptions{Timeout: 300 * time.Millisecond})
	r := stepsRouter(t, hook)
	key, principal := issueKey(t, r, "agent")
	sid := seedFeatureSession(t, principal, nil, false)

	code, res := declare(t, r, key, sid, `{"activity":"register claim"}`)
	if code != http.StatusForbidden || res.Allowed || res.Reason == "" {
		t.Fatalf("policy down must deny: %d %+v", code, res)
	}
	if res.CaseID != sid.String() {
		t.Fatalf("case should default to session id, got %q", res.CaseID)
	}
}

func TestStepsAccessAndValidation(t *testing.T) {
	truncateStepTables(t)
	r := stepsRouter(t, nil)
	ownerKey, owner := issueKey(t, r, "owner")
	otherKey, _ := issueKey(t, r, "other")
	sid := seedFeatureSession(t, owner, nil, false)

	if code, _ := declare(t, r, otherKey, sid, `{"activity":"x"}`); code != http.StatusNotFound {
		t.Fatalf("foreign session: want 404, got %d", code)
	}
	w := rec(r, "GET", "/api/v1/sessions/"+sid.String()+"/steps", "", keyHdr(otherKey))
	if w.Code != http.StatusNotFound {
		t.Fatalf("foreign list: want 404, got %d", w.Code)
	}
	for _, body := range []string{`{}`, `{"activity":"   "}`, `not json`} {
		if code, _ := declare(t, r, ownerKey, sid, body); code != http.StatusBadRequest {
			t.Fatalf("body %s: want 400, got %d", body, code)
		}
	}
	if code, _ := declare(t, r, ownerKey, uuid.New(), `{"activity":"x"}`); code != http.StatusNotFound {
		t.Fatalf("unknown session: want 404, got %d", code)
	}
	w = rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/steps", `{"activity":"x"}`, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("no key: want 401, got %d", w.Code)
	}
	// NUL characters: a clean 400, never a 500 that leaves the attempt unaudited.
	for _, body := range []string{`{"activity":"a\u0000b"}`, `{"activity":"x","case_id":"c\u0000"}`,
		`{"activity":"x","args":{"k":"v\u0000"}}`} {
		if code, _ := declare(t, r, ownerKey, sid, body); code != http.StatusBadRequest {
			t.Fatalf("body %s: want 400, got %d", body, code)
		}
	}
	w = rec(r, "GET", "/api/v1/sessions/"+sid.String()+"/steps?case_id=%00", "", keyHdr(ownerKey))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("list NUL case: want 400, got %d", w.Code)
	}
	// A stopped session cannot declare steps.
	if _, err := testDB.Exec(`UPDATE sessions SET stopped_at = NOW(), status = 'stopped' WHERE id = $1`, sid); err != nil {
		t.Fatal(err)
	}
	if code, _ := declare(t, r, ownerKey, sid, `{"activity":"x"}`); code != http.StatusConflict {
		t.Fatalf("stopped session: want 409, got %d", code)
	}
}

// The advisory lock serializes one case: concurrent declarations get distinct
// sequence numbers and the order policy allows the first step exactly once.
func TestStepsConcurrentDeclarationsSerialized(t *testing.T) {
	truncateStepTables(t)
	srv := orderPolicyServer(t, "register claim", "assess claim")
	hook, _ := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: 2 * time.Second})
	r := stepsRouter(t, hook)
	key, principal := issueKey(t, r, "agent")
	sid := seedFeatureSession(t, principal, nil, false)

	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := declare(t, r, key, sid, `{"case_id":"c1","activity":"register claim"}`)
			if code == http.StatusOK {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != 1 {
		t.Fatalf("allowed %d times, want exactly 1", allowed)
	}
	var n, distinct int
	_ = testDB.Get(&n, `SELECT COUNT(*) FROM session_steps WHERE session_id=$1 AND case_id='c1'`, sid)
	_ = testDB.Get(&distinct, `SELECT COUNT(DISTINCT seq) FROM session_steps WHERE session_id=$1 AND case_id='c1'`, sid)
	if n != 12 || distinct != 12 {
		t.Fatalf("rows=%d distinct seq=%d, want 12/12", n, distinct)
	}
}

// A policy that wants a person's approval: the step answers 403 with
// approval_required, is stored as such, stays out of the history and is
// audited as step.approval_required. Once approved it is an ordinary step.
func TestStepsApprovalRequired(t *testing.T) {
	truncateStepTables(t)
	approved := false
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in policy.StepInput
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		ok := approved
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if in.Activity == "pay out" && !ok {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"allowed": false, "approval_required": true, "reason": "waiting for approval #7",
				"details": map[string]any{"approval": map[string]any{"id": 7, "status": "pending"}},
			})
			return
		}
		if in.Activity == "pay out" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"allowed": true,
				"details": map[string]any{"approval": map[string]any{
					"id": 7, "status": "approved", "by": "controller@example.com",
					"at": "2026-12-09T10:00:00+00:00", "note": "invoice checked", "args": map[string]any{"x": 1},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"allowed": true})
	}))
	t.Cleanup(srv.Close)
	hook, err := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	r := stepsRouter(t, hook)
	key, principal := issueKey(t, r, "agent")
	sid := seedFeatureSession(t, principal, nil, false)

	if code, _ := declare(t, r, key, sid, `{"case_id":"inv-1","activity":"approve"}`); code != http.StatusOK {
		t.Fatalf("approve: %d", code)
	}
	w := rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/steps", `{"case_id":"inv-1","activity":"pay out"}`, keyHdr(key))
	var pending struct {
		Allowed          bool         `json:"allowed"`
		ApprovalRequired bool         `json:"approval_required"`
		Reason           string       `json:"reason"`
		History          []string     `json:"history"`
		Step             steps.Record `json:"step"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &pending)
	if w.Code != http.StatusForbidden || pending.Allowed || !pending.ApprovalRequired || pending.Reason != "waiting for approval #7" {
		t.Fatalf("pending: %d %s", w.Code, w.Body)
	}
	if len(pending.History) != 1 || !pending.Step.ApprovalRequired {
		t.Fatalf("pending history/record: %+v", pending)
	}

	mu.Lock()
	approved = true
	mu.Unlock()
	code, res := declare(t, r, key, sid, `{"case_id":"inv-1","activity":"pay out"}`)
	if code != http.StatusOK || !res.Allowed || res.Step.Seq != 3 || len(res.History) != 2 {
		t.Fatalf("approved: %d %+v", code, res)
	}

	w = rec(r, "GET", "/api/v1/sessions/"+sid.String()+"/steps?case_id=inv-1", "", keyHdr(key))
	var list struct {
		Steps []steps.Record `json:"steps"`
	}
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Steps) != 3 || !list.Steps[1].ApprovalRequired || list.Steps[2].ApprovalRequired {
		t.Fatalf("list: %s", w.Body)
	}

	var actions []string
	if err := testDB.Select(&actions, `
		SELECT action FROM audit_logs WHERE session_id = $1 AND action LIKE 'step.%' ORDER BY seq`, sid); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(actions) != "[step.allowed step.approval_required step.allowed]" {
		t.Fatalf("audit actions: %v", actions)
	}

	// The person's decision is in the signed audit entries: who, when, why;
	// nothing else from the policy's details.
	var metas []string
	if err := testDB.Select(&metas, `
		SELECT COALESCE(metadata->>'approval', '') FROM audit_logs
		WHERE session_id = $1 AND action LIKE 'step.%' ORDER BY seq`, sid); err != nil {
		t.Fatal(err)
	}
	var waited, used map[string]any
	if len(metas) != 3 || metas[0] != "" || json.Unmarshal([]byte(metas[1]), &waited) != nil ||
		json.Unmarshal([]byte(metas[2]), &used) != nil {
		t.Fatalf("approval metadata: %q", metas)
	}
	if waited["status"] != "pending" || used["status"] != "approved" || used["by"] != "controller@example.com" ||
		used["note"] != "invoice checked" || used["args"] != nil {
		t.Fatalf("approval metadata: %v / %v", waited, used)
	}
}

func TestApprovalQueueAllowsAfterAPersonApproves(t *testing.T) {
	truncateStepTables(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"allowed":false,"approval_required":true,"reason":"needs a person"}`))
	}))
	t.Cleanup(srv.Close)
	hook, err := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	r := stepsRouter(t, hook)
	key, principal := issueKey(t, r, "agent")
	sid := seedFeatureSession(t, principal, nil, false)

	w := rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/steps", `{"activity":"pay out","args":{"amount":10}}`, keyHdr(key))
	if w.Code != http.StatusForbidden {
		t.Fatalf("declare: %d %s", w.Code, w.Body)
	}
	var declared struct {
		Status     string `json:"status"`
		ApprovalID string `json:"approval_id"`
	}
	if json.Unmarshal(w.Body.Bytes(), &declared) != nil || declared.Status != "pending_approval" || declared.ApprovalID == "" {
		t.Fatalf("pending: %s", w.Body)
	}
	var paused string
	if err := testDB.Get(&paused, `SELECT status FROM sessions WHERE id = $1`, sid); err != nil || paused != "paused" {
		t.Fatalf("session status %q %v", paused, err)
	}

	// The key that asked cannot approve its own step.
	w = rec(r, "POST", "/api/v1/approvals/"+declared.ApprovalID+"/approve", `{"reason":"self"}`, keyHdr(key))
	if w.Code != http.StatusForbidden {
		t.Fatalf("four eyes: %d %s", w.Code, w.Body)
	}

	w = rec(r, "GET", "/api/v1/approvals?status=pending_approval", "", masterHdr())
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), declared.ApprovalID) {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}

	w = rec(r, "POST", "/api/v1/approvals/"+declared.ApprovalID+"/approve", `{"reason":"invoice checked"}`, masterHdr())
	if w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}

	w = rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/steps", `{"activity":"pay out","args":{"amount":10}}`, keyHdr(key))
	if w.Code != http.StatusOK {
		t.Fatalf("redeclare: %d %s", w.Code, w.Body)
	}
	var again struct {
		Allowed bool   `json:"allowed"`
		Status  string `json:"status"`
	}
	if json.Unmarshal(w.Body.Bytes(), &again) != nil || !again.Allowed || again.Status != "allowed" {
		t.Fatalf("allowed after approval: %s", w.Body)
	}

	w = rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/abort", `{"reason":"stop"}`, masterHdr())
	if w.Code != http.StatusOK {
		t.Fatalf("abort: %d %s", w.Code, w.Body)
	}
}

func approvalHook(t *testing.T) policy.StepHook {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"allowed":false,"approval_required":true,"reason":"needs a person"}`))
	}))
	t.Cleanup(srv.Close)
	hook, err := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return hook
}

func declarePending(t *testing.T, r *gin.Engine, key string, sid uuid.UUID, body string) string {
	t.Helper()
	w := rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/steps", body, keyHdr(key))
	if w.Code != http.StatusForbidden {
		t.Fatalf("declare: %d %s", w.Code, w.Body)
	}
	var declared struct {
		Status     string `json:"status"`
		ApprovalID string `json:"approval_id"`
		Token      string `json:"token"`
	}
	if json.Unmarshal(w.Body.Bytes(), &declared) != nil || declared.ApprovalID == "" || declared.Token != "" {
		t.Fatalf("pending response leaked a token or missed the id: %s", w.Body)
	}
	if strings.Contains(w.Body.String(), "token") {
		t.Fatalf("declare response mentions a token: %s", w.Body)
	}
	return declared.ApprovalID
}

func TestApprovalSecurityRefusesForeignKeysTokensAndReplay(t *testing.T) {
	truncateStepTables(t)
	r := stepsRouter(t, approvalHook(t))
	key, principal := issueKey(t, r, "agent")
	other, _ := issueKey(t, r, "other")
	sid := seedFeatureSession(t, principal, nil, false)
	id := declarePending(t, r, key, sid, `{"activity":"pay out","args":{"amount":10}}`)

	w := rec(r, "GET", "/api/v1/approvals?status=pending_approval", "", keyHdr(other))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), id) {
		t.Fatalf("foreign list: %d %s", w.Code, w.Body)
	}
	w = rec(r, "POST", "/api/v1/approvals/"+id+"/approve", `{"reason":"no"}`, keyHdr(other))
	if w.Code != http.StatusNotFound {
		t.Fatalf("foreign approve: %d %s", w.Code, w.Body)
	}
	w = rec(r, "POST", "/api/v1/approval-links/"+id+"/approve?token=stolen", `{"decided_by":"manager","reason":"ok"}`, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("query token: %d %s", w.Code, w.Body)
	}
	w = rec(r, "POST", "/api/v1/approval-links/"+id+"/approve", `{"token":"nope","decided_by":"manager","reason":"ok"}`, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("wrong token: %d %s", w.Code, w.Body)
	}

	var token string
	// The raw token is only in the webhook. Recreate it by opening is impossible,
	// so read the hash and reject a guessed token; the positive link path uses
	// a webhook capture below.
	if err := testDB.Get(&token, `SELECT token_hash FROM step_approvals WHERE id = $1`, id); err != nil || token == "" {
		t.Fatalf("token hash: %q %v", token, err)
	}
	w = rec(r, "GET", "/api/v1/approvals?status=pending_approval", "", masterHdr())
	if strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), "token_hash") {
		t.Fatalf("list leaked token material: %s", w.Body)
	}

	w = rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/steps", `{"activity":"pay out","args":{"amount":99}}`, keyHdr(key))
	if w.Code != http.StatusForbidden {
		t.Fatalf("other args: %d %s", w.Code, w.Body)
	}
	var paused string
	if err := testDB.Get(&paused, `SELECT status FROM sessions WHERE id = $1`, sid); err != nil || paused != "paused" {
		t.Fatalf("still paused: %q %v", paused, err)
	}

	w = rec(r, "POST", "/api/v1/approvals/"+id+"/deny", `{"reason":"too high"}`, masterHdr())
	if w.Code != http.StatusOK {
		t.Fatalf("deny: %d %s", w.Code, w.Body)
	}
	w = rec(r, "POST", "/api/v1/approvals/"+id+"/approve", `{"reason":"again"}`, masterHdr())
	if w.Code != http.StatusConflict {
		t.Fatalf("replay: %d %s", w.Code, w.Body)
	}
	w = rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/steps", `{"activity":"pay out","args":{"amount":10}}`, keyHdr(key))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "too high") {
		t.Fatalf("denied step stayed refused: %d %s", w.Code, w.Body)
	}
}

func TestApprovalLinkApprovesOnceAndPolicyAllowResumes(t *testing.T) {
	truncateStepTables(t)
	got := make(chan string, 1)
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"allowed":false,"approval_required":true,"reason":"needs a person"}`))
	}))
	t.Cleanup(hookSrv.Close)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Approval-Secret") != "s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct {
			Link string `json:"link"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		got <- body.Link
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(webhook.Close)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	cfg := &config.Config{
		Auth: config.AuthConfig{
			MasterKey: testMasterKey, ApprovalWebhookURL: webhook.URL, ApprovalWebhookSecret: "s3cret",
			ApprovalPublicURL: "https://proofline.example", ApprovalAPIURL: "https://vault.example",
			ApprovalLinkTTL: 30 * time.Minute,
		},
		Workspace: config.WorkspaceConfig{BaseDir: os.TempDir(), MaxFileMB: 100},
	}
	al := audit.New(testDB, testHMACKey)
	hub := handlers.NewHub(testDB, nil, workspace.New(cfg.Workspace.BaseDir), nil, al, cfg,
		policy.AllowAll{}, nil, nil, nil, nil)
	api := engine.Group("/api/v1", middleware.APIKeyAuth(testDB, testMasterKey, nil))
	api.POST("/keys", handlers.NewKeyHandler(hub).Create)
	hook, err := policy.NewWebhookStepHook(hookSrv.URL, policy.WebhookOptions{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	stepsH := handlers.NewStepsHandler(hub, steps.NewService(steps.NewPGRepo(testDB), hook))
	api.POST("/sessions/:id/steps", stepsH.Declare)
	ah := handlers.NewApprovalsHandler(hub)
	engine.POST("/api/v1/approval-links/:id/approve", ah.LinkApprove)
	engine.POST("/api/v1/approval-links/:id/deny", ah.LinkDeny)

	key, principal := issueKey(t, engine, "agent")
	sid := seedFeatureSession(t, principal, nil, false)
	id := declarePending(t, engine, key, sid, `{"activity":"pay out","args":{"amount":10}}`)

	var link string
	select {
	case link = <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("webhook did not receive the approval link")
	}
	if !strings.Contains(link, "token=") || !strings.Contains(link, id) {
		t.Fatalf("link: %s", link)
	}
	token := link[strings.Index(link, "token=")+len("token="):]
	if i := strings.Index(token, "&"); i >= 0 {
		token = token[:i]
	}

	w := rec(engine, "POST", "/api/v1/approval-links/"+id+"/approve", `{"token":"`+token+`","decided_by":"`+principal+`","reason":"self"}`, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("link four eyes: %d %s", w.Code, w.Body)
	}
	w = rec(engine, "POST", "/api/v1/approval-links/"+id+"/approve", `{"token":"`+token+`","decided_by":"manager","reason":"checked"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("link approve: %d %s", w.Code, w.Body)
	}
	w = rec(engine, "POST", "/api/v1/approval-links/"+id+"/approve", `{"token":"`+token+`","decided_by":"manager","reason":"again"}`, nil)
	var by string
	if err := testDB.Get(&by, `SELECT decided_by FROM step_approvals WHERE id = $1`, id); err != nil || by != "manager (typed on the approval link)" {
		t.Fatalf("a typed name is recorded as an identity: %q %v", by, err)
	}
	if w.Code != http.StatusForbidden && w.Code != http.StatusConflict {
		t.Fatalf("token replay: %d %s", w.Code, w.Body)
	}
	var status string
	if err := testDB.Get(&status, `SELECT status FROM sessions WHERE id = $1`, sid); err != nil || status == "paused" {
		t.Fatalf("session stayed paused: %q %v", status, err)
	}
}

func TestPolicyAllowClosesPendingApprovalAndResumes(t *testing.T) {
	truncateStepTables(t)
	allowed := false
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ok := allowed
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			_, _ = w.Write([]byte(`{"allowed":false,"approval_required":true,"reason":"needs a person"}`))
			return
		}
		_, _ = w.Write([]byte(`{"allowed":true,"details":{"approval":{"id":7,"status":"approved","by":"controller@example.com","note":"invoice checked"}}}`))
	}))
	t.Cleanup(srv.Close)
	hook, err := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	r := stepsRouter(t, hook)
	key, principal := issueKey(t, r, "agent")
	sid := seedFeatureSession(t, principal, nil, false)
	declarePending(t, r, key, sid, `{"case_id":"inv-1","activity":"pay out"}`)

	mu.Lock()
	allowed = true
	mu.Unlock()
	w := rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/steps", `{"case_id":"inv-1","activity":"pay out"}`, keyHdr(key))
	if w.Code != http.StatusOK {
		t.Fatalf("policy allow: %d %s", w.Code, w.Body)
	}
	var status, approval string
	if err := testDB.Get(&status, `SELECT status FROM sessions WHERE id = $1`, sid); err != nil || status == "paused" {
		t.Fatalf("session stayed paused after the policy allowed the step: %q %v", status, err)
	}
	if err := testDB.Get(&approval, `SELECT status FROM step_approvals WHERE session_id = $1`, sid); err != nil || approval != "approved" {
		t.Fatalf("queue item: %q %v", approval, err)
	}
}

// setLinkToken gives a waiting approval a known link token; the real one is
// only in the webhook.
func setLinkToken(t *testing.T, id, token string) {
	t.Helper()
	sum := sha256.Sum256([]byte(token))
	if _, err := testDB.Exec(`UPDATE step_approvals SET token_hash = $1 WHERE id = $2`, hex.EncodeToString(sum[:]), id); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalsFollowThePolicy(t *testing.T) {
	truncateStepTables(t)
	r := stepsRouterWith(t, approvalHook(t), config.AuthConfig{StepApprovals: "policy"})
	key, principal := issueKey(t, r, "agent")
	sid := seedFeatureSession(t, principal, nil, false)
	id := declarePending(t, r, key, sid, `{"activity":"pay out","args":{"amount":10}}`)

	setLinkToken(t, id, "link-token")
	for _, verb := range []string{"approve", "deny"} {
		w := rec(r, "POST", "/api/v1/approval-links/"+id+"/"+verb, `{"token":"link-token","decided_by":"manager"}`, nil)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "policy service") {
			t.Fatalf("link %s: %d %s", verb, w.Code, w.Body)
		}
	}
	// A decision in VaultRun is recorded, but the policy still wants a person.
	if w := rec(r, "POST", "/api/v1/approvals/"+id+"/approve", `{"reason":"ok"}`, masterHdr()); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	again := declarePending(t, r, key, sid, `{"activity":"pay out","args":{"amount":10}}`)

	setLinkToken(t, again, "stop-token")
	if w := rec(r, "POST", "/api/v1/approval-links/"+again+"/abort", `{"token":"stop-token","decided_by":"manager"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("link abort: %d %s", w.Code, w.Body)
	}
}

func makeWorkspace(t *testing.T, sid uuid.UUID) {
	t.Helper()
	dir, err := workspace.New(os.TempDir()).Create(sid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
}

func upload(r *gin.Engine, key string, sid uuid.UUID) *httptest.ResponseRecorder {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "log.jsonl")
	_, _ = fw.Write([]byte("{}\n"))
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/api/v1/sessions/"+sid.String()+"/files", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-API-Key", key)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestStepsOnlySessionKeepsItsLogWhileAPersonDecides(t *testing.T) {
	truncateStepTables(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in policy.StepInput
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.Header().Set("Content-Type", "application/json")
		if in.Activity == "pay out" {
			_, _ = w.Write([]byte(`{"allowed":false,"approval_required":true,"reason":"needs a person"}`))
			return
		}
		_, _ = w.Write([]byte(`{"allowed":true}`))
	}))
	t.Cleanup(srv.Close)
	hook, err := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	r := stepsRouterWith(t, hook, config.AuthConfig{StepEnforce: true})
	key, principal := issueKey(t, r, "gateway")
	sid := seedFeatureSession(t, principal, nil, false)
	makeWorkspace(t, sid)
	if _, err := testDB.Exec(`UPDATE sessions SET steps_only = true, step_enforce = true WHERE id = $1`, sid); err != nil {
		t.Fatal(err)
	}
	declarePending(t, r, key, sid, `{"case_id":"c1","activity":"pay out"}`)

	if w := upload(r, key, sid); w.Code >= 300 {
		t.Fatalf("the log was refused while the session waits: %d %s", w.Code, w.Body)
	}
	code, got := declare(t, r, key, sid, `{"case_id":"c1","activity":"write note"}`)
	if code != http.StatusOK {
		t.Fatalf("declare: %d", code)
	}
	use := `{"case_id":"c1","step_id":"` + got.Step.ID.String() + `","effect":"write_note"}`
	if w := rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/steps/use", use, keyHdr(key)); w.Code != http.StatusOK {
		t.Fatalf("use: %d %s", w.Code, w.Body)
	}
	if w := rec(r, "POST", "/api/v1/sessions/"+sid.String()+"/steps/use", use, keyHdr(key)); w.Code != http.StatusForbidden {
		t.Fatalf("a step was spent twice: %d %s", w.Code, w.Body)
	}

	// A session with a container is still frozen.
	other := seedFeatureSession(t, principal, nil, false)
	declarePending(t, r, key, other, `{"case_id":"c2","activity":"pay out"}`)
	if w := upload(r, key, other); w.Code != http.StatusConflict {
		t.Fatalf("upload into a paused sandbox: %d %s", w.Code, w.Body)
	}
}

func TestASessionKeepsTheEnforcementItIsRecordedWith(t *testing.T) {
	truncateStepTables(t)
	hook := policy.AllowAllSteps{}
	enforced := func(auth config.AuthConfig, recorded, network bool) bool {
		t.Helper()
		r := stepsRouterWith(t, hook, auth)
		key, principal := issueKey(t, r, "agent-"+uuid.NewString()[:8])
		sid := seedFeatureSession(t, principal, nil, false)
		if _, err := testDB.Exec(`UPDATE sessions SET step_enforce = $1, network_enabled = $2 WHERE id = $3`,
			recorded, network, sid); err != nil {
			t.Fatal(err)
		}
		makeWorkspace(t, sid)
		w := upload(r, key, sid)
		no := w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), "step_id is required")
		if !no && w.Code >= 300 {
			t.Fatalf("upload: %d %s", w.Code, w.Body)
		}
		return no
	}
	on := config.AuthConfig{StepEnforce: true}
	free := config.AuthConfig{StepEnforce: true, StepOfflineFree: true}
	for _, c := range []struct {
		name              string
		auth              config.AuthConfig
		recorded, network bool
		want              bool
	}{
		{"off", config.AuthConfig{}, false, false, false},
		{"turned off after the session started", config.AuthConfig{}, true, false, true},
		{"on", on, false, false, true},
		{"offline sandbox let free", free, false, false, false},
		{"offline sandbox recorded as enforced", free, true, false, true},
		{"sandbox with a network", free, false, true, true},
	} {
		if got := enforced(c.auth, c.recorded, c.network); got != c.want {
			t.Errorf("%s: enforced = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestARejectionInThePolicyServiceClosesTheQueue(t *testing.T) {
	truncateStepTables(t)
	var rejected atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if rejected.Load() {
			_, _ = w.Write([]byte(`{"allowed":false,"reason":"rejected","details":{"approval":{"id":7,"status":"rejected","by":"controller@example.com","note":"wrong vendor"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"allowed":false,"approval_required":true,"reason":"needs a person"}`))
	}))
	t.Cleanup(srv.Close)
	hook, err := policy.NewWebhookStepHook(srv.URL, policy.WebhookOptions{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	r := stepsRouterWith(t, hook, config.AuthConfig{StepApprovals: "policy"})
	key, principal := issueKey(t, r, "agent")
	sid := seedFeatureSession(t, principal, nil, false)
	id := declarePending(t, r, key, sid, `{"case_id":"inv-1","activity":"pay out"}`)
	rejected.Store(true)
	if code, _ := declare(t, r, key, sid, `{"case_id":"inv-1","activity":"pay out"}`); code != http.StatusForbidden {
		t.Fatalf("declare after the rejection: %d", code)
	}
	var row struct {
		Status string `db:"status"`
		By     string `db:"decided_by"`
	}
	if err := testDB.Get(&row, `SELECT status, decided_by FROM step_approvals WHERE id = $1`, id); err != nil || row.Status != "denied" || row.By != "controller@example.com" {
		t.Fatalf("queue item: %+v %v", row, err)
	}
	var status string
	if err := testDB.Get(&status, `SELECT status FROM sessions WHERE id = $1`, sid); err != nil || status == "paused" {
		t.Fatalf("session stayed paused: %q %v", status, err)
	}
}
