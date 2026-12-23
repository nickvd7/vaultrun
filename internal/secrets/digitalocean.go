package secrets

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nickvd7/vaultrun/internal/httputil"
)

// doAPIBase is the DigitalOcean API. Tests point it at httptest.
var doAPIBase = "https://api.digitalocean.com"

// DOConfig reads DigitalOcean Secrets Manager. The token needs only secret:read.
type DOConfig struct {
	Token  string
	Region string
	Prefix string
	Field  string
}

// DOProvider fetches secrets from DigitalOcean Secrets Manager.
type DOProvider struct {
	token  string
	region string
	prefix string
	field  string
	client *http.Client
	base   string
}

func NewDOProvider(cfg DOConfig) *DOProvider {
	return &DOProvider{
		token:  cfg.Token,
		region: cfg.Region,
		prefix: cfg.Prefix,
		field:  cfg.Field,
		client: httputil.NoRedirectClient(10 * time.Second),
		base:   doAPIBase,
	}
}

func (p *DOProvider) Name() string { return "digitalocean" }

func (p *DOProvider) GetSecret(ctx context.Context, name string) (string, error) {
	if err := validateSecretName(name); err != nil {
		return "", err
	}
	if p.token == "" {
		return "", fmt.Errorf("digitalocean: DIGITALOCEAN_TOKEN is required")
	}
	if p.region == "" {
		return "", fmt.Errorf("digitalocean: SECRETS_DO_REGION is required")
	}
	secretName := p.prefix + name
	u := strings.TrimRight(p.base, "/") + "/v2/security/secrets/" + escapeSecretPath(secretName) +
		"?region=" + url.QueryEscape(p.region)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", fmt.Errorf("digitalocean: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("digitalocean: request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound {
		return "", &NotFoundError{Name: name}
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("digitalocean: unexpected status %d for secret %q", resp.StatusCode, name)
	}
	var result struct {
		Values map[string]string `json:"values"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("digitalocean: decode response: %w", err)
	}
	if len(result.Values) == 0 {
		return "", fmt.Errorf("digitalocean: secret %q has no values", name)
	}
	field := p.field
	if field == "" {
		field = "value"
	}
	if v, ok := result.Values[field]; ok {
		return v, nil
	}
	if p.field == "" {
		if v, ok := result.Values[name]; ok {
			return v, nil
		}
		if len(result.Values) == 1 {
			for _, v := range result.Values {
				return v, nil
			}
		}
	}
	return "", fmt.Errorf("digitalocean: secret %q exists but has no %q field", name, field)
}

// escapeSecretPath encodes each path segment and keeps slashes in a prefix
// such as "vaultrun/".
func escapeSecretPath(name string) string {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}
