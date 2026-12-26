package localgateway

import (
	"fmt"
	"net/url"
	"strings"
)

// Upstream provider identifiers for LOCAL_GATEWAY_UPSTREAM_PROVIDER.
const (
	ProviderAuto      = "auto"
	ProviderOpenAI    = "openai"
	ProviderAnthropic = "anthropic"
	ProviderGemini    = "gemini"
)

// ResolveProvider returns the concrete provider for an explicit setting and
// upstream URL. explicit may be empty (treated as auto).
func ResolveProvider(explicit, upstreamURL string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(explicit))
	if p == "" {
		p = ProviderAuto
	}
	switch p {
	case ProviderOpenAI, ProviderAnthropic, ProviderGemini:
		return p, nil
	case ProviderAuto:
		return detectProvider(upstreamURL), nil
	default:
		return "", fmt.Errorf("LOCAL_GATEWAY_UPSTREAM_PROVIDER must be auto, openai, anthropic, or gemini (got %q)", explicit)
	}
}

// detectProvider infers anthropic/gemini/openai from the upstream URL host/path.
func detectProvider(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ProviderOpenAI
	}
	host := strings.ToLower(u.Hostname())
	if host == "api.anthropic.com" || strings.HasSuffix(host, ".anthropic.com") {
		return ProviderAnthropic
	}
	if host == "generativelanguage.googleapis.com" {
		path := strings.ToLower(u.Path)
		if !strings.Contains(path, "/openai") {
			return ProviderGemini
		}
	}
	return ProviderOpenAI
}

// NewUpstream builds the ChatUpstream for cfg (provider resolved via
// ResolveProvider). Config must already pass Validate.
func NewUpstream(cfg Config) ChatUpstream {
	provider, err := ResolveProvider(cfg.UpstreamProvider, cfg.UpstreamURL)
	if err != nil {
		// Validate already rejects unknown values; fall back safely.
		provider = ProviderOpenAI
	}
	switch provider {
	case ProviderAnthropic:
		return NewAnthropicUpstream(cfg.UpstreamURL, cfg.UpstreamTimeout, cfg.UpstreamAPIKey)
	case ProviderGemini:
		return NewGeminiUpstream(cfg.UpstreamURL, cfg.UpstreamTimeout, cfg.UpstreamAPIKey)
	default:
		return NewHTTPUpstream(cfg.UpstreamURL, cfg.UpstreamTimeout, cfg.UpstreamAPIKey)
	}
}
