package policy

import "strings"

// Stable, dot-namespaced machine-readable reason codes for policy and
// approval decisions. Codes are additive API surface: human-readable Reason
// strings may change; these identifiers must stay stable across releases.
const (
	ReasonExplicitAllow     = "policy.explicit_allow"
	ReasonExplicitDeny      = "policy.explicit_deny"
	ReasonDefaultDeny       = "policy.default_deny"
	ReasonApprovalRequired  = "policy.approval_required"
	ReasonEvaluationFailed  = "policy.evaluation_failed"
	ReasonRateLimited       = "policy.rate_limited"
	ReasonScopeMismatch     = "policy.scope_mismatch"
	ReasonStepUnavailable   = "policy.step_unavailable"

	ReasonApprovalPending  = "approval.pending"
	ReasonApprovalApproved = "approval.approved"
	ReasonApprovalRejected = "approval.rejected"
	ReasonApprovalExpired  = "approval.expired"
	ReasonApprovalAborted  = "approval.aborted"
)

// AllReasonCodes is the documented set of VaultRun reason codes.
var AllReasonCodes = []string{
	ReasonExplicitAllow,
	ReasonExplicitDeny,
	ReasonDefaultDeny,
	ReasonApprovalRequired,
	ReasonEvaluationFailed,
	ReasonRateLimited,
	ReasonScopeMismatch,
	ReasonStepUnavailable,
	ReasonApprovalPending,
	ReasonApprovalApproved,
	ReasonApprovalRejected,
	ReasonApprovalExpired,
	ReasonApprovalAborted,
}

// Annotate fills ReasonCode on a command/file Decision when empty.
func (d Decision) Annotate() Decision {
	if d.ReasonCode != "" {
		return d
	}
	if d.Allowed {
		d.ReasonCode = ReasonExplicitAllow
		return d
	}
	r := strings.ToLower(d.Reason)
	switch {
	case strings.Contains(r, "evaluation failed"),
		strings.Contains(r, "non-boolean"),
		strings.Contains(r, "evaluation error"):
		d.ReasonCode = ReasonEvaluationFailed
	case strings.Contains(r, "rate limit"):
		d.ReasonCode = ReasonRateLimited
	case strings.Contains(r, "scope"), strings.Contains(r, "not in allowlist"), strings.Contains(r, "host not allowed"):
		d.ReasonCode = ReasonScopeMismatch
	case d.Reason == "" || d.Reason == "denied by policy":
		d.ReasonCode = ReasonDefaultDeny
	default:
		d.ReasonCode = ReasonExplicitDeny
	}
	return d
}

// Annotate fills ReasonCode on a StepDecision when empty.
func (d StepDecision) Annotate() StepDecision {
	if d.ReasonCode != "" {
		return d
	}
	if d.Allowed {
		d.ReasonCode = ReasonExplicitAllow
		return d
	}
	if d.ApprovalRequired {
		d.ReasonCode = ReasonApprovalRequired
		return d
	}
	r := strings.ToLower(d.Reason)
	switch {
	case strings.Contains(r, "unavailable"),
		strings.Contains(r, "timeout"),
		strings.Contains(r, "too large"),
		strings.Contains(r, "not signed"),
		strings.Contains(r, "invalid decision"),
		strings.Contains(r, "read failed"):
		d.ReasonCode = ReasonStepUnavailable
	case strings.Contains(r, "rate limit"):
		d.ReasonCode = ReasonRateLimited
	case strings.Contains(r, "scope"), strings.Contains(r, "out of order"):
		d.ReasonCode = ReasonScopeMismatch
	case d.Reason == "" || d.Reason == "denied by step policy":
		d.ReasonCode = ReasonDefaultDeny
	default:
		d.ReasonCode = ReasonExplicitDeny
	}
	return d
}

// ApprovalReasonCode maps a VaultRun approval status to a stable code.
func ApprovalReasonCode(status string) string {
	switch status {
	case "pending_approval", "pending":
		return ReasonApprovalPending
	case "approved":
		return ReasonApprovalApproved
	case "denied", "rejected":
		return ReasonApprovalRejected
	case "aborted":
		return ReasonApprovalAborted
	case "expired":
		return ReasonApprovalExpired
	default:
		return ""
	}
}

// DecisionWord is the short outcome label used in compare/simulate reports.
func DecisionWord(d Decision) string {
	if d.Allowed {
		return "allow"
	}
	return "deny"
}

// StepDecisionWord is the short outcome label for step decisions.
func StepDecisionWord(d StepDecision) string {
	if d.Allowed {
		return "allow"
	}
	if d.ApprovalRequired {
		return "approval_required"
	}
	return "deny"
}
