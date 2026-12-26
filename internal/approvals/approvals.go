// Package approvals is VaultRun's queue of steps that wait for a person.
// The step policy answers approval_required; VaultRun stores that as
// pending_approval, pauses the sandbox, and lets the step through only after
// a matching approval that has not been used.
package approvals

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

const (
	StatusPending  = "pending_approval"
	StatusApproved = "approved"
	StatusDenied   = "denied"
	StatusAborted  = "aborted"
)

var (
	ErrNotFound = errors.New("approval not found")
	ErrDecided  = errors.New("approval is already decided")
	ErrFourEyes = errors.New("the key that asked for this step cannot decide it")
	ErrBadToken = errors.New("approval link is invalid or expired")
	ErrNoReason = errors.New("reason is required")
)

// Approval is one queued decision.
type Approval struct {
	ID             uuid.UUID       `db:"id" json:"id"`
	SessionID      uuid.UUID       `db:"session_id" json:"session_id"`
	StepID         uuid.UUID       `db:"step_id" json:"step_id"`
	CaseID         string          `db:"case_id" json:"case_id"`
	Activity       string          `db:"activity" json:"activity"`
	Args           json.RawMessage `db:"args" json:"args"`
	ArgsDigest     string          `db:"args_digest" json:"args_digest,omitempty"`
	Status         string          `db:"status" json:"status"`
	RequestedBy    string          `db:"requested_by" json:"requested_by"`
	DecidedBy      string          `db:"decided_by" json:"decided_by,omitempty"`
	Reason         string          `db:"reason" json:"reason,omitempty"`
	ReasonCode     string          `db:"-" json:"reason_code,omitempty"`
	SnapshotID     *uuid.UUID      `db:"snapshot_id" json:"snapshot_id,omitempty"`
	TokenHash      string          `db:"token_hash" json:"-"`
	TokenExpiresAt *time.Time      `db:"token_expires_at" json:"token_expires_at,omitempty"`
	CreatedAt      time.Time       `db:"created_at" json:"created_at"`
	DecidedAt      *time.Time      `db:"decided_at" json:"decided_at,omitempty"`
	ConsumedAt     *time.Time      `db:"consumed_at" json:"consumed_at,omitempty"`
	ImpactPreview  *ImpactPreview  `db:"-" json:"impact_preview,omitempty"`
}

