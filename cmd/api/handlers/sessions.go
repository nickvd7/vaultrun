package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/audit"
	dbpkg "github.com/nickvd7/vaultrun/internal/db"
	dockerpkg "github.com/nickvd7/vaultrun/internal/docker"
	"github.com/nickvd7/vaultrun/internal/metrics"
	"github.com/nickvd7/vaultrun/internal/models"
)

type SessionHandler struct {
	h *Hub
}

func NewSessionHandler(h *Hub) *SessionHandler { return &SessionHandler{h: h} }

type createSessionRequest struct {
	Name           *string           `json:"name"`
	Image          string            `json:"image"`
	NetworkEnabled bool              `json:"network_enabled"`
	CPULimit       float64           `json:"cpu_limit"`
	MemoryLimitMB  int               `json:"memory_limit_mb"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Labels         map[string]string `json:"labels"`
	// AllowedHosts is an optional list of hostnames or CIDRs the container
	// may reach when network_enabled is true. Entries are resolved to
	// /etc/hosts entries at container creation time for DNS-level control.
	AllowedHosts []string `json:"allowed_hosts"`
	// OrgID optionally assigns this session to an org for shared access.
	// The caller must be an executor or admin of that org.
	OrgID *string `json:"org_id"`
	// SnapshotID optionally names a snapshot to restore into the new session workspace.
	SnapshotID *string `json:"snapshot_id"`
	// GPUEnabled requests GPU device passthrough when the server has GPUs configured.
	GPUEnabled bool `json:"gpu_enabled"`
	// ReplayEnabled opts the session into checkpoint recording (session replay).
	ReplayEnabled bool `json:"replay_enabled"`
	// StepsOnly creates a session without a container, for declaring business
	// steps outside a sandbox. It stays open until it is deleted.
	StepsOnly bool `json:"steps_only"`
	// StepEnforce asks that effects in this session need a step, also when the
	// server does not require it. It cannot ask for less than the server does.
	StepEnforce bool `json:"step_enforce"`
}

var sessionNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)

const (
	maxLabels        = 32
	maxLabelKeyLen   = 63
	maxLabelValueLen = 256
)

// sessionAuditMeta adds the session name to audit metadata, so an entry stays
// readable after the session itself is gone.
func sessionAuditMeta(s *models.Session, meta models.JSONB) models.JSONB {
	if s != nil && s.Name != nil && *s.Name != "" {
		meta["name"] = *s.Name
	}
	return meta
}

func validateLabels(labels map[string]string) error {
	if len(labels) > maxLabels {
		return fmt.Errorf("at most %d labels are allowed", maxLabels)
	}
	for k, v := range labels {
		if k == "" || len(k) > maxLabelKeyLen {
			return fmt.Errorf("label keys must be 1-%d characters", maxLabelKeyLen)
		}
		if len(v) > maxLabelValueLen {
			return fmt.Errorf("label values must be at most %d characters", maxLabelValueLen)
		}
	}
	return nil
}

// Smaller values are rejected by the kernel (cpu.max needs a quota of at least
// 1ms per 100ms period) or by Docker, and surface as an opaque daemon error.
const (
	minCPULimit      = 0.01
	minMemoryLimitMB = 6
)

// decodeCreateSession rejects unknown JSON fields so typos like mode:"steps"
// (instead of steps_only:true) cannot silently create a normal container session.
func decodeCreateSession(body io.Reader, dest *createSessionRequest) error {
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dest); err != nil {
		var syn *json.SyntaxError
		var typ *json.UnmarshalTypeError
		switch {
		case errors.As(err, &syn) || errors.As(err, &typ):
			return err
		case errors.Is(err, io.EOF):
			return fmt.Errorf("request body is required")
		case strings.HasPrefix(err.Error(), "json: unknown field"):
			field := strings.Trim(strings.TrimPrefix(err.Error(), "json: unknown field "), `"`)
			if field == "mode" {
				return fmt.Errorf("unknown field %q: use steps_only:true for a session without a container (not mode)", field)
			}
			return fmt.Errorf("unknown field %q", field)
		default:
			return err
		}
	}
	// Reject trailing junk after the first JSON value.
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("request body must contain a single JSON object")
	}
	return nil
}

