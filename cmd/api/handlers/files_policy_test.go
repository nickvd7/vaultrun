package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/nickvd7/vaultrun/internal/audit"
	"github.com/nickvd7/vaultrun/internal/config"
	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/workspace"
)

func bundledPolicyPath(t *testing.T, name string) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "policy", name)
}

func loadBundledPolicy(t *testing.T, name string) *policy.OPAHook {
	t.Helper()
	hook, err := policy.NewOPAHookFromFile(context.Background(), bundledPolicyPath(t, name))
	if err != nil {
		t.Fatalf("compile %s: %v", name, err)
	}
	return hook
}

func TestPolicyFilePath(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"/script.py", "/workspace/script.py"},
		{"/sub/dir/file.py", "/workspace/sub/dir/file.py"},
		{"/workspace/script.py", "/workspace/workspace/script.py"},
		{"/.env", "/workspace/.env"},
		{"/.ssh/id_rsa", "/workspace/.ssh/id_rsa"},
		{"/etc/passwd", "/workspace/etc/passwd"},
	}
	for _, tc := range cases {
		if got := policyFilePath(tc.in); got != tc.want {
			t.Errorf("policyFilePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCleanUserPathToPolicyFilePath(t *testing.T) {
	cases := []struct {
		raw, wantClean, wantPolicy string
	}{
		{"script.py", "/script.py", "/workspace/script.py"},
		{"/script.py", "/script.py", "/workspace/script.py"},
		{"sub/dir/file.py", "/sub/dir/file.py", "/workspace/sub/dir/file.py"},
		{"/workspace/script.py", "/workspace/script.py", "/workspace/workspace/script.py"},
		{".env", "/.env", "/workspace/.env"},
		{"%2eenv", "/.env", "/workspace/.env"}, // decoded once before policy
		{"percent%41.txt", "/percentA.txt", "/workspace/percentA.txt"},
		{".ssh/id_rsa", "/.ssh/id_rsa", "/workspace/.ssh/id_rsa"},
		{"/etc/passwd", "/etc/passwd", "/workspace/etc/passwd"},
		{"./x", "/x", "/workspace/x"},
		{"a//b", "/a/b", "/workspace/a/b"},
	}
	for _, tc := range cases {
		cleaned, err := cleanUserPath(tc.raw)
		if err != nil {
			t.Errorf("cleanUserPath(%q) unexpected err: %v", tc.raw, err)
			continue
		}
		if cleaned != tc.wantClean {
			t.Errorf("cleanUserPath(%q) = %q, want %q", tc.raw, cleaned, tc.wantClean)
		}
		if got := policyFilePath(cleaned); got != tc.wantPolicy {
			t.Errorf("policyFilePath(cleanUserPath(%q)) = %q, want %q", tc.raw, got, tc.wantPolicy)
		}
	}
}

func TestCleanUserPathRejectsTraversalAndRoot(t *testing.T) {
	for _, in := range []string{
		"../etc/passwd",
		"/a/../b",
		"a/../../x",
		"..",
		"/",
		".",
		"./",
		"%2e%2e/etc/passwd",
	} {
		if _, err := cleanUserPath(in); err == nil {
			t.Errorf("cleanUserPath(%q) = nil error, want rejection", in)
		}
	}
}

// TestBundledPoliciesDenyRawAPIPathButAllowContainerPath is the core
// regression: cleanUserPath("script.py") == "/script.py", which production
// and restrictive deny for writes; policyFilePath makes them allow.
func TestBundledPoliciesDenyRawAPIPathButAllowContainerPath(t *testing.T) {
	sid := uuid.New()
	ctx := context.Background()

	for _, name := range []string{"production.rego", "restrictive.rego"} {
		t.Run(name, func(t *testing.T) {
			hook := loadBundledPolicy(t, name)

			cleaned, err := cleanUserPath("script.py")
			if err != nil {
				t.Fatal(err)
			}
			if cleaned != "/script.py" {
				t.Fatalf("cleanUserPath(script.py) = %q", cleaned)
			}

			if d := hook.EvalFileAccess(ctx, sid, cleaned, true); d.Allowed {
				t.Fatalf("%s unexpectedly allowed write to raw API path %q", name, cleaned)
			}
			policyPath := policyFilePath(cleaned)
			if d := hook.EvalFileAccess(ctx, sid, policyPath, true); !d.Allowed {
				t.Fatalf("%s denied write to %q: %s", name, policyPath, d.Reason)
			}

			nested, err := cleanUserPath("sub/script.py")
			if err != nil {
				t.Fatal(err)
			}
			if d := hook.EvalFileAccess(ctx, sid, policyFilePath(nested), true); !d.Allowed {
				t.Fatalf("%s denied nested write %q: %s", name, policyFilePath(nested), d.Reason)
			}

			// Reads are allowed anywhere by both policies (including raw API paths).
			if d := hook.EvalFileAccess(ctx, sid, cleaned, false); !d.Allowed {
				t.Fatalf("%s denied read of %q: %s", name, cleaned, d.Reason)
			}
			if d := hook.EvalFileAccess(ctx, sid, policyFilePath(cleaned), false); !d.Allowed {
				t.Fatalf("%s denied read of %q: %s", name, policyFilePath(cleaned), d.Reason)
			}
		})
	}

	t.Run("default.rego", func(t *testing.T) {
		hook := loadBundledPolicy(t, "default.rego")
		cleaned, _ := cleanUserPath("script.py")
		if d := hook.EvalFileAccess(ctx, sid, cleaned, true); !d.Allowed {
			t.Fatalf("default.rego should allow raw path writes, got %s", d.Reason)
		}
		if d := hook.EvalFileAccess(ctx, sid, policyFilePath(cleaned), true); !d.Allowed {
			t.Fatalf("default.rego should allow container path writes, got %s", d.Reason)
		}
	})
}

func TestBundledPoliciesFileAccessMatrix(t *testing.T) {
	sid := uuid.New()
	ctx := context.Background()

	type check struct {
		path  string
		write bool
		want  bool
	}

	cases := map[string][]check{
		"production.rego": {
			{"/workspace/script.py", true, true},
			{"/workspace/sub/script.py", true, true},
			{"/workspace/.env", true, true}, // bundled policies do not special-case secrets
			{"/workspace/.ssh/id_rsa", true, true},
			{"/tmp/out.txt", true, true},
			{"/script.py", true, false},
			{"/etc/passwd", true, false},
			{"/workspace/script.py", false, true},
			{"/etc/passwd", false, true},
			{"/script.py", false, true},
		},
		"restrictive.rego": {
			{"/workspace/script.py", true, true},
			{"/workspace/sub/script.py", true, true},
			{"/workspace/.env", true, true},
			{"/tmp/out.txt", true, false}, // restrictive: writes only under /workspace
			{"/script.py", true, false},
			{"/etc/passwd", true, false},
			{"/workspace/script.py", false, true},
			{"/etc/passwd", false, true},
		},
		"default.rego": {
			{"/workspace/script.py", true, true},
			{"/script.py", true, true},
			{"/etc/passwd", true, true},
			{"/etc/passwd", false, true},
		},
	}

	for name, checks := range cases {
		t.Run(name, func(t *testing.T) {
			hook := loadBundledPolicy(t, name)
			for _, c := range checks {
				d := hook.EvalFileAccess(ctx, sid, c.path, c.write)
				if d.Allowed != c.want {
					t.Errorf("EvalFileAccess(%q, write=%v) allowed=%v want %v (%s)",
						c.path, c.write, d.Allowed, c.want, d.Reason)
				}
			}
		})
	}
}

// pathCaptureHook records every EvalFileAccess path/write flag and delegates
// to an inner hook (or allows everything when inner is nil).
type pathCaptureHook struct {
	inner policy.Hook
	paths []string
	writes []bool
}

func (h *pathCaptureHook) EvalCommand(ctx context.Context, sid uuid.UUID, cmd string, args []string) policy.Decision {
	if h.inner != nil {
		return h.inner.EvalCommand(ctx, sid, cmd, args)
	}
	return policy.Decision{Allowed: true}
}

func (h *pathCaptureHook) EvalFileAccess(ctx context.Context, sid uuid.UUID, path string, write bool) policy.Decision {
	h.paths = append(h.paths, path)
	h.writes = append(h.writes, write)
	if h.inner != nil {
		return h.inner.EvalFileAccess(ctx, sid, path, write)
	}
	return policy.Decision{Allowed: true}
}

func newFileTestDB(t *testing.T) (*sqlx.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return sqlx.NewDb(db, "sqlmock"), mock
}

func expectSession(mock sqlmock.Sqlmock, id uuid.UUID) {
	now := time.Now().UTC()
	rows := sqlmock.NewRows([]string{
		"id", "name", "image", "status", "container_id", "network_enabled",
		"cpu_limit", "memory_limit_mb", "timeout_seconds", "workspace_path",
		"labels", "allowed_hosts", "created_by", "created_at", "updated_at",
		"stopped_at", "paused_at", "pause_reason", "org_id", "steps_only",
		"step_enforce", "replay_enabled", "forked_from_checkpoint_id",
		"total_cost", "last_cost_update", "template_id", "max_agents",
		"allow_collaboration",
	}).AddRow(
		id, nil, "python:3.12-slim", "running", nil, false,
		1.0, 512, 300, "/tmp/ws",
		[]byte("{}"), "{}", "master", now, now,
		nil, nil, "", nil, false,
		false, false, nil,
		nil, nil, nil, nil, nil,
	)
	mock.ExpectQuery(`SELECT \* FROM sessions WHERE id = \$1`).
		WithArgs(id).
		WillReturnRows(rows)
}

func expectAuditInsert(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`INSERT INTO audit_logs`).
		WillReturnResult(sqlmock.NewResult(1, 1))
}

func expectUpsertFile(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`INSERT INTO files`).
		WillReturnResult(sqlmock.NewResult(1, 1))
}

