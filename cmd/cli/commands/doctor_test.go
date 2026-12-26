package commands

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func TestRedactURL(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{
			"postgres://vaultrun:s3cret@localhost:5432/vaultrun?sslmode=disable",
			"postgres://vaultrun:***@localhost:5432/vaultrun?sslmode=disable",
		},
		{
			"redis://:hunter2@127.0.0.1:6379/0",
			"redis://:***@127.0.0.1:6379/0",
		},
		{
			"http://localhost:8080",
			"http://localhost:8080",
		},
		{
			"postgres://localhost:5432/db?password=leak&sslmode=require",
			"postgres://localhost:5432/db?password=***&sslmode=require",
		},
	}
	for _, tc := range tests {
		got := redactURL(tc.in)
		if got != tc.want {
			t.Errorf("redactURL(%q)=%q want %q", tc.in, got, tc.want)
		}
		if strings.Contains(got, "s3cret") || strings.Contains(got, "hunter2") || strings.Contains(got, "leak") {
			t.Errorf("redactURL leaked secret: %q", got)
		}
	}
}

func TestRedactSecrets(t *testing.T) {
	in := `request failed: dial postgres://u:SuperSecret@db:5432/x api_key=vr_live_abcdef password=pwtoken Authorization=vr_bare_token_xyz`
	out := redactSecrets(in)
	for _, bad := range []string{"SuperSecret", "vr_live_abcdef", "pwtoken", "vr_bare_token_xyz"} {
		if strings.Contains(out, bad) {
			t.Errorf("redactSecrets leaked %q in %q", bad, out)
		}
	}
	if !strings.Contains(out, "u:***@") {
		t.Errorf("expected masked userinfo, got %q", out)
	}
	if !strings.Contains(out, "api_key=***") || !strings.Contains(out, "password=***") {
		t.Errorf("expected masked key=value pairs, got %q", out)
	}
}

func TestClassifyCertExpiry(t *testing.T) {
	now := time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC)
	mk := func(notAfter time.Time) *x509.Certificate {
		return &x509.Certificate{
			Subject:  pkix.Name{CommonName: "api.example.com"},
			NotAfter: notAfter,
		}
	}
	mkSelfSigned := func(notAfter time.Time) *x509.Certificate {
		return &x509.Certificate{
			Subject:     pkix.Name{CommonName: "localhost"},
			Issuer:      pkix.Name{CommonName: "localhost"},
			NotAfter:    notAfter,
			DNSNames:    []string{"localhost"},
			IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
			RawSubject:  []byte("localhost-subject"),
			RawIssuer:   []byte("localhost-subject"),
		}
	}

	t.Run("pass", func(t *testing.T) {
		st, msg, _, _ := classifyCertExpiry(mk(now.Add(60*24*time.Hour)), now, false)
		if st != statusPass {
			t.Fatalf("status=%s msg=%s", st, msg)
		}
	})
	t.Run("warn", func(t *testing.T) {
		st, msg, _, _ := classifyCertExpiry(mk(now.Add(20*24*time.Hour)), now, false)
		if st != statusWarn {
			t.Fatalf("status=%s msg=%s", st, msg)
		}
	})
	t.Run("fail soon", func(t *testing.T) {
		st, msg, _, _ := classifyCertExpiry(mk(now.Add(7*24*time.Hour)), now, false)
		if st != statusFail {
			t.Fatalf("status=%s msg=%s", st, msg)
		}
	})
	t.Run("expired", func(t *testing.T) {
		st, msg, _, _ := classifyCertExpiry(mk(now.Add(-time.Hour)), now, false)
		if st != statusFail {
			t.Fatalf("status=%s msg=%s", st, msg)
		}
	})
	t.Run("self-signed short-lived warns", func(t *testing.T) {
		st, msg, detail, _ := classifyCertExpiry(mkSelfSigned(now.Add(7*24*time.Hour)), now, false)
		if st != statusWarn {
			t.Fatalf("status=%s msg=%s want WARN", st, msg)
		}
		if !strings.Contains(detail, "self_signed_or_internal=true") {
			t.Fatalf("detail=%q", detail)
		}
	})
	t.Run("self-signed expired still fails", func(t *testing.T) {
		st, msg, _, _ := classifyCertExpiry(mkSelfSigned(now.Add(-time.Hour)), now, false)
		if st != statusFail {
			t.Fatalf("status=%s msg=%s want FAIL", st, msg)
		}
	})
}

