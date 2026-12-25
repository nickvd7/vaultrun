package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	"github.com/nickvd7/vaultrun/internal/models"
)

// Sessions

func CreateSession(ctx context.Context, db *sqlx.DB, s *models.Session) error {
	q := `
		INSERT INTO sessions (id, name, image, status, network_enabled, cpu_limit,
		    memory_limit_mb, timeout_seconds, workspace_path, labels, allowed_hosts,
		    created_by, org_id, replay_enabled, steps_only, step_enforce, created_at, updated_at)
		VALUES (:id, :name, :image, :status, :network_enabled, :cpu_limit,
		    :memory_limit_mb, :timeout_seconds, :workspace_path, :labels, :allowed_hosts,
		    :created_by, :org_id, :replay_enabled, :steps_only, :step_enforce, :created_at, :updated_at)
	`
	_, err := db.NamedExecContext(ctx, q, s)
	return err
}

func GetSession(ctx context.Context, db *sqlx.DB, id uuid.UUID) (*models.Session, error) {
	var s models.Session
	err := db.GetContext(ctx, &s, `SELECT * FROM sessions WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// ListSessions returns active sessions. When actor is non-empty only that
// actor's sessions are returned (tenant isolation). Master key passes "".
// labelKey/labelValue optionally filter by a specific label (both must be set).
// Initialises the slice to non-nil so JSON always encodes [] instead of null.
func ListSessions(ctx context.Context, db *sqlx.DB, actor, labelKey, labelValue string, limit, offset int) ([]*models.Session, error) {
	sessions := make([]*models.Session, 0)
	var err error
	switch {
	case actor != "" && labelKey != "":
		err = db.SelectContext(ctx, &sessions,
			`SELECT * FROM sessions WHERE stopped_at IS NULL AND created_by = $1
			   AND labels @> jsonb_build_object($2::text, $3::text)
			 ORDER BY created_at DESC LIMIT $4 OFFSET $5`,
			actor, labelKey, labelValue, limit, offset,
		)
	case actor != "":
		err = db.SelectContext(ctx, &sessions,
			`SELECT * FROM sessions WHERE stopped_at IS NULL AND created_by = $1
			 ORDER BY created_at DESC LIMIT $2 OFFSET $3`,
			actor, limit, offset,
		)
	case labelKey != "":
		err = db.SelectContext(ctx, &sessions,
			`SELECT * FROM sessions WHERE stopped_at IS NULL
			   AND labels @> jsonb_build_object($1::text, $2::text)
			 ORDER BY created_at DESC LIMIT $3 OFFSET $4`,
			labelKey, labelValue, limit, offset,
		)
	default:
		err = db.SelectContext(ctx, &sessions,
			`SELECT * FROM sessions WHERE stopped_at IS NULL ORDER BY created_at DESC LIMIT $1 OFFSET $2`,
			limit, offset,
		)
	}
	return sessions, err
}

// UpdateSessionLabels replaces the labels map for a session.
func UpdateSessionLabels(ctx context.Context, db *sqlx.DB, id uuid.UUID, labels models.JSONB) error {
	_, err := db.ExecContext(ctx,
		`UPDATE sessions SET labels = $1, updated_at = NOW() WHERE id = $2`,
		labels, id,
	)
	return err
}

func UpdateSessionStatus(ctx context.Context, db *sqlx.DB, id uuid.UUID, status string, containerID *string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE sessions SET status = $1, container_id = $2, updated_at = NOW() WHERE id = $3`,
		status, containerID, id,
	)
	return err
}

// FailSession marks a session whose container could not be created. It sets
// stopped_at as well so the session no longer counts as active (quota, listings).
func FailSession(ctx context.Context, db *sqlx.DB, id uuid.UUID) error {
	_, err := db.ExecContext(ctx,
		`UPDATE sessions SET status = $1, stopped_at = NOW(), container_id = NULL, updated_at = NOW() WHERE id = $2`,
		models.SessionStatusError, id,
	)
	return err
}

func StopSession(ctx context.Context, db *sqlx.DB, id uuid.UUID) error {
	_, err := db.ExecContext(ctx,
		`UPDATE sessions SET status = $1, stopped_at = NOW(), paused_at = NULL, pause_reason = '', updated_at = NOW() WHERE id = $2`,
		models.SessionStatusStopped, id,
	)
	return err
}

// PauseSession marks a session frozen while it waits for a person.
func PauseSession(ctx context.Context, db *sqlx.DB, id uuid.UUID, reason string) error {
	_, err := db.ExecContext(ctx, `
		UPDATE sessions
		SET status = $1, paused_at = NOW(), pause_reason = $2, updated_at = NOW()
		WHERE id = $3 AND stopped_at IS NULL`,
		models.SessionStatusPaused, reason, id)
	return err
}

// ResumeSession clears an approval pause. A stopped session stays stopped.
func ResumeSession(ctx context.Context, db *sqlx.DB, id uuid.UUID) error {
	_, err := db.ExecContext(ctx, `
		UPDATE sessions
		SET status = $1, paused_at = NULL, pause_reason = '', updated_at = NOW()
		WHERE id = $2 AND stopped_at IS NULL AND paused_at IS NOT NULL`,
		models.SessionStatusRunning, id)
	return err
}

// Runs

