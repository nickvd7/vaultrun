package handlers

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	dbpkg "github.com/nickvd7/vaultrun/internal/db"
	"github.com/nickvd7/vaultrun/internal/models"
	"github.com/nickvd7/vaultrun/internal/regression"
	"github.com/nickvd7/vaultrun/internal/steps"
)

// RegressionHandler exports sessions as regression cases and simulates the
// command policy over them. Nothing is executed.
type RegressionHandler struct {
	h *Hub
}

func NewRegressionHandler(h *Hub) *RegressionHandler { return &RegressionHandler{h: h} }

type exportCaseRequest struct {
	Save bool   `json:"save"`
	Name string `json:"name"`
}

// ExportCase POST /api/v1/sessions/:id/export-case
func (rh *RegressionHandler) ExportCase(c *gin.Context) {
	sessionID, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	session, ok := rh.h.checkSessionAccess(c, sessionID, models.OrgRoleViewer)
	if !ok {
		return
	}
	var req exportCaseRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
			return
		}
	}
	exported, err := rh.buildCase(c, session)
	if err != nil {
		slog.Error("export regression case", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to export case"})
		return
	}
	if !req.Save {
		c.JSON(http.StatusOK, exported)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" && session.Name != nil {
		name = *session.Name
	}
	if name == "" {
		name = session.ID.String()
	}
	if len(name) > 200 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name is too long"})
		return
	}
	exported.Name = name
	body, err := json.Marshal(exported)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to export case"})
		return
	}
	id := uuid.New()
	_, err = rh.h.db.ExecContext(c.Request.Context(), `
		INSERT INTO regression_cases (id, session_id, name, body, created_by)
		VALUES ($1, $2, $3, $4, $5)`,
		id, session.ID, name, body, middleware.Actor(c))
	if err != nil {
		slog.Error("save regression case", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save case"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "case": exported})
}

func sessionName(session *models.Session) string {
	if session.Name == nil {
		return ""
	}
	return *session.Name
}

func (rh *RegressionHandler) buildCase(c *gin.Context, session *models.Session) (regression.Case, error) {
	ctx := c.Request.Context()
	runs, err := dbpkg.ListRuns(ctx, rh.h.db, session.ID, 1000, 0)
	if err != nil {
		return regression.Case{}, err
	}
	out := regression.Case{
		Schema:    regression.Schema,
		SessionID: session.ID.String(),
		Name:      sessionName(session),
		CreatedAt: time.Now().UTC(),
		Runs:      []regression.CaseRun{},
		Steps:     []regression.CaseStep{},
	}
	// ListRuns is newest first; a case reads in the order the commands ran.
	for i := len(runs) - 1; i >= 0; i-- {
		run := runs[i]
		args := []string(run.Args)
		if args == nil {
			args = []string{}
		}
		out.Runs = append(out.Runs, regression.CaseRun{
			Command:         run.Command,
			Args:            args,
			WorkingDir:      run.WorkingDir,
			RecordedAllowed: true,
		})
	}
	repo := steps.NewPGRepo(rh.h.db)
	recs, err := repo.List(ctx, session.ID, "", steps.MaxHistory)
	if err != nil {
		return regression.Case{}, err
	}
	for _, rec := range recs {
		out.Steps = append(out.Steps, regression.CaseStep{
			CaseID:           rec.CaseID,
			Activity:         rec.Activity,
			Args:             rec.Args,
			Allowed:          rec.Allowed,
			ApprovalRequired: rec.ApprovalRequired,
			Reason:           rec.Reason,
		})
	}
	return out, nil
}

// ListCases GET /api/v1/regression-cases
func (rh *RegressionHandler) ListCases(c *gin.Context) {
	rows := []struct {
		ID        uuid.UUID `db:"id" json:"id"`
		SessionID uuid.UUID `db:"session_id" json:"session_id"`
		Name      string    `db:"name" json:"name"`
		CreatedBy string    `db:"created_by" json:"created_by"`
		CreatedAt time.Time `db:"created_at" json:"created_at"`
	}{}
	err := rh.h.db.SelectContext(c.Request.Context(), &rows, `
		SELECT id, session_id, name, created_by, created_at
		FROM regression_cases ORDER BY created_at DESC LIMIT 200`)
	if err != nil {
		slog.Error("list regression cases", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list cases"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"cases": rows})
}

type simulateRequest struct {
	CaseIDs []string `json:"case_ids"`
}

// Simulate POST /api/v1/policies/simulate
// Replays the current command policy over saved regression cases.
func (rh *RegressionHandler) Simulate(c *gin.Context) {
	var req simulateRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
			return
		}
	}
	if len(req.CaseIDs) > 200 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "too many case ids"})
		return
	}
	for _, raw := range req.CaseIDs {
		if _, err := uuid.Parse(raw); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid case id"})
			return
		}
	}
	cases, err := rh.loadCases(c, req.CaseIDs)
	if err != nil {
		slog.Error("load regression cases", "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load cases"})
		return
	}
	c.JSON(http.StatusOK, regression.Simulate(c.Request.Context(), rh.h.Policy(), cases))
}

func (rh *RegressionHandler) loadCases(c *gin.Context, ids []string) ([]regression.Case, error) {
	type row struct {
		Body []byte `db:"body"`
	}
	var rows []row
	if len(ids) == 0 {
		err := rh.h.db.SelectContext(c.Request.Context(), &rows, `
			SELECT body FROM regression_cases ORDER BY created_at DESC LIMIT 200`)
		if err != nil {
			return nil, err
		}
	} else {
		for _, raw := range ids {
			id, err := uuid.Parse(raw)
			if err != nil {
				return nil, err
			}
			var item row
			if err := rh.h.db.GetContext(c.Request.Context(), &item, `SELECT body FROM regression_cases WHERE id = $1`, id); err != nil {
				return nil, err
			}
			rows = append(rows, item)
		}
	}
	out := make([]regression.Case, 0, len(rows))
	for _, item := range rows {
		var parsed regression.Case
		if err := json.Unmarshal(item.Body, &parsed); err != nil {
			return nil, err
		}
		out = append(out, parsed)
	}
	return out, nil
}