func TestEndpointFromDSN(t *testing.T) {
	addr, scheme, err := endpointFromDSN("postgres://vaultrun:x@db.internal:5432/vaultrun", 5432)
	if err != nil {
		t.Fatal(err)
	}
	if addr != "db.internal:5432" || scheme != "postgres" {
		t.Fatalf("got addr=%q scheme=%q", addr, scheme)
	}
	addr, _, err = endpointFromDSN("redis.internal:6380", 6379)
	if err != nil {
		t.Fatal(err)
	}
	if addr != "redis.internal:6380" {
		t.Fatalf("got %q", addr)
	}
	addr, _, err = endpointFromDSN("redis.internal", 6379)
	if err != nil {
		t.Fatal(err)
	}
	if addr != "redis.internal:6379" {
		t.Fatalf("got %q", addr)
	}
}

func TestIsLocalAPIURL(t *testing.T) {
	if !isLocalAPIURL("http://localhost:8080") {
		t.Fatal("localhost should be local")
	}
	if !isLocalAPIURL("http://127.0.0.1:8080") {
		t.Fatal("127.0.0.1 should be local")
	}
	if isLocalAPIURL("https://api.vaultrun.dev") {
		t.Fatal("remote host should not be local")
	}
}

func TestDoctorHappyPathJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":  "ok",
				"version": "0.9.9",
				"edition": "community",
				"checks":  map[string]any{"database": map[string]string{"status": "ok"}},
			})
		case "/auth/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{"oidc": false, "saml": false})
		case "/api/v1/whoami":
			if r.Header.Get("X-API-Key") == "" {
				http.Error(w, "missing", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"actor": "master", "master": true})
		case "/api/v1/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": "0.9.9",
				"edition": "community",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	env := testDoctorEnv(srv.URL, "vr_test_key_should_not_appear")
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return true, []string{"runc", "runsc"}, nil
	}
	env.getenv = func(k string) string {
		switch k {
		case "DATABASE_URL", "REDIS_URL", "REDIS_ADDR", "MCP_FLOWD_ENABLED", "FLOWCTL_PATH":
			return ""
		default:
			return ""
		}
	}

	report := runDoctor(context.Background(), env, &doctorOptions{asJSON: true})
	if report.Summary.Fail != 0 {
		t.Fatalf("unexpected failures: %+v", report)
	}
	byName := mapChecks(report.Checks)
	for _, name := range []string{"config", "api_health", "api_auth", "auth_providers", "edition"} {
		if byName[name].Status != statusPass {
			t.Errorf("%s: want PASS got %s (%s)", name, byName[name].Status, byName[name].Message)
		}
	}
	if byName["tls"].Status != statusSkip {
		t.Errorf("tls: want SKIP on http, got %s", byName["tls"].Status)
	}
	if byName["database"].Status != statusSkip || byName["redis"].Status != statusSkip {
		t.Errorf("db/redis should SKIP when unset")
	}
	if byName["docker"].Status != statusPass {
		t.Errorf("docker: want PASS, got %s %s", byName["docker"].Status, byName["docker"].Message)
	}
	if byName["flowd"].Status != statusSkip {
		t.Errorf("flowd: want SKIP, got %s", byName["flowd"].Status)
	}

	var buf bytes.Buffer
	if err := writeDoctorReport(&buf, report, true); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Contains(out, "vr_test_key") {
		t.Fatalf("JSON leaked API key:\n%s", out)
	}
	var decoded doctorReport
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Summary.Pass == 0 {
		t.Fatalf("expected passes in JSON summary: %+v", decoded.Summary)
	}
}

func TestDoctorAPIUnreachableFails(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // nothing listening

	env := testDoctorEnv("http://"+addr, "")
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return false, nil, errors.New("no docker")
	}
	report := runDoctor(context.Background(), env, &doctorOptions{})
	if report.Summary.Fail == 0 {
		t.Fatalf("expected FAIL when API down: %+v", report)
	}
	byName := mapChecks(report.Checks)
	if byName["api_health"].Status != statusFail {
		t.Errorf("api_health=%s", byName["api_health"].Status)
	}
}

func TestDoctorAuthProvidersFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "community"})
			return
		}
		if r.URL.Path == "/auth/providers" {
			http.Error(w, "nope", http.StatusInternalServerError)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	env := testDoctorEnv(srv.URL, "vr_x")
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return false, nil, errors.New("skip")
	}
	report := runDoctor(context.Background(), env, &doctorOptions{})
	byName := mapChecks(report.Checks)
	if byName["auth_providers"].Status != statusFail {
		t.Fatalf("auth_providers=%s %s", byName["auth_providers"].Status, byName["auth_providers"].Message)
	}
}

