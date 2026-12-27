package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/audit"
	dbpkg "github.com/nickvd7/vaultrun/internal/db"
	"github.com/nickvd7/vaultrun/internal/metrics"
	"github.com/nickvd7/vaultrun/internal/models"
	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/workspace"
)

type FileHandler struct {
	h *Hub
}

func NewFileHandler(h *Hub) *FileHandler { return &FileHandler{h: h} }

// indexWorkspaceFiles rebuilds the files table from what is actually in the
// workspace. Snapshot and checkpoint restore write the disk only; without
// this, GET /files stays empty while the files are there.
func indexWorkspaceFiles(ctx context.Context, db *sqlx.DB, ws *workspace.Manager, sessionID uuid.UUID) error {
	entries, err := ws.ListEntries(sessionID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	files := make([]*models.File, 0, len(entries))
	for _, e := range entries {
		ct := "application/octet-stream"
		if e.Symlink {
			ct = "inode/symlink"
		} else if t := mime.TypeByExtension(filepath.Ext(e.Path)); t != "" {
			ct = t
		}
		files = append(files, &models.File{
			ID:          uuid.New(),
			SessionID:   sessionID,
			Path:        e.Path,
			SizeBytes:   e.Size,
			ContentType: ct,
			CreatedAt:   now,
			UpdatedAt:   now,
		})
	}
	return dbpkg.ReplaceSessionFiles(ctx, db, sessionID, files)
}

// POST /api/v1/sessions/:id/files
func (fh *FileHandler) Upload(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}

	// C-2: verify caller owns the session or is an org executor (upload = write).
	session, ok := fh.h.checkSessionAccess(c, sessionID, models.OrgRoleExecutor)
	if !ok {
		return
	}
	if fh.h.refuseFrozenSandbox(c, session) {
		return
	}
	if _, ok := fh.h.consumeStep(c, session, ticketFromForm(c), "file.upload"); !ok {
		return
	}

	fileHeader, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "file field required"})
		return
	}

	// Respect client-specified path or fall back to filename
	userPath := c.PostForm("path")
	if userPath == "" {
		userPath = fileHeader.Filename
	}
	// Normalize before policy eval so rules see the same canonical form that
	// the filesystem will actually use (prevents ./foo/../secret and %2eenv bypass).
	rawPath := userPath
	if userPath, err = cleanUserPath(userPath); err != nil {
		fh.auditFileRejected(c, sessionID, rawPath, err.Error())
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	maxBytes := fh.h.cfg.Workspace.MaxFileMB * 1024 * 1024

	// Enforce total workspace size cap when MAX_WORKSPACE_MB > 0.
	// We sum sizes of all existing files for the session (from the DB) and
	// reject the upload if adding the new file would exceed the cap.
	if cap := fh.h.cfg.Workspace.MaxWorkspaceMB; cap > 0 {
		total, err := dbpkg.SumWorkspaceBytes(c.Request.Context(), fh.h.db, sessionID)
		if err != nil {
			slog.Warn("upload: workspace size check failed", "session_id", sessionID, "err", err)
		} else if total+fileHeader.Size > cap*1024*1024 {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{
				"error": fmt.Sprintf("workspace size cap of %d MB exceeded", cap),
			})
			return
		}
	}

	if !fh.allowFileAccess(c, sessionID, userPath, true, "write") {
		return
	}

	f, err := fileHeader.Open()
	if err != nil {
		slog.Error("failed to open upload", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to open upload"})
		return
	}
	defer f.Close()

	// M-2: Probe actual content type from the first 512 bytes of the upload
	// instead of trusting the client-supplied Content-Type header, which can
	// be spoofed to bypass downstream content-sniffing defences.
	sniff := make([]byte, 512)
	n, _ := f.Read(sniff)
	ct := http.DetectContentType(sniff[:n])

	// Reconstruct the full stream: sniffed bytes prepended to the remainder.
	written, err := fh.h.ws.WriteFile(sessionID, userPath, io.MultiReader(bytes.NewReader(sniff[:n]), f), maxBytes)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": uploadErrorMessage(sessionID, err)})
		return
	}

	now := time.Now().UTC()

	fileMeta := &models.File{
		ID:          uuid.New(),
		SessionID:   sessionID,
		Path:        filepath.Clean("/" + userPath),
		SizeBytes:   written,
		ContentType: ct,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := dbpkg.UpsertFile(c.Request.Context(), fh.h.db, fileMeta); err != nil {
		slog.Error("failed to persist file metadata", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to persist file metadata"})
		return
	}

	actor := middleware.Actor(c)
	fh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     actor,
		SessionID: &sessionID,
		Action:    models.ActionFileUploaded,
		Metadata: models.JSONB{
			"path":       fileMeta.Path,
			"size_bytes": written,
		},
	})

	metrics.FilesUploadedTotal.Inc()
	metrics.FileBytesUploadedTotal.Add(float64(written))
	c.JSON(http.StatusCreated, fileMeta)
}