func expectDeleteFile(mock sqlmock.Sqlmock, sessionID uuid.UUID, path string) {
	mock.ExpectExec(`DELETE FROM files WHERE session_id = \$1 AND path = \$2`).
		WithArgs(sessionID, path).
		WillReturnResult(sqlmock.NewResult(0, 1))
}

func newFileTestHub(t *testing.T, hook policy.Hook, mockDB *sqlx.DB) (*Hub, *workspace.Manager, uuid.UUID) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	base := t.TempDir()
	ws := workspace.New(base)
	sid := uuid.New()
	if _, err := ws.Create(sid); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	cfg := &config.Config{
		Auth:      config.AuthConfig{MasterKey: "test-master"},
		Workspace: config.WorkspaceConfig{BaseDir: base, MaxFileMB: 10},
	}
	hub := NewHub(mockDB, nil, ws, nil, audit.New(mockDB, ""), cfg, hook, nil, nil, nil, nil)
	return hub, ws, sid
}

// fileTestRouter mounts file routes with a master actor, so ServeHTTP exercises
// real status codes (CreateTestContext swallows StatusNoContent as 200).
func fileTestRouter(fh *FileHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("actor", "master")
		c.Next()
	})
	r.POST("/api/v1/sessions/:id/files", fh.Upload)
	r.GET("/api/v1/sessions/:id/files/*path", fh.Download)
	r.DELETE("/api/v1/sessions/:id/files/*path", fh.Delete)
	r.GET("/api/v1/sessions/:id/workspace.zip", fh.WorkspaceZip)
	return r
}