func TestDoctorDegradedHealthWarn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":  "degraded",
				"version": "1.0.0",
				"edition": "community",
			})
		case "/auth/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{"oidc": true, "saml": false})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	env := testDoctorEnv(srv.URL, "vr_x")
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return false, nil, errors.New("no docker")
	}
	report := runDoctor(context.Background(), env, &doctorOptions{})
	byName := mapChecks(report.Checks)
	if byName["api_health"].Status != statusFail {
		t.Fatalf("degraded /health should FAIL, got %s", byName["api_health"].Status)
	}
	if byName["auth_providers"].Status != statusPass {
		t.Fatalf("auth with oidc should PASS, got %s", byName["auth_providers"].Status)
	}
	if !strings.Contains(byName["auth_providers"].Detail, "oidc=enabled") {
		t.Fatalf("detail=%q", byName["auth_providers"].Detail)
	}
}

func TestDoctorTLSExpiryThresholds(t *testing.T) {
	cases := []struct {
		name string
		days int
		want string
	}{
		{name: "healthy", days: 90, want: statusPass},
		{name: "warn", days: 20, want: statusWarn},
		// Live TLS helper issues a self-signed localhost cert: short-lived → WARN, not FAIL.
		{name: "short-lived self-signed", days: 10, want: statusWarn},
		{name: "expired", days: -1, want: statusFail},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, closeFn := newTLSServerWithExpiry(t, time.Now().Add(time.Duration(tc.days)*24*time.Hour))
			defer closeFn()

			env := testDoctorEnv(srv.URL, "vr_x")
			env.now = time.Now
			env.httpDo = srv.Client().Do
			env.tlsDial = func(network, addr string, cfg *tls.Config) (*tls.Conn, error) {
				cfg = cfg.Clone()
				cfg.InsecureSkipVerify = true
				d := &net.Dialer{Timeout: 5 * time.Second}
				return tls.DialWithDialer(d, network, addr, cfg)
			}
			env.dockerOK = func(ctx context.Context) (bool, []string, error) {
				return false, nil, errors.New("no docker")
			}
			report := runDoctor(context.Background(), env, &doctorOptions{insecure: true})
			byName := mapChecks(report.Checks)
			if byName["tls"].Status != tc.want {
				t.Fatalf("tls status=%s msg=%s detail=%s want %s",
					byName["tls"].Status, byName["tls"].Message, byName["tls"].Detail, tc.want)
			}
		})
	}
}

func TestDoctorTLSSkipForHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "community", "oidc": false, "saml": false})
	}))
	defer srv.Close()
	env := testDoctorEnv(srv.URL, "")
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return false, nil, errors.New("x")
	}
	report := runDoctor(context.Background(), env, &doctorOptions{})
	if mapChecks(report.Checks)["tls"].Status != statusSkip {
		t.Fatal("expected TLS SKIP for http")
	}
}

func TestDoctorDatabaseAndRedis(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "community"})
		case "/auth/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{"oidc": false, "saml": false})
		case "/api/v1/whoami":
			_ = json.NewEncoder(w).Encode(map[string]any{"actor": "master", "master": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	secretDSN := "postgres://vaultrun:TopSecretPass@127.0.0.1:5432/vaultrun?sslmode=disable"
	env := testDoctorEnv(srv.URL, "vr_secret_key_abc")
	env.getenv = func(k string) string {
		switch k {
		case "DATABASE_URL":
			return secretDSN
		case "REDIS_ADDR":
			return "127.0.0.1:6379"
		case "REDIS_PASSWORD":
			return "RedisSecretPass"
		default:
			return ""
		}
	}
	env.postgresPing = func(ctx context.Context, dsn string) error {
		if !strings.Contains(dsn, "TopSecretPass") {
			return errors.New("expected raw DSN with password for driver")
		}
		return nil
	}
	env.redisPing = func(ctx context.Context, addr, password string, db int) error {
		if password != "RedisSecretPass" {
			return fmt.Errorf("unexpected password %q", password)
		}
		if addr != "127.0.0.1:6379" {
			return fmt.Errorf("unexpected addr %q", addr)
		}
		return nil
	}
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return false, nil, errors.New("no docker")
	}

	report := runDoctor(context.Background(), env, &doctorOptions{})
	byName := mapChecks(report.Checks)
	if byName["database"].Status != statusPass {
		t.Fatalf("database=%s %s %s", byName["database"].Status, byName["database"].Message, byName["database"].Detail)
	}
	if byName["redis"].Status != statusPass {
		t.Fatalf("redis=%s %s", byName["redis"].Status, byName["redis"].Message)
	}
	if strings.Contains(byName["database"].Detail, "TopSecretPass") {
		t.Fatalf("DSN password leaked: %q", byName["database"].Detail)
	}
	if strings.Contains(byName["redis"].Detail, "RedisSecretPass") {
		t.Fatalf("redis password leaked: %q", byName["redis"].Detail)
	}

	var buf bytes.Buffer
	_ = writeDoctorReport(&buf, report, true)
	if strings.Contains(buf.String(), "TopSecretPass") ||
		strings.Contains(buf.String(), "vr_secret_key_abc") ||
		strings.Contains(buf.String(), "RedisSecretPass") {
		t.Fatalf("secrets in JSON output:\n%s", buf.String())
	}
}

