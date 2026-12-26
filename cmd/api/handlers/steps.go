package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/approvals"
	"github.com/nickvd7/vaultrun/internal/audit"
	"github.com/nickvd7/vaultrun/internal/models"
	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/steps"
)

// StepsHandler serves business-step declarations for a session.
type StepsHandler struct {
	h   *Hub
	svc *steps.Service
}

// NewStepsHandler creates a StepsHandler.
func NewStepsHandler(h *Hub, svc *steps.Service) *StepsHandler {
	return &StepsHandler{h: h, svc: svc}
}

type declareStepRequest struct {
	CaseID   string         `json:"case_id"`
	Activity string         `json:"activity" binding:"required"`
	Args     map[string]any `json:"args"`
}

// Declare POST /api/v1/sessions/:id/steps
//
// The agent names the step it is about to take. The step policy sees the
// case history and allows or denies it; both outcomes are stored and written
// to the audit chain. A denied step answers 403 with the reason, so the agent
// must not carry it out. A step that waits for a person's approval also
// answers 403 ("allowed": false), with "approval_required": true, and is
// audited as step.approval_required: a client that does not know approvals
// still does not act on it.
func (sh *StepsHandler) Declare(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	var req declareStepRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	session, ok := sh.h.checkSessionAccess(c, sessionID, models.OrgRoleExecutor)
	if !ok {
		return
	}
	// A stopped session can no longer act, so it cannot declare steps either.
	if session.StoppedAt != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "session is stopped"})
		return
	}

	actor := middleware.Actor(c)
	res, err := sh.svc.Declare(c.Request.Context(), steps.Declaration{
		SessionID: sessionID,
		CaseID:    req.CaseID,
		Activity:  req.Activity,
		Args:      req.Args,
		Actor:     actor,
	})
	if errors.Is(err, steps.ErrInvalid) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		slog.Error("declare step", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to record step"})
		return
	}

	rec := res.Record
	var approvalID string
	if rec.ApprovalRequired {
		approvalID = sh.settleApproval(c, session, rec, actor)
	} else if rec.Allowed {
		sh.consumeMatchingApproval(c, session, rec)
	} else {
		sh.closeRejected(c, session, rec)
	}
	action := models.ActionStepAllowed
	switch {
	case rec.ApprovalRequired:
		action = models.ActionStepApprovalRequired
	case !rec.Allowed:
		action = models.ActionStepDenied
	}
	meta := models.JSONB{
		"step_id":  rec.ID.String(),
		"case_id":  rec.CaseID,
		"seq":      rec.Seq,
		"activity": rec.Activity,
	}
	if rec.Reason != "" {
		meta["reason"] = rec.Reason
	}
	// A person's decision the policy reported (who approved or rejected the
	// step, when, why) goes into the signed audit chain, and so into the
	// evidence pack: anyone can check it without asking the policy service.
	if a := policy.ApprovalFromDetails(rec.Details); a != nil {
		meta["approval"] = a.Meta()
	}
	sh.h.audit.Log(c.Request.Context(), audit.Event{
		Actor:     actor,
		SessionID: &sessionID,
		Action:    action,
		Metadata:  meta,
	})

	status := http.StatusOK
	if !rec.Allowed {
		status = http.StatusForbidden
	}
	stepStatus := "denied"
	switch {
	case rec.Allowed:
		stepStatus = "allowed"
	case rec.ApprovalRequired:
		stepStatus = approvals.StatusPending
	}
	body := gin.H{
		"allowed":           rec.Allowed,
		"approval_required": rec.ApprovalRequired,
		"status":            stepStatus,
		"step":              rec,
		"case_id":           rec.CaseID,
		"history":           res.History,
		"reason":            rec.Reason,
		"reason_code":       rec.ReasonCode,
		"details":           rec.Details,
	}
	if approvalID != "" {
		body["approval_id"] = approvalID
	}
	c.JSON(status, body)
}

// settleApproval applies a person's earlier decision, or opens the queue and
// freezes the session. It returns the approval id when the step still waits.
func (sh *StepsHandler) settleApproval(c *gin.Context, session *models.Session, rec *steps.Record, actor string) string {
	ctx := c.Request.Context()
	digest := approvals.Digest(session.ID, rec.CaseID, rec.Activity, rec.Args)
	if denied, err := approvals.LatestDenied(ctx, sh.h.db, session.ID, rec.CaseID, rec.Activity, digest); err != nil {
		slog.Error("load denied approval", "err", err)
	} else if denied != nil {
		rec.ApprovalRequired = false
		rec.Reason = "approval denied"
		if denied.Reason != "" {
			rec.Reason = denied.Reason
		}
		_, _ = sh.h.db.ExecContext(ctx, `UPDATE session_steps SET approval_required = false, reason = $1 WHERE id = $2`, rec.Reason, rec.ID)
		return ""
	}
	if sh.h.approvalsFollowPolicy() {
		// The policy still says a person has to decide, so nobody it accepts has.
	} else if approved, err := approvals.UnusedApproved(ctx, sh.h.db, session.ID, rec.CaseID, rec.Activity, digest); err != nil {
		slog.Error("load approved approval", "err", err)
	} else if approved != nil {
		if err := approvals.Consume(ctx, sh.h.db, approved.ID); err == nil {
			rec.Allowed = true
			rec.ApprovalRequired = false
			rec.Reason = "approved"
			_, _ = sh.h.db.ExecContext(ctx, `
				UPDATE session_steps SET allowed = true, approval_required = false, reason = $1 WHERE id = $2`,
				rec.Reason, rec.ID)
			sh.h.audit.Log(ctx, audit.Event{
				Actor: approved.DecidedBy, SessionID: &session.ID, Action: models.ActionStepAllowed,
				Metadata: models.JSONB{
					"step_id": rec.ID.String(), "case_id": rec.CaseID, "activity": rec.Activity,
					"approval_id": approved.ID.String(), "decided_by": approved.DecidedBy,
					"reason": approved.Reason, "decided_at": approved.DecidedAt,
				},
			})
			sh.h.resumeAfterApproval(ctx, session.ID, approved.DecidedBy)
			return ""
		}
	}
	a := &approvals.Approval{
		SessionID: session.ID, StepID: rec.ID, CaseID: rec.CaseID, Activity: rec.Activity,
		Args: rec.Args, ArgsDigest: digest, RequestedBy: actor,
	}
	token, created, err := approvals.Open(ctx, sh.h.db, a, sh.h.approvalTTL())
	if err != nil {
		slog.Error("open approval", "err", err)
		return ""
	}
	if created {
		if snap := sh.h.pauseForApproval(ctx, session, actor, a.ID); snap != nil {
			_, _ = sh.h.db.ExecContext(ctx, `UPDATE step_approvals SET snapshot_id = $1 WHERE id = $2`, *snap, a.ID)
		}
		sh.h.notifyApproval(a, token)
	}
	return a.ID.String()
}

