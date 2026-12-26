package commands

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// Check statuses for vaultrun doctor.
const (
	statusPass = "PASS"
	statusWarn = "WARN"
	statusFail = "FAIL"
	statusSkip = "SKIP"
)

const (
	tlsWarnDays = 30
	tlsFailDays = 14
)

// doctorCheck is one row in the doctor report.
type doctorCheck struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	Detail     string `json:"detail,omitempty"`
	Hint       string `json:"hint,omitempty"`
	DurationMs int64  `json:"duration_ms"`
}

// doctorSummary counts outcomes.
type doctorSummary struct {
	Pass int `json:"pass"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
	Skip int `json:"skip"`
}

// doctorReport is the structured --json payload.
type doctorReport struct {
	Checks  []doctorCheck `json:"checks"`
	Summary doctorSummary `json:"summary"`
}

// errDoctorFailed is returned when any check has status FAIL (exit code 1).
var errDoctorFailed = errors.New("doctor found failures")

type doctorOptions struct {
	asJSON   bool
	insecure bool
}

// doctorEnv abstracts env/time/network so unit tests need no external services.
type doctorEnv struct {
	apiURL   string
	apiKey   string
	getenv   func(string) string
	lookup   func(string) (string, error)
	now      func() time.Time
	dial     func(network, address string, timeout time.Duration) (net.Conn, error)
	httpDo   func(req *http.Request) (*http.Response, error)
	tlsDial  func(network, addr string, cfg *tls.Config) (*tls.Conn, error)
	dockerOK func(ctx context.Context) (daemonOK bool, runtimes []string, err error)
}

func newDoctorEnv(insecure bool) *doctorEnv {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: insecure, //nolint:gosec // --insecure is an explicit operator choice
		},
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: transport}
	return &doctorEnv{
		apiURL: apiURL,
		apiKey: apiKey,
		getenv: os.Getenv,
		lookup: exec.LookPath,
		now:    time.Now,
		dial: func(network, address string, timeout time.Duration) (net.Conn, error) {
			return net.DialTimeout(network, address, timeout)
		},
		httpDo: client.Do,
		tlsDial: func(network, addr string, cfg *tls.Config) (*tls.Conn, error) {
			dialer := &net.Dialer{Timeout: 10 * time.Second}
			return tls.DialWithDialer(dialer, network, addr, cfg)
		},
		dockerOK: probeDockerDaemon,
	}
}

func newDoctorCmd() *cobra.Command {
	opts := &doctorOptions{}
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Run read-only health checks against local config and the VaultRun API",
		Long: `Probe CLI configuration, API reachability, auth providers, TLS certificates,
local Docker (when available), and optional DATABASE_URL / Redis connectivity.

All checks are strictly read-only: doctor never mutates state and never prints
API keys, passwords, DSN credentials, or tokens.

Exit status: 0 when no checks FAIL (WARN and SKIP are OK); 1 when any check fails.

Examples:
  vaultrun doctor
  vaultrun doctor --json
  vaultrun doctor --api-url https://api.example.com --insecure`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			env := newDoctorEnv(opts.insecure)
			report := runDoctor(cmd.Context(), env, opts)
			if err := writeDoctorReport(cmd.OutOrStdout(), report, opts.asJSON); err != nil {
				return err
			}
			if report.Summary.Fail > 0 {
				return errDoctorFailed
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&opts.asJSON, "json", false, "emit structured JSON instead of a human checklist")
	cmd.Flags().BoolVar(&opts.insecure, "insecure", false, "skip TLS certificate verification (still reports expiry when possible)")
	return cmd
}

