package steps

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Use is a request to spend one allowed step on an effect (a run, a file
// write, an outbound fetch). Case and args must match the declaration.
type Use struct {
	SessionID uuid.UUID
	StepID    uuid.UUID // zero means the caller sent no step_id
	CaseID    string
	Args      map[string]any
	Effect    string
	Actor     string
	Enforce   bool
	TTL       time.Duration // 0 = no expiry
}

// Consume spends a matching unused allowed step. When Enforce is false and
// StepID is zero, it is a no-op and returns (nil, nil).
func (s *Service) Consume(ctx context.Context, u Use) (*Record, error) {
	if u.StepID == uuid.Nil {
		if u.Enforce {
			return nil, ErrRequired
		}
		return nil, nil
	}
	if strings.ContainsRune(u.CaseID, 0) {
		return nil, fmt.Errorf("%w: case_id contains a NUL character", ErrInvalid)
	}
	rec, err := s.repo.Get(ctx, u.SessionID, u.StepID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: step not found", ErrNotUsable)
		}
		return nil, err
	}
	if !rec.Allowed || rec.ApprovalRequired {
		return nil, fmt.Errorf("%w: step was not allowed", ErrNotUsable)
	}
	if rec.UsedAt != nil {
		return nil, fmt.Errorf("%w: step already used", ErrNotUsable)
	}
	if u.TTL > 0 && time.Since(rec.CreatedAt) > u.TTL {
		return nil, fmt.Errorf("%w: step expired", ErrNotUsable)
	}
	caseID := strings.TrimSpace(u.CaseID)
	if caseID == "" {
		caseID = u.SessionID.String()
	}
	if rec.CaseID != caseID {
		return nil, fmt.Errorf("%w: case_id does not match the step", ErrNotUsable)
	}
	want, err := canonicalJSON(rec.Args)
	if err != nil {
		return nil, err
	}
	got, err := canonicalMap(u.Args)
	if err != nil {
		return nil, fmt.Errorf("%w: step_args are not JSON", ErrInvalid)
	}
	if !bytes.Equal(want, got) {
		return nil, fmt.Errorf("%w: step_args do not match the step", ErrNotUsable)
	}
	used, err := s.repo.Consume(ctx, u.SessionID, u.StepID, u.Effect, u.Actor)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: step already used", ErrNotUsable)
		}
		return nil, err
	}
	return used, nil
}

func canonicalMap(args map[string]any) ([]byte, error) {
	if args == nil {
		return []byte("{}"), nil
	}
	b, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	return canonicalJSON(b)
}

func canonicalJSON(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return []byte("{}"), nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	if v == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(v)
}

// ArgString returns a string field from stored step args, or "".
func ArgString(rec *Record, key string) string {
	if rec == nil || len(rec.Args) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(rec.Args, &m) != nil {
		return ""
	}
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}
