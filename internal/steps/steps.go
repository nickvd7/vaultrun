// Package steps records the business steps an agent declares in a session and
// asks the step policy (policy.StepHook) whether each one may happen now.
//
// A case is one unit of work inside a session (a claim, an invoice). Its
// history is the list of activities that were allowed earlier, oldest first;
// denied steps, and steps waiting for a person's approval, are stored as
// evidence but never become history. Declarations
// for the same case are serialized, so the policy always sees a consistent
// history.
package steps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/internal/policy"
)

const (
	MaxActivityLen = 200
	MaxCaseIDLen   = 200
	MaxArgsBytes   = 16 * 1024
	MaxHistory     = 1000
)

// ErrInvalid wraps validation failures (safe to show to the caller).
var ErrInvalid = errors.New("invalid step")

// ErrRequired means STEP_ENFORCE is on and the caller sent no step_id.
var ErrRequired = errors.New("step_id is required")

// ErrNotUsable means the step cannot be consumed (missing, denied, already used, mismatch).
var ErrNotUsable = errors.New("step cannot be used")

// Record is one stored declaration and its decision.
type Record struct {
	ID        uuid.UUID       `db:"id" json:"id"`
	SessionID uuid.UUID       `db:"session_id" json:"session_id"`
	CaseID    string          `db:"case_id" json:"case_id"`
	Seq       int             `db:"seq" json:"seq"`
	Activity  string          `db:"activity" json:"activity"`
	Args      json.RawMessage `db:"args" json:"args"`
	Allowed   bool            `db:"allowed" json:"allowed"`
	// ApprovalRequired: not allowed yet, waiting for a person (never with Allowed).
	ApprovalRequired bool            `db:"approval_required" json:"approval_required,omitempty"`
	Reason           string          `db:"reason" json:"reason,omitempty"`
	ReasonCode       string          `db:"-" json:"reason_code,omitempty"`
	Details          json.RawMessage `db:"details" json:"details,omitempty"`
	Actor            string          `db:"actor" json:"actor,omitempty"`
	CreatedAt        time.Time       `db:"created_at" json:"created_at"`
	UsedAt           *time.Time      `db:"used_at" json:"used_at,omitempty"`
	UsedEffect       string          `db:"used_effect" json:"used_effect,omitempty"`
	UsedBy           string          `db:"used_by" json:"used_by,omitempty"`
}

// Declaration is what a caller asks for.
type Declaration struct {
	SessionID uuid.UUID
	CaseID    string // empty means the session itself is the case
	Activity  string
	Args      map[string]any
	Actor     string
}

// Result is the decision plus the stored record and the case history after it.
type Result struct {
	Record  *Record
	History []string // allowed activities in this case, including this one if allowed
}

// Repo stores declarations. Declare must serialize calls per (session, case),
// pass the current allowed history to decide, and store the record it returns
// with the next sequence number.
type Repo interface {
	Declare(ctx context.Context, sessionID uuid.UUID, caseID string,
		decide func(history []string) (*Record, error)) (*Record, []string, error)
	List(ctx context.Context, sessionID uuid.UUID, caseID string, limit int) ([]Record, error)
	Get(ctx context.Context, sessionID, stepID uuid.UUID) (*Record, error)
	Consume(ctx context.Context, sessionID, stepID uuid.UUID, effect, actor string) (*Record, error)
}

// Service ties a Repo to a StepHook.
type Service struct {
	repo Repo
	hook policy.StepHook
}

// NewService returns a Service. A nil hook allows every step.
func NewService(repo Repo, hook policy.StepHook) *Service {
	if hook == nil {
		hook = policy.AllowAllSteps{}
	}
	return &Service{repo: repo, hook: hook}
}

// Normalize validates a declaration and fills defaults.
func Normalize(d *Declaration) error {
	d.Activity = strings.TrimSpace(d.Activity)
	d.CaseID = strings.TrimSpace(d.CaseID)
	if d.Activity == "" {
		return fmt.Errorf("%w: activity is required", ErrInvalid)
	}
	if utf8.RuneCountInString(d.Activity) > MaxActivityLen {
		return fmt.Errorf("%w: activity too long", ErrInvalid)
	}
	if strings.ContainsRune(d.Activity, 0) {
		return fmt.Errorf("%w: activity contains a NUL character", ErrInvalid)
	}
	if strings.ContainsRune(d.CaseID, 0) {
		return fmt.Errorf("%w: case_id contains a NUL character", ErrInvalid)
	}
	if d.CaseID == "" {
		d.CaseID = d.SessionID.String()
	}
	if utf8.RuneCountInString(d.CaseID) > MaxCaseIDLen {
		return fmt.Errorf("%w: case_id too long", ErrInvalid)
	}
	if d.Args != nil {
		b, err := json.Marshal(d.Args)
		if err != nil {
			return fmt.Errorf("%w: args are not JSON", ErrInvalid)
		}
		if len(b) > MaxArgsBytes {
			return fmt.Errorf("%w: args too large", ErrInvalid)
		}
		// Postgres jsonb cannot store U+0000; refuse it here instead of failing
		// the insert (which would leave the attempt out of the audit trail).
		if bytes.Contains(b, []byte(`\u0000`)) {
			return fmt.Errorf("%w: args contain a NUL character", ErrInvalid)
		}
	}
	return nil
}

// Declare evaluates and records one step.
func (s *Service) Declare(ctx context.Context, d Declaration) (*Result, error) {
	if err := Normalize(&d); err != nil {
		return nil, err
	}
	argsJSON := json.RawMessage(`{}`)
	if d.Args != nil {
		b, _ := json.Marshal(d.Args)
		argsJSON = b
	}

	rec, history, err := s.repo.Declare(ctx, d.SessionID, d.CaseID, func(history []string) (*Record, error) {
		r := &Record{
			SessionID: d.SessionID,
			CaseID:    d.CaseID,
			Activity:  d.Activity,
			Args:      argsJSON,
			Actor:     d.Actor,
		}
		if len(history) >= MaxHistory {
			r.Reason = "case has too many steps"
			r.ReasonCode = policy.ReasonExplicitDeny
			return r, nil
		}
		dec := s.hook.EvalStep(ctx, policy.StepInput{
			SessionID: d.SessionID,
			CaseID:    d.CaseID,
			Activity:  d.Activity,
			History:   append([]string{}, history...),
			Args:      d.Args,
			Actor:     d.Actor,
		}).Annotate()
		r.Allowed, r.Reason, r.ReasonCode, r.Details = dec.Allowed, dec.Reason, dec.ReasonCode, dec.Details
		r.ApprovalRequired = dec.ApprovalRequired && !dec.Allowed
		return r, nil
	})
	if err != nil {
		return nil, err
	}
	return &Result{Record: rec, History: history}, nil
}

// Get returns one step of this session.
func (s *Service) Get(ctx context.Context, sessionID, stepID uuid.UUID) (*Record, error) {
	return s.repo.Get(ctx, sessionID, stepID)
}

// List returns declarations for a session, optionally one case, oldest first.
func (s *Service) List(ctx context.Context, sessionID uuid.UUID, caseID string, limit int) ([]Record, error) {
	if strings.ContainsRune(caseID, 0) {
		return nil, fmt.Errorf("%w: case_id contains a NUL character", ErrInvalid)
	}
	if limit <= 0 || limit > MaxHistory {
		limit = MaxHistory
	}
	return s.repo.List(ctx, sessionID, strings.TrimSpace(caseID), limit)
}
