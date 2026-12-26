package policy_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/internal/policy"
)

func TestReasonCodesAreStableAndDocumented(t *testing.T) {
	want := map[string]bool{
		"policy.explicit_allow":     true,
		"policy.explicit_deny":      true,
		"policy.default_deny":       true,
		"policy.approval_required":  true,
		"policy.evaluation_failed":  true,
		"policy.rate_limited":       true,
		"policy.scope_mismatch":     true,
		"policy.step_unavailable":   true,
		"approval.pending":          true,
		"approval.approved":         true,
		"approval.rejected":         true,
		"approval.expired":          true,
		"approval.aborted":          true,
	}
	if len(policy.AllReasonCodes) != len(want) {
		t.Fatalf("AllReasonCodes len=%d, want %d", len(policy.AllReasonCodes), len(want))
	}
	for _, code := range policy.AllReasonCodes {
		if !want[code] {
			t.Errorf("unexpected code %q", code)
		}
		delete(want, code)
	}
	for missing := range want {
		t.Errorf("missing documented code %q", missing)
	}
}

func TestDecisionReasonCodesAcrossPaths(t *testing.T) {
	ctx := context.Background()
	sid := uuid.New()

	allow := policy.AllowAll{}.EvalCommand(ctx, sid, "python", nil)
	if allow.ReasonCode != policy.ReasonExplicitAllow {
		t.Errorf("AllowAll: got %q", allow.ReasonCode)
	}

	deny := policy.DenyAll{Reason: "locked"}.EvalCommand(ctx, sid, "bash", nil)
	if deny.ReasonCode != policy.ReasonExplicitDeny {
		t.Errorf("DenyAll: got %q", deny.ReasonCode)
	}

	h, err := policy.NewOPAHook(ctx, denyShellModule)
	if err != nil {
		t.Fatalf("NewOPAHook: %v", err)
	}
	blocked := h.EvalCommand(ctx, sid, "bash", nil)
	if blocked.Allowed || blocked.ReasonCode != policy.ReasonExplicitDeny {
		t.Errorf("OPA blocked: allowed=%v code=%q", blocked.Allowed, blocked.ReasonCode)
	}
	safe := h.EvalCommand(ctx, sid, "python", nil)
	if !safe.Allowed || safe.ReasonCode != policy.ReasonExplicitAllow {
		t.Errorf("OPA safe: allowed=%v code=%q", safe.Allowed, safe.ReasonCode)
	}

	// default-deny path: policy denies without a deny_reason string
	defaultDenyMod := `
package vaultrun
import rego.v1
default allow_command := false
default allow_file := false
`
	dh, err := policy.NewOPAHook(ctx, defaultDenyMod)
	if err != nil {
		t.Fatalf("NewOPAHook default deny: %v", err)
	}
	d := dh.EvalCommand(ctx, sid, "anything", nil)
	if d.Allowed || d.ReasonCode != policy.ReasonDefaultDeny {
		t.Errorf("default deny: allowed=%v code=%q reason=%q", d.Allowed, d.ReasonCode, d.Reason)
	}
}

func TestStepDecisionReasonCodes(t *testing.T) {
	allow := policy.AllowAllSteps{}.EvalStep(context.Background(), policy.StepInput{Activity: "x"})
	if allow.ReasonCode != policy.ReasonExplicitAllow {
		t.Errorf("AllowAllSteps: %q", allow.ReasonCode)
	}

	need := policy.StepDecision{Allowed: false, ApprovalRequired: true, Reason: "wait"}.Annotate()
	if need.ReasonCode != policy.ReasonApprovalRequired {
		t.Errorf("approval required: %q", need.ReasonCode)
	}

	scope := policy.StepDecision{Allowed: false, Reason: "out of order"}.Annotate()
	if scope.ReasonCode != policy.ReasonScopeMismatch {
		t.Errorf("scope: %q", scope.ReasonCode)
	}

	unavail := policy.StepDecision{Allowed: false, Reason: "step policy unavailable: timeout"}.Annotate()
	if unavail.ReasonCode != policy.ReasonStepUnavailable {
		t.Errorf("unavailable: %q", unavail.ReasonCode)
	}
}

func TestApprovalReasonCodes(t *testing.T) {
	cases := map[string]string{
		"pending_approval": policy.ReasonApprovalPending,
		"approved":         policy.ReasonApprovalApproved,
		"denied":           policy.ReasonApprovalRejected,
		"rejected":         policy.ReasonApprovalRejected,
		"aborted":          policy.ReasonApprovalAborted,
		"expired":          policy.ReasonApprovalExpired,
	}
	for status, want := range cases {
		if got := policy.ApprovalReasonCode(status); got != want {
			t.Errorf("status %q: got %q want %q", status, got, want)
		}
	}
}
