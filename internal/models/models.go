package models

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// Status constants

const (
	SessionStatusCreated = "created"
	SessionStatusRunning = "running"
	SessionStatusPaused  = "paused"
	SessionStatusStopped = "stopped"
	SessionStatusError   = "error"

	RunStatusPending   = "pending"
	RunStatusRunning   = "running"
	RunStatusCompleted = "completed"
	RunStatusFailed    = "failed"
	RunStatusTimeout   = "timeout"
)

// Audit action constants

const (
	ActionSessionCreated  = "session.created"
	ActionSessionDeleted  = "session.deleted"
	ActionFileUploaded    = "file.uploaded"
	ActionFileDownloaded  = "file.downloaded"
	ActionCommandStarted  = "command.started"
	ActionCommandFinished = "command.finished"
	ActionCommandFailed   = "command.failed"
	ActionCommandDenied   = "command.denied"
	ActionAPIKeyCreated   = "apikey.created"
	ActionAPIKeyRevoked   = "apikey.revoked"
	ActionAPIKeyDeleted   = "apikey.deleted"
	ActionAPIKeySecrets   = "apikey.secrets_updated"
	ActionSecretDenied    = "secret.denied"
	ActionFileDeleted     = "file.deleted"
	ActionFileDenied      = "file.denied"   // policy denied read/write/delete
	ActionFileRejected    = "file.rejected" // invalid/traversal path rejected before policy
	ActionSessionExpired  = "session.expired" // emitted by background cleanup goroutine

	// Org actions
	ActionOrgCreated       = "org.created"
	ActionOrgDeleted       = "org.deleted"
	ActionOrgMemberAdded   = "org.member.added"
	ActionOrgMemberRemoved = "org.member.removed"

	// Snapshot actions
	ActionSnapshotCreated = "snapshot.created"
	ActionSnapshotDeleted = "snapshot.deleted"

	// Artifact actions
	ActionArtifactCreated = "artifact.created"
	ActionArtifactDeleted = "artifact.deleted"

	// Session replay actions
	ActionCheckpointCreated  = "checkpoint.created"
	ActionCheckpointRestored = "checkpoint.restored"
	ActionCheckpointForked   = "checkpoint.forked"
	ActionCheckpointDeleted  = "checkpoint.deleted"

	// Session template actions
	ActionTemplateCreated     = "template.created"
	ActionTemplateUpdated     = "template.updated"
	ActionTemplateDeleted     = "template.deleted"
	ActionSessionFromTemplate = "session.created_from_template"

	// Business step actions (step policy decisions)
	ActionStepAllowed          = "step.allowed"
	ActionStepDenied           = "step.denied"
	ActionStepApprovalRequired = "step.approval_required"
	ActionStepApproved         = "step.approved"
	ActionStepApprovalDenied   = "step.approval_denied"
	ActionStepUsed             = "step.used"
	ActionStepRequired         = "step.required"
	ActionSessionPaused        = "session.paused"
	ActionSessionResumed       = "session.resumed"
	ActionSessionAborted       = "session.aborted"
	ActionFetchCompleted       = "fetch.completed"
	ActionFetchDenied          = "fetch.denied"
	ActionBrokerCompleted      = "broker.completed"
	ActionBrokerDenied         = "broker.denied"

	// Multi-agent collaboration actions
	ActionAgentJoined          = "agent.joined"
	ActionCollaborationEnabled = "collaboration.enabled"

	// Evidence packs.
	ActionEvidenceExported = "evidence.exported"
)

// JSONB is a map that implements sql Scanner/Valuer for Postgres JSONB.
type JSONB map[string]interface{}

func (j JSONB) Value() (driver.Value, error) {
	if j == nil {
		return "{}", nil
	}
	b, err := json.Marshal(j)
	return string(b), err
}

func (j *JSONB) Scan(src interface{}) error {
	switch v := src.(type) {
	case []byte:
		return json.Unmarshal(v, j)
	case string:
		return json.Unmarshal([]byte(v), j)
	case nil:
		*j = JSONB{}
		return nil
	}
	return fmt.Errorf("unsupported JSONB source type %T", src)
}