func multipartUpload(t *testing.T, filename, formPath string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fw, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatal(err)
	}
	if formPath != "" {
		if err := w.WriteField("path", formPath); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &body, w.FormDataContentType()
}

func TestUploadDownloadDeletePolicyPathsWithBundledPolicies(t *testing.T) {
	for _, policyName := range []string{"production.rego", "restrictive.rego"} {
		t.Run(policyName, func(t *testing.T) {
			inner := loadBundledPolicy(t, policyName)
			cap := &pathCaptureHook{inner: inner}
			db, mock := newFileTestDB(t)
			hub, ws, sid := newFileTestHub(t, cap, db)
			fh := NewFileHandler(hub)

			r := fileTestRouter(fh)
			base := "/api/v1/sessions/" + sid.String()

			// ── Upload script.py ──────────────────────────────────────────
			expectSession(mock, sid)
			expectUpsertFile(mock)
			expectAuditInsert(mock)

			body, ct := multipartUpload(t, "script.py", "script.py", []byte("print(1)\n"))
			req := httptest.NewRequest(http.MethodPost, base+"/files", body)
			req.Header.Set("Content-Type", ct)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusCreated {
				t.Fatalf("upload status = %d body=%s", w.Code, w.Body.String())
			}
			var uploaded map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &uploaded); err != nil {
				t.Fatal(err)
			}
			if uploaded["path"] != "/script.py" {
				t.Fatalf("stored path = %v, want /script.py (API path unchanged)", uploaded["path"])
			}
			if len(cap.paths) != 1 || cap.paths[0] != "/workspace/script.py" || !cap.writes[0] {
				t.Fatalf("upload policy path = %v writes=%v, want [/workspace/script.py] write=true", cap.paths, cap.writes)
			}

			// ── Upload nested sub/script.py ───────────────────────────────
			cap.paths, cap.writes = nil, nil
			expectSession(mock, sid)
			expectUpsertFile(mock)
			expectAuditInsert(mock)

			body, ct = multipartUpload(t, "script.py", "sub/script.py", []byte("print(2)\n"))
			req = httptest.NewRequest(http.MethodPost, base+"/files", body)
			req.Header.Set("Content-Type", ct)
			w = httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusCreated {
				t.Fatalf("nested upload status = %d body=%s", w.Code, w.Body.String())
			}
			if len(cap.paths) != 1 || cap.paths[0] != "/workspace/sub/script.py" {
				t.Fatalf("nested upload policy path = %v, want [/workspace/sub/script.py]", cap.paths)
			}

			// ── Download script.py ────────────────────────────────────────
			cap.paths, cap.writes = nil, nil
			expectSession(mock, sid)
			expectAuditInsert(mock)

			req = httptest.NewRequest(http.MethodGet, base+"/files/script.py", nil)
			w = httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("download status = %d body=%s", w.Code, w.Body.String())
			}
			if got, _ := io.ReadAll(w.Body); string(got) != "print(1)\n" {
				t.Fatalf("download body = %q", got)
			}
			if len(cap.paths) != 1 || cap.paths[0] != "/workspace/script.py" || cap.writes[0] {
				t.Fatalf("download policy path = %v writes=%v", cap.paths, cap.writes)
			}

			// ── Delete script.py ──────────────────────────────────────────
			cap.paths, cap.writes = nil, nil
			expectSession(mock, sid)
			expectDeleteFile(mock, sid, "/script.py")
			expectAuditInsert(mock)

			req = httptest.NewRequest(http.MethodDelete, base+"/files/script.py", nil)
			w = httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusNoContent {
				t.Fatalf("delete status = %d body=%s", w.Code, w.Body.String())
			}
			if len(cap.paths) != 1 || cap.paths[0] != "/workspace/script.py" || !cap.writes[0] {
				t.Fatalf("delete policy path = %v writes=%v", cap.paths, cap.writes)
			}

			// File removed from workspace disk.
			if _, err := ws.OpenFile(sid, "/script.py"); err == nil {
				t.Fatal("expected file gone after delete")
			}

			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("sqlmock: %v", err)
			}
		})
	}
}

