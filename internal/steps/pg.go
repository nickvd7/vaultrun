package steps

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// PGRepo is the Postgres Repo (table session_steps, migrations 025, 026 and 028).
type PGRepo struct {
	db *sqlx.DB
}

// NewPGRepo returns a Postgres-backed Repo.
func NewPGRepo(db *sqlx.DB) *PGRepo { return &PGRepo{db: db} }

// Declare takes a transaction-scoped advisory lock on (session, case), so
// concurrent declarations for one case are evaluated one after another. The
// lock is held while the step policy answers; the policy's own timeout bounds
// how long that is.
func (r *PGRepo) Declare(ctx context.Context, sessionID uuid.UUID, caseID string,
	decide func(history []string) (*Record, error)) (*Record, []string, error) {

	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"session_steps:"+sessionID.String()+":"+caseID); err != nil {
		return nil, nil, fmt.Errorf("lock case: %w", err)
	}

	history := []string{}
	if err := tx.SelectContext(ctx, &history, `
		SELECT activity FROM session_steps
		WHERE session_id = $1 AND case_id = $2 AND allowed
		ORDER BY seq`, sessionID, caseID); err != nil {
		return nil, nil, fmt.Errorf("load history: %w", err)
	}
	var maxSeq int
	if err := tx.GetContext(ctx, &maxSeq, `
		SELECT COALESCE(MAX(seq), 0) FROM session_steps
		WHERE session_id = $1 AND case_id = $2`, sessionID, caseID); err != nil {
		return nil, nil, fmt.Errorf("load seq: %w", err)
	}

	rec, err := decide(history)
	if err != nil {
		return nil, nil, err
	}
	rec.ID = uuid.New()
	rec.Seq = maxSeq + 1
	rec.CreatedAt = time.Now().UTC().Truncate(time.Microsecond)
	var details any
	if len(rec.Details) > 0 {
		details = []byte(rec.Details)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO session_steps
			(id, session_id, case_id, seq, activity, args, allowed, approval_required, reason, details, actor, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		rec.ID, sessionID, caseID, rec.Seq, rec.Activity, []byte(rec.Args),
		rec.Allowed, rec.ApprovalRequired, rec.Reason, details, rec.Actor, rec.CreatedAt); err != nil {
		return nil, nil, fmt.Errorf("insert step: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit: %w", err)
	}
	if rec.Allowed {
		history = append(history, rec.Activity)
	}
	return rec, history, nil
}

// List returns declarations oldest first.
func (r *PGRepo) List(ctx context.Context, sessionID uuid.UUID, caseID string, limit int) ([]Record, error) {
	out := []Record{}
	// details is NULL for most steps; COALESCE because json.RawMessage cannot scan NULL.
	q := `SELECT id, session_id, case_id, seq, activity, args, allowed, approval_required, reason,
	             COALESCE(details, 'null'::jsonb) AS details, actor, created_at,
	             used_at, used_effect, used_by
	      FROM session_steps WHERE session_id = $1`
	args := []any{sessionID}
	if caseID != "" {
		q += ` AND case_id = $2 ORDER BY seq LIMIT $3`
		args = append(args, caseID, limit)
	} else {
		q += ` ORDER BY created_at, case_id, seq LIMIT $2`
		args = append(args, limit)
	}
	if err := r.db.SelectContext(ctx, &out, q, args...); err != nil {
		return nil, fmt.Errorf("list steps: %w", err)
	}
	for i := range out {
		if string(out[i].Details) == "null" {
			out[i].Details = nil
		}
	}
	return out, nil
}

const stepSelect = `SELECT id, session_id, case_id, seq, activity, args, allowed, approval_required, reason,
	             COALESCE(details, 'null'::jsonb) AS details, actor, created_at,
	             used_at, used_effect, used_by
	      FROM session_steps`

func scanStep(rec *Record) {
	if string(rec.Details) == "null" {
		rec.Details = nil
	}
}

// Get returns one step of this session.
func (r *PGRepo) Get(ctx context.Context, sessionID, stepID uuid.UUID) (*Record, error) {
	var rec Record
	err := r.db.GetContext(ctx, &rec, stepSelect+` WHERE session_id = $1 AND id = $2`, sessionID, stepID)
	if err != nil {
		return nil, err
	}
	scanStep(&rec)
	return &rec, nil
}

// Consume marks an unused allowed step as used. A concurrent second consume
// loses: the UPDATE matches no unused row.
func (r *PGRepo) Consume(ctx context.Context, sessionID, stepID uuid.UUID, effect, actor string) (*Record, error) {
	var rec Record
	err := r.db.GetContext(ctx, &rec, `
		UPDATE session_steps
		SET used_at = NOW(), used_effect = $3, used_by = $4
		WHERE session_id = $1 AND id = $2 AND allowed AND NOT approval_required AND used_at IS NULL
		RETURNING id, session_id, case_id, seq, activity, args, allowed, approval_required, reason,
		          COALESCE(details, 'null'::jsonb) AS details, actor, created_at,
		          used_at, used_effect, used_by`,
		sessionID, stepID, effect, actor)
	if err != nil {
		return nil, err
	}
	scanStep(&rec)
	return &rec, nil
}
