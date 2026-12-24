package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/approvals"
	"github.com/nickvd7/vaultrun/internal/audit"
	dbpkg "github.com/nickvd7/vaultrun/internal/db"
	"github.com/nickvd7/vaultrun/internal/evidence"
	"github.com/nickvd7/vaultrun/internal/models"
	"github.com/nickvd7/vaultrun/internal/steps"
	"github.com/nickvd7/vaultrun/internal/version"
)

// EvidenceHandler exports signed session evidence packs.
type EvidenceHandler struct {
	h *Hub
}

func NewEvidenceHandler(h *Hub) *EvidenceHandler { return &EvidenceHandler{h: h} }

const evidenceNotConfigured = "evidence export is not configured: set EVIDENCE_SIGNING_KEY (see docs/features/evidence-packs.md)"

// GET /api/v1/evidence/public-key
// The key an auditor verifies packs with. It is not secret.
func (eh *EvidenceHandler) PublicKey(c *gin.Context) {
	s := eh.h.evidenceSigner
	if s == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": evidenceNotConfigured})
		return
	}
	body := gin.H{
		"algorithm":      evidence.SignatureAlg,
		"key_id":         s.KeyID(),
		"public_key_pem": string(s.PublicKeyPEM()),
	}
	if pem := s.PQPublicKeyPEM(); len(pem) > 0 {
		body["signature_algorithm"] = evidence.HybridSignatureAlg
		body["pq_algorithm"] = evidence.PQSignatureAlg
		body["pq_key_id"] = s.PQKeyID()
		body["pq_public_key_pem"] = string(pem)
	}
	c.JSON(http.StatusOK, body)
}

