package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/approvals"
	"github.com/nickvd7/vaultrun/internal/audit"
	dbpkg "github.com/nickvd7/vaultrun/internal/db"
	"github.com/nickvd7/vaultrun/internal/models"
)

// ApprovalsHandler serves the queue of steps that wait for a person.
type ApprovalsHandler struct {
	h *Hub
}

func NewApprovalsHandler(h *Hub) *ApprovalsHandler { return &ApprovalsHandler{h: h} }

func (h *Hub) approvalTTL() time.Duration {
	if h.cfg != nil && h.cfg.Auth.ApprovalLinkTTL > 0 {
		return h.cfg.Auth.ApprovalLinkTTL
	}
	return 30 * time.Minute
}

// refuseFrozen writes 409 when the session is stopped or paused for approval.
func (h *Hub) refuseFrozen(c *gin.Context, session *models.Session) bool {
	if session.StoppedAt != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "session is stopped"})
		return true
	}
	if session.PausedAt != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "session is paused for approval", "status": "pending_approval"})
		return true
	}
	return false
}

// refuseFrozenSandbox is refuseFrozen for what may go on in a paused
// steps-only session. It has no container to freeze: its log belongs in the
// evidence while a person thinks, and a step that was allowed may be spent.
func (h *Hub) refuseFrozenSandbox(c *gin.Context, session *models.Session) bool {
	if session.StepsOnly && session.StoppedAt == nil {
		return false
	}
	return h.refuseFrozen(c, session)
}

// approvalsFollowPolicy reports whether only the step policy's own answer lets
// a waiting step through (STEP_APPROVALS=policy).
func (h *Hub) approvalsFollowPolicy() bool {
	return h.cfg != nil && h.cfg.Auth.StepApprovals == "policy"
}

// linkName is how a decision through a link is recorded: anyone who holds the
// link can type any name.
func linkName(typed string) string { return typed + " (typed on the approval link)" }

func (h *Hub) pauseForApproval(ctx context.Context, session *models.Session, actor string, approvalID uuid.UUID) *uuid.UUID {
	var snapID *uuid.UUID
	if h.ws != nil && !session.StepsOnly {
		id := uuid.New()
		archive, size, err := h.ws.CreateSnapshot(session.ID, id)
		if err != nil {
			slog.Warn("approval snapshot failed", "session_id", session.ID, "err", err)
		} else {
			snap := &models.Snapshot{
				ID: id, SessionID: session.ID, Name: "approval-" + approvalID.String(),
				CreatedBy: actor, SizeBytes: size, ArchivePath: archive, CreatedAt: time.Now().UTC(),
			}
			if err := dbpkg.CreateSnapshot(ctx, h.db, snap); err != nil {
				_ = h.ws.DeleteSnapshot(archive)
				slog.Warn("approval snapshot persist failed", "session_id", session.ID, "err", err)
			} else {
				snapID = &id
				h.audit.Log(ctx, audit.Event{
					Actor: actor, SessionID: &session.ID, Action: models.ActionSnapshotCreated,
					Metadata: models.JSONB{"snapshot_id": id.String(), "name": snap.Name, "reason": "pending_approval"},
				})
			}
		}
	}
	// Stop commands this process is already running. Pause then freezes the rest.
	if h.runner != nil {
		h.runner.AbortSession(session.ID)
	}
	if h.docker != nil && session.ContainerID != nil {
		if err := h.docker.PauseSandbox(ctx, *session.ContainerID); err != nil {
			slog.Error("approval pause failed; session stays marked paused so new work is refused", "session_id", session.ID, "err", err)
		}
	}
	if err := dbpkg.PauseSession(ctx, h.db, session.ID, "pending_approval"); err != nil {
		slog.Error("mark session paused", "session_id", session.ID, "err", err)
	}
	h.audit.Log(ctx, audit.Event{
		Actor: actor, SessionID: &session.ID, Action: models.ActionSessionPaused,
		Metadata: models.JSONB{"approval_id": approvalID.String(), "reason": "pending_approval"},
	})
	return snapID
}