func runDoctor(ctx context.Context, env *doctorEnv, opts *doctorOptions) doctorReport {
	var checks []doctorCheck

	checks = append(checks, checkConfig(env))
	checks = append(checks, checkAPIHealth(ctx, env))
	checks = append(checks, checkAuthProviders(ctx, env))
	checks = append(checks, checkTLS(env, opts))
	checks = append(checks, checkDocker(ctx, env))
	checks = append(checks, checkDatabase(env))
	checks = append(checks, checkRedis(env))
	checks = append(checks, checkEdition(ctx, env))
	checks = append(checks, checkFlowd(env))

	return doctorReport{Checks: checks, Summary: summarizeDoctor(checks)}
}

func summarizeDoctor(checks []doctorCheck) doctorSummary {
	var s doctorSummary
	for _, c := range checks {
		switch c.Status {
		case statusPass:
			s.Pass++
		case statusWarn:
			s.Warn++
		case statusFail:
			s.Fail++
		case statusSkip:
			s.Skip++
		}
	}
	return s
}

func writeDoctorReport(w io.Writer, report doctorReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}

	nameWidth := 0
	for _, c := range report.Checks {
		if len(c.Name) > nameWidth {
			nameWidth = len(c.Name)
		}
	}
	for _, c := range report.Checks {
		line := fmt.Sprintf("%-*s  %-4s  %s", nameWidth, c.Name, c.Status, c.Message)
		if c.Detail != "" {
			line += " — " + c.Detail
		}
		fmt.Fprintln(w, line)
		if c.Hint != "" && (c.Status == statusFail || c.Status == statusWarn) {
			fmt.Fprintf(w, "  ↳ %s\n", c.Hint)
		}
	}
	s := report.Summary
	fmt.Fprintf(w, "\nSummary: %d pass, %d warn, %d fail, %d skip\n", s.Pass, s.Warn, s.Fail, s.Skip)
	return nil
}

func timedCheck(name string, fn func() (status, message, detail, hint string)) doctorCheck {
	start := time.Now()
	status, message, detail, hint := fn()
	return doctorCheck{
		Name:       name,
		Status:     status,
		Message:    message,
		Detail:     detail,
		Hint:       hint,
		DurationMs: time.Since(start).Milliseconds(),
	}
}

// ── Individual checks ────────────────────────────────────────────────────────

func checkConfig(env *doctorEnv) doctorCheck {
	return timedCheck("config", func() (string, string, string, string) {
		base := strings.TrimSpace(env.apiURL)
		if base == "" {
			return statusFail, "API URL is empty", "", "Set VAULTRUN_API_URL or pass --api-url"
		}
		if _, err := url.ParseRequestURI(base); err != nil {
			return statusFail, "API URL is invalid", redactSecrets(base), "Set a full URL such as http://localhost:8080"
		}
		keySet := strings.TrimSpace(env.apiKey) != ""
		keyStatus := "unset"
		if keySet {
			keyStatus = "set (masked)"
		}
		detail := fmt.Sprintf("api_url=%s api_key=%s", redactURL(base), keyStatus)
		if !keySet {
			return statusWarn, "API key not set", detail,
				"Set VAULTRUN_API_KEY or pass --api-key for authenticated API calls"
		}
		return statusPass, "CLI config present", detail, ""
	})
}

func checkAPIHealth(ctx context.Context, env *doctorEnv) doctorCheck {
	return timedCheck("api_health", func() (string, string, string, string) {
		body, code, latency, err := doctorGET(ctx, env, "/health")
		if err != nil {
			return statusFail, "API unreachable", redactSecrets(err.Error()),
				"Confirm the API is running and --api-url / VAULTRUN_API_URL is correct"
		}
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		statusVal, _ := payload["status"].(string)
		version, _ := payload["version"].(string)
		edition, _ := payload["edition"].(string)

		detailParts := []string{fmt.Sprintf("http=%d", code), fmt.Sprintf("latency=%dms", latency.Milliseconds())}
		if version != "" {
			detailParts = append(detailParts, "version="+version)
		}
		if edition != "" {
			detailParts = append(detailParts, "edition="+edition)
		}
		if region, _ := payload["region"].(string); region != "" {
			detailParts = append(detailParts, "region="+region)
		}
		detail := strings.Join(detailParts, " ")

		switch {
		case code >= 500:
			msg := "API health degraded"
			if statusVal != "" {
				msg = "API status=" + statusVal
			}
			return statusFail, msg, detail, "Inspect API logs; /health reports dependency failures"
		case code != http.StatusOK:
			return statusWarn, fmt.Sprintf("unexpected HTTP %d", code), detail,
				"Expected 200 from GET /health"
		case statusVal != "" && statusVal != "ok":
			return statusWarn, "API status="+statusVal, detail,
				"One or more dependency checks inside /health are not ok"
		default:
			msg := "API reachable"
			if version != "" {
				msg = fmt.Sprintf("API reachable (v%s)", version)
			}
			return statusPass, msg, detail, ""
		}
	})
}

