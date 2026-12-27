package localgateway

import (
	"context"
	"strings"
	"testing"

	vaultrun "github.com/nickvd7/vaultrun/sdk/go"
)

func TestExecuteToolRunDeclaresAndSpendsStepWhenEnforced(t *testing.T) {
	vr := newMockVR()
	vr.requireStep = true
	g := New(testConfig(), vr, &mockUpstream{})
	ctx := context.Background()
	sess, err := vr.CreateSession(ctx, vaultrun.CreateSessionOptions{})
	if err != nil {
		t.Fatal(err)
	}

	out, err := g.executeTool(ctx, sess.ID, toolRunCommand, `{"command":"python","args":["-c","print(1)"]}`)
	if err != nil {
		t.Fatalf("expected run to succeed with auto step: %v", err)
	}
	if !strings.Contains(out, `"exit_code":0`) {
		t.Fatalf("run result: %s", out)
	}
	if len(vr.declared) != 1 {
		t.Fatalf("expected 1 declare, got %d", len(vr.declared))
	}
	if vr.declared[0].Activity != toolRunCommand {
		t.Fatalf("activity=%q", vr.declared[0].Activity)
	}
	if vr.lastRunTicket.StepID == "" {
		t.Fatal("expected step_id on run")
	}
	st := vr.steps[vr.lastRunTicket.StepID]
	if st == nil || !st.used || st.effect != "run" {
		t.Fatalf("step not spent on run: %+v", st)
	}
	// Command args must not leak into step metadata (secrets often live there).
	if _, ok := vr.declared[0].Args["args"]; ok {
		t.Fatalf("raw args must not be stored in step args: %#v", vr.declared[0].Args)
	}
	if cmd, _ := vr.declared[0].Args["command"].(string); cmd != "python" {
		t.Fatalf("command summary=%q", cmd)
	}
}

func TestExecuteToolWriteDeclaresAndSpendsStepWhenEnforced(t *testing.T) {
	vr := newMockVR()
	vr.requireStep = true
	g := New(testConfig(), vr, &mockUpstream{})
	ctx := context.Background()
	sess, _ := vr.CreateSession(ctx, vaultrun.CreateSessionOptions{})

	out, err := g.executeTool(ctx, sess.ID, toolWriteFile, `{"path":"hi.txt","content":"secret-token-value"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"ok":true`) {
		t.Fatalf("write result: %s", out)
	}
	if vr.lastUploadTicket.StepID == "" {
		t.Fatal("expected step_id on upload")
	}
	st := vr.steps[vr.lastUploadTicket.StepID]
	if st == nil || !st.used || st.effect != "file.upload" {
		t.Fatalf("step not spent on upload: %+v", st)
	}
	if _, ok := vr.declared[0].Args["content"]; ok {
		t.Fatal("file content must not appear in step args")
	}
}

func TestExecuteToolRunWithoutStepWhenEnforceOff(t *testing.T) {
	vr := newMockVR()
	vr.requireStep = false
	g := New(testConfig(), vr, &mockUpstream{})
	ctx := context.Background()
	sess, _ := vr.CreateSession(ctx, vaultrun.CreateSessionOptions{})

	if _, err := g.executeTool(ctx, sess.ID, toolRunCommand, `{"command":"echo","args":["hi"]}`); err != nil {
		t.Fatal(err)
	}
	// Still declares when the endpoint exists (audit-friendly), and spends it.
	if len(vr.declared) != 1 {
		t.Fatalf("expected declare even when enforce off, got %d", len(vr.declared))
	}
	if vr.lastRunTicket.StepID == "" {
		t.Fatal("expected step_id passed when declare succeeded")
	}
}

func TestExecuteToolRunDegradesWhenStepsEndpointMissing(t *testing.T) {
	vr := newMockVR()
	vr.stepsUnsupported = true
	vr.requireStep = false
	g := New(testConfig(), vr, &mockUpstream{})
	ctx := context.Background()
	sess, _ := vr.CreateSession(ctx, vaultrun.CreateSessionOptions{})

	if _, err := g.executeTool(ctx, sess.ID, toolRunCommand, `{"command":"echo"}`); err != nil {
		t.Fatalf("404 steps should degrade: %v", err)
	}
	if len(vr.declared) != 0 {
		t.Fatalf("declare should not succeed on unsupported server")
	}
	if vr.lastRunTicket.StepID != "" {
		t.Fatalf("expected empty step_id, got %q", vr.lastRunTicket.StepID)
	}
}

func TestExecuteToolRunFailsWhenStepDenied(t *testing.T) {
	vr := newMockVR()
	vr.requireStep = true
	vr.declareDenied = true
	g := New(testConfig(), vr, &mockUpstream{})
	ctx := context.Background()
	sess, _ := vr.CreateSession(ctx, vaultrun.CreateSessionOptions{})

	_, err := g.executeTool(ctx, sess.ID, toolRunCommand, `{"command":"echo"}`)
	if err == nil || !strings.Contains(err.Error(), "step denied") {
		t.Fatalf("expected step denied error, got %v", err)
	}
	if vr.runs != 0 {
		t.Fatal("run must not execute when step denied")
	}
}

func TestExecuteToolRunFailsWhenStepNeedsApproval(t *testing.T) {
	vr := newMockVR()
	vr.requireStep = true
	vr.declareApproval = true
	g := New(testConfig(), vr, &mockUpstream{})
	ctx := context.Background()
	sess, _ := vr.CreateSession(ctx, vaultrun.CreateSessionOptions{})

	_, err := g.executeTool(ctx, sess.ID, toolRunCommand, `{"command":"echo"}`)
	if err == nil || !strings.Contains(err.Error(), "awaiting approval") {
		t.Fatalf("expected approval error, got %v", err)
	}
}

func TestExecuteToolUsesCallerProvidedStepID(t *testing.T) {
	vr := newMockVR()
	vr.requireStep = true
	g := New(testConfig(), vr, &mockUpstream{})
	ctx := context.Background()
	sess, _ := vr.CreateSession(ctx, vaultrun.CreateSessionOptions{})

	// Pre-declare as an external client would.
	res, err := vr.DeclareStep(ctx, sess.ID, vaultrun.DeclareStepOptions{Activity: "custom"})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"command":"echo","step_id":"` + res.Step.ID + `"}`
	if _, err := g.executeTool(ctx, sess.ID, toolRunCommand, body); err != nil {
		t.Fatal(err)
	}
	if len(vr.declared) != 1 {
		t.Fatalf("must not auto-declare when step_id provided, got %d declares", len(vr.declared))
	}
	if vr.lastRunTicket.StepID != res.Step.ID {
		t.Fatalf("step_id=%q want %q", vr.lastRunTicket.StepID, res.Step.ID)
	}
}

func TestStepMetadataRedactsSecrets(t *testing.T) {
	got := commandSummary("/usr/bin/vr_abc12345secrettoken")
	if strings.Contains(got, "vr_abc") {
		t.Fatalf("secret leaked in summary: %q", got)
	}
	if !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("expected redaction, got %q", got)
	}
	args := sanitizeStepArgs(map[string]any{
		"api_key": "should-drop",
		"command": "python",
		"nested":  map[string]any{"password": "x"},
	})
	if _, ok := args["api_key"]; ok {
		t.Fatal("secret-looking keys must be dropped")
	}
	if _, ok := args["nested"]; ok {
		t.Fatal("nested objects must be dropped")
	}
	if args["command"] != "python" {
		t.Fatalf("command=%v", args["command"])
	}
}