func CreateRun(ctx context.Context, db *sqlx.DB, r *models.Run) error {
	q := `
		INSERT INTO runs (id, session_id, command, args, env, working_dir, status,
		    timeout_seconds, callback_url, created_at, updated_at)
		VALUES (:id, :session_id, :command, :args, :env, :working_dir, :status,
		    :timeout_seconds, :callback_url, :created_at, :updated_at)
	`
	_, err := db.NamedExecContext(ctx, q, r)
	return err
}

func GetRun(ctx context.Context, db *sqlx.DB, id uuid.UUID) (*models.Run, error) {
	var r models.Run
	err := db.GetContext(ctx, &r, `SELECT * FROM runs WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func ListRuns(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID, limit, offset int) ([]*models.Run, error) {
	runs := make([]*models.Run, 0)
	err := db.SelectContext(ctx, &runs,
		`SELECT * FROM runs WHERE session_id = $1 ORDER BY created_at DESC LIMIT $2 OFFSET $3`,
		sessionID, limit, offset,
	)
	return runs, err
}

type UpdateRunParams struct {
	ID               uuid.UUID
	Status           string
	ExitCode         *int
	Stdout           *string
	Stderr           *string
	DurationMS       *int64
	StartedAt        *time.Time
	FinishedAt       *time.Time
	InputSHA256      *string
	FilesSHA256Start *string
	FilesSHA256End   *string
}

func UpdateRun(ctx context.Context, db *sqlx.DB, p UpdateRunParams) error {
	_, err := db.ExecContext(ctx, `
		UPDATE runs
		SET status      = $1,
		    exit_code   = $2,
		    stdout      = $3,
		    stderr      = $4,
		    duration_ms = $5,
		    started_at  = $6,
		    finished_at = $7,
		    input_sha256 = COALESCE($9, input_sha256),
		    files_sha256_start = COALESCE($10, files_sha256_start),
		    files_sha256_end = COALESCE($11, files_sha256_end),
		    updated_at  = NOW()
		WHERE id = $8
	`, p.Status, p.ExitCode, p.Stdout, p.Stderr, p.DurationMS, p.StartedAt, p.FinishedAt, p.ID,
		p.InputSHA256, p.FilesSHA256Start, p.FilesSHA256End)
	return err
}

// Files

func UpsertFile(ctx context.Context, db *sqlx.DB, f *models.File) error {
	q := `
		INSERT INTO files (id, session_id, path, size_bytes, content_type, created_at, updated_at)
		VALUES (:id, :session_id, :path, :size_bytes, :content_type, :created_at, :updated_at)
		ON CONFLICT (session_id, path) DO UPDATE
		    SET size_bytes   = EXCLUDED.size_bytes,
		        content_type = EXCLUDED.content_type,
		        updated_at   = EXCLUDED.updated_at
	`
	_, err := db.NamedExecContext(ctx, q, f)
	return err
}

func GetFile(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID, path string) (*models.File, error) {
	var f models.File
	err := db.GetContext(ctx, &f, `SELECT * FROM files WHERE session_id = $1 AND path = $2`, sessionID, path)
	if err != nil {
		return nil, err
	}
	return &f, nil
}

func ListFiles(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID) ([]*models.File, error) {
	files := make([]*models.File, 0)
	err := db.SelectContext(ctx, &files,
		`SELECT * FROM files WHERE session_id = $1 ORDER BY path ASC`,
		sessionID,
	)
	return files, err
}

// ReplaceSessionFiles replaces every file row for a session with files.
// Used after a snapshot or checkpoint restore, which writes the workspace
// on disk and would otherwise leave the files table empty or stale.
func ReplaceSessionFiles(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID, files []*models.File) error {
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE session_id = $1`, sessionID); err != nil {
		return err
	}
	if len(files) > 0 {
		if _, err := tx.NamedExecContext(ctx, `
			INSERT INTO files (id, session_id, path, size_bytes, content_type, created_at, updated_at)
			VALUES (:id, :session_id, :path, :size_bytes, :content_type, :created_at, :updated_at)
		`, files); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func DeleteFile(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID, path string) error {
	res, err := db.ExecContext(ctx, `DELETE FROM files WHERE session_id = $1 AND path = $2`, sessionID, path)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// Audit logs

func CreateAuditLog(ctx context.Context, db sqlx.ExtContext, a *models.AuditLog) error {
	q := `
		INSERT INTO audit_logs (id, timestamp, actor, session_id, run_id, action, metadata, sig, seq, prev_sig)
		VALUES (:id, :timestamp, :actor, :session_id, :run_id, :action, :metadata, :sig, :seq, :prev_sig)
	`
	_, err := sqlx.NamedExecContext(ctx, db, q, a)
	return err
}

// AuditChainHead is the single audit_chain row: the newest chained entry, how
// far retention has pruned the chain and when chaining began. MAC is computed
// by the audit package.
type AuditChainHead struct {
	Seq           int64     `db:"seq"`
	LastSig       string    `db:"last_sig"`
	PrunedThrough int64     `db:"pruned_through"`
	StartedAt     time.Time `db:"started_at"`
	MAC           string    `db:"mac"`
}

// ExecQuerier is the part of *sqlx.DB and *sqlx.Tx the audit chain needs.
type ExecQuerier interface {
	sqlx.ExtContext
	GetContext(ctx context.Context, dest interface{}, query string, args ...interface{}) error
	SelectContext(ctx context.Context, dest interface{}, query string, args ...interface{}) error
}

// GetAuditChainHead reads the chain head; lock takes a row lock (inside a tx).
// sql.ErrNoRows means chaining has not started.
func GetAuditChainHead(ctx context.Context, q ExecQuerier, lock bool) (*AuditChainHead, error) {
	query := `SELECT seq, last_sig, pruned_through, started_at, mac FROM audit_chain WHERE id = 1`
	if lock {
		query += ` FOR UPDATE`
	}
	var h AuditChainHead
	if err := q.GetContext(ctx, &h, query); err != nil {
		return nil, err
	}
	return &h, nil
}

// InsertAuditChainHead creates the head row unless it exists.
func InsertAuditChainHead(ctx context.Context, q ExecQuerier, h *AuditChainHead) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO audit_chain (id, seq, last_sig, pruned_through, started_at, mac)
		VALUES (1, $1, $2, $3, $4, $5) ON CONFLICT (id) DO NOTHING`,
		h.Seq, h.LastSig, h.PrunedThrough, h.StartedAt, h.MAC)
	return err
}

func UpdateAuditChainHead(ctx context.Context, q ExecQuerier, h *AuditChainHead) error {
	_, err := q.ExecContext(ctx,
		`UPDATE audit_chain SET seq = $1, last_sig = $2, pruned_through = $3, mac = $4 WHERE id = 1`,
		h.Seq, h.LastSig, h.PrunedThrough, h.MAC)
	return err
}

// LastChainedAuditEntry returns the highest-numbered chained entry, or
// sql.ErrNoRows.
func LastChainedAuditEntry(ctx context.Context, q ExecQuerier) (seq int64, sig string, err error) {
	var row struct {
		Seq int64  `db:"seq"`
		Sig string `db:"sig"`
	}
	err = q.GetContext(ctx, &row, `SELECT seq, sig FROM audit_logs WHERE seq IS NOT NULL ORDER BY seq DESC LIMIT 1`)
	return row.Seq, row.Sig, err
}

// AuditPred is what a chained entry needs to know about its predecessor.
type AuditPred struct {
	Sig       string
	Timestamp time.Time
}

// AuditPredsBySeq returns the signature and timestamp stored for each
// requested sequence number.
func AuditPredsBySeq(ctx context.Context, q ExecQuerier, seqs []int64) (map[int64]AuditPred, error) {
	out := map[int64]AuditPred{}
	if len(seqs) == 0 {
		return out, nil
	}
	var rows []struct {
		Seq       int64     `db:"seq"`
		Sig       string    `db:"sig"`
		Timestamp time.Time `db:"timestamp"`
	}
	if err := q.SelectContext(ctx, &rows, `SELECT seq, sig, timestamp FROM audit_logs WHERE seq = ANY($1)`, pq.Array(seqs)); err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.Seq] = AuditPred{Sig: r.Sig, Timestamp: r.Timestamp}
	}
	return out, nil
}

// DeleteAuditSeqThrough deletes the chained entries numbered 1 through seq and
// returns how many rows went. The caller has already checked that they form an
// intact, old prefix of the chain.
func DeleteAuditSeqThrough(ctx context.Context, q ExecQuerier, seq int64) (int64, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM audit_logs WHERE seq IS NOT NULL AND seq <= $1`, seq)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// DeleteUnchainedAuditBefore deletes entries that never had a chain number and
// are older than before. When chainStart is set, only those written before
// chaining began count: an unnumbered entry from later is not legacy, it is an
// entry whose number was removed, and it is evidence.
func DeleteUnchainedAuditBefore(ctx context.Context, q ExecQuerier, before time.Time, chainStart *time.Time) (int64, error) {
	if chainStart != nil && chainStart.Before(before) {
		before = *chainStart
	}
	res, err := q.ExecContext(ctx, `DELETE FROM audit_logs WHERE seq IS NULL AND timestamp < $1`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// AuditFilter narrows an audit log query. SessionID and Actor are both applied
// when set, so a regular key looking at one session still only sees its own
// entries. ActionPrefix, From and To are optional user filters.
type AuditFilter struct {
	SessionID    *uuid.UUID
	Actor        string
	ActionPrefix string
	From, To     *time.Time // From inclusive, To exclusive
	// Seq and ID pick out a single entry (the dashboard links to the entries an
	// integrity warning names). BySeq orders by chain position instead of time.
	Seq   *int64
	ID    *uuid.UUID
	BySeq bool
}

func (f AuditFilter) where() (string, []interface{}) {
	var conds []string
	var args []interface{}
	add := func(cond string, v interface{}) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf(cond, len(args)))
	}
	if f.SessionID != nil {
		add("session_id = $%d", *f.SessionID)
	}
	if f.Actor != "" {
		add("actor = $%d", f.Actor)
	}
	if f.ActionPrefix != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.ActionPrefix)
		add(`action LIKE $%d ESCAPE '\'`, esc+"%")
	}
	if f.Seq != nil {
		add("seq = $%d", *f.Seq)
	}
	if f.ID != nil {
		add("id = $%d", *f.ID)
	}
	if f.From != nil {
		add("timestamp >= $%d", *f.From)
	}
	if f.To != nil {
		add("timestamp < $%d", *f.To)
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func ListAuditLogsFiltered(ctx context.Context, db *sqlx.DB, f AuditFilter, limit, offset int) ([]*models.AuditLog, error) {
	logs := make([]*models.AuditLog, 0)
	where, args := f.where()
	args = append(args, limit, offset)
	order := "timestamp DESC"
	if f.BySeq {
		order = "seq DESC NULLS LAST, timestamp DESC"
	}
	q := fmt.Sprintf(`SELECT * FROM audit_logs%s ORDER BY %s LIMIT $%d OFFSET $%d`, where, order, len(args)-1, len(args))
	err := db.SelectContext(ctx, &logs, q, args...)
	return logs, err
}

func CountAuditLogsFiltered(ctx context.Context, db *sqlx.DB, f AuditFilter) (int, error) {
	var n int
	where, args := f.where()
	err := db.GetContext(ctx, &n, `SELECT COUNT(*) FROM audit_logs`+where, args...)
	return n, err
}

// ListAuditLogs returns audit log entries. When actor is non-empty only
// that actor's log entries are returned (tenant isolation), including when
// sessionID is also set. Master key passes actor="".
// Initialises the slice to non-nil so JSON always encodes [] instead of null.
func ListAuditLogs(ctx context.Context, db *sqlx.DB, sessionID *uuid.UUID, actor string, limit, offset int) ([]*models.AuditLog, error) {
	return ListAuditLogsFiltered(ctx, db, AuditFilter{SessionID: sessionID, Actor: actor}, limit, offset)
}

// API Keys

func CreateAPIKey(ctx context.Context, db *sqlx.DB, k *models.APIKey) error {
	q := `
		INSERT INTO api_keys (id, name, key_hash, prefix, created_at, expires_at, active, allowed_secrets)
		VALUES (:id, :name, :key_hash, :prefix, :created_at, :expires_at, :active, :allowed_secrets)
	`
	_, err := db.NamedExecContext(ctx, q, k)
	return err
}

func GetAPIKeyByHash(ctx context.Context, db *sqlx.DB, keyHash string) (*models.APIKey, error) {
	var k models.APIKey
	err := db.GetContext(ctx, &k,
		`SELECT * FROM api_keys
		 WHERE key_hash = $1
		   AND active = TRUE
		   AND (expires_at IS NULL OR expires_at > NOW())`,
		keyHash)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func UpdateAPIKeyLastUsed(ctx context.Context, db *sqlx.DB, id uuid.UUID) error {
	_, err := db.ExecContext(ctx, `UPDATE api_keys SET last_used_at = NOW() WHERE id = $1`, id)
	return err
}

// GetAPIKeyAllowedSecrets returns the key's secret allowlist; a nil slice means
// the key is unrestricted.
func GetAPIKeyAllowedSecrets(ctx context.Context, db *sqlx.DB, id uuid.UUID) ([]string, error) {
	var allowed pq.StringArray
	if err := db.GetContext(ctx, &allowed, `SELECT allowed_secrets FROM api_keys WHERE id = $1`, id); err != nil {
		return nil, err
	}
	return allowed, nil
}

// SetAPIKeyAllowedSecrets replaces the key's secret allowlist (nil = unrestricted).
func SetAPIKeyAllowedSecrets(ctx context.Context, db *sqlx.DB, id uuid.UUID, allowed []string) error {
	var arg interface{}
	if allowed != nil {
		arg = pq.StringArray(allowed)
	}
	res, err := db.ExecContext(ctx, `UPDATE api_keys SET allowed_secrets = $2 WHERE id = $1`, id, arg)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func ListAPIKeys(ctx context.Context, db *sqlx.DB) ([]*models.APIKey, error) {
	keys := make([]*models.APIKey, 0)
	err := db.SelectContext(ctx, &keys, `SELECT * FROM api_keys ORDER BY created_at DESC`)
	return keys, err
}

// ResolveAPIKeyPrincipal maps an org-member principal to the API key UUID that
// auth middleware stores as the actor. Callers may pass either the key ID or
// the unique key name; both resolve to the same ID string.
func ResolveAPIKeyPrincipal(ctx context.Context, db *sqlx.DB, principal string) (string, error) {
	principal = strings.TrimSpace(principal)
	if principal == "" {
		return "", sql.ErrNoRows
	}
	if id, err := uuid.Parse(principal); err == nil {
		var exists bool
		if err := db.GetContext(ctx, &exists, `SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = $1)`, id); err != nil {
			return "", err
		}
		if !exists {
			return "", sql.ErrNoRows
		}
		return id.String(), nil
	}
	var id string
	err := db.GetContext(ctx, &id, `SELECT id::text FROM api_keys WHERE name = $1`, principal)
	if err != nil {
		return "", err
	}
	return id, nil
}

// APIKeyNames maps actor identifiers (API key UUIDs, or "master") to key names.
// Identifiers that are not UUIDs or belong to a deleted key are left out, so
// callers fall back to showing the raw identifier.
func APIKeyNames(ctx context.Context, db *sqlx.DB, actors []string) (map[string]string, error) {
	names := make(map[string]string)
	ids := make([]string, 0, len(actors))
	seen := make(map[string]bool)
	for _, a := range actors {
		if a == "master" {
			names[a] = "master"
			continue
		}
		if _, err := uuid.Parse(a); err != nil || seen[a] {
			continue
		}
		seen[a] = true
		ids = append(ids, a)
	}
	if len(ids) == 0 {
		return names, nil
	}
	rows := []struct {
		ID   string `db:"id"`
		Name string `db:"name"`
	}{}
	if err := db.SelectContext(ctx, &rows,
		`SELECT id::text AS id, name FROM api_keys WHERE id::text = ANY($1)`, pq.Array(ids)); err != nil {
		return names, err
	}
	for _, r := range rows {
		names[r.ID] = r.Name
	}
	return names, nil
}

func RevokeAPIKey(ctx context.Context, db *sqlx.DB, id uuid.UUID) error {
	// No active=TRUE filter: makes revocation idempotent (revoking an already-
	// revoked key returns success rather than 404, preventing oracle attacks).
	// We still return ErrNoRows if the key never existed at all.
	//
	// revoked_at is set only when transitioning from active=TRUE so that the
	// timestamp records when the key was first revoked (not re-revoked).
	res, err := db.ExecContext(ctx,
		`UPDATE api_keys
		    SET active = FALSE,
		        revoked_at = COALESCE(revoked_at, NOW())
		  WHERE id = $1`,
		id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ErrKeyStillActive is returned by PurgeAPIKey for a key that has not been
// revoked.
var ErrKeyStillActive = errors.New("api key is still active")

// PurgeAPIKey deletes a revoked key's row (freeing its name for reuse). Active
// keys are refused: revoking first keeps deletion from being a one-step way to
// lose a key that is still in use.
func PurgeAPIKey(ctx context.Context, db *sqlx.DB, id uuid.UUID) error {
	res, err := db.ExecContext(ctx, `DELETE FROM api_keys WHERE id = $1 AND active = FALSE`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var exists bool
	if err := db.GetContext(ctx, &exists, `SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = $1)`, id); err != nil {
		return err
	}
	if exists {
		return ErrKeyStillActive
	}
	return sql.ErrNoRows
}

// ListActiveSessions returns sessions that are still running (for cleanup jobs).
func ListActiveSessions(ctx context.Context, db *sqlx.DB) ([]*models.Session, error) {
	var sessions []*models.Session
	err := db.SelectContext(ctx, &sessions,
		`SELECT * FROM sessions WHERE status IN ($1, $2) AND stopped_at IS NULL`,
		models.SessionStatusCreated, models.SessionStatusRunning,
	)
	return sessions, err
}

// CountActiveSessionsByActor returns the number of active (not stopped) sessions
// with a sandbox for a given actor. Used to enforce per-actor session limits.
func CountActiveSessionsByActor(ctx context.Context, db *sqlx.DB, actor string) (int, error) {
	var n int
	err := db.GetContext(ctx, &n,
		`SELECT COUNT(*) FROM sessions WHERE created_by = $1 AND stopped_at IS NULL AND NOT steps_only`,
		actor,
	)
	return n, err
}

// CountStepsOnlySessionsByActor counts an actor's active steps-only sessions.
func CountStepsOnlySessionsByActor(ctx context.Context, db *sqlx.DB, actor string) (int, error) {
	var n int
	err := db.GetContext(ctx, &n,
		`SELECT COUNT(*) FROM sessions WHERE created_by = $1 AND stopped_at IS NULL AND steps_only`,
		actor,
	)
	return n, err
}

func CountSessions(ctx context.Context, db *sqlx.DB) (int, error) {
	var n int
	err := db.GetContext(ctx, &n, `SELECT COUNT(*) FROM sessions WHERE stopped_at IS NULL`)
	return n, err
}

// CountSessionsFiltered returns the number of active sessions matching the same
// filters as ListSessions (actor + optional label key/value).
func CountSessionsFiltered(ctx context.Context, db *sqlx.DB, actor, labelKey, labelValue string) (int, error) {
	var n int
	var err error
	switch {
	case actor != "" && labelKey != "":
		err = db.GetContext(ctx, &n,
			`SELECT COUNT(*) FROM sessions WHERE stopped_at IS NULL AND created_by = $1
			   AND labels @> jsonb_build_object($2::text, $3::text)`,
			actor, labelKey, labelValue)
	case actor != "":
		err = db.GetContext(ctx, &n,
			`SELECT COUNT(*) FROM sessions WHERE stopped_at IS NULL AND created_by = $1`, actor)
	case labelKey != "":
		err = db.GetContext(ctx, &n,
			`SELECT COUNT(*) FROM sessions WHERE stopped_at IS NULL
			   AND labels @> jsonb_build_object($1::text, $2::text)`,
			labelKey, labelValue)
	default:
		err = db.GetContext(ctx, &n, `SELECT COUNT(*) FROM sessions WHERE stopped_at IS NULL`)
	}
	return n, err
}

func CountRuns(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID) (int, error) {
	var n int
	err := db.GetContext(ctx, &n, `SELECT COUNT(*) FROM runs WHERE session_id = $1`, sessionID)
	return n, err
}

func CountRunsGlobal(ctx context.Context, db *sqlx.DB) (int, error) {
	var n int
	err := db.GetContext(ctx, &n, `SELECT COUNT(*) FROM runs`)
	return n, err
}

func CountFiles(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID) (int, error) {
	var n int
	err := db.GetContext(ctx, &n, `SELECT COUNT(*) FROM files WHERE session_id = $1`, sessionID)
	return n, err
}

// SumWorkspaceBytes returns the total size in bytes of all files tracked for
// the given session. Used by the upload handler to enforce MAX_WORKSPACE_MB.
func SumWorkspaceBytes(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID) (int64, error) {
	var total int64
	err := db.GetContext(ctx, &total,
		`SELECT COALESCE(SUM(size_bytes), 0) FROM files WHERE session_id = $1`, sessionID)
	return total, err
}

// CountAuditLogs mirrors the filter logic of ListAuditLogs for accurate totals.
func CountAuditLogs(ctx context.Context, db *sqlx.DB, sessionID *uuid.UUID, actor string) (int, error) {
	return CountAuditLogsFiltered(ctx, db, AuditFilter{SessionID: sessionID, Actor: actor})
}

func CountAPIKeys(ctx context.Context, db *sqlx.DB) (int, error) {
	var n int
	err := db.GetContext(ctx, &n, `SELECT COUNT(*) FROM api_keys`)
	return n, err
}

// ListAuditSince returns up to limit audit entries created after since, ordered by timestamp ASC.
func ListAuditSince(ctx context.Context, db *sqlx.DB, since time.Time, limit int) ([]models.AuditLog, error) {
	var entries []models.AuditLog
	err := db.SelectContext(ctx, &entries,
		`SELECT id, timestamp, actor, session_id, run_id, action, metadata
		   FROM audit_logs
		  WHERE timestamp > $1
		  ORDER BY timestamp ASC
		  LIMIT $2`,
		since, limit)
	return entries, err
}

// DeleteOldAuditLogs removes audit log entries whose timestamp is older than
// the given cutoff. Returns the number of rows deleted.
// Called by the background cleanup goroutine when AUDIT_LOG_RETENTION_DAYS > 0.
func DeleteOldAuditLogs(ctx context.Context, db *sqlx.DB, before time.Time) (int64, error) {
	result, err := db.ExecContext(ctx,
		`DELETE FROM audit_logs WHERE timestamp < $1`, before)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// FailStalePendingRuns marks as "failed" any runs that are still in the
// "pending" state and were created before the given cutoff timestamp.
//
// This is called at startup to clean up runs that were mid-flight when the
// previous server instance was killed (e.g., a crash or SIGKILL during an
// in-memory queue drain). Without this cleanup, such runs sit in "pending"
// forever and are never surfaced to callers as failures.
//
// For the Redis Streams backend, the reaper goroutine handles re-delivery;
// this function is a last-resort safety net for both queue backends.
func FailStalePendingRuns(ctx context.Context, db *sqlx.DB, before time.Time) (int64, error) {
	result, err := db.ExecContext(ctx, `
		UPDATE runs
		SET    status     = 'failed',
		       updated_at = NOW()
		WHERE  status     = 'pending'
		AND    created_at < $1
	`, before)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// Organizations

func CreateOrg(ctx context.Context, db *sqlx.DB, o *models.Organization) error {
	_, err := db.NamedExecContext(ctx, `
		INSERT INTO organizations (id, name, slug, created_at, updated_at)
		VALUES (:id, :name, :slug, :created_at, :updated_at)
	`, o)
	return err
}

func GetOrg(ctx context.Context, db *sqlx.DB, id uuid.UUID) (*models.Organization, error) {
	var o models.Organization
	err := db.GetContext(ctx, &o, `SELECT * FROM organizations WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func GetOrgBySlug(ctx context.Context, db *sqlx.DB, slug string) (*models.Organization, error) {
	var o models.Organization
	err := db.GetContext(ctx, &o, `SELECT * FROM organizations WHERE slug = $1`, slug)
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func ListOrgs(ctx context.Context, db *sqlx.DB, limit, offset int) ([]*models.Organization, error) {
	orgs := make([]*models.Organization, 0)
	err := db.SelectContext(ctx, &orgs,
		`SELECT * FROM organizations ORDER BY created_at DESC LIMIT $1 OFFSET $2`,
		limit, offset,
	)
	return orgs, err
}

func CountOrgs(ctx context.Context, db *sqlx.DB) (int, error) {
	var n int
	err := db.GetContext(ctx, &n, `SELECT COUNT(*) FROM organizations`)
	return n, err
}

func DeleteOrg(ctx context.Context, db *sqlx.DB, id uuid.UUID) error {
	res, err := db.ExecContext(ctx, `DELETE FROM organizations WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// Org members

func AddOrgMember(ctx context.Context, db *sqlx.DB, m *models.OrgMember) error {
	_, err := db.NamedExecContext(ctx, `
		INSERT INTO org_members (org_id, principal, role, created_at)
		VALUES (:org_id, :principal, :role, :created_at)
		ON CONFLICT (org_id, principal) DO UPDATE SET role = EXCLUDED.role
	`, m)
	return err
}

func GetOrgMember(ctx context.Context, db *sqlx.DB, orgID uuid.UUID, principal string) (*models.OrgMember, error) {
	var m models.OrgMember
	err := db.GetContext(ctx, &m,
		`SELECT * FROM org_members WHERE org_id = $1 AND principal = $2`,
		orgID, principal,
	)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// GetOrgMemberRole returns the role for the given actor in the given org,
// or sql.ErrNoRows if they are not a member.
func GetOrgMemberRole(ctx context.Context, db *sqlx.DB, orgID uuid.UUID, principal string) (string, error) {
	var role string
	err := db.GetContext(ctx, &role,
		`SELECT role FROM org_members WHERE org_id = $1 AND principal = $2`,
		orgID, principal,
	)
	return role, err
}

func ListOrgMembers(ctx context.Context, db *sqlx.DB, orgID uuid.UUID) ([]*models.OrgMember, error) {
	members := make([]*models.OrgMember, 0)
	err := db.SelectContext(ctx, &members,
		`SELECT * FROM org_members WHERE org_id = $1 ORDER BY created_at ASC`,
		orgID,
	)
	return members, err
}

func RemoveOrgMember(ctx context.Context, db *sqlx.DB, orgID uuid.UUID, principal string) error {
	res, err := db.ExecContext(ctx,
		`DELETE FROM org_members WHERE org_id = $1 AND principal = $2`,
		orgID, principal,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetActorOrgs returns all org memberships for the given actor.
func GetActorOrgs(ctx context.Context, db *sqlx.DB, principal string) ([]*models.OrgMember, error) {
	members := make([]*models.OrgMember, 0)
	err := db.SelectContext(ctx, &members,
		`SELECT * FROM org_members WHERE principal = $1`,
		principal,
	)
	return members, err
}

// OrgWithRole is an organization plus the caller's membership role.
type OrgWithRole struct {
	models.Organization
	Role string `db:"role" json:"role"`
}

// ListOrgsForActor returns organizations the principal belongs to, with role.
func ListOrgsForActor(ctx context.Context, db *sqlx.DB, principal string) ([]OrgWithRole, error) {
	out := make([]OrgWithRole, 0)
	err := db.SelectContext(ctx, &out, `
		SELECT o.id, o.name, o.slug, o.created_at, o.updated_at, m.role
		FROM organizations o
		INNER JOIN org_members m ON m.org_id = o.id
		WHERE m.principal = $1
		ORDER BY o.name ASC
	`, principal)
	return out, err
}

// ListOrgSessions returns active sessions belonging to the given org.
func ListOrgSessions(ctx context.Context, db *sqlx.DB, orgID uuid.UUID, limit, offset int) ([]*models.Session, error) {
	sessions := make([]*models.Session, 0)
	err := db.SelectContext(ctx, &sessions,
		`SELECT * FROM sessions WHERE stopped_at IS NULL AND org_id = $1
		 ORDER BY created_at DESC LIMIT $2 OFFSET $3`,
		orgID, limit, offset,
	)
	return sessions, err
}

func CountOrgSessions(ctx context.Context, db *sqlx.DB, orgID uuid.UUID) (int, error) {
	var n int
	err := db.GetContext(ctx, &n,
		`SELECT COUNT(*) FROM sessions WHERE stopped_at IS NULL AND org_id = $1`, orgID)
	return n, err
}

// ListSessionsForActor returns all active sessions visible to the actor:
// own sessions UNION sessions in any org the actor belongs to.
// When actor is empty (master), all sessions are returned.
func ListSessionsForActor(ctx context.Context, db *sqlx.DB, actor, labelKey, labelValue string, limit, offset int) ([]*models.Session, error) {
	sessions := make([]*models.Session, 0)
	if actor == "" {
		// master: existing ListSessions logic handles this
		return ListSessions(ctx, db, "", labelKey, labelValue, limit, offset)
	}
	if labelKey != "" {
		err := db.SelectContext(ctx, &sessions, `
			SELECT DISTINCT s.*
			FROM sessions s
			LEFT JOIN org_members om ON om.org_id = s.org_id AND om.principal = $1
			WHERE s.stopped_at IS NULL
			  AND (s.created_by = $1 OR om.principal IS NOT NULL)
			  AND s.labels @> jsonb_build_object($2::text, $3::text)
			ORDER BY s.created_at DESC
			LIMIT $4 OFFSET $5
		`, actor, labelKey, labelValue, limit, offset)
		return sessions, err
	}
	err := db.SelectContext(ctx, &sessions, `
		SELECT DISTINCT s.*
		FROM sessions s
		LEFT JOIN org_members om ON om.org_id = s.org_id AND om.principal = $1
		WHERE s.stopped_at IS NULL
		  AND (s.created_by = $1 OR om.principal IS NOT NULL)
		ORDER BY s.created_at DESC
		LIMIT $2 OFFSET $3
	`, actor, limit, offset)
	return sessions, err
}

// CountSessionsForActor mirrors ListSessionsForActor for pagination totals.
func CountSessionsForActor(ctx context.Context, db *sqlx.DB, actor, labelKey, labelValue string) (int, error) {
	var n int
	if actor == "" {
		return CountSessionsFiltered(ctx, db, "", labelKey, labelValue)
	}
	if labelKey != "" {
		err := db.GetContext(ctx, &n, `
			SELECT COUNT(DISTINCT s.id)
			FROM sessions s
			LEFT JOIN org_members om ON om.org_id = s.org_id AND om.principal = $1
			WHERE s.stopped_at IS NULL
			  AND (s.created_by = $1 OR om.principal IS NOT NULL)
			  AND s.labels @> jsonb_build_object($2::text, $3::text)
		`, actor, labelKey, labelValue)
		return n, err
	}
	err := db.GetContext(ctx, &n, `
		SELECT COUNT(DISTINCT s.id)
		FROM sessions s
		LEFT JOIN org_members om ON om.org_id = s.org_id AND om.principal = $1
		WHERE s.stopped_at IS NULL
		  AND (s.created_by = $1 OR om.principal IS NOT NULL)
	`, actor)
	return n, err
}

// ─── Snapshots ────────────────────────────────────────────────────────────────

func CreateSnapshot(ctx context.Context, db *sqlx.DB, s *models.Snapshot) error {
	_, err := db.NamedExecContext(ctx, `
		INSERT INTO session_snapshots (id, session_id, name, created_by, size_bytes, archive_path, created_at)
		VALUES (:id, :session_id, :name, :created_by, :size_bytes, :archive_path, :created_at)
	`, s)
	return err
}

func GetSnapshot(ctx context.Context, db *sqlx.DB, id uuid.UUID) (*models.Snapshot, error) {
	var s models.Snapshot
	err := db.GetContext(ctx, &s, `SELECT * FROM session_snapshots WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func ListSnapshots(ctx context.Context, db *sqlx.DB, sessionID uuid.UUID) ([]*models.Snapshot, error) {
	snaps := make([]*models.Snapshot, 0)
	err := db.SelectContext(ctx, &snaps,
		`SELECT * FROM session_snapshots WHERE session_id = $1 ORDER BY created_at DESC`,
		sessionID,
	)
	return snaps, err
}

func DeleteSnapshot(ctx context.Context, db *sqlx.DB, id uuid.UUID) (string, error) {
	var archivePath string
	err := db.GetContext(ctx, &archivePath,
		`DELETE FROM session_snapshots WHERE id = $1 RETURNING archive_path`, id)
	if err == sql.ErrNoRows {
		return "", sql.ErrNoRows
	}
	return archivePath, err
}

// ─── Shared artifacts ─────────────────────────────────────────────────────────

func CreateArtifact(ctx context.Context, db *sqlx.DB, a *models.SharedArtifact) error {
	_, err := db.NamedExecContext(ctx, `
		INSERT INTO shared_artifacts (id, name, artifact_path, size_bytes, content_type, created_by, session_id, created_at)
		VALUES (:id, :name, :artifact_path, :size_bytes, :content_type, :created_by, :session_id, :created_at)
	`, a)
	return err
}

func GetArtifact(ctx context.Context, db *sqlx.DB, id uuid.UUID) (*models.SharedArtifact, error) {
	var a models.SharedArtifact
	err := db.GetContext(ctx, &a, `SELECT * FROM shared_artifacts WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func ListArtifacts(ctx context.Context, db *sqlx.DB, actor string, limit, offset int) ([]*models.SharedArtifact, error) {
	artifacts := make([]*models.SharedArtifact, 0)
	if actor != "" {
		err := db.SelectContext(ctx, &artifacts,
			`SELECT * FROM shared_artifacts WHERE created_by = $1 ORDER BY created_at DESC LIMIT $2 OFFSET $3`,
			actor, limit, offset,
		)
		return artifacts, err
	}
	err := db.SelectContext(ctx, &artifacts,
		`SELECT * FROM shared_artifacts ORDER BY created_at DESC LIMIT $1 OFFSET $2`,
		limit, offset,
	)
	return artifacts, err
}

func CountArtifacts(ctx context.Context, db *sqlx.DB, actor string) (int, error) {
	var n int
	var err error
	if actor != "" {
		err = db.GetContext(ctx, &n, `SELECT COUNT(*) FROM shared_artifacts WHERE created_by = $1`, actor)
	} else {
		err = db.GetContext(ctx, &n, `SELECT COUNT(*) FROM shared_artifacts`)
	}
	return n, err
}

// TotalArtifactBytes returns the sum of size_bytes for all artifacts owned by actor.
// Pass an empty actor to sum across all actors (master use).
func TotalArtifactBytes(ctx context.Context, db *sqlx.DB, actor string) (int64, error) {
	var total int64
	var err error
	if actor != "" {
		err = db.GetContext(ctx, &total,
			`SELECT COALESCE(SUM(size_bytes), 0) FROM shared_artifacts WHERE created_by = $1`, actor)
	} else {
		err = db.GetContext(ctx, &total,
			`SELECT COALESCE(SUM(size_bytes), 0) FROM shared_artifacts`)
	}
	return total, err
}

func DeleteArtifact(ctx context.Context, db *sqlx.DB, id uuid.UUID) (string, error) {
	var artifactPath string
	err := db.GetContext(ctx, &artifactPath,
		`DELETE FROM shared_artifacts WHERE id = $1 RETURNING artifact_path`, id)
	if err == sql.ErrNoRows {
		return "", sql.ErrNoRows
	}
	return artifactPath, err
}

// FirstPrefixedAuditTime returns the timestamp of the earliest audit entry whose
// signature starts with prefix, or nil when there is none.
func FirstPrefixedAuditTime(ctx context.Context, db *sqlx.DB, prefix string) (*time.Time, error) {
	var ts time.Time
	err := db.GetContext(ctx, &ts,
		`SELECT timestamp FROM audit_logs WHERE left(sig, $2::int) = $1 ORDER BY timestamp ASC LIMIT 1`,
		prefix, len(prefix))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ts, nil
}