func checkAuthProviders(ctx context.Context, env *doctorEnv) doctorCheck {
	return timedCheck("auth_providers", func() (string, string, string, string) {
		body, code, _, err := doctorGET(ctx, env, "/auth/providers")
		if err != nil {
			return statusFail, "auth providers unreachable", redactSecrets(err.Error()),
				"Confirm GET /auth/providers is exposed on the API"
		}
		if code != http.StatusOK {
			return statusFail, fmt.Sprintf("HTTP %d from /auth/providers", code), "",
				"Community builds should return {\"oidc\":false,\"saml\":false}"
		}
		var providers struct {
			OIDC bool `json:"oidc"`
			SAML bool `json:"saml"`
		}
		if err := json.Unmarshal(body, &providers); err != nil {
			return statusWarn, "could not parse auth providers", "", "Response should be JSON with oidc/saml booleans"
		}
		parts := []string{"api_key=available"}
		if providers.OIDC {
			parts = append(parts, "oidc=enabled")
		} else {
			parts = append(parts, "oidc=disabled")
		}
		if providers.SAML {
			parts = append(parts, "saml=enabled")
		} else {
			parts = append(parts, "saml=disabled")
		}
		return statusPass, "auth providers reachable", strings.Join(parts, " "), ""
	})
}

func checkTLS(env *doctorEnv, opts *doctorOptions) doctorCheck {
	return timedCheck("tls", func() (string, string, string, string) {
		u, err := url.Parse(strings.TrimSpace(env.apiURL))
		if err != nil || u.Scheme == "" {
			return statusSkip, "no API URL to check", "", ""
		}
		if !strings.EqualFold(u.Scheme, "https") {
			return statusSkip, "API URL is not https", "scheme="+u.Scheme, ""
		}
		host := u.Hostname()
		port := u.Port()
		if port == "" {
			port = "443"
		}
		addr := net.JoinHostPort(host, port)

		cfg := &tls.Config{
			ServerName:         host,
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: opts.insecure, //nolint:gosec
		}
		conn, err := env.tlsDial("tcp", addr, cfg)
		if err != nil {
			hint := "Fix the certificate or pass --insecure only for trusted lab hosts"
			if opts.insecure {
				hint = "TLS handshake failed even with --insecure; check host/port reachability"
			}
			return statusFail, "TLS handshake failed", redactSecrets(err.Error()), hint
		}
		defer conn.Close()

		certs := conn.ConnectionState().PeerCertificates
		if len(certs) == 0 {
			return statusWarn, "no peer certificate presented", "", "Unexpected empty certificate chain"
		}
		leaf := certs[0]
		return classifyCertExpiry(leaf, env.now(), opts.insecure)
	})
}