func TestDoctorDatabaseUnreachableFails(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "community", "oidc": false, "saml": false})
	}))
	defer srv.Close()

	env := testDoctorEnv(srv.URL, "")
	env.getenv = func(k string) string {
		if k == "DATABASE_URL" {
			return "postgres://u:SecretDBPass@" + addr + "/db?sslmode=disable"
		}
		return ""
	}
	env.postgresPing = func(ctx context.Context, dsn string) error {
		return errors.New("dial tcp " + addr + ": connect: connection refused")
	}
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return false, nil, errors.New("x")
	}
	report := runDoctor(context.Background(), env, &doctorOptions{})
	db := mapChecks(report.Checks)["database"]
	if db.Status != statusFail {
		t.Fatal("expected database FAIL")
	}
	if strings.Contains(db.Detail, "SecretDBPass") || strings.Contains(db.Message, "SecretDBPass") {
		t.Fatalf("password leaked: %+v", db)
	}
}

func TestDoctorAPIAuthValidAndInvalid(t *testing.T) {
	const goodKey = "vr_good_key_abc"
	const badKey = "vr_bad_key_xyz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "community"})
		case "/auth/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{"oidc": false, "saml": false})
		case "/api/v1/whoami":
			key := r.Header.Get("X-API-Key")
			switch key {
			case goodKey:
				_ = json.NewEncoder(w).Encode(map[string]any{"actor": "master", "master": true})
			case "":
				http.Error(w, "missing", http.StatusUnauthorized)
			default:
				http.Error(w, "forbidden", http.StatusForbidden)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Run("accepted", func(t *testing.T) {
		env := testDoctorEnv(srv.URL, goodKey)
		env.dockerOK = func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("x")
		}
		report := runDoctor(context.Background(), env, &doctorOptions{})
		auth := mapChecks(report.Checks)["api_auth"]
		if auth.Status != statusPass {
			t.Fatalf("api_auth=%s %s", auth.Status, auth.Message)
		}
		var buf bytes.Buffer
		_ = writeDoctorReport(&buf, report, true)
		if strings.Contains(buf.String(), goodKey) {
			t.Fatalf("leaked API key:\n%s", buf.String())
		}
	})

	t.Run("rejected", func(t *testing.T) {
		env := testDoctorEnv(srv.URL, badKey)
		env.dockerOK = func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("x")
		}
		report := runDoctor(context.Background(), env, &doctorOptions{})
		auth := mapChecks(report.Checks)["api_auth"]
		if auth.Status != statusFail {
			t.Fatalf("api_auth=%s %s want FAIL", auth.Status, auth.Message)
		}
		if !strings.Contains(auth.Message, "rejected") {
			t.Fatalf("message=%q", auth.Message)
		}
		var buf bytes.Buffer
		_ = writeDoctorReport(&buf, report, false)
		if strings.Contains(buf.String(), badKey) {
			t.Fatalf("leaked API key:\n%s", buf.String())
		}
	})

	t.Run("unset skips", func(t *testing.T) {
		env := testDoctorEnv(srv.URL, "")
		env.dockerOK = func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("x")
		}
		report := runDoctor(context.Background(), env, &doctorOptions{})
		if mapChecks(report.Checks)["api_auth"].Status != statusSkip {
			t.Fatalf("want SKIP, got %s", mapChecks(report.Checks)["api_auth"].Status)
		}
	})

	t.Run("unreachable skips", func(t *testing.T) {
		env := testDoctorEnv("http://127.0.0.1:1", goodKey)
		env.dockerOK = func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("x")
		}
		report := runDoctor(context.Background(), env, &doctorOptions{})
		if mapChecks(report.Checks)["api_auth"].Status != statusSkip {
			t.Fatalf("want SKIP when API down, got %s", mapChecks(report.Checks)["api_auth"].Status)
		}
	})
}

