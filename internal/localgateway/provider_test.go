package localgateway

import (
	"testing"
	"time"
)

func TestResolveProviderExplicit(t *testing.T) {
	cases := []struct {
		explicit string
		want     string
		wantErr  bool
	}{
		{"", ProviderOpenAI, false}, // auto + default ollama URL below
		{"auto", ProviderOpenAI, false},
		{"openai", ProviderOpenAI, false},
		{"anthropic", ProviderAnthropic, false},
		{"gemini", ProviderGemini, false},
		{"ANTHROPIC", ProviderAnthropic, false},
		{"bogus", "", true},
		{"claude", "", true},
	}
	for _, tc := range cases {
		got, err := ResolveProvider(tc.explicit, "http://127.0.0.1:11434")
		if tc.wantErr {
			if err == nil {
				t.Errorf("ResolveProvider(%q) = %q, want error", tc.explicit, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ResolveProvider(%q) err=%v", tc.explicit, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ResolveProvider(%q)=%q want %q", tc.explicit, got, tc.want)
		}
	}
}

func TestDetectProviderAuto(t *testing.T) {
	cases := []struct {
		url  string
		want string
	}{
		{"http://127.0.0.1:11434", ProviderOpenAI},
		{"https://api.openai.com/v1", ProviderOpenAI},
		{"https://openrouter.ai/api/v1", ProviderOpenAI},
		{"https://api.moonshot.ai/v1", ProviderOpenAI},
		{"https://api.x.ai/v1", ProviderOpenAI},
		{"https://api.anthropic.com", ProviderAnthropic},
		{"https://api.anthropic.com/v1", ProviderAnthropic},
		{"https://claude.anthropic.com", ProviderAnthropic},
		{"https://generativelanguage.googleapis.com", ProviderGemini},
		{"https://generativelanguage.googleapis.com/v1beta", ProviderGemini},
		{"https://generativelanguage.googleapis.com/v1beta/openai", ProviderOpenAI},
		{"https://generativelanguage.googleapis.com/openai/v1", ProviderOpenAI},
	}
	for _, tc := range cases {
		got, err := ResolveProvider("auto", tc.url)
		if err != nil {
			t.Fatalf("url %q: %v", tc.url, err)
		}
		if got != tc.want {
			t.Errorf("auto detect %q = %q want %q", tc.url, got, tc.want)
		}
	}
}

func TestNewUpstreamSelectsAdapters(t *testing.T) {
	cfg := testConfig()
	cfg.UpstreamTimeout = 5 * time.Second

	cfg.UpstreamProvider = ProviderOpenAI
	if _, ok := NewUpstream(cfg).(*HTTPUpstream); !ok {
		t.Fatal("expected HTTPUpstream for openai")
	}

	cfg.UpstreamProvider = ProviderAnthropic
	cfg.UpstreamURL = "https://api.anthropic.com"
	if _, ok := NewUpstream(cfg).(*AnthropicUpstream); !ok {
		t.Fatal("expected AnthropicUpstream")
	}

	cfg.UpstreamProvider = ProviderGemini
	cfg.UpstreamURL = "https://generativelanguage.googleapis.com"
	if _, ok := NewUpstream(cfg).(*GeminiUpstream); !ok {
		t.Fatal("expected GeminiUpstream")
	}

	cfg.UpstreamProvider = ProviderAuto
	cfg.UpstreamURL = "https://api.anthropic.com/v1"
	if _, ok := NewUpstream(cfg).(*AnthropicUpstream); !ok {
		t.Fatal("auto anthropic host should select AnthropicUpstream")
	}
}

func TestConfigRejectsUnknownProvider(t *testing.T) {
	cfg := testConfig()
	cfg.UpstreamProvider = "cohere"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for unknown provider")
	}
}
