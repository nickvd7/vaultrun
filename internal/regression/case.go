// Package regression exports a session as a case and replays the command
// policy over recorded runs. It does not execute anything.
package regression

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/internal/policy"
)

const Schema = "vaultrun.regression.case.v1"

// Case is one saved session: the commands that ran and the steps that were declared.
type Case struct {
	Schema    string     `json:"schema"`
	SessionID string     `json:"session_id"`
	Name      string     `json:"name,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	Runs      []CaseRun  `json:"runs"`
	Steps     []CaseStep `json:"steps"`
}

// CaseRun is one command. A stored run was allowed when it executed.
type CaseRun struct {
	Command         string   `json:"command"`
	Args            []string `json:"args"`
	WorkingDir      string   `json:"working_dir,omitempty"`
	RecordedAllowed bool     `json:"recorded_allowed"`
}

// CaseStep is one declared business step and the decision recorded for it.
type CaseStep struct {
	CaseID           string          `json:"case_id"`
	Activity         string          `json:"activity"`
	Args             json.RawMessage `json:"args,omitempty"`
	Allowed          bool            `json:"allowed"`
	ApprovalRequired bool            `json:"approval_required,omitempty"`
	Reason           string          `json:"reason,omitempty"`
}

// Diff is one command whose decision under the current policy differs from
// the decision recorded when the case was saved.
type Diff struct {
	SessionID  string   `json:"session_id"`
	CaseName   string   `json:"case_name,omitempty"`
	Command    string   `json:"command"`
	Args       []string `json:"args"`
	Was        string   `json:"was"`
	Now        string   `json:"now"`
	Reason     string   `json:"reason,omitempty"`
	ReasonCode string   `json:"reason_code,omitempty"`
}

// Result is the outcome of simulating the current command policy.
type Result struct {
	Checked int    `json:"checked"`
	Changed int    `json:"changed"`
	Diffs   []Diff `json:"diffs"`
	// Steps are not re-decided here: the step policy is an external service.
	// The count is how many recorded step decisions the cases hold.
	Steps int `json:"steps"`
}

func decisionWord(allowed bool) string {
	if allowed {
		return "allowed"
	}
	return "denied"
}

// Simulate evaluates each recorded command against hook and reports changes.
func Simulate(ctx context.Context, hook policy.Hook, cases []Case) Result {
	out := Result{Diffs: []Diff{}}
	if hook == nil {
		hook = policy.AllowAll{}
	}
	for _, c := range cases {
		out.Steps += len(c.Steps)
		sessionID, _ := uuid.Parse(c.SessionID)
		for _, run := range c.Runs {
			out.Checked++
			d := hook.EvalCommand(ctx, sessionID, run.Command, run.Args).Annotate()
			if d.Allowed == run.RecordedAllowed {
				continue
			}
			out.Changed++
			out.Diffs = append(out.Diffs, Diff{
				SessionID:  c.SessionID,
				CaseName:   c.Name,
				Command:    run.Command,
				Args:       run.Args,
				Was:        decisionWord(run.RecordedAllowed),
				Now:        decisionWord(d.Allowed),
				Reason:     d.Reason,
				ReasonCode: d.ReasonCode,
			})
		}
	}
	return out
}