func classifyCertExpiry(leaf *x509.Certificate, now time.Time, insecure bool) (status, message, detail, hint string) {
	until := leaf.NotAfter
	remaining := until.Sub(now)
	days := int(remaining.Hours() / 24)
	subject := leaf.Subject.CommonName
	if subject == "" && len(leaf.DNSNames) > 0 {
		subject = leaf.DNSNames[0]
	}
	detail = fmt.Sprintf("not_after=%s days_left=%d", until.UTC().Format(time.RFC3339), days)
	if subject != "" {
		detail = "cn=" + subject + " " + detail
	}
	if insecure {
		detail += " insecure=true"
	}

	switch {
	case now.After(until) || remaining < 0:
		return statusFail, "TLS certificate expired", detail,
			"Renew the certificate before clients refuse the connection"
	case days < tlsFailDays:
		return statusFail, fmt.Sprintf("TLS certificate expires in %d days", days), detail,
			"Renew the certificate (fail threshold: <14 days)"
	case days < tlsWarnDays:
		return statusWarn, fmt.Sprintf("TLS certificate expires in %d days", days), detail,
			"Plan renewal soon (warn threshold: <30 days)"
	default:
		msg := fmt.Sprintf("TLS certificate valid (%d days left)", days)
		if insecure {
			msg = "TLS certificate accepted with --insecure"
		}
		return statusPass, msg, detail, ""
	}
}

func checkDocker(ctx context.Context, env *doctorEnv) doctorCheck {
	return timedCheck("docker", func() (string, string, string, string) {
		if env.dockerOK == nil {
			return statusSkip, "docker probe not available", "", ""
		}
		localAPI := isLocalAPIURL(env.apiURL)
		ok, runtimes, err := env.dockerOK(ctx)
		if err != nil {
			if !localAPI {
				return statusSkip, "local Docker not reachable (remote API)", redactSecrets(err.Error()),
					"Docker is checked on the API host; this CLI host has no reachable daemon"
			}
			return statusWarn, "Docker daemon unreachable", redactSecrets(err.Error()),
				"Start Docker or set DOCKER_HOST; sandboxes need a daemon on the API host"
		}
		if !ok {
			if !localAPI {
				return statusSkip, "local Docker not checked (remote API)", "", ""
			}
			return statusWarn, "Docker daemon not available", "", "Install/start Docker for local sandbox runs"
		}
		detail := "daemon=ok"
		if len(runtimes) > 0 {
			detail += " runtimes=" + strings.Join(runtimes, ",")
		}
		hasRunsc := false
		hasRunc := false
		for _, r := range runtimes {
			lr := strings.ToLower(r)
			if lr == "runsc" || strings.HasPrefix(lr, "runsc-") {
				hasRunsc = true
			}
			if lr == "runc" || lr == "io.containerd.runc.v2" {
				hasRunc = true
			}
		}
		msg := "Docker daemon reachable"
		if hasRunsc {
			msg = "Docker daemon reachable (gVisor/runsc available)"
		} else if hasRunc {
			msg = "Docker daemon reachable (runc available)"
		} else if len(runtimes) == 0 {
			return statusWarn, msg, detail, "Could not list OCI runtimes; ensure runc or runsc is installed"
		}
		return statusPass, msg, detail, ""
	})
}

func checkDatabase(env *doctorEnv) doctorCheck {
	return timedCheck("database", func() (string, string, string, string) {
		dsn := strings.TrimSpace(env.getenv("DATABASE_URL"))
		if dsn == "" {
			return statusSkip, "DATABASE_URL not set", "",
				"Set DATABASE_URL on the VaultRun host to probe Postgres from this CLI"
		}
		addr, scheme, err := endpointFromDSN(dsn, 5432)
		safe := redactURL(dsn)
		if err != nil {
			return statusFail, "DATABASE_URL unparseable", safe, "Use a postgres:// or host:port DSN"
		}
		if err := dialReachable(env, addr); err != nil {
			return statusFail, "database unreachable", fmt.Sprintf("%s scheme=%s", safe, scheme),
				"Confirm Postgres is listening and DATABASE_URL host/port are correct"
		}
		return statusPass, "database TCP reachable", fmt.Sprintf("%s scheme=%s", safe, scheme), ""
	})
}