// StringArray handles Postgres text[] arrays.
// Delegates to pq.StringArray which serialises to/from the native Postgres
// array literal format {"a","b"} — NOT JSON ["a","b"]. The previous
// json.Marshal implementation produced JSON which caused
// "pq: malformed array literal" errors at INSERT time.
type StringArray []string

// Value serialises the slice, mapping a nil slice to an empty array rather than
// NULL.
//
// pq returns NULL for a nil slice, but every column this type is bound to
// (sessions.allowed_hosts, runs.args) is NOT NULL DEFAULT '{}'. A nil slice is
// the normal state — a run without arguments, a template without an allowed-host
// list — so passing NULL turned those ordinary requests into constraint
// violations.
func (a StringArray) Value() (driver.Value, error) {
	if a == nil {
		return pq.StringArray{}.Value()
	}
	return pq.StringArray(a).Value()
}

func (a *StringArray) Scan(src interface{}) error {
	tmp := pq.StringArray(*a)
	if err := tmp.Scan(src); err != nil {
		return err
	}
	*a = StringArray(tmp)
	return nil
}

type APIKey struct {
	ID         uuid.UUID  `db:"id"           json:"id"`
	Name       string     `db:"name"         json:"name"`
	KeyHash    string     `db:"key_hash"     json:"-"`
	Prefix     string     `db:"prefix"       json:"prefix"`
	CreatedAt  time.Time  `db:"created_at"   json:"created_at"`
	LastUsedAt *time.Time `db:"last_used_at" json:"last_used_at,omitempty"`
	ExpiresAt  *time.Time `db:"expires_at"   json:"expires_at,omitempty"`
	RevokedAt  *time.Time `db:"revoked_at"   json:"revoked_at,omitempty"`
	Active     bool       `db:"active"       json:"active"`
	OrgID      *uuid.UUID `db:"org_id"     json:"org_id,omitempty"`
	// AllowedSecrets restricts which secret names the key may inject into runs.
	// nil means unrestricted; an empty list means no secrets.
	AllowedSecrets pq.StringArray `db:"allowed_secrets" json:"allowed_secrets"`
}

type Session struct {
	ID             uuid.UUID `db:"id"               json:"id"`
	Name           *string   `db:"name"             json:"name,omitempty"`
	Image          string    `db:"image"            json:"image"`
	Status         string    `db:"status"           json:"status"`
	ContainerID    *string   `db:"container_id"     json:"container_id,omitempty"`
	NetworkEnabled bool      `db:"network_enabled"  json:"network_enabled"`
	CPULimit       float64   `db:"cpu_limit"        json:"cpu_limit"`
	MemoryLimitMB  int       `db:"memory_limit_mb"  json:"memory_limit_mb"`
	TimeoutSeconds int       `db:"timeout_seconds"  json:"timeout_seconds"`
	WorkspacePath  string    `db:"workspace_path"   json:"-"` // internal host path — never expose to callers
	Labels         JSONB     `db:"labels"           json:"labels"`
	// AllowedHosts is an optional list of hostnames or CIDRs the container may
	// reach when NetworkEnabled is true. An empty list means unrestricted bridge
	// access. Entries are resolved to /etc/hosts at container creation time.
	// For full egress enforcement, operators should pair this with host iptables.
	AllowedHosts StringArray `db:"allowed_hosts"    json:"allowed_hosts,omitempty"`
	CreatedBy    string      `db:"created_by"       json:"created_by"`
	// CreatedByName is the API key name for CreatedBy, filled in on read.
	CreatedByName string     `db:"-"                json:"created_by_name,omitempty"`
	CreatedAt     time.Time  `db:"created_at"       json:"created_at"`
	UpdatedAt     time.Time  `db:"updated_at"       json:"updated_at"`
	StoppedAt     *time.Time `db:"stopped_at"       json:"stopped_at,omitempty"`
	PausedAt      *time.Time `db:"paused_at"        json:"paused_at,omitempty"`
	PauseReason   string     `db:"pause_reason"     json:"pause_reason,omitempty"`
	OrgID         *uuid.UUID `db:"org_id"           json:"org_id,omitempty"`
	// StepsOnly sessions have no container: they only record business steps
	// (step policy) and files, and idle cleanup does not stop them (migration 027).
	StepsOnly bool `db:"steps_only" json:"steps_only,omitempty"`
	// StepEnforce is whether effects in this session need a step, decided at
	// creation. It stays in force when STEP_ENFORCE is turned off later, and
	// evidence uses this, not the setting at export time.
	StepEnforce bool `db:"step_enforce" json:"step_enforce"`

	// Session Replay (migration 011). Checkpoints are only recorded when
	// ReplayEnabled is true.
	ReplayEnabled          bool       `db:"replay_enabled"             json:"replay_enabled"`
	ForkedFromCheckpointID *uuid.UUID `db:"forked_from_checkpoint_id"  json:"forked_from_checkpoint_id,omitempty"`

	// Cost Intelligence (migration 012). Running totals maintained by the
	// tracker; the authoritative per-period records live in cost_metrics.
	TotalCost      *float64   `db:"total_cost"       json:"total_cost,omitempty"`
	LastCostUpdate *time.Time `db:"last_cost_update" json:"last_cost_update,omitempty"`

	// Session Templates (migration 013). Set when the session was created from
	// a marketplace template.
	TemplateID *uuid.UUID `db:"template_id" json:"template_id,omitempty"`

	// Multi-Agent Collaboration (migration 014).
	MaxAgents          *int  `db:"max_agents"          json:"max_agents,omitempty"`
	AllowCollaboration *bool `db:"allow_collaboration" json:"allow_collaboration,omitempty"`
}