func (h *Hub) resumeAfterApproval(ctx context.Context, sessionID uuid.UUID, actor string) {
	session, err := dbpkg.GetSession(ctx, h.db, sessionID)
	if err != nil || session.StoppedAt != nil || session.PausedAt == nil {
		return
	}
	n, err := approvals.PendingCount(ctx, h.db, sessionID)
	if err != nil || n > 0 {
		return
	}
	if h.docker != nil && session.ContainerID != nil && session.PausedAt != nil {
		if err := h.docker.UnpauseSandbox(ctx, *session.ContainerID); err != nil {
			slog.Warn("approval unpause failed", "session_id", sessionID, "err", err)
		}
	}
	if err := dbpkg.ResumeSession(ctx, h.db, sessionID); err != nil {
		slog.Error("mark session resumed", "session_id", sessionID, "err", err)
		return
	}
	h.audit.Log(ctx, audit.Event{
		Actor: actor, SessionID: &sessionID, Action: models.ActionSessionResumed,
		Metadata: models.JSONB{"reason": "approval decided"},
	})
}

func (h *Hub) notifyApproval(a *approvals.Approval, token string) {
	if h.cfg == nil || h.cfg.Auth.ApprovalWebhookURL == "" || token == "" {
		return
	}
	link := ""
	if base := strings.TrimRight(h.cfg.Auth.ApprovalPublicURL, "/"); base != "" {
		link = base + "/approve.html?id=" + a.ID.String() + "&token=" + token
		if apiBase := strings.TrimRight(h.cfg.Auth.ApprovalAPIURL, "/"); apiBase != "" {
			link += "&api=" + apiBase
		}
	}
	body, _ := json.Marshal(map[string]any{
		"approval_id": a.ID.String(),
		"session_id":  a.SessionID.String(),
		"case_id":     a.CaseID,
		"activity":    a.Activity,
		"status":      a.Status,
		"link":        link,
		"expires_at":  a.TokenExpiresAt,
	})
	url := h.cfg.Auth.ApprovalWebhookURL
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		if secret := h.cfg.Auth.ApprovalWebhookSecret; secret != "" {
			req.Header.Set("X-Approval-Secret", secret)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			slog.Warn("approval webhook failed", "err", err)
			return
		}
		resp.Body.Close()
	}()
}

// List GET /api/v1/approvals?status=pending_approval
func (ah *ApprovalsHandler) List(c *gin.Context) {
	actor := middleware.Actor(c)
	if actor == "master" {
		actor = ""
	}
	rows, err := approvals.List(c.Request.Context(), ah.h.db, actor, c.Query("status"), 100)
	if err != nil {
		slog.Error("list approvals", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list approvals"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"approvals": rows})
}

type decideRequest struct {
	Reason    string `json:"reason"`
	DecidedBy string `json:"decided_by"`
	Token     string `json:"token"`
}

func (ah *ApprovalsHandler) decide(c *gin.Context, approve bool, viaToken bool) {
	id, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	var req decideRequest
	_ = c.ShouldBindJSON(&req)
	req.Reason = strings.TrimSpace(req.Reason)
	if len(req.Reason) > 500 {
		req.Reason = req.Reason[:500]
	}
	a, err := approvals.Get(c.Request.Context(), ah.h.db, id)
	if errors.Is(err, approvals.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "approval not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load approval"})
		return
	}
	actor := ""
	allowSame := false
	if viaToken {
		// The token stays in the body. A query string ends up in logs and Referer.
		if err := approvals.CheckToken(a, req.Token); err != nil {
			c.JSON(http.StatusForbidden, gin.H{"error": "approval link is invalid or expired"})
			return
		}
		actor = strings.TrimSpace(req.DecidedBy)
		if actor == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "decided_by is required"})
			return
		}
		if actor == a.RequestedBy {
			c.JSON(http.StatusForbidden, gin.H{"error": approvals.ErrFourEyes.Error()})
			return
		}
		if len(actor) > 200 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "decided_by is too long"})
			return
		}
		if ah.h.approvalsFollowPolicy() {
			c.JSON(http.StatusForbidden, gin.H{"error": "decide this in the policy service, with your own login; the link can only stop the session"})
			return
		}
		actor = linkName(actor)
	} else {
		if _, ok := ah.h.checkSessionAccess(c, a.SessionID, models.OrgRoleExecutor); !ok {
			return
		}
		actor = middleware.Actor(c)
		allowSame = actor == "master"
	}
	decided, err := approvals.Decide(c.Request.Context(), ah.h.db, id, approve, actor, req.Reason, allowSame)
	if errors.Is(err, approvals.ErrFourEyes) {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, approvals.ErrDecided) {
		c.JSON(http.StatusConflict, gin.H{"error": "approval is already decided"})
		return
	}
	if err != nil {
		slog.Error("decide approval", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to decide approval"})
		return
	}
	action := models.ActionStepApprovalDenied
	if approve {
		action = models.ActionStepApproved
	}
	ah.h.audit.Log(c.Request.Context(), audit.Event{
		Actor: actor, SessionID: &a.SessionID, Action: action,
		Metadata: models.JSONB{
			"approval_id": decided.ID.String(),
			"step_id":     decided.StepID.String(),
			"case_id":     decided.CaseID,
			"activity":    decided.Activity,
			"decided_by":  decided.DecidedBy,
			"reason":      decided.Reason,
			"decided_at":  decided.DecidedAt,
		},
	})
	ah.h.resumeAfterApproval(c.Request.Context(), a.SessionID, actor)
	c.JSON(http.StatusOK, decided)
}