// GET /api/v1/sessions/:id/files
func (fh *FileHandler) List(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}

	// C-2: verify caller owns the session or is an org viewer (list = read).
	if _, ok := fh.h.checkSessionAccess(c, sessionID, models.OrgRoleViewer); !ok {
		return
	}

	files, err := dbpkg.ListFiles(c.Request.Context(), fh.h.db, sessionID)
	if err != nil {
		slog.Error("failed to list files", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list files"})
		return
	}
	for _, f := range files {
		if fh.h.ws.IsSymlink(sessionID, f.Path) {
			f.Symlink = true
		}
	}
	total, _ := dbpkg.CountFiles(c.Request.Context(), fh.h.db, sessionID)
	c.JSON(http.StatusOK, gin.H{"files": files, "total": total})
}

// GET /api/v1/sessions/:id/files/*path
func (fh *FileHandler) Download(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}

	// C-2: verify caller owns the session or is an org viewer (download = read).
	if _, ok := fh.h.checkSessionAccess(c, sessionID, models.OrgRoleViewer); !ok {
		return
	}

	rawPath := c.Param("path")
	if rawPath == "" || rawPath == "/" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "path is required"})
		return
	}
	userPath, err := cleanUserPath(rawPath)
	if err != nil {
		fh.auditFileRejected(c, sessionID, rawPath, err.Error())
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if !fh.allowFileAccess(c, sessionID, userPath, false, "read") {
		return
	}

	f, err := fh.h.ws.OpenFile(sessionID, userPath)
	if err != nil {
		if errors.Is(err, workspace.ErrIsDirectory) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "path is a directory, not a file"})
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
		return
	}
	defer f.Close()

	ct := detectContentType(userPath)

	// Sanitize filename for Content-Disposition to prevent header injection.
	// RFC 6266: only allow safe ASCII; strip control characters and quotes.
	safeName := sanitizeFilename(filepath.Base(userPath))
	c.Header("Content-Disposition", `attachment; filename="`+safeName+`"`)

	actor := middleware.Actor(c)
	fh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     actor,
		SessionID: &sessionID,
		Action:    models.ActionFileDownloaded,
		Metadata:  models.JSONB{"path": userPath},
	})

	c.DataFromReader(http.StatusOK, -1, ct, f, nil)
}

// DELETE /api/v1/sessions/:id/files/*path
func (fh *FileHandler) Delete(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}

	// C-2: verify caller owns the session or is an org executor (delete file = write).
	session, ok := fh.h.checkSessionAccess(c, sessionID, models.OrgRoleExecutor)
	if !ok {
		return
	}
	if fh.h.refuseFrozen(c, session) {
		return
	}

	rawPath := c.Param("path")
	if rawPath == "" || rawPath == "/" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "path is required"})
		return
	}
	userPath, err := cleanUserPath(rawPath)
	if err != nil {
		fh.auditFileRejected(c, sessionID, rawPath, err.Error())
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if _, ok := fh.h.consumeStep(c, session, ticketFromQuery(c), "file.delete"); !ok {
		return
	}

	if !fh.allowFileAccess(c, sessionID, userPath, true, "delete") {
		return
	}

	// Remove from filesystem (best-effort — may not exist if metadata got out of sync)
	_ = fh.h.ws.Remove(sessionID, userPath)

	if err := dbpkg.DeleteFile(c.Request.Context(), fh.h.db, sessionID, userPath); err == sql.ErrNoRows {
		c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
		return
	} else if err != nil {
		slog.Error("failed to delete file", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete file"})
		return
	}

	fh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     middleware.Actor(c),
		SessionID: &sessionID,
		Action:    models.ActionFileDeleted,
		Metadata:  models.JSONB{"path": userPath},
	})

	c.Status(http.StatusNoContent)
}

