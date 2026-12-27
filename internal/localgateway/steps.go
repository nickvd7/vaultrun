package localgateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	vaultrun "github.com/nickvd7/vaultrun/sdk/go"
)

// secretyToken matches common API-key / token shapes so they never land in
// step metadata or logs. Deliberately broad; false positives are fine.
var secretyToken = regexp.MustCompile(`(?i)\b(vr_|sk-|sk_|rk_|pk_|ghp_|gho_|ghu_|ghs_|ghr_|xox[baprs]-|Bearer\s+|AIza)[A-Za-z0-9_\-.=]{8,}`)

const maxStepSummaryLen = 80

// ensureStepTicket returns a ticket to spend on a step-enforced effect.
// When the caller already supplied a step_id, that ticket is used as-is.
// Otherwise the gateway declares a step with safe metadata. A missing steps
// endpoint (older server) degrades to an empty ticket so the effect still runs
// when STEP_ENFORCE is off.
func (g *Gateway) ensureStepTicket(ctx context.Context, sessionID string, provided vaultrun.StepTicket, activity string, args map[string]any) (vaultrun.StepTicket, error) {
	if strings.TrimSpace(provided.StepID) != "" {
		return provided, nil
	}
	if g.vr == nil {
		return vaultrun.StepTicket{}, nil
	}

	safeArgs := sanitizeStepArgs(args)
	res, err := g.vr.DeclareStep(ctx, sessionID, vaultrun.DeclareStepOptions{
		Activity: activity,
		CaseID:   strings.TrimSpace(provided.CaseID),
		Args:     safeArgs,
	})
	if errors.Is(err, vaultrun.ErrStepsUnsupported) {
		slog.Debug("localgateway: steps endpoint unavailable; continuing without step_id",
			"session_id", sessionID, "activity", activity)
		return vaultrun.StepTicket{}, nil
	}
	if err != nil {
		return vaultrun.StepTicket{}, fmt.Errorf("declare step: %w", err)
	}
	if res == nil || res.Step == nil || res.Step.ID == "" {
		return vaultrun.StepTicket{}, fmt.Errorf("declare step: empty response")
	}
	if res.ApprovalRequired && !res.Allowed {
		reason := redactSecrets(res.Reason)
		if reason == "" {
			reason = "a person must approve this step first"
		}
		return vaultrun.StepTicket{}, fmt.Errorf("step awaiting approval: %s", reason)
	}
	if !res.Allowed {
		reason := redactSecrets(res.Reason)
		if reason == "" {
			reason = "denied by step policy"
		}
		return vaultrun.StepTicket{}, fmt.Errorf("step denied: %s", reason)
	}

	ticket := vaultrun.StepTicket{
		StepID:   res.Step.ID,
		CaseID:   res.CaseID,
		StepArgs: safeArgs,
	}
	if ticket.CaseID == "" {
		ticket.CaseID = res.Step.CaseID
	}
	slog.Debug("localgateway: declared step",
		"session_id", sessionID, "step_id", ticket.StepID, "activity", activity)
	return ticket, nil
}

func runStepArgs(command string, argCount int) map[string]any {
	return map[string]any{
		"tool":      toolRunCommand,
		"command":   commandSummary(command),
		"arg_count": argCount,
	}
}

func writeStepArgs(filePath string) map[string]any {
	return map[string]any{
		"tool": toolWriteFile,
		"path": truncateRunes(filePath, maxStepSummaryLen),
	}
}

func commandSummary(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	// Prefer the executable basename so absolute paths do not bloat metadata.
	base := path.Base(command)
	if base == "." || base == "/" || base == "" {
		base = command
	}
	return redactSecrets(truncateRunes(base, maxStepSummaryLen))
}

func sanitizeStepArgs(args map[string]any) map[string]any {
	if args == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		key := strings.TrimSpace(k)
		if key == "" || looksSecretKey(key) {
			continue
		}
		switch t := v.(type) {
		case string:
			out[key] = redactSecrets(truncateRunes(t, maxStepSummaryLen))
		case float64, int, int64, bool:
			out[key] = t
		default:
			// Drop nested objects/arrays — they often carry payloads or secrets.
		}
	}
	return out
}

func looksSecretKey(key string) bool {
	lower := strings.ToLower(key)
	for _, needle := range []string{"secret", "password", "token", "api_key", "apikey", "authorization", "credential"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func redactSecrets(s string) string {
	if s == "" {
		return s
	}
	return secretyToken.ReplaceAllString(s, "[REDACTED]")
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	var b strings.Builder
	b.Grow(max)
	n := 0
	for _, r := range s {
		if n >= max {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String() + "…"
}