type Run struct {
	ID               uuid.UUID   `db:"id"              json:"id"`
	SessionID        uuid.UUID   `db:"session_id"      json:"session_id"`
	Command          string      `db:"command"         json:"command"`
	Args             StringArray `db:"args"            json:"args"`
	Env              JSONB       `db:"env"             json:"-"` // may contain secrets — never expose to callers
	WorkingDir       string      `db:"working_dir"     json:"working_dir"`
	Status           string      `db:"status"          json:"status"`
	ExitCode         *int        `db:"exit_code"       json:"exit_code,omitempty"`
	Stdout           *string     `db:"stdout"          json:"stdout,omitempty"`
	Stderr           *string     `db:"stderr"          json:"stderr,omitempty"`
	DurationMS       *int64      `db:"duration_ms"     json:"duration_ms,omitempty"`
	TimeoutSeconds   int         `db:"timeout_seconds" json:"timeout_seconds"`
	CreatedAt        time.Time   `db:"created_at"      json:"created_at"`
	UpdatedAt        time.Time   `db:"updated_at"      json:"updated_at"`
	StartedAt        *time.Time  `db:"started_at"       json:"started_at,omitempty"`
	FinishedAt       *time.Time  `db:"finished_at"      json:"finished_at,omitempty"`
	InputSHA256      *string     `db:"input_sha256"        json:"input_sha256,omitempty"`
	FilesSHA256Start *string     `db:"files_sha256_start"  json:"files_sha256_start,omitempty"`
	FilesSHA256End   *string     `db:"files_sha256_end"    json:"files_sha256_end,omitempty"`
	// CallbackURL is stored but never returned in API responses (may contain secrets).
	CallbackURL *string `db:"callback_url"     json:"-"`
	// Session Replay (migration 011). Linked when a checkpoint was recorded for
	// this run, or when the run was started after restoring a checkpoint.
	CheckpointID             *uuid.UUID `db:"checkpoint_id"               json:"checkpoint_id,omitempty"`
	RestoredFromCheckpointID *uuid.UUID `db:"restored_from_checkpoint_id" json:"restored_from_checkpoint_id,omitempty"`
	// OutputTruncated is not persisted; set in-memory when docker capped output.
	OutputTruncated bool `db:"-"                json:"output_truncated,omitempty"`
}