// GET /api/v1/sessions/:id/evidence
// Builds and signs an evidence pack for the session: its configuration, every
// run with output hashes, the declared steps, the workspace files with hashes,
// and its audit entries as verified now. A regular key gets its own audit
// entries only, the same scope as GET /audit; the pack records which scope it has.
func (eh *EvidenceHandler) Export(c *gin.Context) {
	s := eh.h.evidenceSigner
	if s == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": evidenceNotConfigured})
		return
	}
	id, ok := parseUUID(c, "id")
	if !ok {
		return
	}
	session, ok := eh.h.checkSessionAccess(c, id, models.OrgRoleViewer)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	actor := middleware.Actor(c)

	pack := &evidence.Pack{
		Schema:     evidence.PackSchema,
		ID:         uuid.NewString(),
		CreatedAt:  time.Now().UTC(),
		Issuer:     evidence.Issuer{Product: "vaultrun", Version: version.Version()},
		ExportedBy: actor,
		Session: evidence.Session{
			ID:             session.ID.String(),
			Image:          session.Image,
			Status:         session.Status,
			NetworkEnabled: session.NetworkEnabled,
			AllowedHosts:   []string(session.AllowedHosts),
			CPULimit:       session.CPULimit,
			MemoryLimitMB:  session.MemoryLimitMB,
			TimeoutSeconds: session.TimeoutSeconds,
			StepsOnly:      session.StepsOnly,
			StepEnforce:    session.StepEnforce,
			CreatedBy:      session.CreatedBy,
			CreatedAt:      session.CreatedAt.UTC(),
			StoppedAt:      session.StoppedAt,
		},
	}
	if session.Name != nil {
		pack.Session.Name = *session.Name
	}

	runs, err := eh.runs(c, id, pack)
	if err != nil {
		return
	}
	pack.Runs = runs

	if err := eh.steps(c, id, pack); err != nil {
		return
	}

	files, truncated, err := evidence.HashWorkspace(eh.h.ws.SessionPath(id))
	if err != nil {
		slog.Error("evidence: hash workspace", "session_id", id, "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read workspace files"})
		return
	}
	pack.Files = files
	if truncated {
		pack.Notes = append(pack.Notes, fmt.Sprintf("only the first %d workspace files are listed", evidence.MaxFiles))
	}
	if session.Status != models.SessionStatusRunning && len(files) == 0 {
		pack.Notes = append(pack.Notes, "the session's workspace was removed; files are not listed")
	}

	if rows, err := approvals.ListSession(c.Request.Context(), eh.h.db, id); err != nil {
		slog.Error("evidence: list approvals", "session_id", id, "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list approvals"})
		return
	} else {
		pack.Approvals = make([]evidence.Approval, 0, len(rows))
		for _, a := range rows {
			item := evidence.Approval{
				ID: a.ID.String(), StepID: a.StepID.String(), CaseID: a.CaseID, Activity: a.Activity,
				Status: a.Status, RequestedBy: a.RequestedBy, DecidedBy: a.DecidedBy, Reason: a.Reason,
				CreatedAt: a.CreatedAt.UTC(),
			}
			if a.DecidedAt != nil {
				t := a.DecidedAt.UTC()
				item.DecidedAt = &t
			}
			pack.Approvals = append(pack.Approvals, item)
		}
	}

	if err := eh.audit(c, id, actor, pack); err != nil {
		return
	}

	names := []string{session.CreatedBy}
	for _, e := range pack.Audit.Entries {
		names = append(names, e.Actor)
	}
	if n, err := dbpkg.APIKeyNames(ctx, eh.h.db, names); err == nil {
		pack.Session.CreatedByName = n[session.CreatedBy]
		for i := range pack.Audit.Entries {
			pack.Audit.Entries[i].ActorName = n[pack.Audit.Entries[i].Actor]
		}
	}

	env, err := s.Sign(pack)
	if err != nil {
		slog.Error("evidence: sign", "session_id", id, "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to sign evidence pack"})
		return
	}
	var stamp *evidence.TimestampInfo
	if eh.h.evidenceTSAURL != "" {
		// Fail closed: a deployment that asks for timestamps never hands out
		// a pack without one.
		tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := evidence.RequestTimestamp(tctx, http.DefaultClient, eh.h.evidenceTSAURL, env)
		cancel()
		if err == nil {
			stamp, err = evidence.VerifyTimestamp(env, eh.h.evidenceTSARoots)
		}
		if err != nil {
			slog.Error("evidence: timestamp", "session_id", id, "tsa", eh.h.evidenceTSAURL, "err", err)
			c.JSON(http.StatusBadGateway, gin.H{"error": "timestamp authority failed: " + err.Error()})
			return
		}
	}
	body, err := json.Marshal(env)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to encode evidence pack"})
		return
	}

	eh.h.audit.Log(ctx, audit.Event{
		Actor:     actor,
		SessionID: &id,
		Action:    models.ActionEvidenceExported,
		Metadata: models.JSONB{
			"pack_id":       pack.ID,
			"key_id":        s.KeyID(),
			"runs":          len(pack.Runs),
			"files":         len(pack.Files),
			"steps":         len(pack.Steps),
			"audit_entries": len(pack.Audit.Entries),
			"audit_scope":   pack.Audit.Scope,
			"timestamped":   stamp != nil,
		},
	})
	if stamp != nil {
		c.Header("X-Evidence-Timestamp", stamp.Time.Format(time.RFC3339))
	}

	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="vaultrun-evidence-%s.json"`, id))
	c.Data(http.StatusOK, "application/json", body)
}

// runs returns the session's runs, oldest first, with output hashes.
func (eh *EvidenceHandler) runs(c *gin.Context, id uuid.UUID, pack *evidence.Pack) ([]evidence.Run, error) {
	const page = 100
	out := []evidence.Run{}
	for offset := 0; ; offset += page {
		rows, err := dbpkg.ListRuns(c.Request.Context(), eh.h.db, id, page, offset)
		if err != nil {
			slog.Error("evidence: list runs", "session_id", id, "err", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list runs"})
			return nil, err
		}
		for _, r := range rows {
			if len(out) == evidence.MaxRuns {
				pack.Notes = append(pack.Notes, fmt.Sprintf("only the newest %d runs are included", evidence.MaxRuns))
				slices.Reverse(out)
				return out, nil
			}
			out = append(out, evidence.NewRun(evidence.Run{
				ID:               r.ID.String(),
				Command:          r.Command,
				Args:             []string(r.Args),
				WorkingDir:       r.WorkingDir,
				Status:           r.Status,
				ExitCode:         r.ExitCode,
				CreatedAt:        r.CreatedAt.UTC(),
				StartedAt:        r.StartedAt,
				FinishedAt:       r.FinishedAt,
				DurationMS:       r.DurationMS,
				InputSHA256:      deref(r.InputSHA256),
				FilesSHA256Start: deref(r.FilesSHA256Start),
				FilesSHA256End:   deref(r.FilesSHA256End),
			}, deref(r.Stdout), deref(r.Stderr)))
		}
		if len(rows) < page {
			break
		}
	}
	// ListRuns is newest first; a record reads in the order things happened.
	slices.Reverse(out)
	return out, nil
}

// steps fills pack.Steps with the session's declared steps, oldest first.
// A missing steps service leaves the field empty: older deployments and tests
// that do not wire step policy still export a pack.
func (eh *EvidenceHandler) steps(c *gin.Context, id uuid.UUID, pack *evidence.Pack) error {
	if eh.h.steps == nil {
		return nil
	}
	recs, err := eh.h.steps.List(c.Request.Context(), id, "", evidence.MaxSteps)
	if err != nil {
		slog.Error("evidence: list steps", "session_id", id, "err", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list steps"})
		return err
	}
	pack.Steps = make([]evidence.Step, 0, len(recs))
	for _, r := range recs {
		step := evidence.Step{
			ID:               r.ID.String(),
			CaseID:           r.CaseID,
			Seq:              r.Seq,
			Activity:         r.Activity,
			Args:             r.Args,
			Allowed:          r.Allowed,
			ApprovalRequired: r.ApprovalRequired,
			Reason:           r.Reason,
			Actor:            r.Actor,
			CreatedAt:        r.CreatedAt.UTC(),
			UsedEffect:       r.UsedEffect,
			UsedBy:           r.UsedBy,
			Host:             stepHost(r),
		}
		if r.UsedAt != nil {
			used := r.UsedAt.UTC()
			step.UsedAt = &used
		}
		pack.Steps = append(pack.Steps, step)
	}
	if len(recs) == evidence.MaxSteps {
		pack.Notes = append(pack.Notes, fmt.Sprintf("only the first %d steps are included", evidence.MaxSteps))
	}
	return nil
}

func stepHost(r steps.Record) string {
	if len(r.Args) == 0 {
		return ""
	}
	var args map[string]any
	if json.Unmarshal(r.Args, &args) != nil {
		return ""
	}
	if host, ok := args["host"].(string); ok && host != "" {
		return host
	}
	if raw, ok := args["url"].(string); ok && raw != "" {
		if u, err := url.Parse(raw); err == nil {
			return u.Hostname()
		}
	}
	return ""
}

// audit fills pack.Audit with the session's entries (verified by the server
// now) and pack.Session.Runtime from the signed session.created entry.
func (eh *EvidenceHandler) audit(c *gin.Context, id uuid.UUID, actor string, pack *evidence.Pack) error {
	ctx := c.Request.Context()
	filter := dbpkg.AuditFilter{SessionID: &id, BySeq: true}
	pack.Audit.Scope = evidence.AuditScopeAll
	if actor != "master" {
		filter.Actor = actor
		pack.Audit.Scope = evidence.AuditScopeActor
	}

	const page = 500
	var logs []*models.AuditLog
	for offset := 0; ; offset += page {
		rows, err := dbpkg.ListAuditLogsFiltered(ctx, eh.h.db, filter, page, offset)
		if err != nil {
			slog.Error("evidence: list audit", "session_id", id, "err", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list audit entries"})
			return err
		}
		logs = append(logs, rows...)
		if len(logs) >= evidence.MaxAuditEntries {
			logs = logs[:evidence.MaxAuditEntries]
			pack.Notes = append(pack.Notes, fmt.Sprintf("only the newest %d audit entries are included", evidence.MaxAuditEntries))
			break
		}
		if len(rows) < page {
			break
		}
	}
	pack.Audit.Signed = eh.h.audit != nil && eh.h.audit.Enabled()
	if pack.Audit.Signed {
		eh.h.audit.Classify(ctx, logs)
	}
	slices.Reverse(logs) // oldest first

	pack.Audit.Entries = make([]evidence.AuditEntry, 0, len(logs))
	for _, l := range logs {
		e := evidence.AuditEntry{
			ID:        l.ID.String(),
			Seq:       l.Seq,
			Timestamp: l.Timestamp.UTC(),
			Actor:     l.Actor,
			Action:    l.Action,
			Metadata:  l.Metadata,
			Sig:       l.Sig,
			SigStatus: l.SigStatus,
			SigReason: l.SigReason,
		}
		if l.RunID != nil {
			e.RunID = l.RunID.String()
		}
		pack.Audit.Entries = append(pack.Audit.Entries, e)
	}

	// The runtime is recorded in session.created, which a regular key may not
	// see when another key created the session; read it regardless.
	created, err := dbpkg.ListAuditLogsFiltered(ctx, eh.h.db,
		dbpkg.AuditFilter{SessionID: &id, ActionPrefix: models.ActionSessionCreated}, 10, 0)
	if err == nil {
		for _, l := range created {
			if l.Action != models.ActionSessionCreated {
				continue
			}
			if rt, ok := l.Metadata["runtime"].(string); ok {
				pack.Session.Runtime = rt
			}
		}
	}
	return nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
