package handlers

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/audit"
	dbpkg "github.com/nickvd7/vaultrun/internal/db"
	dockerpkg "github.com/nickvd7/vaultrun/internal/docker"
	"github.com/nickvd7/vaultrun/internal/httputil"
	"github.com/nickvd7/vaultrun/internal/jobqueue"
	"github.com/nickvd7/vaultrun/internal/models"
	"github.com/nickvd7/vaultrun/internal/runner"
	"github.com/nickvd7/vaultrun/internal/secrets"
)

type RunHandler struct {
	h *Hub
}

func NewRunHandler(h *Hub) *RunHandler { return &RunHandler{h: h} }

// deniedSecret returns the first requested secret not covered by allowed.
// A nil allowlist is unrestricted.
func deniedSecret(allowed []string, requested []string) (string, bool) {
	if allowed == nil {
		return "", false
	}
	set := make(map[string]struct{}, len(allowed))
	for _, n := range allowed {
		set[n] = struct{}{}
	}
	for _, n := range requested {
		if _, ok := set[n]; !ok {
			return n, true
		}
	}
	return "", false
}

// authorizeSecrets enforces the calling key's secret allowlist before any
// secret is looked up, so a denial reveals nothing about which secrets exist.
// It writes the error response and returns false when the request must stop.
func (rh *RunHandler) authorizeSecrets(c *gin.Context, requested []string) bool {
	actor := middleware.Actor(c)
	if actor == "master" {
		return true
	}
	keyID, err := uuid.Parse(actor)
	if err != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "secrets are not available for this identity"})
		return false
	}
	allowed, err := dbpkg.GetAPIKeyAllowedSecrets(c.Request.Context(), rh.h.db, keyID)
	if err != nil {
		slog.Error("failed to check secret permissions", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to check secret permissions"})
		return false
	}
	name, denied := deniedSecret(allowed, requested)
	if !denied {
		return true
	}
	rh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:    actor,
		Action:   models.ActionSecretDenied,
		Metadata: models.JSONB{"secret": name},
	})
	c.JSON(http.StatusForbidden, gin.H{"error": "secret not permitted for this key: " + name})
	return false
}

// secretClientError is what a run caller sees when a lookup fails.
// A missing name stays "secret not found". A login, network or configuration
// failure is a different message, and the detail stays in the server log:
// the response never includes the backend body or the secret value.
func secretClientError(name string, err error) (int, string) {
	switch {
	case secrets.IsInvalidName(err):
		return http.StatusBadRequest, "invalid secret name"
	case secrets.IsNotFound(err):
		return http.StatusBadRequest, "secret not found: " + name
	default:
		return http.StatusBadGateway, "secret backend unavailable: " + name
	}
}

func (rh *RunHandler) failSecret(c *gin.Context, name string, err error) {
	if !secrets.IsNotFound(err) && !secrets.IsInvalidName(err) {
		slog.Error("secret backend", "secret", name, "err", err)
	}
	code, msg := secretClientError(name, err)
	c.JSON(code, gin.H{"error": msg})
}

