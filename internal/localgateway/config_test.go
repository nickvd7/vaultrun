package localgateway

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestConfigValidateRejectsWeakToken(t *testing.T) {
	cfg := testConfig()
	cfg.AuthToken = "short"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for short auth token")
	}
}

func TestConfigValidateRejectsMissingVaultRun(t *testing.T) {
	cfg := testConfig()
	cfg.VaultRunBaseURL = ""
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for missing VAULTRUN_BASE_URL")
	}
}

func TestValidateUpstreamURL(t *testing.T) {
	cases := []struct {
		url     string
		wantErr bool
	}{
		{"http://127.0.0.1:11434", false},
		{"http://localhost:1234", false},
		{"https://llm.example.com", false},
		{"", true},
		{"ftp://127.0.0.1", true},
		{"http://user:pass@127.0.0.1:11434", true},
		{"http://metadata.google.internal/", true},
		{"http://metadata/", true},
	}
	for _, tc := range cases {
		err := validateUpstreamURL(tc.url)
		if tc.wantErr && err == nil {
			t.Errorf("validateUpstreamURL(%q) = nil, want error", tc.url)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("validateUpstreamURL(%q) = %v, want nil", tc.url, err)
		}
	}
}

func TestConfigBounds(t *testing.T) {
	cfg := testConfig()
	cfg.MaxToolLoops = 100
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected max tool loops bound")
	}
	cfg = testConfig()
	cfg.UpstreamTimeout = 100 * time.Millisecond
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected upstream timeout lower bound")
	}
}

func TestLoadConfigUpstreamAPIKeyTrimmed(t *testing.T) {
	t.Setenv("LOCAL_GATEWAY_AUTH_TOKEN", "test-token-16chars")
	t.Setenv("VAULTRUN_BASE_URL", "http://127.0.0.1:8080")
	t.Setenv("VAULTRUN_API_KEY", "vr_test")
	t.Setenv("LOCAL_GATEWAY_UPSTREAM_URL", "https://api.moonshot.ai/v1")
	t.Setenv("LOCAL_GATEWAY_UPSTREAM_API_KEY", "  sk-cloud-key  ")
	// Clear optional vars that might leak from the environment.
	for _, k := range []string{
		"LOCAL_GATEWAY_PORT", "LOCAL_GATEWAY_DEFAULT_MODEL", "LOCAL_GATEWAY_PROFILE",
		"LOCAL_GATEWAY_MODEL_BUDGET", "LOCAL_GATEWAY_MODEL_BALANCED", "LOCAL_GATEWAY_MODEL_QUALITY",
		"LOCAL_GATEWAY_ACTING_USER_CLAIM", "LOCAL_GATEWAY_VAULTRUN_KEY",
		"LOCAL_GATEWAY_DISABLE_TOOLS",
	} {
		_ = os.Unsetenv(k)
	}

	cfg, err := LoadConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UpstreamAPIKey != "sk-cloud-key" {
		t.Fatalf("UpstreamAPIKey=%q, want trimmed key", cfg.UpstreamAPIKey)
	}
	if cfg.DisableTools {
		t.Fatal("DisableTools should default false")
	}
}

func TestLoadConfigDisableTools(t *testing.T) {
	t.Setenv("LOCAL_GATEWAY_AUTH_TOKEN", "test-token-16chars")
	t.Setenv("VAULTRUN_BASE_URL", "http://127.0.0.1:8080")
	t.Setenv("VAULTRUN_API_KEY", "vr_test")
	t.Setenv("LOCAL_GATEWAY_DISABLE_TOOLS", "true")
	for _, k := range []string{
		"LOCAL_GATEWAY_PORT", "LOCAL_GATEWAY_DEFAULT_MODEL", "LOCAL_GATEWAY_PROFILE",
		"LOCAL_GATEWAY_MODEL_BUDGET", "LOCAL_GATEWAY_MODEL_BALANCED", "LOCAL_GATEWAY_MODEL_QUALITY",
		"LOCAL_GATEWAY_ACTING_USER_CLAIM", "LOCAL_GATEWAY_VAULTRUN_KEY",
		"LOCAL_GATEWAY_UPSTREAM_API_KEY",
	} {
		_ = os.Unsetenv(k)
	}
	cfg, err := LoadConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.DisableTools {
		t.Fatal("expected DisableTools=true")
	}
}

func TestUpstreamAPIKeyNotInJSON(t *testing.T) {
	cfg := testConfig()
	cfg.UpstreamAPIKey = "sk-must-not-serialize"
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-must-not-serialize") {
		t.Fatalf("UpstreamAPIKey leaked in JSON: %s", raw)
	}
	if strings.Contains(string(raw), "UpstreamAPIKey") {
		t.Fatalf("UpstreamAPIKey field name present in JSON: %s", raw)
	}
}

func TestNormalizeListenAddrDefaultsToLoopback(t *testing.T) {
	cases := map[string]string{
		"8091":            "127.0.0.1:8091",
		"127.0.0.1:8091":  "127.0.0.1:8091",
		":8091":           ":8091", // explicit all-interfaces
		"0.0.0.0:8091":    "0.0.0.0:8091",
		"":                "127.0.0.1:8091",
	}
	for in, want := range cases {
		if got := normalizeListenAddr(in); got != want {
			t.Errorf("normalizeListenAddr(%q)=%q want %q", in, got, want)
		}
	}
}

func TestListenAddrExposesNonLoopback(t *testing.T) {
	if ListenAddrExposesNonLoopback("127.0.0.1:8091") {
		t.Fatal("loopback should not warn")
	}
	if ListenAddrExposesNonLoopback("localhost:8091") {
		t.Fatal("localhost should not warn")
	}
	if !ListenAddrExposesNonLoopback(":8091") {
		t.Fatal(":port should warn")
	}
	if !ListenAddrExposesNonLoopback("0.0.0.0:8091") {
		t.Fatal("0.0.0.0 should warn")
	}
}
