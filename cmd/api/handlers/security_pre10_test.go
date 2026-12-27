package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/internal/audit"
	"github.com/nickvd7/vaultrun/internal/models"
	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/runner"
)

// denyDotEnvPolicy blocks read/write/delete of /workspace/.env (and only that path).
const denyDotEnvPolicy = `
package vaultrun
import rego.v1
default allow_command := true
default allow_file := false
allow_file if {
  input.path != "/workspace/.env"
}
deny_reason := "dotenv denied" if {
  input.path == "/workspace/.env"
}
`

func loadDenyDotEnv(t *testing.T) *policy.OPAHook {
	t.Helper()
	h, err := policy.NewOPAHook(context.Background(), denyDotEnvPolicy)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// TestPercentEncodedPathCannotBypassDotEnvPolicy ensures %2eenv is decoded once
// before policy and disk agree — the classic double-decode bypass is closed.
func TestPercentEncodedPathCannotBypassDotEnvPolicy(t *testing.T) {
	hook := loadDenyDotEnv(t)
	db, mock := newFileTestDB(t)
	hub, ws, sid := newFileTestHub(t, hook, db)
	fh := NewFileHandler(hub)
	r := fileTestRouter(fh)
	base := "/api/v1/sessions/" + sid.String()

	// Direct .env upload denied.
	expectSession(mock, sid)
	expectAuditInsert(mock)
	body, ct := multipartUpload(t, ".env", ".env", []byte("SECRET=1\n"))
	req := httptest.NewRequest(http.MethodPost, base+"/files", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("direct .env upload status=%d want 403 body=%s", w.Code, w.Body.String())
	}

	// Percent-encoded bypass attempt also denied (decoded to /.env).
	expectSession(mock, sid)
	expectAuditInsert(mock)
	body, ct = multipartUpload(t, "x", "%2eenv", []byte("SECRET=2\n"))
	req = httptest.NewRequest(http.MethodPost, base+"/files", body)
	req.Header.Set("Content-Type", ct)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("%%2eenv upload status=%d want 403 body=%s", w.Code, w.Body.String())
	}
	if _, err := ws.OpenFile(sid, "/.env"); err == nil {
		t.Fatal("%2eenv upload must not create /.env on disk")
	}

	if _, err := ws.WriteFile(sid, "/.env", strings.NewReader("SECRET=seed\n"), 1024); err != nil {
		t.Fatal(err)
	}

	expectSession(mock, sid)
	expectAuditInsert(mock)
	req = httptest.NewRequest(http.MethodGet, base+"/files/%2eenv", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("%%2eenv download status=%d want 403 body=%s", w.Code, w.Body.String())
	}

	expectSession(mock, sid)
	expectAuditInsert(mock)
	req = httptest.NewRequest(http.MethodDelete, base+"/files/%2eenv", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("%%2eenv delete status=%d want 403 body=%s", w.Code, w.Body.String())
	}
	if f, err := ws.OpenFile(sid, "/.env"); err != nil {
		t.Fatal(".env should still exist after denied delete")
	} else {
		f.Close()
	}

	// Literal percent%41.txt decodes once to percentA.txt (policy+disk agree).
	expectSession(mock, sid)
	expectUpsertFile(mock)
	expectAuditInsert(mock)
	body, ct = multipartUpload(t, "x", "percent%41.txt", []byte("ok\n"))
	req = httptest.NewRequest(http.MethodPost, base+"/files", body)
	req.Header.Set("Content-Type", ct)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("percent%%41.txt upload status=%d want 201 body=%s", w.Code, w.Body.String())
	}
	if _, err := ws.OpenFile(sid, "/percentA.txt"); err != nil {
		t.Fatalf("expected on-disk percentA.txt after one decode: %v", err)
	}
	if _, err := ws.OpenFile(sid, "/percent%41.txt"); err == nil {
		t.Fatal("must not leave a literal percent%41.txt when form path was encoded")
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
}