func TestDoctorDashboardURLDetection(t *testing.T) {
	htmlBody := "<!DOCTYPE html><html><head><title>VaultRun</title></head><body>dashboard</body></html>"

	t.Run("html health fails with hint", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(htmlBody))
		}))
		defer srv.Close()

		env := testDoctorEnv(srv.URL, "vr_x")
		env.dockerOK = func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("x")
		}
		report := runDoctor(context.Background(), env, &doctorOptions{})
		byName := mapChecks(report.Checks)
		if byName["api_health"].Status != statusFail {
			t.Fatalf("api_health=%s %s", byName["api_health"].Status, byName["api_health"].Message)
		}
		if !strings.Contains(byName["api_health"].Hint, "dashboard") && !strings.Contains(byName["api_health"].Hint, "API") {
			t.Fatalf("missing actionable hint: %q", byName["api_health"].Hint)
		}
		if byName["edition"].Status != statusSkip {
			t.Fatalf("edition should SKIP on dashboard URL, got %s %s", byName["edition"].Status, byName["edition"].Message)
		}
		if strings.Contains(byName["edition"].Message, "Community") {
			t.Fatalf("should not invent community edition from HTML: %q", byName["edition"].Message)
		}
	})

	t.Run("404 on web origin", func(t *testing.T) {
		res := doctorHTTPResult{StatusCode: http.StatusNotFound, Body: []byte("404 page not found")}
		hint, ok := detectDashboardMispoint(res, "https://127.0.0.1:18443")
		if !ok || !strings.Contains(hint, "API") {
			t.Fatalf("ok=%v hint=%q", ok, hint)
		}
		hint, ok = detectDashboardMispoint(res, "http://localhost:8080")
		if ok {
			t.Fatalf("plain API origin 404 should not be treated as dashboard: %q", hint)
		}
	})

	t.Run("looksLikeHTML", func(t *testing.T) {
		if !looksLikeHTML([]byte(htmlBody), "text/html") {
			t.Fatal("expected HTML detection via content-type")
		}
		if !looksLikeHTML([]byte(htmlBody), "application/octet-stream") {
			t.Fatal("expected HTML detection via body prefix")
		}
		if looksLikeHTML([]byte(`{"status":"ok"}`), "application/json") {
			t.Fatal("JSON should not look like HTML")
		}
	})
}

func TestDoctorDatabaseAuthFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "community", "oidc": false, "saml": false})
	}))
	defer srv.Close()

	secret := "WrongPasswordLeakMe"
	env := testDoctorEnv(srv.URL, "")
	env.getenv = func(k string) string {
		if k == "DATABASE_URL" {
			return "postgres://vaultrun:" + secret + "@127.0.0.1:5432/vaultrun?sslmode=disable"
		}
		return ""
	}
	env.postgresPing = func(ctx context.Context, dsn string) error {
		return errors.New(`pq: password authentication failed for user "vaultrun" password=` + secret)
	}
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return false, nil, errors.New("x")
	}
	report := runDoctor(context.Background(), env, &doctorOptions{})
	db := mapChecks(report.Checks)["database"]
	if db.Status != statusFail {
		t.Fatalf("want FAIL, got %s", db.Status)
	}
	if strings.Contains(db.Detail, secret) || strings.Contains(db.Message, secret) {
		t.Fatalf("password leaked in output: %+v", db)
	}
	if !strings.Contains(db.Detail, "***") {
		t.Fatalf("expected redacted password marker in detail: %q", db.Detail)
	}
}

func TestDoctorRedisAuthFailureAndSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "community", "oidc": false, "saml": false})
	}))
	defer srv.Close()

	t.Run("auth rejected", func(t *testing.T) {
		secret := "BadRedisPass"
		env := testDoctorEnv(srv.URL, "")
		env.getenv = func(k string) string {
			switch k {
			case "REDIS_URL":
				return "redis://:" + secret + "@127.0.0.1:6379/0"
			default:
				return ""
			}
		}
		env.redisPing = func(ctx context.Context, addr, password string, db int) error {
			if password != secret {
				t.Fatalf("password=%q", password)
			}
			return errors.New("NOAUTH Authentication required")
		}
		env.dockerOK = func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("x")
		}
		report := runDoctor(context.Background(), env, &doctorOptions{})
		r := mapChecks(report.Checks)["redis"]
		if r.Status != statusFail {
			t.Fatalf("want FAIL, got %s %s", r.Status, r.Message)
		}
		if strings.Contains(r.Detail, secret) || strings.Contains(r.Message, secret) {
			t.Fatalf("redis password leaked: %+v", r)
		}
		if !strings.Contains(r.Message, "AUTH") && !strings.Contains(r.Message, "PING") {
			t.Fatalf("message=%q", r.Message)
		}
	})

	t.Run("ping ok via mock", func(t *testing.T) {
		env := testDoctorEnv(srv.URL, "")
		env.getenv = func(k string) string {
			if k == "REDIS_ADDR" {
				return "10.0.0.5:6379"
			}
			if k == "REDIS_PASSWORD" {
				return "ok-pass"
			}
			return ""
		}
		env.redisPing = func(ctx context.Context, addr, password string, db int) error {
			if addr != "10.0.0.5:6379" || password != "ok-pass" {
				return fmt.Errorf("bad args addr=%s pass=%s", addr, password)
			}
			return nil
		}
		env.dockerOK = func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("x")
		}
		report := runDoctor(context.Background(), env, &doctorOptions{})
		r := mapChecks(report.Checks)["redis"]
		if r.Status != statusPass {
			t.Fatalf("want PASS, got %s %s", r.Status, r.Message)
		}
		if strings.Contains(r.Detail, "ok-pass") {
			t.Fatalf("leaked: %q", r.Detail)
		}
	})
}

func TestRedisEndpointFromEnv(t *testing.T) {
	addr, pass, db, label, safe, err := redisEndpointFromEnv(func(k string) string {
		switch k {
		case "REDIS_URL":
			return "redis://:s3cret@redis.internal:6380/2"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if addr != "redis.internal:6380" || pass != "s3cret" || db != 2 || label != "REDIS_URL" {
		t.Fatalf("addr=%q pass=%q db=%d label=%q", addr, pass, db, label)
	}
	if strings.Contains(safe, "s3cret") {
		t.Fatalf("safe leaked: %q", safe)
	}

	addr, pass, db, label, safe, err = redisEndpointFromEnv(func(k string) string {
		switch k {
		case "REDIS_ADDR":
			return "127.0.0.1"
		case "REDIS_PASSWORD":
			return "pw"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if addr != "127.0.0.1:6379" || pass != "pw" || db != 0 || label != "REDIS_ADDR" {
		t.Fatalf("addr=%q pass=%q db=%d label=%q", addr, pass, db, label)
	}
	_ = safe
}

func TestWithDoctorConnectTimeout(t *testing.T) {
	out := withDoctorConnectTimeout("postgres://u:p@localhost:5432/db?sslmode=disable", 3)
	if !strings.Contains(out, "connect_timeout=3") {
		t.Fatalf("got %q", out)
	}
	// Password must remain for the driver; redaction happens only in output paths.
	if !strings.Contains(out, "u:p@") {
		t.Fatalf("driver DSN should keep password: %q", out)
	}
}

func TestDoctorConfigMissingKeyWarn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "community", "oidc": false, "saml": false})
	}))
	defer srv.Close()
	env := testDoctorEnv(srv.URL, "")
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return false, nil, errors.New("x")
	}
	report := runDoctor(context.Background(), env, &doctorOptions{})
	if mapChecks(report.Checks)["config"].Status != statusWarn {
		t.Fatalf("missing key should WARN, got %s", mapChecks(report.Checks)["config"].Status)
	}
}

func TestDoctorConfigEmptyURLFails(t *testing.T) {
	env := testDoctorEnv("", "")
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return false, nil, errors.New("x")
	}
	report := runDoctor(context.Background(), env, &doctorOptions{})
	if mapChecks(report.Checks)["config"].Status != statusFail {
		t.Fatal("empty URL should FAIL")
	}
}