func TestUploadRejectedByPolicyOutsideWorkspaceSemantics(t *testing.T) {
	// Path traversal is rejected by cleanUserPath before policy runs.
	for _, raw := range []string{"../etc/passwd", "/a/../secret", ".."} {
		t.Run("traverse_"+raw, func(t *testing.T) {
			db, mock := newFileTestDB(t)
			hub, _, sid := newFileTestHub(t, loadBundledPolicy(t, "production.rego"), db)
			fh := NewFileHandler(hub)
			r := fileTestRouter(fh)

			expectSession(mock, sid)
			expectAuditInsert(mock) // file.rejected
			body, ct := multipartUpload(t, "x", raw, []byte("x"))
			req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/"+sid.String()+"/files", body)
			req.Header.Set("Content-Type", ct)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 for traversal %q body=%s", w.Code, raw, w.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("sqlmock: %v", err)
			}
		})
	}
}

func TestUploadDownloadDeleteDeniedWhenPolicyDeniesContainerPath(t *testing.T) {
	// Policy that denies everything under /workspace (inverse of production).
	denyWorkspace := `
package vaultrun
import rego.v1
default allow_command := true
default allow_file := false
allow_file if {
  not input.write
  not startswith(input.path, "/workspace/")
}
`
	hook, err := policy.NewOPAHook(context.Background(), denyWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	cap := &pathCaptureHook{inner: hook}
	db, mock := newFileTestDB(t)
	hub, ws, sid := newFileTestHub(t, cap, db)
	fh := NewFileHandler(hub)
	r := fileTestRouter(fh)
	base := "/api/v1/sessions/" + sid.String()

	// Seed a file for download/delete attempts.
	if _, err := ws.WriteFile(sid, "/script.py", strings.NewReader("x"), 1024); err != nil {
		t.Fatal(err)
	}

	expectSession(mock, sid)
	expectAuditInsert(mock) // file.denied
	body, ct := multipartUpload(t, "script.py", "script.py", []byte("y"))
	req := httptest.NewRequest(http.MethodPost, base+"/files", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("upload status = %d, want 403 body=%s", w.Code, w.Body.String())
	}
	if len(cap.paths) != 1 || cap.paths[0] != "/workspace/script.py" {
		t.Fatalf("denied upload still must evaluate container path, got %v", cap.paths)
	}

	cap.paths = nil
	expectSession(mock, sid)
	expectAuditInsert(mock) // file.denied
	req = httptest.NewRequest(http.MethodGet, base+"/files/script.py", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	// Custom policy allows reads outside /workspace only; container path is denied.
	if w.Code != http.StatusForbidden {
		t.Fatalf("download status = %d, want 403 body=%s", w.Code, w.Body.String())
	}

	cap.paths = nil
	expectSession(mock, sid)
	expectAuditInsert(mock) // file.denied
	req = httptest.NewRequest(http.MethodDelete, base+"/files/script.py", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("delete status = %d, want 403 body=%s", w.Code, w.Body.String())
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
}

func TestUploadWorkspacePrefixedPathMapsConsistently(t *testing.T) {
	cap := &pathCaptureHook{inner: loadBundledPolicy(t, "production.rego")}
	db, mock := newFileTestDB(t)
	hub, _, sid := newFileTestHub(t, cap, db)
	fh := NewFileHandler(hub)
	r := fileTestRouter(fh)

	expectSession(mock, sid)
	expectUpsertFile(mock)
	expectAuditInsert(mock)

	body, ct := multipartUpload(t, "script.py", "/workspace/script.py", []byte("z"))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/"+sid.String()+"/files", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	var uploaded map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &uploaded)
	if uploaded["path"] != "/workspace/script.py" {
		t.Fatalf("stored path = %v, want /workspace/script.py", uploaded["path"])
	}
	if len(cap.paths) != 1 || cap.paths[0] != "/workspace/workspace/script.py" {
		t.Fatalf("policy path = %v, want /workspace/workspace/script.py (no strip)", cap.paths)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
}

func TestRegressionScriptPyUploadSucceedsAgainstProductionAndRestrictive(t *testing.T) {
	content := []byte("print('ok')\n")
	for _, policyName := range []string{"production.rego", "restrictive.rego"} {
		t.Run(policyName, func(t *testing.T) {
			db, mock := newFileTestDB(t)
			hub, _, sid := newFileTestHub(t, loadBundledPolicy(t, policyName), db)
			fh := NewFileHandler(hub)
			r := fileTestRouter(fh)

			expectSession(mock, sid)
			expectUpsertFile(mock)
			expectAuditInsert(mock)

			body, ct := multipartUpload(t, "script.py", "", content) // path falls back to filename
			req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/"+sid.String()+"/files", body)
			req.Header.Set("Content-Type", ct)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusCreated {
				t.Fatalf("uploading script.py against %s failed: %d %s", policyName, w.Code, w.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("sqlmock: %v", err)
			}
		})
	}
}

func TestPolicyEvalEndpointStillTakesExplicitPaths(t *testing.T) {
	// The /policy/eval endpoint is not an API file path — callers pass
	// container paths directly. Ensure we did not "fix" that path.
	hook := loadBundledPolicy(t, "production.rego")
	h := newPolicyHub(bundledPolicyPath(t, "production.rego"), hook)
	ph := NewPolicyHandler(h)

	c, w := newPolicyTestContext(http.MethodPost, "/api/v1/policy/eval",
		`{"type":"file","path":"/script.py","write":true}`)
	ph.Eval(c)
	got := decodeJSON(t, w)
	if got["allowed"] != false {
		t.Fatalf("policy eval of raw /script.py write should still deny under production, got %+v", got)
	}

	c, w = newPolicyTestContext(http.MethodPost, "/api/v1/policy/eval",
		`{"type":"file","path":"/workspace/script.py","write":true}`)
	ph.Eval(c)
	got = decodeJSON(t, w)
	if got["allowed"] != true {
		t.Fatalf("policy eval of /workspace/script.py write should allow, got %+v", got)
	}
}