// TestWorkspaceZipAndSymlinkRespectDotEnvPolicy covers archive export and
// internal symlink reads under a custom .env-denying policy.
func TestWorkspaceZipAndSymlinkRespectDotEnvPolicy(t *testing.T) {
	hook := loadDenyDotEnv(t)
	db, mock := newFileTestDB(t)
	hub, ws, sid := newFileTestHub(t, hook, db)
	fh := NewFileHandler(hub)
	r := fileTestRouter(fh)
	base := "/api/v1/sessions/" + sid.String()

	if _, err := ws.WriteFile(sid, "/.env", strings.NewReader("SECRET=zip\n"), 1024); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.WriteFile(sid, "/ok.txt", strings.NewReader("visible\n"), 1024); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".env", filepath.Join(ws.SessionPath(sid), "link.txt")); err != nil {
		t.Fatal(err)
	}

	expectSession(mock, sid)
	expectAuditInsert(mock) // file.denied on resolved .env
	req := httptest.NewRequest(http.MethodGet, base+"/files/link.txt", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("symlink download status=%d want 403 body=%s", w.Code, w.Body.String())
	}

	// Escaping symlink pointing outside the workspace must return 404 (not 400,
	// matching OpenFile's non-oracle behavior).
	outside := filepath.Join(t.TempDir(), "host-secret.txt")
	if err := os.WriteFile(outside, []byte("host\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ws.SessionPath(sid), "leak")); err != nil {
		t.Fatal(err)
	}
	expectSession(mock, sid)
	expectAuditInsert(mock) // file.rejected on symlink escape
	req = httptest.NewRequest(http.MethodGet, base+"/files/leak", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("escaping symlink download status=%d want 404 body=%s", w.Code, w.Body.String())
	}

	// Internal directory symlink upload targeting denied .env must also 403.
	if err := os.Symlink(".", filepath.Join(ws.SessionPath(sid), "dirlink")); err != nil {
		t.Fatal(err)
	}
	expectSession(mock, sid)
	expectAuditInsert(mock) // file.denied on resolved /.env
	body, ct := multipartUpload(t, ".env", "dirlink/.env", []byte("OVERWRITE=1\n"))
	req = httptest.NewRequest(http.MethodPost, base+"/files", body)
	req.Header.Set("Content-Type", ct)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("dir symlink upload status=%d want 403 body=%s", w.Code, w.Body.String())
	}
	// Remove extra fixtures before testing workspace.zip walk expectations.
	_ = os.Remove(filepath.Join(ws.SessionPath(sid), "dirlink"))

	// Denial audits for .env and link.txt (resolved); leak is skipped silently
	// by zipEntryAllowed; then the zip download audit.
	expectSession(mock, sid)
	expectAuditInsert(mock)
	expectAuditInsert(mock)
	expectAuditInsert(mock)

	req = httptest.NewRequest(http.MethodGet, base+"/workspace.zip", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("workspace.zip status=%d body=%s", w.Code, w.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
		if f.Name == ".env" || f.Name == "link.txt" || f.Name == "leak" {
			t.Fatalf("workspace.zip must not include denied/escaping entry %q", f.Name)
		}
	}
	if !names["ok.txt"] {
		t.Fatalf("workspace.zip missing ok.txt; got %v", names)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
}

func TestFileDenialAndRejectionAuditInserts(t *testing.T) {
	hook := loadDenyDotEnv(t)
	db, mock := newFileTestDB(t)
	hub, _, sid := newFileTestHub(t, hook, db)
	fh := NewFileHandler(hub)
	r := fileTestRouter(fh)
	base := "/api/v1/sessions/" + sid.String()

	expectSession(mock, sid)
	expectAuditInsert(mock) // file.denied
	body, ct := multipartUpload(t, ".env", ".env", []byte("x"))
	req := httptest.NewRequest(http.MethodPost, base+"/files", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d", w.Code)
	}

	expectSession(mock, sid)
	expectAuditInsert(mock) // file.rejected
	body, ct = multipartUpload(t, "x", "../etc/passwd", []byte("x"))
	req = httptest.NewRequest(http.MethodPost, base+"/files", body)
	req.Header.Set("Content-Type", ct)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("traversal status=%d", w.Code)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
}

func TestCommandDeniedWritesAuditEvent(t *testing.T) {
	db, mock := newFileTestDB(t)
	al := audit.New(db, "")
	hook := policy.DenyAll{Reason: "blocked for test"}
	rn := runner.New(db, nil, al, hook)

	expectAuditInsert(mock)
	_, err := rn.PrepareAsync(context.Background(), runner.RunRequest{
		SessionID: uuid.New(),
		Command:   "python3",
		Args:      []string{"--token", "secret-value"},
		Actor:     "master",
	})
	if err == nil || !strings.Contains(err.Error(), "command denied by policy") {
		t.Fatalf("expected policy denial, got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
}

func TestAuditActionConstantsMatchConvention(t *testing.T) {
	if models.ActionCommandDenied != "command.denied" {
		t.Fatal(models.ActionCommandDenied)
	}
	if models.ActionFileDenied != "file.denied" {
		t.Fatal(models.ActionFileDenied)
	}
	if models.ActionFileRejected != "file.rejected" {
		t.Fatal(models.ActionFileRejected)
	}
}

func TestCleanUserPathDecodesOnce(t *testing.T) {
	got, err := cleanUserPath("%2eenv")
	if err != nil || got != "/.env" {
		t.Fatalf("cleanUserPath(%%2eenv)=%q %v want /.env", got, err)
	}
	got, err = cleanUserPath("percent%41.txt")
	if err != nil || got != "/percentA.txt" {
		t.Fatalf("cleanUserPath(percent%%41.txt)=%q %v want /percentA.txt", got, err)
	}
	for _, bad := range []string{"foo\x00bar", "foo%00bar", ".env%00.txt"} {
		if _, err := cleanUserPath(bad); err == nil {
			t.Fatalf("cleanUserPath(%q) = nil, want rejection for null byte", bad)
		}
	}
}

func TestWorkspaceZipIncludesAllowedFiles(t *testing.T) {
	db, mock := newFileTestDB(t)
	hub, ws, sid := newFileTestHub(t, loadBundledPolicy(t, "default.rego"), db)
	fh := NewFileHandler(hub)
	r := fileTestRouter(fh)

	if _, err := ws.WriteFile(sid, "/a.txt", strings.NewReader("a\n"), 1024); err != nil {
		t.Fatal(err)
	}
	expectSession(mock, sid)
	expectAuditInsert(mock)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/"+sid.String()+"/workspace.zip", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != "a.txt" {
		t.Fatalf("unexpected zip contents: %+v", zr.File)
	}
	rc, err := zr.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	got, _ := io.ReadAll(rc)
	if string(got) != "a\n" {
		t.Fatalf("content=%q", got)
	}
}