// POST /api/v1/sessions
func (sh *SessionHandler) Create(c *gin.Context) {
	var req createSessionRequest
	if err := decodeCreateSession(c.Request.Body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		switch {
		case name == "":
			req.Name = nil
		case !sessionNameRe.MatchString(name) || strings.HasSuffix(name, " "):
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid name: use 1-64 letters, digits, spaces, '.', '_' or '-', starting with a letter or digit"})
			return
		default:
			req.Name = &name
		}
	}

	if req.StepsOnly {
		sh.createStepsOnly(c, req)
		return
	}

	limits := sh.h.cfg.SessionLimits()

	if req.CPULimit < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cpu_limit must not be negative"})
		return
	}
	if req.MemoryLimitMB < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "memory_limit_mb must not be negative"})
		return
	}
	if req.CPULimit > 0 && req.CPULimit < minCPULimit {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("cpu_limit must be at least %g", minCPULimit)})
		return
	}
	if req.MemoryLimitMB > 0 && req.MemoryLimitMB < minMemoryLimitMB {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("memory_limit_mb must be at least %d (Docker minimum)", minMemoryLimitMB)})
		return
	}
	if req.TimeoutSeconds < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "timeout_seconds must not be negative"})
		return
	}

	// An allowlist only means something when the container has a network at
	// all; without network_enabled the hosts used to be ignored without a word.
	if len(req.AllowedHosts) > 0 && !req.NetworkEnabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "allowed_hosts requires network_enabled: true " +
			"(without a network there is nothing to restrict)"})
		return
	}

	if err := dockerpkg.ValidateAllowedHosts(req.AllowedHosts); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Under gVisor without --nvproxy a GPU sandbox cannot start; say why up
	// front instead of answering "container creation failed".
	if req.GPUEnabled && sh.h.cfg.Docker.GPUDevices != "" {
		if err := sh.h.docker.GPUSupported(); err != nil {
			c.JSON(http.StatusNotImplemented, gin.H{"error": "gpu_enabled is not available in this deployment: " + err.Error()})
			return
		}
	}

	// Apply defaults for omitted (zero) values
	if req.Image == "" {
		req.Image = sh.h.cfg.Docker.DefaultImage
	}
	if req.CPULimit <= 0 {
		req.CPULimit = 1.0
	}
	if req.MemoryLimitMB <= 0 {
		req.MemoryLimitMB = 512
	}
	if req.TimeoutSeconds <= 0 {
		req.TimeoutSeconds = 300
	}

	// Enforce hard upper bounds to prevent resource exhaustion
	if req.CPULimit > limits.MaxCPU {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("cpu_limit exceeds maximum of %.1f", limits.MaxCPU)})
		return
	}
	if req.MemoryLimitMB > limits.MaxMemoryMB {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("memory_limit_mb exceeds maximum of %d", limits.MaxMemoryMB)})
		return
	}
	if req.TimeoutSeconds > limits.MaxTimeoutSec {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("timeout_seconds exceeds maximum of %d", limits.MaxTimeoutSec)})
		return
	}

	// Enforce image allowlist (when configured)
	if !sh.h.cfg.ImageAllowed(req.Image) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "image not permitted"})
		return
	}

	// Enforce per-actor session quota (M-6). Master key is exempt.
	actor := middleware.Actor(c)
	if limits.MaxSessionsPerActor > 0 && actor != "master" {
		count, err := dbpkg.CountActiveSessionsByActor(c.Request.Context(), sh.h.db, actor)
		if err != nil {
			slog.Error("failed to count sessions", "err", err, "method", c.Request.Method, "path", c.FullPath())
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to count sessions"})
			return
		}
		if count >= limits.MaxSessionsPerActor {
			c.JSON(http.StatusTooManyRequests, gin.H{
				"error": fmt.Sprintf("active session limit of %d reached", limits.MaxSessionsPerActor),
			})
			return
		}
	}

	orgID, ok := sh.resolveOrg(c, req.OrgID, actor)
	if !ok {
		return
	}

	sessionID := uuid.New()

	wspath, err := sh.h.ws.Create(sessionID)
	if err != nil {
		slog.Error("workspace init failed", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "workspace init failed"})
		return
	}
	// The hard quota goes on before anything (a restored snapshot) is written:
	// only files created afterwards count against it. Fail closed.
	if sh.h.xfsQuota != nil {
		if err := sh.h.xfsQuota.Apply(c.Request.Context(), sessionID); err != nil {
			_ = sh.h.ws.Delete(sessionID)
			slog.Error("workspace quota failed", "session_id", sessionID, "err", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "workspace quota could not be set"})
			return
		}
	}

	var restoredSnapshot bool
	if req.SnapshotID != nil && *req.SnapshotID != "" {
		snapUUID, err := uuid.Parse(*req.SnapshotID)
		if err != nil {
			_ = sh.h.ws.Delete(sessionID)
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid snapshot_id"})
			return
		}
		snap, err := dbpkg.GetSnapshot(c.Request.Context(), sh.h.db, snapUUID)
		if err == sql.ErrNoRows {
			_ = sh.h.ws.Delete(sessionID)
			c.JSON(http.StatusNotFound, gin.H{"error": "snapshot not found"})
			return
		}
		if err != nil {
			_ = sh.h.ws.Delete(sessionID)
			slog.Error("failed to load snapshot", "err", err, "method", c.Request.Method, "path", c.FullPath())
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load snapshot"})
			return
		}
		// Verify the caller can access the source session the snapshot came from.
		// Without this, any authenticated user who knows a snapshot UUID can restore
		// another tenant's workspace contents into their own session.
		if _, ok := sh.h.checkSessionAccess(c, snap.SessionID, models.OrgRoleViewer); !ok {
			_ = sh.h.ws.Delete(sessionID)
			return
		}
		if err := sh.h.ws.RestoreSnapshot(sessionID, snap.ArchivePath); err != nil {
			_ = sh.h.ws.Delete(sessionID)
			slog.Error("restore snapshot failed", "session_id", sessionID, "err", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "restore snapshot failed"})
			return
		}
		restoredSnapshot = true
	}

	now := time.Now().UTC()

	if err := validateLabels(req.Labels); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	labels := models.JSONB{}
	for k, v := range req.Labels {
		labels[k] = v
	}

	allowedHosts := models.StringArray(req.AllowedHosts)
	if allowedHosts == nil {
		allowedHosts = models.StringArray{}
	}

	session := &models.Session{
		ID:             sessionID,
		Name:           req.Name,
		Image:          req.Image,
		Status:         models.SessionStatusCreated,
		NetworkEnabled: req.NetworkEnabled,
		CPULimit:       req.CPULimit,
		MemoryLimitMB:  req.MemoryLimitMB,
		TimeoutSeconds: req.TimeoutSeconds,
		WorkspacePath:  wspath,
		Labels:         labels,
		AllowedHosts:   allowedHosts,
		CreatedBy:      actor,
		StepEnforce:    req.StepEnforce || sh.h.enforceNew(req.NetworkEnabled, false),
		OrgID:          orgID,
		ReplayEnabled:  req.ReplayEnabled,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	if err := dbpkg.CreateSession(c.Request.Context(), sh.h.db, session); err != nil {
		_ = sh.h.ws.Delete(sessionID)
		slog.Error("persist session failed", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "persist session failed"})
		return
	}

	// Create Docker container
	// Use the full UUID as the container name suffix to avoid birthday collisions
	// (8-char hex has ~1% collision at 65 K sessions).
	containerName := fmt.Sprintf("%s-%s", sh.h.cfg.Docker.ContainerPrefix, sessionID.String())

	gpuDevices := ""
	if req.GPUEnabled && sh.h.cfg.Docker.GPUDevices != "" {
		gpuDevices = sh.h.cfg.Docker.GPUDevices
	}

	// Warm pool acquire is disabled: pooled containers are bound to warm-<uuid>
	// workspaces and always have NetworkMode:none, so acquiring one would break
	// the Files API, artifact detection, snapshot restore, and network-policy
	// enforcement for the new session. The pool still pre-starts containers for
	// future use once workspace-adoption is redesigned. On-demand CreateSandbox
	// is always used for correctness.
	var containerID string

	if containerID == "" {
		// Calculate host workspace path for Docker bind mount.
		// When DOCKER_HOST_WORKSPACE_BASE_DIR is set, use it; otherwise default to WorkspacePath.
		hostWorkspacePath := wspath
		if sh.h.cfg.Workspace.DockerHostBaseDir != "" {
			// Replace the API container's base dir with the host base dir
			hostWorkspacePath = strings.Replace(wspath, sh.h.cfg.Workspace.BaseDir, sh.h.cfg.Workspace.DockerHostBaseDir, 1)
		}

		containerID, err = sh.h.docker.CreateSandbox(c.Request.Context(), dockerpkg.SandboxConfig{
			SessionID:          sessionID,
			Image:              req.Image,
			WorkspacePath:      wspath,
			HostWorkspacePath:  hostWorkspacePath,
			NetworkEnabled:     req.NetworkEnabled,
			CPULimit:           req.CPULimit,
			MemoryLimitMB:      req.MemoryLimitMB,
			ContainerName:      containerName,
			AllowedHosts:       []string(allowedHosts),
			AllowPrivateEgress: sh.h.cfg.Docker.AllowPrivateNetworks,
			GPUDevices:         gpuDevices,
		})
	}
	if err != nil {
		slog.Error("container creation failed",
			"session_id", sessionID,
			"image", req.Image,
			"err", err,
		)
		// A session that never started must not keep counting against the actor's
		// quota or keep its workspace directory.
		_ = dbpkg.FailSession(c.Request.Context(), sh.h.db, sessionID)
		_ = sh.h.ws.Delete(sessionID)
		if errors.Is(err, dockerpkg.ErrImageUnavailable) {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("image %q not found or not accessible", req.Image)})
			return
		}
		if errors.Is(err, dockerpkg.ErrInvalidAllowedHosts) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, dockerpkg.ErrEgressUnavailable) {
			c.JSON(http.StatusNotImplemented, gin.H{"error": "allowed_hosts is not available in this deployment: " +
				"the API cannot install host iptables rules (see docs/security.md, Network Egress Filtering)"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "container creation failed"})
		return
	}

	if err := dbpkg.UpdateSessionStatus(c.Request.Context(), sh.h.db, sessionID, models.SessionStatusRunning, &containerID); err != nil {
		// Container is running but we failed to persist its ID — stop it now to
		// prevent an orphaned container that can never be cleaned up (H-3).
		_ = sh.h.docker.StopSandbox(context.Background(), containerID)
		_ = sh.h.ws.Delete(sessionID)
		slog.Error("update session status failed", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "update session status failed"})
		return
	}
	if restoredSnapshot {
		if err := indexWorkspaceFiles(c.Request.Context(), sh.h.db, sh.h.ws, sessionID); err != nil {
			_ = sh.h.docker.StopSandbox(context.Background(), containerID)
			_ = sh.h.ws.Delete(sessionID)
			_ = dbpkg.FailSession(c.Request.Context(), sh.h.db, sessionID)
			slog.Error("index restored files failed", "session_id", sessionID, "err", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "restored files could not be indexed"})
			return
		}
	}
	session.ContainerID = &containerID
	session.Status = models.SessionStatusRunning

	createdMeta := models.JSONB{
		"image":           req.Image,
		"network_enabled": req.NetworkEnabled,
		"cpu_limit":       req.CPULimit,
		"memory_limit_mb": req.MemoryLimitMB,
		"timeout_seconds": req.TimeoutSeconds,
	}
	// Record the isolation runtime (DOCKER_RUNTIME, e.g. gVisor's runsc) in the
	// signed entry, so the audit log shows how each sandbox was isolated.
	if rt := sh.h.docker.Runtime(); rt != "" {
		createdMeta["runtime"] = rt
	}
	sh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     actor,
		SessionID: &sessionID,
		Action:    models.ActionSessionCreated,
		Metadata:  sessionAuditMeta(session, createdMeta),
	})

	metrics.ActiveSessions.Inc()
	c.JSON(http.StatusCreated, session)
}