func checkRedis(env *doctorEnv) doctorCheck {
	return timedCheck("redis", func() (string, string, string, string) {
		raw := strings.TrimSpace(env.getenv("REDIS_URL"))
		addrEnv := strings.TrimSpace(env.getenv("REDIS_ADDR"))
		if raw == "" && addrEnv == "" {
			return statusSkip, "REDIS_URL / REDIS_ADDR not set", "",
				"Set REDIS_ADDR (or REDIS_URL) on the VaultRun host to probe Redis from this CLI"
		}
		var (
			addr  string
			safe  string
			label string
		)
		if raw != "" {
			var err error
			addr, _, err = endpointFromDSN(raw, 6379)
			safe = redactURL(raw)
			label = "REDIS_URL"
			if err != nil {
				return statusFail, "REDIS_URL unparseable", safe, "Use redis://host:port or host:port"
			}
		} else {
			addr = addrEnv
			if !strings.Contains(addr, ":") {
				addr = net.JoinHostPort(addr, "6379")
			}
			safe = addr
			label = "REDIS_ADDR"
		}
		if err := dialReachable(env, addr); err != nil {
			return statusFail, "redis unreachable", fmt.Sprintf("%s=%s", label, safe),
				"Confirm Redis is listening and the address is correct"
		}
		return statusPass, "redis TCP reachable", fmt.Sprintf("%s=%s", label, safe), ""
	})
}

func checkEdition(ctx context.Context, env *doctorEnv) doctorCheck {
	return timedCheck("edition", func() (string, string, string, string) {
		body, code, _, err := doctorGET(ctx, env, "/health")
		if err != nil {
			return statusSkip, "skipped (API unreachable)", "", ""
		}
		if code >= 500 && code != http.StatusServiceUnavailable {
			return statusSkip, "skipped (API error)", fmt.Sprintf("http=%d", code), ""
		}
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		edition, _ := payload["edition"].(string)
		if edition == "" {
			edition = "unknown"
		}
		detail := "edition=" + edition

		// Prefer /api/v1/info when an API key is configured (edition_detail / license hints).
		if strings.TrimSpace(env.apiKey) != "" {
			infoBody, infoCode, _, infoErr := doctorGET(ctx, env, "/api/v1/info")
			if infoErr == nil && infoCode == http.StatusOK {
				var info map[string]any
				_ = json.Unmarshal(infoBody, &info)
				if e, _ := info["edition"].(string); e != "" {
					edition = e
					detail = "edition=" + edition
				}
				if ed, _ := info["edition_detail"].(string); ed != "" {
					detail += " detail=" + redactSecrets(ed)
					lower := strings.ToLower(ed)
					if strings.Contains(lower, "expir") {
						return statusWarn, "Enterprise edition with expiry notice", detail,
							"Review the Enterprise license before it expires"
					}
				}
			}
		}

		switch strings.ToLower(edition) {
		case "enterprise":
			return statusPass, "Enterprise edition", detail, ""
		case "community", "unknown":
			return statusPass, "Community edition", detail, ""
		default:
			return statusPass, "edition="+edition, detail, ""
		}
	})
}

