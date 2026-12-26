package policy

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const (
	MaxCompareScenarios = 500
	MaxCompareRegoBytes = 256 * 1024
)

// Scenario is one dry-run input for policy comparison.
type Scenario struct {
	ID        string   `json:"id,omitempty"`
	Group     string   `json:"group,omitempty"`
	Type      string   `json:"type"` // "command" or "file"
	SessionID string   `json:"session_id,omitempty"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	Path      string   `json:"path,omitempty"`
	Write     bool     `json:"write,omitempty"`
}

// Outcome is one side of a scenario comparison.
type Outcome struct {
	Decision   string `json:"decision"` // allow | deny
	Allowed    bool   `json:"allowed"`
	Reason     string `json:"reason,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
}

// ScenarioDiff is the baseline vs candidate result for one scenario.
type ScenarioDiff struct {
	ID        string  `json:"id,omitempty"`
	Group     string  `json:"group,omitempty"`
	Type      string  `json:"type"`
	Command   string  `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	Path      string  `json:"path,omitempty"`
	Write     bool    `json:"write,omitempty"`
	Baseline  Outcome `json:"baseline"`
	Candidate Outcome `json:"candidate"`
	Changed   bool    `json:"changed"`
}

// Metrics summarizes decision counts and deltas for a set of scenarios.
type Metrics struct {
	Allow                    int `json:"allow"`
	Deny                     int `json:"deny"`
	Unchanged                int `json:"unchanged"`
	Changed                  int `json:"changed"`
	NewlyBlocked             int `json:"newly_blocked"`
	NewlyAllowed             int `json:"newly_allowed"`
	// NewlyRequiringApproval is reserved for step-policy compare extensions;
	// command/file hooks only produce allow/deny today.
	NewlyRequiringApproval int `json:"newly_requiring_approval"`
}

// CompareResult is the full baseline-vs-candidate report.
type CompareResult struct {
	Checked  int                     `json:"checked"`
	Changed  int                     `json:"changed"`
	Scenarios []ScenarioDiff         `json:"scenarios"`
	Overall  Metrics                 `json:"overall"`
	ByGroup  map[string]Metrics      `json:"by_group"`
}

// PolicySource selects how a compare side is built.
type PolicySource struct {
	UseCurrent bool   `json:"use_current,omitempty"`
	Rego       string `json:"rego,omitempty"`
	Mode       string `json:"mode,omitempty"` // "allow_all" | "deny_all"
	Reason     string `json:"reason,omitempty"`
}

// ResolveHook builds a Hook from a PolicySource. current is used when UseCurrent.
func ResolveHook(ctx context.Context, src PolicySource, current Hook) (Hook, error) {
	if src.UseCurrent {
		if current == nil {
			return AllowAll{}, nil
		}
		return current, nil
	}
	mode := strings.ToLower(strings.TrimSpace(src.Mode))
	switch mode {
	case "allow_all", "allow-all":
		return AllowAll{}, nil
	case "deny_all", "deny-all":
		reason := src.Reason
		if reason == "" {
			reason = "denied by compare policy"
		}
		return DenyAll{Reason: reason}, nil
	}
	if strings.TrimSpace(src.Rego) == "" {
		return nil, fmt.Errorf("policy source needs use_current, mode, or rego")
	}
	if len(src.Rego) > MaxCompareRegoBytes {
		return nil, fmt.Errorf("rego policy exceeds %d bytes", MaxCompareRegoBytes)
	}
	return NewOPAHook(ctx, src.Rego)
}

// Compare evaluates each scenario under baseline and candidate hooks.
func Compare(ctx context.Context, baseline, candidate Hook, scenarios []Scenario) (CompareResult, error) {
	out := CompareResult{
		Scenarios: []ScenarioDiff{},
		ByGroup:   map[string]Metrics{},
	}
	if baseline == nil {
		baseline = AllowAll{}
	}
	if candidate == nil {
		candidate = AllowAll{}
	}
	if len(scenarios) > MaxCompareScenarios {
		return out, fmt.Errorf("too many scenarios (max %d)", MaxCompareScenarios)
	}
	for i, s := range scenarios {
		diff, err := evalScenario(ctx, baseline, candidate, s, i)
		if err != nil {
			return out, err
		}
		out.Checked++
		out.Scenarios = append(out.Scenarios, diff)
		if diff.Changed {
			out.Changed++
		}
		out.Overall = accumulate(out.Overall, diff)
		group := s.Group
		if group == "" {
			group = "ungrouped"
		}
		out.ByGroup[group] = accumulate(out.ByGroup[group], diff)
	}
	return out, nil
}

func evalScenario(ctx context.Context, baseline, candidate Hook, s Scenario, idx int) (ScenarioDiff, error) {
	typ := strings.ToLower(strings.TrimSpace(s.Type))
	if typ == "" {
		typ = "command"
	}
	if typ != "command" && typ != "file" {
		return ScenarioDiff{}, fmt.Errorf("scenario %d: type must be command or file", idx)
	}
	sessionID := uuid.UUID{}
	if s.SessionID != "" {
		parsed, err := uuid.Parse(s.SessionID)
		if err != nil {
			return ScenarioDiff{}, fmt.Errorf("scenario %d: invalid session_id", idx)
		}
		sessionID = parsed
	}
	id := s.ID
	if id == "" {
		id = fmt.Sprintf("s%d", idx+1)
	}
	var baseDec, candDec Decision
	switch typ {
	case "command":
		if strings.TrimSpace(s.Command) == "" {
			return ScenarioDiff{}, fmt.Errorf("scenario %d: command is required", idx)
		}
		baseDec = baseline.EvalCommand(ctx, sessionID, s.Command, s.Args).Annotate()
		candDec = candidate.EvalCommand(ctx, sessionID, s.Command, s.Args).Annotate()
	case "file":
		if strings.TrimSpace(s.Path) == "" {
			return ScenarioDiff{}, fmt.Errorf("scenario %d: path is required", idx)
		}
		baseDec = baseline.EvalFileAccess(ctx, sessionID, s.Path, s.Write).Annotate()
		candDec = candidate.EvalFileAccess(ctx, sessionID, s.Path, s.Write).Annotate()
	}
	diff := ScenarioDiff{
		ID:      id,
		Group:   s.Group,
		Type:    typ,
		Command: s.Command,
		Args:    s.Args,
		Path:    s.Path,
		Write:   s.Write,
		Baseline: Outcome{
			Decision:   DecisionWord(baseDec),
			Allowed:    baseDec.Allowed,
			Reason:     baseDec.Reason,
			ReasonCode: baseDec.ReasonCode,
		},
		Candidate: Outcome{
			Decision:   DecisionWord(candDec),
			Allowed:    candDec.Allowed,
			Reason:     candDec.Reason,
			ReasonCode: candDec.ReasonCode,
		},
		Changed: baseDec.Allowed != candDec.Allowed,
	}
	return diff, nil
}

func accumulate(m Metrics, d ScenarioDiff) Metrics {
	if d.Candidate.Allowed {
		m.Allow++
	} else {
		m.Deny++
	}
	if d.Changed {
		m.Changed++
		if d.Baseline.Allowed && !d.Candidate.Allowed {
			m.NewlyBlocked++
		}
		if !d.Baseline.Allowed && d.Candidate.Allowed {
			m.NewlyAllowed++
		}
	} else {
		m.Unchanged++
	}
	return m
}
