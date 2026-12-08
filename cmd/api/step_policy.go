package main

import (
	"log/slog"
	"time"

	"github.com/nickvd7/vaultrun/internal/config"
	"github.com/nickvd7/vaultrun/internal/policy"
)

// stepHookFromConfig returns the webhook step policy when STEP_POLICY_URL is
// set, and nil (allow every step) otherwise.
func stepHookFromConfig(cfg *config.Config) (policy.StepHook, error) {
	if cfg.Auth.StepPolicyURL == "" {
		return nil, nil
	}
	h, err := policy.NewWebhookStepHook(cfg.Auth.StepPolicyURL, policy.WebhookOptions{
		Secret:         cfg.Auth.StepPolicySecret,
		Token:          cfg.Auth.StepPolicyToken,
		Timeout:        time.Duration(cfg.Auth.StepPolicyTimeoutMs) * time.Millisecond,
		VerifyResponse: cfg.Auth.StepPolicyVerifyResponse,
	})
	if err != nil {
		return nil, err
	}
	if cfg.Auth.StepPolicySecret == "" {
		slog.Warn("STEP_POLICY_SECRET not set — step policy requests are unsigned")
	}
	slog.Info("step policy webhook enabled", "timeout_ms", cfg.Auth.StepPolicyTimeoutMs,
		"verify_response", cfg.Auth.StepPolicyVerifyResponse)
	return h, nil
}