func checkFlowd(env *doctorEnv) doctorCheck {
	return timedCheck("flowd", func() (string, string, string, string) {
		enabled := env.getenv("MCP_FLOWD_ENABLED") == "true"
		flowctl := strings.TrimSpace(env.getenv("FLOWCTL_PATH"))
		if flowctl == "" {
			flowctl = "flowctl"
		}
		if !enabled && env.getenv("FLOWCTL_PATH") == "" {
			return statusSkip, "Flowd bridge not enabled", "",
				"Set MCP_FLOWD_ENABLED=true and install flowctl to use VaultRun↔Flowd MCP tools"
		}
		path, err := env.lookup(flowctl)
		if err != nil {
			status := statusWarn
			if enabled {
				status = statusFail
			}
			return status, "flowctl not found", "path="+flowctl,
				"Install flowctl from https://github.com/nickvd7/flowd (cargo install --path crates/flow-cli)"
		}
		msg := "flowctl available"
		if enabled {
			msg = "Flowd bridge enabled; flowctl found"
		}
		return statusPass, msg, "path="+path, ""
	})
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func doctorGET(ctx context.Context, env *doctorEnv, path string) ([]byte, int, time.Duration, error) {
	base := strings.TrimRight(strings.TrimSpace(env.apiURL), "/")
	if base == "" {
		return nil, 0, 0, errors.New("empty API URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, 0, 0, err
	}
	if key := strings.TrimSpace(env.apiKey); key != "" {
		req.Header.Set("X-API-Key", key)
	}
	start := time.Now()
	resp, err := env.httpDo(req)
	latency := time.Since(start)
	if err != nil {
		return nil, 0, latency, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, latency, err
	}
	return body, resp.StatusCode, latency, nil
}

func dialReachable(env *doctorEnv, addr string) error {
	conn, err := env.dial("tcp", addr, 3*time.Second)
	if err != nil {
		return err
	}
	return conn.Close()
}

func endpointFromDSN(raw string, defaultPort int) (addr, scheme string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", errors.New("empty DSN")
	}
	// host:port without scheme
	if !strings.Contains(raw, "://") {
		host, port, splitErr := net.SplitHostPort(raw)
		if splitErr != nil {
			return net.JoinHostPort(raw, fmt.Sprintf("%d", defaultPort)), "tcp", nil
		}
		return net.JoinHostPort(host, port), "tcp", nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", err
	}
	host := u.Hostname()
	if host == "" {
		return "", "", errors.New("DSN missing host")
	}
	port := u.Port()
	if port == "" {
		port = fmt.Sprintf("%d", defaultPort)
	}
	return net.JoinHostPort(host, port), u.Scheme, nil
}

func isLocalAPIURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return true
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0":
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// redactURL strips userinfo from URLs and masks password-looking query values.
func redactURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return redactSecrets(raw)
	}
	var userinfo string
	if u.User != nil {
		if _, hasPass := u.User.Password(); hasPass {
			userinfo = u.User.Username() + ":***@"
		} else if u.User.Username() != "" {
			userinfo = u.User.Username() + "@"
		}
	}
	q := u.Query()
	for _, key := range []string{"password", "pass", "pwd", "token", "api_key", "apikey", "secret"} {
		if q.Has(key) {
			q.Set(key, "***")
		}
	}
	// Build manually so "***" is not percent-encoded by url.URL.String().
	host := u.Host
	path := u.EscapedPath()
	if path == "" && u.Opaque != "" {
		path = u.Opaque
	}
	out := u.Scheme + "://" + userinfo + host + path
	if enc := q.Encode(); enc != "" {
		// q.Encode percent-encodes "***" → "%2A%2A%2A"; restore literals.
		enc = strings.ReplaceAll(enc, "%2A%2A%2A", "***")
		out += "?" + enc
	}
	if u.Fragment != "" {
		out += "#" + u.Fragment
	}
	return out
}

// redactSecrets removes common secret patterns from free-form error strings.
func redactSecrets(s string) string {
	if s == "" {
		return s
	}
	out := s
	// postgres://user:password@host → postgres://user:***@host
	out = redactUserinfo(out)
	// bare password=... / token=... fragments
	for _, key := range []string{"password", "passwd", "pwd", "token", "api_key", "apikey", "secret", "authorization"} {
		out = maskKeyValue(out, key)
	}
	// VaultRun API keys
	out = maskPrefix(out, "vr_")
	return out
}