type File struct {
	ID          uuid.UUID `db:"id"           json:"id"`
	SessionID   uuid.UUID `db:"session_id"   json:"session_id"`
	Path        string    `db:"path"         json:"path"`
	SizeBytes   int64     `db:"size_bytes"   json:"size_bytes"`
	ContentType string    `db:"content_type" json:"content_type"`
	// Symlink is computed on read from the workspace, never stored. A symlink
	// is listed so it is not invisible, but it is not a regular file.
	Symlink   bool      `db:"-"            json:"symlink,omitempty"`
	CreatedAt time.Time `db:"created_at"   json:"created_at"`
	UpdatedAt time.Time `db:"updated_at"   json:"updated_at"`
}

type AuditLog struct {
	ID        uuid.UUID `db:"id"         json:"id"`
	Timestamp time.Time `db:"timestamp"  json:"timestamp"`
	Actor     string    `db:"actor"      json:"actor"`
	// ActorName is the API key name for Actor, filled in on read. It is not
	// stored or signed; Actor stays the immutable identifier.
	ActorName string     `db:"-"          json:"actor_name,omitempty"`
	SessionID *uuid.UUID `db:"session_id" json:"session_id,omitempty"`
	RunID     *uuid.UUID `db:"run_id"     json:"run_id,omitempty"`
	Action    string     `db:"action"     json:"action"`
	Metadata  JSONB      `db:"metadata"   json:"metadata"`
	// Sig is an HMAC-SHA256 hex digest over the immutable fields of this entry.
	// It is empty when AUDIT_HMAC_KEY is not configured. Non-empty values can be
	// verified with VerifyAuditSig to detect tampering after the fact.
	Sig string `db:"sig" json:"sig,omitempty"`
	// Seq numbers chained entries (1, 2, 3, ...) and PrevSig is the signature
	// of entry Seq-1; both are covered by Sig. Entries written before chaining
	// (v0.4.4 and earlier, or with signing off) have no Seq.
	Seq     *int64 `db:"seq"      json:"seq,omitempty"`
	PrevSig string `db:"prev_sig" json:"-"`
	// SigValid is computed on read, never stored: true when Sig matches the
	// entry, false when it does not or the entry is unsigned. It is only
	// present when AUDIT_HMAC_KEY is configured.
	SigValid *bool `db:"-" json:"sig_valid,omitempty"`
	// SigStatus is computed on read like SigValid, but tells the kinds of
	// "not valid" apart: AuditSigUnsigned and AuditSigUnverifiable are expected
	// for entries written before verifiable signing started, AuditSigInvalid is
	// not (altered, or its signature removed).
	SigStatus string `db:"-" json:"sig_status,omitempty"`
	// SigReason says why an entry is AuditSigInvalid (changed, signature
	// removed, previous entry missing or altered).
	SigReason string `db:"-" json:"sig_reason,omitempty"`
	// SigKind separates an entry that was itself altered (AuditKindAltered)
	// from one whose own content is intact but whose predecessor was altered or
	// deleted (AuditKindChain). Only set when SigStatus is AuditSigInvalid.
	SigKind string `db:"-" json:"sig_kind,omitempty"`
	// SigDetail is a full-sentence explanation of SigReason.
	SigDetail string `db:"-" json:"sig_detail,omitempty"`
	// OutOfOrder is true when the entry is dated earlier than the entry before
	// it in the chain, which cannot happen to an untouched log.
	OutOfOrder bool `db:"-" json:"out_of_order,omitempty"`
}

// Kinds of invalid entry reported in AuditLog.SigKind.
const (
	AuditKindAltered = "altered"
	AuditKindChain   = "chain"
)

// Audit signature states reported in AuditLog.SigStatus.
const (
	AuditSigValid        = "valid"
	AuditSigInvalid      = "invalid"
	AuditSigUnsigned     = "unsigned"
	AuditSigUnverifiable = "unverifiable"
)

// Org RBAC roles
const (
	OrgRoleViewer   = "viewer"   // read-only: list/get sessions, runs, files, audit
	OrgRoleExecutor = "executor" // viewer + create sessions, run commands, upload/delete files
	OrgRoleAdmin    = "admin"    // executor + delete sessions, manage org members
	// OrgRoleAuditor is a dedicated read-only compliance role outside the
	// mutating hierarchy. It satisfies viewer-level reads (audit logs,
	// evidence, sessions, approvals) but never executor/admin mutations.
	OrgRoleAuditor = "auditor"
)