// Digest binds an approval to the session, case, activity and arguments.
func Digest(sessionID uuid.UUID, caseID, activity string, args json.RawMessage) string {
	if len(args) == 0 {
		args = []byte("{}")
	}
	sum := sha256.Sum256([]byte(sessionID.String() + "\n" + caseID + "\n" + activity + "\n" + string(args)))
	return hex.EncodeToString(sum[:])
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewToken returns a short-lived link secret and its stored hash.
func NewToken() (token, hash string, err error) {
	var b [32]byte
	if _, err = rand.Read(b[:]); err != nil {
		return "", "", err
	}
	token = hex.EncodeToString(b[:])
	return token, hashToken(token), nil
}

// Open inserts a pending approval, or returns the one already waiting for
// the same step. token is the raw link secret; it is not stored.
func Open(ctx context.Context, db *sqlx.DB, a *Approval, ttl time.Duration) (token string, created bool, err error) {
	existing, err := Pending(ctx, db, a.SessionID, a.CaseID, a.Activity, a.ArgsDigest)
	if err != nil {
		return "", false, err
	}
	if existing != nil {
		*a = *existing
		return "", false, nil
	}
	token, hash, err := NewToken()
	if err != nil {
		return "", false, err
	}
	if a.ID == uuid.Nil {
		a.ID = uuid.New()
	}
	a.Status = StatusPending
	a.TokenHash = hash
	exp := time.Now().UTC().Add(ttl)
	a.TokenExpiresAt = &exp
	a.CreatedAt = time.Now().UTC()
	if len(a.Args) == 0 {
		a.Args = json.RawMessage(`{}`)
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO step_approvals
			(id, session_id, step_id, case_id, activity, args, args_digest, status,
			 requested_by, snapshot_id, token_hash, token_expires_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		a.ID, a.SessionID, a.StepID, a.CaseID, a.Activity, []byte(a.Args), a.ArgsDigest,
		a.Status, a.RequestedBy, a.SnapshotID, a.TokenHash, a.TokenExpiresAt, a.CreatedAt)
	if err != nil {
		return "", false, fmt.Errorf("insert approval: %w", err)
	}
	return token, true, nil
}

// Pending returns the waiting approval for this step, or nil.
func Pending(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID, caseID, activity, digest string) (*Approval, error) {
	var a Approval
	err := db.GetContext(ctx, &a, `
		SELECT * FROM step_approvals
		WHERE session_id = $1 AND case_id = $2 AND activity = $3 AND args_digest = $4
		  AND status = $5
		ORDER BY created_at DESC LIMIT 1`,
		sessionID, caseID, activity, digest, StatusPending)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// UnusedApproved returns an approved approval that has not been spent.
func UnusedApproved(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID, caseID, activity, digest string) (*Approval, error) {
	var a Approval
	err := db.GetContext(ctx, &a, `
		SELECT * FROM step_approvals
		WHERE session_id = $1 AND case_id = $2 AND activity = $3 AND args_digest = $4
		  AND status = $5 AND consumed_at IS NULL
		ORDER BY decided_at DESC LIMIT 1`,
		sessionID, caseID, activity, digest, StatusApproved)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// LatestDenied returns the newest denial for this step, if the latest
// decision on it was a denial and nothing newer is pending or approved.
func LatestDenied(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID, caseID, activity, digest string) (*Approval, error) {
	var a Approval
	err := db.GetContext(ctx, &a, `
		SELECT * FROM step_approvals
		WHERE session_id = $1 AND case_id = $2 AND activity = $3 AND args_digest = $4
		ORDER BY created_at DESC LIMIT 1`,
		sessionID, caseID, activity, digest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if a.Status != StatusDenied {
		return nil, nil
	}
	return &a, nil
}

// Get returns one approval.
func Get(ctx context.Context, db *sqlx.DB, id uuid.UUID) (*Approval, error) {
	var a Approval
	err := db.GetContext(ctx, &a, `SELECT * FROM step_approvals WHERE id = $1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	Enrich(&a)
	return &a, nil
}

// Enrich adds computed reason_code and impact_preview fields.
func Enrich(a *Approval) {
	if a == nil {
		return
	}
	a.ReasonCode = approvalReasonCode(a)
	preview := BuildImpactPreview(a.Activity, a.Args)
	a.ImpactPreview = &preview
}

func approvalReasonCode(a *Approval) string {
	if a.Status == StatusPending && a.TokenExpiresAt != nil && time.Now().UTC().After(*a.TokenExpiresAt) {
		return "approval.expired"
	}
	switch a.Status {
	case StatusPending:
		return "approval.pending"
	case StatusApproved:
		return "approval.approved"
	case StatusDenied:
		return "approval.rejected"
	case StatusAborted:
		return "approval.aborted"
	default:
		return ""
	}
}

// EnrichAll adds computed fields to each approval.
func EnrichAll(rows []Approval) {
	for i := range rows {
		Enrich(&rows[i])
	}
}

// List returns approvals, newest first. actor "" means every session (master).
func List(ctx context.Context, db *sqlx.DB, actor, status string, limit int) ([]Approval, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	out := []Approval{}
	var err error
	switch {
	case actor == "" && status != "":
		err = db.SelectContext(ctx, &out, `
			SELECT a.* FROM step_approvals a
			WHERE a.status = $1
			ORDER BY a.created_at DESC LIMIT $2`, status, limit)
	case actor == "":
		err = db.SelectContext(ctx, &out, `
			SELECT a.* FROM step_approvals a
			ORDER BY a.created_at DESC LIMIT $1`, limit)
	case status != "":
		err = db.SelectContext(ctx, &out, `
			SELECT a.* FROM step_approvals a
			JOIN sessions s ON s.id = a.session_id
			LEFT JOIN org_members om ON om.org_id = s.org_id AND om.principal = $1
			WHERE a.status = $2 AND (s.created_by = $1 OR om.principal IS NOT NULL)
			ORDER BY a.created_at DESC LIMIT $3`, actor, status, limit)
	default:
		err = db.SelectContext(ctx, &out, `
			SELECT a.* FROM step_approvals a
			JOIN sessions s ON s.id = a.session_id
			LEFT JOIN org_members om ON om.org_id = s.org_id AND om.principal = $1
			WHERE s.created_by = $1 OR om.principal IS NOT NULL
			ORDER BY a.created_at DESC LIMIT $2`, actor, limit)
	}
	if err == nil {
		EnrichAll(out)
	}
	return out, err
}

// ListSession returns every approval of one session, oldest first.
func ListSession(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID) ([]Approval, error) {
	out := []Approval{}
	err := db.SelectContext(ctx, &out, `
		SELECT * FROM step_approvals WHERE session_id = $1 ORDER BY created_at`, sessionID)
	if err == nil {
		EnrichAll(out)
	}
	return out, err
}

// Decide records approve or deny. decidedBy must differ from the key that
// asked, unless allowSame is set (the master key, for operations).
func Decide(ctx context.Context, db *sqlx.DB, id uuid.UUID, approve bool, decidedBy, reason string, allowSame bool) (*Approval, error) {
	a, err := Get(ctx, db, id)
	if err != nil {
		return nil, err
	}
	if a.Status != StatusPending {
		return nil, ErrDecided
	}
	if !allowSame && decidedBy == a.RequestedBy {
		return nil, ErrFourEyes
	}
	status := StatusDenied
	if approve {
		status = StatusApproved
	}
	now := time.Now().UTC()
	res, err := db.ExecContext(ctx, `
		UPDATE step_approvals
		SET status = $1, decided_by = $2, reason = $3, decided_at = $4, token_hash = ''
		WHERE id = $5 AND status = $6`,
		status, decidedBy, reason, now, id, StatusPending)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil, ErrDecided
	}
	return Get(ctx, db, id)
}

// CheckToken reports whether token matches a still-pending approval.
func CheckToken(a *Approval, token string) error {
	if a == nil || a.Status != StatusPending || a.TokenHash == "" || token == "" {
		return ErrBadToken
	}
	if a.TokenExpiresAt != nil && time.Now().UTC().After(*a.TokenExpiresAt) {
		return ErrBadToken
	}
	got := hashToken(token)
	if subtle.ConstantTimeCompare([]byte(got), []byte(a.TokenHash)) != 1 {
		return ErrBadToken
	}
	return nil
}

// Consume marks an approved approval used, once.
func Consume(ctx context.Context, db *sqlx.DB, id uuid.UUID) error {
	res, err := db.ExecContext(ctx, `
		UPDATE step_approvals SET consumed_at = NOW()
		WHERE id = $1 AND status = $2 AND consumed_at IS NULL`, id, StatusApproved)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrDecided
	}
	return nil
}

// AbortPending marks every waiting approval of a session aborted.
func AbortPending(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID, actor, reason string) error {
	_, err := db.ExecContext(ctx, `
		UPDATE step_approvals
		SET status = $1, decided_by = $2, reason = $3, decided_at = NOW(), token_hash = ''
		WHERE session_id = $4 AND status = $5`,
		StatusAborted, actor, reason, sessionID, StatusPending)
	return err
}

// PendingCount is how many approvals of this session still wait.
func PendingCount(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID) (int, error) {
	var n int
	err := db.GetContext(ctx, &n, `
		SELECT COUNT(*) FROM step_approvals WHERE session_id = $1 AND status = $2`,
		sessionID, StatusPending)
	return n, err
}