// Approve POST /api/v1/approvals/:id/approve
func (ah *ApprovalsHandler) Approve(c *gin.Context) { ah.decide(c, true, false) }

// Deny POST /api/v1/approvals/:id/deny
func (ah *ApprovalsHandler) Deny(c *gin.Context) { ah.decide(c, false, false) }

// LinkApprove POST /api/v1/approval-links/:id/approve
func (ah *ApprovalsHandler) LinkApprove(c *gin.Context) { ah.decide(c, true, true) }

// LinkDeny POST /api/v1/approval-links/:id/deny
func (ah *ApprovalsHandler) LinkDeny(c *gin.Context) { ah.decide(c, false, true) }

// LinkAbort POST /api/v1/approval-links/:id/abort
func (ah *ApprovalsHandler) LinkAbort(c *gin.Context) {
	id, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	var req decideRequest
	_ = c.ShouldBindJSON(&req)
	a, err := approvals.Get(c.Request.Context(), ah.h.db, id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "approval not found"})
		return
	}
	if err := approvals.CheckToken(a, req.Token); err != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "approval link is invalid or expired"})
		return
	}
	actor := strings.TrimSpace(req.DecidedBy)
	if actor == "" {
		actor = "approval-link"
	} else {
		actor = linkName(actor)
	}
	ah.h.abortSession(c, a.SessionID, actor, strings.TrimSpace(req.Reason))
}

// Abort POST /api/v1/sessions/:id/abort
func (ah *ApprovalsHandler) Abort(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	if _, ok := ah.h.checkSessionAccess(c, sessionID, models.OrgRoleExecutor); !ok {
		return
	}
	var req decideRequest
	_ = c.ShouldBindJSON(&req)
	ah.h.abortSession(c, sessionID, middleware.Actor(c), strings.TrimSpace(req.Reason))
}

func (h *Hub) abortSession(c *gin.Context, sessionID uuid.UUID, actor, reason string) {
	session, err := dbpkg.GetSession(c.Request.Context(), h.db, sessionID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
		return
	}
	if session.StoppedAt != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "session is stopped"})
		return
	}
	if h.runner != nil {
		h.runner.AbortSession(sessionID)
	}
	if h.docker != nil && session.ContainerID != nil {
		if session.PausedAt != nil {
			_ = h.docker.UnpauseSandbox(c.Request.Context(), *session.ContainerID)
		}
		if err := h.docker.KillSandbox(c.Request.Context(), *session.ContainerID); err != nil {
			slog.Warn("abort kill failed", "session_id", sessionID, "err", err)
		}
		if err := h.docker.StopSandbox(c.Request.Context(), *session.ContainerID); err != nil {
			slog.Warn("abort stop failed", "session_id", sessionID, "err", err)
		}
	}
	if err := approvals.AbortPending(c.Request.Context(), h.db, sessionID, actor, reason); err != nil {
		slog.Error("abort approvals", "session_id", sessionID, "err", err)
	}
	if err := dbpkg.StopSession(c.Request.Context(), h.db, sessionID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to abort session"})
		return
	}
	h.audit.Log(c.Request.Context(), audit.Event{
		Actor: actor, SessionID: &sessionID, Action: models.ActionSessionAborted,
		Metadata: models.JSONB{"reason": reason},
	})
	c.JSON(http.StatusOK, gin.H{"aborted": true, "session_id": sessionID})
}