// roleRank maps each linear role to a numeric precedence for ≥ comparisons.
// Auditor is intentionally absent: it is a sideline role (see RoleAtLeast).
var roleRank = map[string]int{
	OrgRoleViewer:   1,
	OrgRoleExecutor: 2,
	OrgRoleAdmin:    3,
}

// ValidOrgRole reports whether role is an assignable org membership role.
func ValidOrgRole(role string) bool {
	switch role {
	case OrgRoleViewer, OrgRoleExecutor, OrgRoleAdmin, OrgRoleAuditor:
		return true
	default:
		return false
	}
}

// RoleAtLeast returns true when have is at least as permissive as need.
// Auditor is a read-only sideline: it satisfies viewer and auditor gates, and
// only admin (plus auditor itself) satisfies an auditor gate. Unknown role
// names map to 0; an unknown "have" never satisfies a ranked "need".
func RoleAtLeast(have, need string) bool {
	if have == OrgRoleAuditor {
		return need == OrgRoleAuditor || need == OrgRoleViewer
	}
	if need == OrgRoleAuditor {
		return have == OrgRoleAdmin || have == OrgRoleAuditor
	}
	return roleRank[have] >= roleRank[need]
}

type Organization struct {
	ID        uuid.UUID `db:"id"         json:"id"`
	Name      string    `db:"name"       json:"name"`
	Slug      string    `db:"slug"       json:"slug"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
	UpdatedAt time.Time `db:"updated_at" json:"updated_at"`
}

type OrgMember struct {
	OrgID     uuid.UUID `db:"org_id"    json:"org_id"`
	Principal string    `db:"principal" json:"principal"`
	Role      string    `db:"role"      json:"role"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

type Snapshot struct {
	ID        uuid.UUID `db:"id"           json:"id"`
	SessionID uuid.UUID `db:"session_id"   json:"session_id"`
	Name      string    `db:"name"         json:"name"`
	CreatedBy string    `db:"created_by"   json:"created_by"`
	// CreatedByName is the API key name for CreatedBy, filled in on read.
	CreatedByName string    `db:"-"            json:"created_by_name,omitempty"`
	SizeBytes     int64     `db:"size_bytes"   json:"size_bytes"`
	ArchivePath   string    `db:"archive_path" json:"-"` // host path — never expose
	CreatedAt     time.Time `db:"created_at"   json:"created_at"`
}

type SharedArtifact struct {
	ID           uuid.UUID `db:"id"            json:"id"`
	Name         string    `db:"name"          json:"name"`
	ArtifactPath string    `db:"artifact_path" json:"-"` // host path — never expose
	SizeBytes    int64     `db:"size_bytes"    json:"size_bytes"`
	ContentType  string    `db:"content_type"  json:"content_type"`
	CreatedBy    string    `db:"created_by"    json:"created_by"`
	// CreatedByName is the API key name for CreatedBy, filled in on read.
	CreatedByName string     `db:"-"             json:"created_by_name,omitempty"`
	SessionID     *uuid.UUID `db:"session_id"    json:"session_id,omitempty"`
	CreatedAt     time.Time  `db:"created_at"    json:"created_at"`
}

// SSOUser maps an external identity (OIDC sub / SAML NameID) to a VaultRun API key.
type SSOUser struct {
	ID          uuid.UUID  `db:"id"            json:"id"`
	Email       string     `db:"email"         json:"email"`
	Name        string     `db:"name"          json:"name"`
	Provider    string     `db:"provider"      json:"provider"`
	ExternalID  string     `db:"external_id"   json:"-"` // OIDC sub or SAML NameID
	APIKeyID    *uuid.UUID `db:"api_key_id"    json:"-"`
	CreatedAt   time.Time  `db:"created_at"    json:"created_at"`
	LastLoginAt time.Time  `db:"last_login_at" json:"last_login_at"`
}
