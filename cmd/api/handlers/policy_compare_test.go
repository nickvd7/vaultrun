package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/nickvd7/vaultrun/internal/policy"
)

const compareDenyShell = `
package vaultrun
import rego.v1
blocked_commands := {"bash", "sh", "curl"}
default allow_command := false
allow_command if { not input.command in blocked_commands }
deny_reason := r if {
    input.command in blocked_commands
    r := concat("", ["command blocked by policy: ", input.command])
}
default allow_file := true
`

func TestPolicyCompareReportsDeltas(t *testing.T) {
	h := newPolicyHub("", policy.AllowAll{})
	ph := NewPolicyHandler(h)

	body := map[string]any{
		"baseline":  map[string]any{"mode": "allow_all"},
		"candidate": map[string]any{"rego": compareDenyShell},
		"scenarios": []map[string]any{
			{"id": "py", "group": "safe", "type": "command", "command": "python"},
			{"id": "sh", "group": "shell", "type": "command", "command": "bash"},
		},
	}
	raw, _ := json.Marshal(body)
	c, w := newPolicyTestContext(http.MethodPost, "/api/v1/policies/compare", string(raw))
	ph.Compare(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	got := decodeJSON(t, w)
	if got["checked"] != float64(2) {
		t.Fatalf("checked=%v", got["checked"])
	}
	if got["changed"] != float64(1) {
		t.Fatalf("changed=%v", got["changed"])
	}
	overall, _ := got["overall"].(map[string]any)
	if overall["newly_blocked"] != float64(1) {
		t.Fatalf("overall=%v", overall)
	}
	scenarios, _ := got["scenarios"].([]any)
	if len(scenarios) != 2 {
		t.Fatalf("scenarios=%d", len(scenarios))
	}
	for _, s := range scenarios {
		m := s.(map[string]any)
		base := m["baseline"].(map[string]any)
		cand := m["candidate"].(map[string]any)
		if base["reason_code"] == nil || cand["reason_code"] == nil {
			t.Fatalf("missing reason_code in %+v", m)
		}
	}
}

func TestPolicyCompareUseCurrent(t *testing.T) {
	h := newPolicyHub("", policy.DenyAll{Reason: "locked"})
	ph := NewPolicyHandler(h)
	body := `{"baseline":{"use_current":true},"candidate":{"mode":"allow_all"},"scenarios":[{"type":"command","command":"ls"}]}`
	c, w := newPolicyTestContext(http.MethodPost, "/api/v1/policies/compare", body)
	ph.Compare(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	got := decodeJSON(t, w)
	if got["changed"] != float64(1) {
		t.Fatalf("changed=%v want 1 (deny→allow)", got["changed"])
	}
	overall := got["overall"].(map[string]any)
	if overall["newly_allowed"] != float64(1) {
		t.Fatalf("overall=%v", overall)
	}
}

func TestPolicyCompareRequiresScenarios(t *testing.T) {
	h := newPolicyHub("", policy.AllowAll{})
	ph := NewPolicyHandler(h)
	c, w := newPolicyTestContext(http.MethodPost, "/api/v1/policies/compare",
		`{"baseline":{"mode":"allow_all"},"candidate":{"mode":"deny_all"}}`)
	ph.Compare(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestPolicyCompareInvalidRego(t *testing.T) {
	h := newPolicyHub("", policy.AllowAll{})
	ph := NewPolicyHandler(h)
	body := `{"baseline":{"mode":"allow_all"},"candidate":{"rego":"not valid rego!!!"},"scenarios":[{"type":"command","command":"ls"}]}`
	c, w := newPolicyTestContext(http.MethodPost, "/api/v1/policies/compare", body)
	ph.Compare(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "candidate") {
		t.Fatalf("expected candidate error, got %s", w.Body.String())
	}
}

func TestPolicyEvalIncludesReasonCode(t *testing.T) {
	h := newPolicyHub("", policy.DenyAll{Reason: "no"})
	ph := NewPolicyHandler(h)
	c, w := newPolicyTestContext(http.MethodPost, "/api/v1/policy/eval", `{"type":"command","command":"ls"}`)
	ph.Eval(c)
	got := decodeJSON(t, w)
	if got["reason_code"] != policy.ReasonExplicitDeny {
		t.Fatalf("reason_code=%v", got["reason_code"])
	}
}