// resolveOrg returns the org a new session is shared with, nil for none. It
// writes the error response itself when the org or the caller's role is wrong.
func (sh *SessionHandler) resolveOrg(c *gin.Context, raw *string, actor string) (*uuid.UUID, bool) {
	if raw == nil || *raw == "" {
		return nil, true
	}
	oid, err := uuid.Parse(*raw)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid org_id"})
		return nil, false
	}
	// Verify the org exists.
	if _, err := dbpkg.GetOrg(c.Request.Context(), sh.h.db, oid); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "org not found"})
		return nil, false
	}
	// Non-master callers must be at least executor in that org.
	if actor != "master" {
		role, err := dbpkg.GetOrgMemberRole(c.Request.Context(), sh.h.db, oid, actor)
		if err != nil || !models.RoleAtLeast(role, models.OrgRoleExecutor) {
			c.JSON(http.StatusForbidden, gin.H{"error": "org executor role required to create org sessions"})
			return nil, false
		}
	}
	return &oid, true
}

// createStepsOnly creates a session without a container. The step policy, the
// files and the evidence pack work as for any session; commands cannot run in it.
func (sh *SessionHandler) createStepsOnly(c *gin.Context, req createSessionRequest) {
	if req.Image != "" || req.NetworkEnabled || len(req.AllowedHosts) > 0 || req.CPULimit != 0 || req.MemoryLimitMB != 0 ||
		req.TimeoutSeconds != 0 || req.GPUEnabled || req.ReplayEnabled || (req.SnapshotID != nil && *req.SnapshotID != "") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "steps_only takes only name, labels and org_id: the session has no container"})
		return
	}
	if err := validateLabels(req.Labels); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ctx := c.Request.Context()
	actor := middleware.Actor(c)
	if limit := sh.h.cfg.SessionLimits().MaxStepsOnlySessionsPerActor; limit > 0 && actor != "master" {
		count, err := dbpkg.CountStepsOnlySessionsByActor(ctx, sh.h.db, actor)
		if err != nil {
			slog.Error("failed to count steps-only sessions", "err", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to count sessions"})
			return
		}
		if count >= limit {
			c.JSON(http.StatusTooManyRequests, gin.H{"error": fmt.Sprintf("steps-only session limit of %d reached", limit)})
			return
		}
	}
	orgID, ok := sh.resolveOrg(c, req.OrgID, actor)
	if !ok {
		return
	}

	id := uuid.New()
	wspath, err := sh.h.ws.Create(id)
	if err == nil && sh.h.xfsQuota != nil {
		err = sh.h.xfsQuota.Apply(ctx, id)
	}
	if err != nil {
		_ = sh.h.ws.Delete(id)
		slog.Error("steps-only session: workspace", "session_id", id, "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "workspace init failed"})
		return
	}
	labels := models.JSONB{}
	for k, v := range req.Labels {
		labels[k] = v
	}
	now := time.Now().UTC()
	session := &models.Session{
		ID:            id,
		Name:          req.Name,
		Status:        models.SessionStatusRunning,
		WorkspacePath: wspath,
		Labels:        labels,
		AllowedHosts:  models.StringArray{},
		CreatedBy:     actor,
		OrgID:         orgID,
		StepsOnly:     true,
		StepEnforce:   req.StepEnforce || sh.h.enforceNew(false, true),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := dbpkg.CreateSession(ctx, sh.h.db, session); err != nil {
		_ = sh.h.ws.Delete(id)
		slog.Error("persist session failed", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "persist session failed"})
		return
	}
	sh.h.audit.Log(ctx, audit.Event{
		Actor:     actor,
		SessionID: &id,
		Action:    models.ActionSessionCreated,
		Metadata:  sessionAuditMeta(session, models.JSONB{"steps_only": true}),
	})
	metrics.ActiveSessions.Inc()
	c.JSON(http.StatusCreated, session)
}

// GET /api/v1/sessions
// Returns the caller's own sessions plus sessions in any org they belong to.
// Master key sees all sessions. Supports optional ?label=key:value filter.
func (sh *SessionHandler) List(c *gin.Context) {
	pg := pagination(c)
	// Non-master callers see their own sessions + sessions shared via org membership.
	listActor := middleware.Actor(c)
	if listActor == "master" {
		listActor = ""
	}

	// Optional label filter: ?label=key:value
	var labelKey, labelValue string
	if lv := c.Query("label"); lv != "" {
		if idx := strings.IndexByte(lv, ':'); idx > 0 {
			labelKey = lv[:idx]
			labelValue = lv[idx+1:]
		}
	}

	sessions, err := dbpkg.ListSessionsForActor(c.Request.Context(), sh.h.db, listActor, labelKey, labelValue, pg.limit, pg.offset)
	if err != nil {
		slog.Error("failed to list sessions", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list sessions"})
		return
	}
	total, _ := dbpkg.CountSessionsForActor(c.Request.Context(), sh.h.db, listActor, labelKey, labelValue)
	creators := make([]string, 0, len(sessions))
	for _, s := range sessions {
		creators = append(creators, s.CreatedBy)
	}
	if names, err := dbpkg.APIKeyNames(c.Request.Context(), sh.h.db, creators); err != nil {
		slog.Warn("resolve session creator names", "err", err)
	} else {
		for _, s := range sessions {
			s.CreatedByName = names[s.CreatedBy]
		}
	}
	c.JSON(http.StatusOK, gin.H{"sessions": sessions, "pagination": pg.response(total)})
}

// GET /api/v1/sessions/:id
func (sh *SessionHandler) Get(c *gin.Context) {
	id, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	session, ok := sh.h.checkSessionAccess(c, id, models.OrgRoleViewer)
	if !ok {
		return
	}
	if names, err := dbpkg.APIKeyNames(c.Request.Context(), sh.h.db, []string{session.CreatedBy}); err == nil {
		session.CreatedByName = names[session.CreatedBy]
	}
	c.JSON(http.StatusOK, session)
}

// DELETE /api/v1/sessions/:id
func (sh *SessionHandler) Delete(c *gin.Context) {
	id, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	session, ok := sh.h.checkSessionAccess(c, id, models.OrgRoleAdmin)
	if !ok {
		return
	}

	// Stop container — log failure but continue to clean up DB and workspace.
	if session.ContainerID != nil {
		if err := sh.h.docker.StopSandbox(c.Request.Context(), *session.ContainerID); err != nil {
			slog.Warn("container stop failed during session delete",
				"session_id", id,
				"container_id", *session.ContainerID,
				"err", err,
			)
		}
	}

	// Remove all snapshots belonging to this session (DB rows + archive files).
	// Best-effort: log failures but never abort the delete flow.
	if snaps, err := dbpkg.ListSnapshots(c.Request.Context(), sh.h.db, id); err != nil {
		slog.Warn("session delete: list snapshots failed", "session_id", id, "err", err)
	} else {
		for _, snap := range snaps {
			archivePath, err := dbpkg.DeleteSnapshot(c.Request.Context(), sh.h.db, snap.ID)
			if err != nil {
				slog.Warn("session delete: remove snapshot DB row failed",
					"session_id", id, "snapshot_id", snap.ID, "err", err)
				continue
			}
			if err := os.Remove(archivePath); err != nil && !os.IsNotExist(err) {
				slog.Warn("session delete: remove snapshot archive failed",
					"session_id", id, "snapshot_id", snap.ID, "path", archivePath, "err", err)
			}
		}
	}

	// Remove workspace
	if err := sh.h.ws.Delete(id); err != nil {
		slog.Warn("workspace delete failed", "session_id", id, "err", err)
	}

	if err := dbpkg.StopSession(c.Request.Context(), sh.h.db, id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to stop session"})
		return
	}

	actor := middleware.Actor(c)
	sh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     actor,
		SessionID: &id,
		Action:    models.ActionSessionDeleted,
		Metadata:  sessionAuditMeta(session, models.JSONB{"image": session.Image}),
	})

	metrics.ActiveSessions.Dec()
	c.JSON(http.StatusOK, gin.H{"message": "session deleted"})
}

// PATCH /api/v1/sessions/:id/labels
// Replaces the session's entire label set. Pass {} to clear all labels.
func (sh *SessionHandler) UpdateLabels(c *gin.Context) {
	id, ok := parseUUID(c, "id")
	if !ok {
		return
	}

	if _, ok := sh.h.checkSessionAccess(c, id, models.OrgRoleExecutor); !ok {
		return
	}

	var body struct {
		Labels map[string]string `json:"labels" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if err := validateLabels(body.Labels); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	labels := models.JSONB{}
	for k, v := range body.Labels {
		labels[k] = v
	}

	if err := dbpkg.UpdateSessionLabels(c.Request.Context(), sh.h.db, id, labels); err != nil {
		slog.Error("failed to update labels", "err", err, "method", c.Request.Method, "path", c.FullPath())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update labels"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"labels": labels})
}
