package regression

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/internal/policy"
)

func TestSimulateReportsACommandThePolicyNowDenies(t *testing.T) {
	cases := []Case{{
		SessionID: "11111111-1111-1111-1111-111111111111",
		Name:      "payout",
		Runs: []CaseRun{
			{Command: "python", Args: []string{"ok.py"}, RecordedAllowed: true},
			{Command: "curl", Args: []string{"https://example.test"}, RecordedAllowed: true},
		},
		Steps: []CaseStep{{Activity: "pay out", Allowed: true}},
	}}
	got := Simulate(context.Background(), denyCurl{}, cases)
	if got.Checked != 2 || got.Changed != 1 || got.Steps != 1 {
		t.Fatalf("result: %+v", got)
	}
	if got.Diffs[0].Command != "curl" || got.Diffs[0].Was != "allowed" || got.Diffs[0].Now != "denied" {
		t.Fatalf("diff: %+v", got.Diffs[0])
	}
}

func TestSimulateWithNoPolicyChangesNothing(t *testing.T) {
	got := Simulate(context.Background(), nil, []Case{{
		Runs: []CaseRun{{Command: "ls", RecordedAllowed: true}},
	}})
	if got.Checked != 1 || got.Changed != 0 || len(got.Diffs) != 0 {
		t.Fatalf("result: %+v", got)
	}
}

type denyCurl struct{}

func (denyCurl) EvalCommand(_ context.Context, _ uuid.UUID, command string, _ []string) policy.Decision {
	if command == "curl" {
		return policy.Decision{Allowed: false, Reason: "blocked"}
	}
	return policy.Decision{Allowed: true}
}

func (denyCurl) EvalFileAccess(context.Context, uuid.UUID, string, bool) policy.Decision {
	return policy.Decision{Allowed: true}
}