// consumeMatchingApproval spends a VaultRun approval when the policy itself
// allowed the step after a person decided in the policy service.
func (sh *StepsHandler) consumeMatchingApproval(c *gin.Context, session *models.Session, rec *steps.Record) {
	ctx := c.Request.Context()
	digest := approvals.Digest(session.ID, rec.CaseID, rec.Activity, rec.Args)
	approved, err := approvals.UnusedApproved(ctx, sh.h.db, session.ID, rec.CaseID, rec.Activity, digest)
	if err != nil {
		slog.Error("load approved approval", "err", err)
		return
	}
	if approved == nil {
		// The policy allowed the step after its own approval. Close the
		// matching queue item, otherwise the session stays paused.
		if pending, perr := approvals.Pending(ctx, sh.h.db, session.ID, rec.CaseID, rec.Activity, digest); perr != nil {
			slog.Error("load pending approval", "err", perr)
			return
		} else if pending != nil {
			by, reason := rec.Actor, "policy allowed the step"
			if a := policy.ApprovalFromDetails(rec.Details); a != nil {
				if a.By != "" {
					by = a.By
				}
				if a.Note != "" {
					reason = a.Note
				}
			}
			decided, derr := approvals.Decide(ctx, sh.h.db, pending.ID, true, by, reason, true)
			if derr != nil {
				slog.Error("close pending approval", "err", derr)
				return
			}
			approved = decided
		}
	}
	if approved == nil {
		sh.h.resumeAfterApproval(ctx, session.ID, rec.Actor)
		return
	}
	_ = approvals.Consume(ctx, sh.h.db, approved.ID)
	sh.h.resumeAfterApproval(ctx, session.ID, approved.DecidedBy)
}

// closeRejected closes the queue item of a step whose approval a person
// refused in the policy service, so that the session does not stay paused.
func (sh *StepsHandler) closeRejected(c *gin.Context, session *models.Session, rec *steps.Record) {
	a := policy.ApprovalFromDetails(rec.Details)
	if a == nil || a.Status != "rejected" {
		return
	}
	ctx := c.Request.Context()
	digest := approvals.Digest(session.ID, rec.CaseID, rec.Activity, rec.Args)
	pending, err := approvals.Pending(ctx, sh.h.db, session.ID, rec.CaseID, rec.Activity, digest)
	if err != nil {
		slog.Error("load pending approval", "err", err)
		return
	}
	if pending == nil {
		return
	}
	by := a.By
	if by == "" {
		by = "policy"
	}
	if _, err := approvals.Decide(ctx, sh.h.db, pending.ID, false, by, a.Note, true); err != nil {
		slog.Error("close rejected approval", "err", err)
		return
	}
	sh.h.resumeAfterApproval(ctx, session.ID, by)
}

type useStepRequest struct {
	stepTicket
	Effect string `json:"effect"`
}

// Use POST /api/v1/sessions/:id/steps/use
// Spends an unused allowed step on an effect that does not go through /run
// (for example an MCP tool that talks to S3). The same match rules as a run.
func (sh *StepsHandler) Use(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	session, ok := sh.h.checkSessionAccess(c, sessionID, models.OrgRoleExecutor)
	if !ok {
		return
	}
	if sh.h.refuseFrozenSandbox(c, session) {
		return
	}
	var req useStepRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	effect := strings.TrimSpace(req.Effect)
	if effect == "" {
		effect = "use"
	}
	if len(effect) > 80 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "effect too long"})
		return
	}
	rec, ok := sh.h.consumeStep(c, session, req.stepTicket, effect)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"used": rec != nil, "step": rec})
}

// List GET /api/v1/sessions/:id/steps?case_id=&limit=
func (sh *StepsHandler) List(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	if _, ok := sh.h.checkSessionAccess(c, sessionID, models.OrgRoleViewer); !ok {
		return
	}
	limit := 0
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid limit"})
			return
		}
		limit = n
	}
	recs, err := sh.svc.List(c.Request.Context(), sessionID, c.Query("case_id"), limit)
	if errors.Is(err, steps.ErrInvalid) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		slog.Error("list steps", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list steps"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"steps": recs})
}