func redactUserinfo(s string) string {
	// Match scheme://user:pass@host
	const sep = "://"
	out := s
	for {
		i := strings.Index(out, sep)
		if i < 0 {
			break
		}
		rest := out[i+len(sep):]
		at := strings.Index(rest, "@")
		if at < 0 {
			break
		}
		userinfo := rest[:at]
		if colon := strings.Index(userinfo, ":"); colon >= 0 {
			redacted := userinfo[:colon+1] + "***"
			out = out[:i+len(sep)] + redacted + rest[at:]
			// continue scanning after this host
			next := i + len(sep) + len(redacted) + 1
			if next >= len(out) {
				break
			}
			prefix := out[:next]
			suffix := redactUserinfo(out[next:])
			return prefix + suffix
		}
		break
	}
	return out
}

func maskKeyValue(s, key string) string {
	lower := strings.ToLower(s)
	keyLower := strings.ToLower(key)
	var b strings.Builder
	i := 0
	for i < len(s) {
		idx := strings.Index(lower[i:], keyLower+"=")
		if idx < 0 {
			b.WriteString(s[i:])
			break
		}
		idx += i
		b.WriteString(s[i:idx])
		b.WriteString(s[idx : idx+len(key)+1]) // keep original key casing + '='
		j := idx + len(key) + 1
		for j < len(s) && s[j] != ' ' && s[j] != '&' && s[j] != ';' && s[j] != '"' && s[j] != '\'' {
			j++
		}
		b.WriteString("***")
		i = j
	}
	return b.String()
}

func maskPrefix(s, prefix string) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		idx := strings.Index(s[i:], prefix)
		if idx < 0 {
			b.WriteString(s[i:])
			break
		}
		idx += i
		b.WriteString(s[i:idx])
		b.WriteString(prefix + "***")
		j := idx + len(prefix)
		for j < len(s) && isSecretChar(s[j]) {
			j++
		}
		i = j
	}
	return b.String()
}

func isSecretChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
}

// probeDockerDaemon talks to the local Docker Engine API without pulling images
// or creating containers. Returns available OCI runtime names when the daemon
// answers Info.
func probeDockerDaemon(ctx context.Context) (bool, []string, error) {
	host := os.Getenv("DOCKER_HOST")
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	if strings.HasPrefix(host, "unix://") {
		sock := strings.TrimPrefix(host, "unix://")
		if _, err := os.Stat(sock); err != nil {
			return false, nil, fmt.Errorf("docker socket %s: %w", sock, err)
		}
	}

	// Prefer the docker CLI when present — avoids importing the Engine SDK into
	// the doctor path and keeps the check read-only (info only).
	dockerBin, err := exec.LookPath("docker")
	if err != nil {
		return false, nil, err
	}
	cmd := exec.CommandContext(ctx, dockerBin, "info", "--format", "{{json .Runtimes}}")
	cmd.Env = os.Environ()
	out, err := cmd.Output()
	if err != nil {
		return false, nil, err
	}
	runtimes := parseDockerRuntimesJSON(strings.TrimSpace(string(out)))
	if len(runtimes) == 0 {
		// Fallback: also try listing default names via docker info text.
		cmd2 := exec.CommandContext(ctx, dockerBin, "info")
		cmd2.Env = os.Environ()
		text, err2 := cmd2.Output()
		if err2 != nil {
			return true, nil, nil
		}
		runtimes = parseDockerRuntimesText(string(text))
	}
	return true, runtimes, nil
}

func parseDockerRuntimesJSON(raw string) []string {
	if raw == "" || raw == "null" {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil
	}
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	return names
}

func parseDockerRuntimesText(text string) []string {
	var names []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "Runtimes:") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "Runtimes:"))
		for _, part := range strings.Fields(rest) {
			names = append(names, part)
		}
	}
	// Also detect Default Runtime
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Default Runtime:") {
			def := strings.TrimSpace(strings.TrimPrefix(line, "Default Runtime:"))
			if def != "" {
				found := false
				for _, n := range names {
					if n == def {
						found = true
						break
					}
				}
				if !found {
					names = append(names, def)
				}
			}
		}
	}
	return names
}