// GET /api/v1/sessions/:id/workspace.zip
// Streams the entire workspace as a ZIP archive. Symlink escape protection is
// applied: symlinks whose real target lies outside the workspace are skipped.
func (fh *FileHandler) WorkspaceZip(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}

	// C-2: verify caller owns the session or is an org viewer (zip = read).
	if _, ok := fh.h.checkSessionAccess(c, sessionID, models.OrgRoleViewer); !ok {
		return
	}

	// Every read goes through the workspace's os.Root: the sandbox controls
	// its workspace and could otherwise swap a directory for a symlink between
	// a check and the open, and have the API zip up its own files.
	root, err := fh.h.ws.Root(sessionID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "workspace not found"})
		return
	}
	defer root.Close()

	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition",
		fmt.Sprintf(`attachment; filename="workspace-%s.zip"`, sessionID))
	c.Header("Cache-Control", "no-store")

	zw := zip.NewWriter(c.Writer)
	defer zw.Close()

	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil // skip inaccessible entries
		}
		entryPath := "/" + filepath.ToSlash(rel)
		// Per-file read policy: skip denied entries (and symlink targets that
		// resolve to a denied path) instead of leaking them via the archive.
		if !fh.zipEntryAllowed(c, sessionID, entryPath) {
			return nil
		}
		// Symlinks are followed only within the workspace (os.Root refuses
		// the rest); devices, FIFOs and directories are not archived.
		f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil
		}
		defer f.Close()
		if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
			return nil
		}

		// Backslashes are legal in Linux file names but extractors on Windows
		// treat them as separators, which would turn "a\..\x" into a traversal.
		fw, err := zw.Create(strings.ReplaceAll(rel, `\`, "_"))
		if err != nil {
			return err
		}

		_, err = io.Copy(fw, f)
		return err
	})
	if err != nil {
		// Headers already sent; log and let the client detect the truncated ZIP.
		slog.Error("workspace zip walk error", "session_id", sessionID, "err", err)
	}

	fh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     middleware.Actor(c),
		SessionID: &sessionID,
		Action:    models.ActionFileDownloaded,
		Metadata:  models.JSONB{"path": "workspace.zip"},
	})
}

// sanitizeFilename returns a safe filename for use in Content-Disposition headers.
// Only alphanumeric characters, dots, hyphens, and underscores are allowed;
// everything else (including quotes, semicolons, CRLF, and Unicode) is replaced
// with an underscore. This prevents header injection and response splitting.
func sanitizeFilename(name string) string {
	if name == "" {
		return "file"
	}
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	s := b.String()
	// Prevent empty result or all-dots names (e.g. "..." → "___" is fine)
	if s == "" || strings.Trim(s, "_.") == "" {
		return "file"
	}
	return s
}

// detectContentType returns a MIME type for the given file path using the
// file extension. Used for Download responses where we are not trusting
// client input (no provided parameter accepted to prevent spoofing).
func detectContentType(path string) string {
	ext := filepath.Ext(path)
	if ext != "" {
		if t := mime.TypeByExtension(ext); t != "" {
			return t
		}
	}
	return "application/octet-stream"
}

// uploadErrorMessage turns a workspace write error into a message that is safe
// to return: errors that wrap OS failures carry host paths, so those are logged
// and replaced by a generic text.
func uploadErrorMessage(sessionID uuid.UUID, err error) string {
	msg := err.Error()
	switch {
	case errors.Is(err, workspace.ErrPathTraversal),
		strings.HasPrefix(msg, "file exceeds maximum size"),
		strings.HasPrefix(msg, "symlink escape"),
		strings.HasPrefix(msg, "write target is a symlink"):
		return msg
	}
	slog.Warn("upload: workspace write failed", "session_id", sessionID, "err", err)
	return "cannot write a file at this path (a parent is a file, or the path is a directory)"
}

// cleanUserPath normalizes a path from the request ("./a//b" becomes "/a/b",
// "%2eenv" becomes "/.env") so policy rules see the same canonical form the
// filesystem will use. It refuses ".." (including percent-encoded forms)
// instead of silently resolving them. Decoding happens once here; workspace
// helpers must not decode again.
func cleanUserPath(raw string) (string, error) {
	decoded, err := workspace.CheckPath(raw)
	if err != nil {
		return "", errors.New("path must not contain '..'")
	}
	cleaned := filepath.Clean("/" + decoded)
	if cleaned == "/" {
		return "", errors.New("path must name a file or directory below the workspace root")
	}
	return cleaned, nil
}

// allowFileAccess evaluates policy on the requested path and, when the path is
// a symlink whose target stays in the workspace, also on the resolved target.
// A denial is audited and answered with 403.
func (fh *FileHandler) allowFileAccess(c *gin.Context, sessionID uuid.UUID, userPath string, write bool, action string) bool {
	ctx := c.Request.Context()
	d := fh.h.policy.EvalFileAccess(ctx, sessionID, policyFilePath(userPath), write)
	if !d.Allowed {
		fh.auditFileDenied(c, sessionID, action, userPath, "", d)
		c.JSON(http.StatusForbidden, gin.H{"error": "file access denied by policy"})
		return false
	}
	resolved, err := fh.h.ws.ResolvedUserPath(sessionID, userPath)
	if err != nil {
		fh.auditFileRejected(c, sessionID, userPath, err.Error())
		if action == "read" && errors.Is(err, workspace.ErrSymlinkEscape) {
			// Match OpenFile's ErrNotFound response so reads through escaping
			// symlinks cannot serve as an existence oracle for host paths.
			c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
			return false
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return false
	}
	if resolved != "" && resolved != userPath {
		d2 := fh.h.policy.EvalFileAccess(ctx, sessionID, policyFilePath(resolved), write)
		if !d2.Allowed {
			fh.auditFileDenied(c, sessionID, action, userPath, resolved, d2)
			c.JSON(http.StatusForbidden, gin.H{"error": "file access denied by policy"})
			return false
		}
	}
	return true
}

// zipEntryAllowed reports whether a workspace.zip entry may be included.
// Denied entries are skipped (and audited) without failing the whole archive.
func (fh *FileHandler) zipEntryAllowed(c *gin.Context, sessionID uuid.UUID, entryPath string) bool {
	ctx := c.Request.Context()
	d := fh.h.policy.EvalFileAccess(ctx, sessionID, policyFilePath(entryPath), false)
	if !d.Allowed {
		fh.auditFileDenied(c, sessionID, "read", entryPath, "", d)
		return false
	}
	resolved, err := fh.h.ws.ResolvedUserPath(sessionID, entryPath)
	if err != nil || resolved == "" || resolved == entryPath {
		return err == nil
	}
	d2 := fh.h.policy.EvalFileAccess(ctx, sessionID, policyFilePath(resolved), false)
	if !d2.Allowed {
		fh.auditFileDenied(c, sessionID, "read", entryPath, resolved, d2)
		return false
	}
	return true
}

// auditFileDenied records a hash-chained denial for a policy-blocked file op.
func (fh *FileHandler) auditFileDenied(c *gin.Context, sessionID uuid.UUID, action, path, resolved string, d policy.Decision) {
	meta := models.JSONB{
		"action": action,
		"path":   truncateAuditPath(path),
		"reason": d.Reason,
	}
	if d.ReasonCode != "" {
		meta["reason_code"] = d.ReasonCode
	}
	if resolved != "" {
		meta["resolved_path"] = truncateAuditPath(resolved)
	}
	fh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     middleware.Actor(c),
		SessionID: &sessionID,
		Action:    models.ActionFileDenied,
		Metadata:  meta,
	})
}

func (fh *FileHandler) auditFileRejected(c *gin.Context, sessionID uuid.UUID, rawPath, reason string) {
	fh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     middleware.Actor(c),
		SessionID: &sessionID,
		Action:    models.ActionFileRejected,
		Metadata: models.JSONB{
			"path":   truncateAuditPath(rawPath),
			"reason": reason,
		},
	})
}

// truncateAuditPath caps path length in audit metadata so a hostile client
// cannot bloat the signed chain with megabyte-long paths.
func truncateAuditPath(p string) string {
	const max = 256
	if len(p) <= max {
		return p
	}
	return p[:max] + "…"
}

// policyFilePath maps a cleaned workspace-relative API path (e.g. "/script.py")
// to the canonical container path Rego policies evaluate
// (e.g. "/workspace/script.py").
//
// The host workspace directory is bind-mounted at /workspace inside the
// sandbox, so a file stored as {session}/script.py is /workspace/script.py
// in the container. Bundled policies (production.rego, restrictive.rego)
// require startswith(input.path, "/workspace/") for writes; passing the
// API path "/script.py" directly caused a false 403.
//
// Paths that already start with "/workspace" are not stripped: uploading
// path="/workspace/script.py" writes session/workspace/script.py on disk
// (container /workspace/workspace/script.py), and policy sees that same
// location. DB / API responses keep the cleaned userPath unchanged.
func policyFilePath(cleanedUserPath string) string {
	return "/workspace" + cleanedUserPath
}
