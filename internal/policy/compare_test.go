package policy_test

import (
	"context"
	"testing"

	"github.com/nickvd7/vaultrun/internal/policy"
)

func TestCompareBaselineVsCandidate(t *testing.T) {
	ctx := context.Background()
	baseline := policy.AllowAll{}
	candidate, err := policy.NewOPAHook(ctx, denyShellModule)
	if err != nil {
		t.Fatalf("NewOPAHook: %v", err)
	}

	res, err := policy.Compare(ctx, baseline, candidate, []policy.Scenario{
		{ID: "py", Group: "safe", Type: "command", Command: "python", Args: []string{"a.py"}},
		{ID: "sh", Group: "shell", Type: "command", Command: "bash"},
		{ID: "curl", Group: "shell", Type: "command", Command: "curl", Args: []string{"https://x"}},
		{ID: "read", Group: "files", Type: "file", Path: "/workspace/a", Write: false},
	})
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if res.Checked != 4 {
		t.Fatalf("checked=%d", res.Checked)
	}
	if res.Changed != 2 { // bash + curl newly blocked
		t.Fatalf("changed=%d want 2; overall=%+v scenarios=%+v", res.Changed, res.Overall, res.Scenarios)
	}
	if res.Overall.NewlyBlocked != 2 || res.Overall.NewlyAllowed != 0 {
		t.Fatalf("overall deltas: %+v", res.Overall)
	}
	shell := res.ByGroup["shell"]
	if shell.NewlyBlocked != 2 || shell.Changed != 2 {
		t.Fatalf("shell group: %+v", shell)
	}
	safe := res.ByGroup["safe"]
	if safe.Unchanged != 1 || safe.Allow != 1 {
		t.Fatalf("safe group: %+v", safe)
	}

	var bash *policy.ScenarioDiff
	for i := range res.Scenarios {
		if res.Scenarios[i].ID == "sh" {
			bash = &res.Scenarios[i]
			break
		}
	}
	if bash == nil || !bash.Changed || bash.Baseline.Decision != "allow" || bash.Candidate.Decision != "deny" {
		t.Fatalf("bash diff: %+v", bash)
	}
	if bash.Candidate.ReasonCode != policy.ReasonExplicitDeny {
		t.Errorf("bash reason_code=%q", bash.Candidate.ReasonCode)
	}
	if bash.Baseline.ReasonCode != policy.ReasonExplicitAllow {
		t.Errorf("bash baseline reason_code=%q", bash.Baseline.ReasonCode)
	}
}

func TestResolveHookModes(t *testing.T) {
	ctx := context.Background()
	cur := policy.DenyAll{Reason: "cur"}
	h, err := policy.ResolveHook(ctx, policy.PolicySource{UseCurrent: true}, cur)
	if err != nil {
		t.Fatal(err)
	}
	if d := h.EvalCommand(ctx, [16]byte{}, "x", nil); d.Allowed {
		t.Fatal("expected current deny")
	}
	h, err = policy.ResolveHook(ctx, policy.PolicySource{Mode: "allow_all"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := h.EvalCommand(ctx, [16]byte{}, "x", nil); !d.Allowed {
		t.Fatal("expected allow_all")
	}
	_, err = policy.ResolveHook(ctx, policy.PolicySource{}, nil)
	if err == nil {
		t.Fatal("expected error for empty source")
	}
}

func TestCompareRejectsBadScenarios(t *testing.T) {
	_, err := policy.Compare(context.Background(), policy.AllowAll{}, policy.AllowAll{}, []policy.Scenario{
		{Type: "command"},
	})
	if err == nil {
		t.Fatal("expected command required error")
	}
}
