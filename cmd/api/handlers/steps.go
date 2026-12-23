package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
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
	body := gin.H{
		"allowed":           rec.Allowed,
		"approval_required": rec.ApprovalRequired,
		"step":              rec,
		"case_id":           rec.CaseID,
		"history":           res.History,
		"reason":            rec.Reason,
		"details":           rec.Details,
	}
	c.JSON(status, body)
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
	if session.StoppedAt != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "session is stopped"})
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
	rec, ok := sh.h.consumeStep(c, sessionID, req.stepTicket, effect)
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
