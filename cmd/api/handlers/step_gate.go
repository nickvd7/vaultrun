package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/audit"
	"github.com/nickvd7/vaultrun/internal/models"
	"github.com/nickvd7/vaultrun/internal/steps"
)

// stepTicket is the step a caller spends on an effect.
type stepTicket struct {
	StepID   string         `json:"step_id"`
	CaseID   string         `json:"case_id"`
	StepArgs map[string]any `json:"step_args"`
}

func (h *Hub) stepTTL() time.Duration {
	if h.cfg == nil || h.cfg.Auth.StepTTLSeconds <= 0 {
		return 0
	}
	return time.Duration(h.cfg.Auth.StepTTLSeconds) * time.Second
}

func (h *Hub) stepEnforce() bool {
	return h.cfg != nil && h.cfg.Auth.StepEnforce
}

// offlineExempt reports whether STEP_ENFORCE_OFFLINE=false applies: a sandbox
// without a network can change nothing but its own workspace.
func (h *Hub) offlineExempt(network, stepsOnly bool) bool {
	return h.cfg != nil && h.cfg.Auth.StepOfflineFree && !network && !stepsOnly
}

// enforceNew is the step_enforce a new session is recorded with.
func (h *Hub) enforceNew(network, stepsOnly bool) bool {
	return h.stepEnforce() && !h.offlineExempt(network, stepsOnly)
}

// enforceFor reports whether this effect needs a step. A session recorded as
// enforced stays enforced when STEP_ENFORCE is turned off later; otherwise its
// evidence would claim more than was checked.
func (h *Hub) enforceFor(s *models.Session, effect string) bool {
	if s.StepsOnly && effect == "file.upload" {
		// No container: the file is a record for the evidence, not an effect.
		return false
	}
	if s.StepEnforce {
		return true
	}
	if !h.stepEnforce() {
		return false
	}
	sandboxed := effect == "run" || effect == "file.upload" || effect == "file.delete"
	return !(sandboxed && h.offlineExempt(s.NetworkEnabled, s.StepsOnly))
}

// consumeStep spends a matching unused allowed step. It writes the error
// response and returns nil, false when the request must stop. A nil record
// with true means enforcement is off and no step was sent.
func (h *Hub) consumeStep(c *gin.Context, session *models.Session, ticket stepTicket, effect string) (*steps.Record, bool) {
	sessionID, enforce := session.ID, h.enforceFor(session, effect)
	if h.steps == nil {
		if enforce || strings.TrimSpace(ticket.StepID) != "" {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "step service unavailable"})
			return nil, false
		}
		return nil, true
	}
	var stepID uuid.UUID
	if s := strings.TrimSpace(ticket.StepID); s != "" {
		id, err := uuid.Parse(s)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid step_id"})
			return nil, false
		}
		stepID = id
	}
	if enforce && len(ticket.StepArgs) > 0 {
		if b, err := json.Marshal(ticket.StepArgs); err != nil || len(b) > steps.MaxArgsBytes {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid step_args"})
			return nil, false
		}
	}
	rec, err := h.steps.Consume(c.Request.Context(), steps.Use{
		SessionID: sessionID,
		StepID:    stepID,
		CaseID:    ticket.CaseID,
		Args:      ticket.StepArgs,
		Effect:    effect,
		Actor:     middleware.Actor(c),
		Enforce:   enforce,
		TTL:       h.stepTTL(),
	})
	if errors.Is(err, steps.ErrRequired) {
		h.audit.Log(c.Request.Context(), audit.Event{
			Actor:     middleware.Actor(c),
			SessionID: &sessionID,
			Action:    models.ActionStepRequired,
			Metadata:  models.JSONB{"effect": effect},
		})
		c.JSON(http.StatusForbidden, gin.H{"error": "step_id is required"})
		return nil, false
	}
	if errors.Is(err, steps.ErrInvalid) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil, false
	}
	if errors.Is(err, steps.ErrNotUsable) {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return nil, false
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to use step"})
		return nil, false
	}
	if rec != nil {
		h.audit.Log(c.Request.Context(), audit.Event{
			Actor:     middleware.Actor(c),
			SessionID: &sessionID,
			Action:    models.ActionStepUsed,
			Metadata: models.JSONB{
				"step_id":  rec.ID.String(),
				"case_id":  rec.CaseID,
				"activity": rec.Activity,
				"effect":   effect,
			},
		})
	}
	return rec, true
}

func ticketFromQuery(c *gin.Context) stepTicket {
	t := stepTicket{
		StepID: c.Query("step_id"),
		CaseID: c.Query("case_id"),
	}
	if raw := strings.TrimSpace(c.Query("step_args")); raw != "" {
		_ = json.Unmarshal([]byte(raw), &t.StepArgs)
	}
	return t
}

func ticketFromForm(c *gin.Context) stepTicket {
	t := stepTicket{
		StepID: c.PostForm("step_id"),
		CaseID: c.PostForm("case_id"),
	}
	if t.StepID == "" {
		t = ticketFromQuery(c)
	}
	if raw := strings.TrimSpace(c.PostForm("step_args")); raw != "" {
		_ = json.Unmarshal([]byte(raw), &t.StepArgs)
	}
	return t
}
