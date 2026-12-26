package approvals

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildImpactPreviewRedactsSecrets(t *testing.T) {
	args, _ := json.Marshal(map[string]any{
		"api_key":  "sk-abcdefghijklmnopqrstuvwxyz012345",
		"password": "hunter2-secret",
		"host":     "api.example.com",
		"amount":   1200,
		"token":    "vr_abcdefghijklmnopqrstuvwxyz",
	})
	p := BuildImpactPreview("pay out invoice", args)
	if p.RiskLevel != RiskHigh {
		t.Fatalf("risk=%q want high", p.RiskLevel)
	}
	joined := strings.Join(p.AffectedTargets, " ")
	if strings.Contains(joined, "sk-") || strings.Contains(joined, "hunter2") || strings.Contains(joined, "vr_") {
		t.Fatalf("secret leaked into targets: %v", p.AffectedTargets)
	}
	if !strings.Contains(joined, "[redacted]") {
		t.Fatalf("expected redacted markers: %v", p.AffectedTargets)
	}
	if !strings.Contains(joined, "api.example.com") {
		t.Fatalf("host should remain visible: %v", p.AffectedTargets)
	}
	if p.Summary == "" {
		t.Fatal("empty summary")
	}
	if p.Reversible != false {
		t.Fatalf("payout should be irreversible, got %#v", p.Reversible)
	}
}

func TestBuildImpactPreviewLowRiskRead(t *testing.T) {
	args, _ := json.Marshal(map[string]any{"path": "/workspace/report.txt"})
	p := BuildImpactPreview("read report", args)
	if p.RiskLevel == RiskHigh {
		t.Fatalf("unexpected high risk: %+v", p)
	}
	if len(p.AffectedTargets) == 0 {
		t.Fatal("expected targets")
	}
}

func TestBuildImpactPreviewBoundsTargets(t *testing.T) {
	m := map[string]any{}
	for i := 0; i < 40; i++ {
		m[string(rune('a'+i%26))+string(rune('0'+i/26))] = i
	}
	args, _ := json.Marshal(m)
	p := BuildImpactPreview("bulk update", args)
	if len(p.AffectedTargets) > maxAffectedTargets {
		t.Fatalf("targets=%d > max", len(p.AffectedTargets))
	}
}