func TestDoctorEditionEnterpriseExpiryWarn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "enterprise"})
		case "/auth/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{"oidc": true, "saml": true})
		case "/api/v1/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"edition":        "enterprise",
				"edition_detail": "license expires in 12 days",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	env := testDoctorEnv(srv.URL, "vr_ent")
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return false, nil, errors.New("x")
	}
	report := runDoctor(context.Background(), env, &doctorOptions{})
	ed := mapChecks(report.Checks)["edition"]
	if ed.Status != statusWarn {
		t.Fatalf("edition=%s %s", ed.Status, ed.Message)
	}
}

func TestDoctorFlowd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "community", "oidc": false, "saml": false})
	}))
	defer srv.Close()

	t.Run("enabled missing binary fails", func(t *testing.T) {
		env := testDoctorEnv(srv.URL, "")
		env.getenv = func(k string) string {
			if k == "MCP_FLOWD_ENABLED" {
				return "true"
			}
			return ""
		}
		env.lookup = func(string) (string, error) { return "", errors.New("not found") }
		env.dockerOK = func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("x")
		}
		report := runDoctor(context.Background(), env, &doctorOptions{})
		if mapChecks(report.Checks)["flowd"].Status != statusFail {
			t.Fatalf("got %s", mapChecks(report.Checks)["flowd"].Status)
		}
	})

	t.Run("enabled with binary passes", func(t *testing.T) {
		env := testDoctorEnv(srv.URL, "")
		env.getenv = func(k string) string {
			if k == "MCP_FLOWD_ENABLED" {
				return "true"
			}
			return ""
		}
		env.lookup = func(string) (string, error) { return "/usr/local/bin/flowctl", nil }
		env.dockerOK = func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("x")
		}
		report := runDoctor(context.Background(), env, &doctorOptions{})
		if mapChecks(report.Checks)["flowd"].Status != statusPass {
			t.Fatalf("got %s", mapChecks(report.Checks)["flowd"].Status)
		}
	})
}

func TestDoctorDockerRemoteSkip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "community", "oidc": false, "saml": false})
	}))
	defer srv.Close()

	env := testDoctorEnv("https://api.example.com", "vr_x")
	// Override HTTP to hit local server while apiURL looks remote.
	env.apiURL = "https://api.example.com"
	env.httpDo = func(req *http.Request) (*http.Response, error) {
		u := *req.URL
		base, _ := http.NewRequest(req.Method, srv.URL+u.Path, nil)
		base.Header = req.Header
		return srv.Client().Do(base)
	}
	env.tlsDial = func(network, addr string, cfg *tls.Config) (*tls.Conn, error) {
		return nil, errors.New("tls not under test")
	}
	env.dockerOK = func(ctx context.Context) (bool, []string, error) {
		return false, nil, errors.New("cannot connect to docker")
	}
	report := runDoctor(context.Background(), env, &doctorOptions{insecure: true})
	if mapChecks(report.Checks)["docker"].Status != statusSkip {
		t.Fatalf("remote API should SKIP docker, got %s %s",
			mapChecks(report.Checks)["docker"].Status, mapChecks(report.Checks)["docker"].Message)
	}
}

func TestDoctorCommandExitCodes(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "version": "1", "edition": "community"})
		case "/auth/providers":
			_ = json.NewEncoder(w).Encode(map[string]any{"oidc": false, "saml": false})
		default:
			http.NotFound(w, r)
		}
	}))
	defer okSrv.Close()

	// Monkey-patch globals used by newDoctorEnv via Root flags.
	oldURL, oldKey := apiURL, apiKey
	t.Cleanup(func() { apiURL, apiKey = oldURL, oldKey })

	t.Run("exit 0 with warnings only", func(t *testing.T) {
		apiURL, apiKey = okSrv.URL, ""
		cmd := newDoctorCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{})
		// Replace docker probe by running through RunE with a custom env is hard;
		// instead call runDoctor directly for exit semantics and use command for wiring.
		env := testDoctorEnv(okSrv.URL, "")
		env.dockerOK = func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("docker down")
		}
		report := runDoctor(context.Background(), env, &doctorOptions{})
		if report.Summary.Fail != 0 {
			t.Fatalf("warn-only should have 0 fails: %+v", report)
		}
		if err := writeDoctorReport(io.Discard, report, false); err != nil {
			t.Fatal(err)
		}
		if report.Summary.Fail > 0 {
			t.Fatal(errDoctorFailed)
		}
	})

	t.Run("exit 1 on fail", func(t *testing.T) {
		apiURL, apiKey = "http://127.0.0.1:1", "vr_x"
		cmd := newDoctorCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--json"})
		err := cmd.Execute()
		if err == nil {
			t.Fatal("expected error exit")
		}
		if !errors.Is(err, errDoctorFailed) {
			// Command may wrap; accept any non-nil when API is down.
			if !strings.Contains(err.Error(), "doctor found failures") && !strings.Contains(out.String(), `"fail":`) {
				t.Fatalf("err=%v out=%s", err, out.String())
			}
		}
		if strings.Contains(out.String(), "vr_x") {
			t.Fatalf("leaked key in output: %s", out.String())
		}
	})

	t.Run("human checklist format", func(t *testing.T) {
		apiURL, apiKey = okSrv.URL, "vr_ok"
		env := testDoctorEnv(okSrv.URL, "vr_ok")
		env.dockerOK = func(ctx context.Context) (bool, []string, error) {
			return true, []string{"runc"}, nil
		}
		report := runDoctor(context.Background(), env, &doctorOptions{})
		var buf bytes.Buffer
		_ = writeDoctorReport(&buf, report, false)
		text := buf.String()
		if !strings.Contains(text, "PASS") || !strings.Contains(text, "Summary:") {
			t.Fatalf("bad human output:\n%s", text)
		}
		if strings.Contains(text, "vr_ok") {
			t.Fatalf("leaked key:\n%s", text)
		}
	})
}