type createRunRequest struct {
	Command        string            `json:"command" binding:"required"`
	Args           []string          `json:"args"`
	Env            map[string]string `json:"env"`
	WorkingDir     string            `json:"working_dir"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	// Secrets is a list of secret names to resolve and inject as environment variables.
	Secrets []string `json:"secrets"`
	stepTicket
}

// validateCommand rejects a command line passed as the executable. Commands
// are exec'd, not run through a shell, so "python -c 'print(1)'" as one string
// looks for a program with that exact name and used to fail inside the
// sandbox with exit 126 and a 200 response.
func validateCommand(c *gin.Context, command string) bool {
	if strings.TrimSpace(command) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "command must not be empty"})
		return false
	}
	if strings.ContainsAny(command, " \t\r\n") {
		first := strings.Fields(command)[0]
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf(
			"command must be the executable only and arguments go in args (commands are not run through a shell): "+
				"use {\"command\": %q, \"args\": [...]} or {\"command\": \"sh\", \"args\": [\"-c\", \"...\"]} for a shell line", first)})
		return false
	}
	return true
}

// POST /api/v1/sessions/:id/run
func (rh *RunHandler) Execute(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}

	session, ok := rh.h.checkSessionAccess(c, sessionID, models.OrgRoleExecutor)
	if !ok {
		return
	}
	if session.StoppedAt != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "session is stopped"})
		return
	}
	if session.ContainerID == nil || session.Status != models.SessionStatusRunning {
		c.JSON(http.StatusConflict, gin.H{"error": "session container is not running"})
		return
	}
	if !rh.h.admitRun(c, session) {
		return
	}

	var req createRunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !validateCommand(c, req.Command) {
		return
	}
	if !validateWorkingDir(c, &req.WorkingDir) {
		return
	}
	if rh.h.stepEnforce() && len(req.Secrets) > 0 {
		c.JSON(http.StatusForbidden, gin.H{"error": "secrets cannot be injected into a run when STEP_ENFORCE is on; use POST /sessions/:id/fetch"})
		return
	}
	if _, ok := rh.h.consumeStep(c, sessionID, req.stepTicket, "run"); !ok {
		return
	}

	// Resolve requested secrets into a separate map that is passed to the container
	// at runtime but never written to the database.
	var secretEnv map[string]string
	if len(req.Secrets) > 0 && rh.h.secrets != nil {
		if !rh.authorizeSecrets(c, req.Secrets) {
			return
		}
		secretEnv = make(map[string]string, len(req.Secrets))
		for _, name := range req.Secrets {
			val, err := rh.h.secrets.GetSecret(c.Request.Context(), name)
			if err != nil {
				rh.failSecret(c, name, err)
				return
			}
			secretEnv[name] = val
		}
	}

	limits := rh.h.cfg.SessionLimits()
	if req.TimeoutSeconds < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "timeout_seconds must be non-negative"})
		return
	}
	if req.TimeoutSeconds > limits.MaxTimeoutSec {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("timeout_seconds exceeds maximum of %d", limits.MaxTimeoutSec)})
		return
	}

	run, err := rh.h.runner.Execute(c.Request.Context(), runner.RunRequest{
		SessionID:      sessionID,
		ContainerID:    *session.ContainerID,
		Command:        req.Command,
		Args:           req.Args,
		Env:            req.Env,
		SecretEnv:      secretEnv,
		WorkingDir:     req.WorkingDir,
		TimeoutSeconds: req.TimeoutSeconds,
		Actor:          middleware.Actor(c),
		WorkspacePath:  session.WorkspacePath,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, run)
}

// POST /api/v1/sessions/:id/run/stream
// Same request body as Execute, but responds with text/event-stream (SSE).
// Events:
//
//	data: {"type":"stdout","data":"..."}\n\n
//	data: {"type":"stderr","data":"..."}\n\n
//	data: {"type":"done","run_id":"...","exit_code":0,"status":"completed","duration_ms":123}\n\n
func (rh *RunHandler) Stream(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}

	session, ok := rh.h.checkSessionAccess(c, sessionID, models.OrgRoleExecutor)
	if !ok {
		return
	}
	if session.StoppedAt != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "session is stopped"})
		return
	}
	if session.ContainerID == nil || session.Status != models.SessionStatusRunning {
		c.JSON(http.StatusConflict, gin.H{"error": "session container is not running"})
		return
	}
	if !rh.h.admitRun(c, session) {
		return
	}

	var req createRunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !validateCommand(c, req.Command) {
		return
	}
	if !validateWorkingDir(c, &req.WorkingDir) {
		return
	}
	if rh.h.stepEnforce() && len(req.Secrets) > 0 {
		c.JSON(http.StatusForbidden, gin.H{"error": "secrets cannot be injected into a run when STEP_ENFORCE is on; use POST /sessions/:id/fetch"})
		return
	}
	if _, ok := rh.h.consumeStep(c, sessionID, req.stepTicket, "run"); !ok {
		return
	}

	var secretEnvStream map[string]string
	if len(req.Secrets) > 0 && rh.h.secrets != nil {
		if !rh.authorizeSecrets(c, req.Secrets) {
			return
		}
		secretEnvStream = make(map[string]string, len(req.Secrets))
		for _, name := range req.Secrets {
			val, err := rh.h.secrets.GetSecret(c.Request.Context(), name)
			if err != nil {
				rh.failSecret(c, name, err)
				return
			}
			secretEnvStream[name] = val
		}
	}

	limits := rh.h.cfg.SessionLimits()
	if req.TimeoutSeconds < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "timeout_seconds must be non-negative"})
		return
	}
	if req.TimeoutSeconds > limits.MaxTimeoutSec {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("timeout_seconds exceeds maximum of %d", limits.MaxTimeoutSec)})
		return
	}

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "streaming not supported"})
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no") // disable nginx buffering

	stdoutW := &sseWriter{w: c.Writer, flusher: flusher, kind: "stdout"}
	stderrW := &sseWriter{w: c.Writer, flusher: flusher, kind: "stderr"}

	run, runErr := rh.h.runner.Stream(c.Request.Context(), runner.RunRequest{
		SessionID:      sessionID,
		ContainerID:    *session.ContainerID,
		Command:        req.Command,
		Args:           req.Args,
		Env:            req.Env,
		SecretEnv:      secretEnvStream,
		WorkingDir:     req.WorkingDir,
		TimeoutSeconds: req.TimeoutSeconds,
		Actor:          middleware.Actor(c),
		WorkspacePath:  session.WorkspacePath,
	}, stdoutW, stderrW)

	// Send final done event regardless of error
	doneEvent := map[string]any{"type": "done"}
	if runErr != nil {
		doneEvent["error"] = runErr.Error()
	} else if run != nil {
		doneEvent["run_id"] = run.ID
		doneEvent["status"] = run.Status
		doneEvent["duration_ms"] = run.DurationMS
		if run.ExitCode != nil {
			doneEvent["exit_code"] = *run.ExitCode
		}
		if run.OutputTruncated {
			doneEvent["output_truncated"] = true
		}
	}
	writeSSEEvent(c.Writer, flusher, doneEvent)
}

// GET /api/v1/sessions/:id/runs
func (rh *RunHandler) ListBySession(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	if _, ok := rh.h.checkSessionAccess(c, sessionID, models.OrgRoleViewer); !ok {
		return
	}

	pg := pagination(c)
	runs, err := dbpkg.ListRuns(c.Request.Context(), rh.h.db, sessionID, pg.limit, pg.offset)
	if err != nil {
		slog.Error("failed to list runs", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list runs"})
		return
	}
	total, _ := dbpkg.CountRuns(c.Request.Context(), rh.h.db, sessionID)
	c.JSON(http.StatusOK, gin.H{"runs": runs, "pagination": pg.response(total)})
}

// GET /api/v1/runs/:id
func (rh *RunHandler) Get(c *gin.Context) {
	id, ok := parseUUID(c, "id")
	if !ok {
		return
	}

	run, err := dbpkg.GetRun(c.Request.Context(), rh.h.db, id)
	if err == sql.ErrNoRows {
		c.JSON(http.StatusNotFound, gin.H{"error": "run not found"})
		return
	}
	if err != nil {
		slog.Error("failed to get run", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to get run"})
		return
	}

	if _, ok := rh.h.checkSessionAccess(c, run.SessionID, models.OrgRoleViewer); !ok {
		return
	}

	c.JSON(http.StatusOK, run)
}

// POST /api/v1/sessions/:id/run/async
// Non-blocking variant: creates the run record immediately (status=pending),
// returns 202 with the run_id, and executes the command in a background worker.
// Optional "callback_url" field in the request body receives an HTTP POST with
// the completed Run when finished.
func (rh *RunHandler) Async(c *gin.Context) {
	if rh.h.queue == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "async runs not configured"})
		return
	}

	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}

	session, ok := rh.h.checkSessionAccess(c, sessionID, models.OrgRoleExecutor)
	if !ok {
		return
	}
	if session.StoppedAt != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "session is stopped"})
		return
	}
	if session.ContainerID == nil || session.Status != models.SessionStatusRunning {
		c.JSON(http.StatusConflict, gin.H{"error": "session container is not running"})
		return
	}
	if !rh.h.admitRun(c, session) {
		return
	}

	var req struct {
		createRunRequest
		CallbackURL string `json:"callback_url"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !validateCommand(c, req.Command) {
		return
	}
	if !validateWorkingDir(c, &req.WorkingDir) {
		return
	}
	if rh.h.stepEnforce() && len(req.Secrets) > 0 {
		c.JSON(http.StatusForbidden, gin.H{"error": "secrets cannot be injected into a run when STEP_ENFORCE is on; use POST /sessions/:id/fetch"})
		return
	}
	if _, ok := rh.h.consumeStep(c, sessionID, req.stepTicket, "run"); !ok {
		return
	}

	// Validate callback URL to prevent SSRF.
	if req.CallbackURL != "" {
		if err := httputil.ValidatePublicURL(req.CallbackURL, false); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid callback_url: " + err.Error()})
			return
		}
	}

	var secretEnvAsync map[string]string
	if len(req.Secrets) > 0 && rh.h.secrets != nil {
		if !rh.authorizeSecrets(c, req.Secrets) {
			return
		}
		secretEnvAsync = make(map[string]string, len(req.Secrets))
		for _, name := range req.Secrets {
			val, err := rh.h.secrets.GetSecret(c.Request.Context(), name)
			if err != nil {
				rh.failSecret(c, name, err)
				return
			}
			secretEnvAsync[name] = val
		}
	}

	limits := rh.h.cfg.SessionLimits()
	if req.TimeoutSeconds < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "timeout_seconds must be non-negative"})
		return
	}
	if req.TimeoutSeconds > limits.MaxTimeoutSec {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("timeout_seconds exceeds maximum of %d", limits.MaxTimeoutSec)})
		return
	}

	actor := middleware.Actor(c)
	runReq := runner.RunRequest{
		SessionID:      sessionID,
		ContainerID:    *session.ContainerID,
		Command:        req.Command,
		Args:           req.Args,
		Env:            req.Env,
		SecretEnv:      secretEnvAsync,
		WorkingDir:     req.WorkingDir,
		TimeoutSeconds: req.TimeoutSeconds,
		Actor:          actor,
		CallbackURL:    req.CallbackURL,
		WorkspacePath:  session.WorkspacePath,
	}

	// Create the pending run record now so we can return its ID.
	run, err := rh.h.runner.PrepareAsync(c.Request.Context(), runReq)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if !rh.h.queue.Submit(jobqueue.Job{Req: runReq, Run: run, CallbackURL: req.CallbackURL}) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "job queue full — try again later"})
		return
	}

	c.JSON(http.StatusAccepted, gin.H{
		"run_id":  run.ID,
		"status":  run.Status,
		"message": "run enqueued",
	})
}

// sseWriter wraps an http.ResponseWriter and formats each Write call as an SSE data event.
type sseWriter struct {
	w       io.Writer
	flusher http.Flusher
	kind    string // "stdout" or "stderr"
}

func (s *sseWriter) Write(p []byte) (int, error) {
	event := map[string]any{"type": s.kind, "data": string(p)}
	writeSSEEvent(s.w, s.flusher, event)
	return len(p), nil
}

func writeSSEEvent(w io.Writer, flusher http.Flusher, event map[string]any) {
	b, _ := json.Marshal(event)
	fmt.Fprintf(w, "data: %s\n\n", b)
	flusher.Flush()
}

func validateWorkingDir(c *gin.Context, wd *string) bool {
	if *wd == "" {
		return true
	}
	clean, err := dockerpkg.NormalizeWorkingDir(*wd)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return false
	}
	*wd = clean
	return true
}