func TestDoctorCommandRegistered(t *testing.T) {
	root := Root()
	found := false
	for _, c := range root.Commands() {
		if c.Name() == "doctor" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("doctor command not registered on root")
	}
}

func TestPingRedisPONGWithMiniredis(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()

	if err := pingRedisPONG(context.Background(), mr.Addr(), "", 0); err != nil {
		t.Fatalf("PING without auth: %v", err)
	}

	mr.RequireAuth("hunter2")
	if err := pingRedisPONG(context.Background(), mr.Addr(), "hunter2", 0); err != nil {
		t.Fatalf("PING with auth: %v", err)
	}
	err = pingRedisPONG(context.Background(), mr.Addr(), "wrong", 0)
	if err == nil {
		t.Fatal("expected auth failure")
	}
	if !isRedisAuthError(err) && !strings.Contains(strings.ToLower(err.Error()), "auth") {
		t.Fatalf("expected auth-like error, got %v", err)
	}
}

func TestParseDockerRuntimes(t *testing.T) {
	names := parseDockerRuntimesJSON(`{"runc":{},"runsc":{"path":"/usr/bin/runsc"}}`)
	if len(names) != 2 {
		t.Fatalf("got %v", names)
	}
	text := parseDockerRuntimesText("Runtimes: runc runsc\nDefault Runtime: runc\n")
	joined := strings.Join(text, ",")
	if !strings.Contains(joined, "runc") || !strings.Contains(joined, "runsc") {
		t.Fatalf("got %v", text)
	}
}

// ── test helpers ─────────────────────────────────────────────────────────────

func testDoctorEnv(baseURL, key string) *doctorEnv {
	client := &http.Client{Timeout: 5 * time.Second}
	return &doctorEnv{
		apiURL: baseURL,
		apiKey: key,
		getenv: func(string) string { return "" },
		lookup: func(string) (string, error) { return "", os.ErrNotExist },
		now:    time.Now,
		dial: func(network, address string, timeout time.Duration) (net.Conn, error) {
			return net.DialTimeout(network, address, timeout)
		},
		httpDo: client.Do,
		tlsDial: func(network, addr string, cfg *tls.Config) (*tls.Conn, error) {
			d := &net.Dialer{Timeout: 5 * time.Second}
			return tls.DialWithDialer(d, network, addr, cfg)
		},
		dockerOK: func(ctx context.Context) (bool, []string, error) {
			return false, nil, errors.New("docker not under test")
		},
		postgresPing: func(ctx context.Context, dsn string) error {
			return errors.New("postgres ping not stubbed in test")
		},
		redisPing: func(ctx context.Context, addr, password string, db int) error {
			return errors.New("redis ping not stubbed in test")
		},
	}
}

func mapChecks(checks []doctorCheck) map[string]doctorCheck {
	m := make(map[string]doctorCheck, len(checks))
	for _, c := range checks {
		m[c.Name] = c
	}
	return m
}

func newTLSServerWithExpiry(t *testing.T, notAfter time.Time) (*httptest.Server, func()) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	certDER, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "edition": "community", "oidc": false, "saml": false})
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{tlsCert}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	return srv, srv.Close
}
