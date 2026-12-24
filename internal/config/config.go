package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Server        ServerConfig
	Database      DatabaseConfig
	Redis         RedisConfig
	Docker        DockerConfig
	Workspace     WorkspaceConfig
	Auth          AuthConfig
	Broker        BrokerConfig
	Observability ObservabilityConfig
	SSO           SSOConfig
	MultiRegion   MultiRegionConfig
	Production    ProductionConfig
}

// ProductionConfig drives the startup hardening check, which is strict unless
// InsecureDev is set. See
// docs/production-hardening.md.
type ProductionConfig struct {
	InsecureDev  bool   // VAULTRUN_INSECURE_DEV: start anyway (with a warning) when ProductionProblems() is non-empty
	OPAAllowAll  bool   // OPA_ALLOW_ALL: explicitly accept running without an OPA policy
	TLSDisabled  bool   // TLS_DISABLED: explicitly accept plain HTTP (e.g. TLS terminated by a proxy)
	MetricsToken string // METRICS_TOKEN: bearer token protecting /metrics
}

type ServerConfig struct {
	Host            string
	Port            int
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	ShutdownTimeout time.Duration
	CORSOrigins     []string // allowed CORS origins; empty = same-origin only
	RateLimit       int      // max requests per minute per IP (0 = disabled)
	ActorRateLimit  int      // max requests per minute per actor/API-key (0 = same as RateLimit; -1 = disabled)
	// Static TLS: when both are set the server listens over HTTPS using the provided cert/key files.
	TLSCertFile string // TLS_CERT_FILE — PEM certificate chain
	TLSKeyFile  string // TLS_KEY_FILE  — PEM private key
	// ACME / Let's Encrypt: when set, the server obtains and auto-renews a certificate.
	// Requires port 443 access and a publicly routable hostname.
	// Takes precedence over TLS_CERT_FILE/TLS_KEY_FILE when set.
	ACMEDomain   string // ACME_DOMAIN  — hostname to obtain a cert for (e.g. "api.example.com")
	ACMECacheDir string // ACME_CACHE_DIR — directory to persist ACME account keys + certs (default: /data/acme-cache)
	ACMEEmail    string // ACME_EMAIL — contact email registered with Let's Encrypt (optional but recommended)
}

type DatabaseConfig struct {
	DSN             string
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	// TLS / SSL configuration for the PostgreSQL connection.
	// These take effect via injectSSLParams in internal/db/db.go and override
	// any sslmode already present in the DSN.
	SSLMode     string // DB_SSL_MODE: disable|require|verify-ca|verify-full (empty = use DATABASE_URL)
	SSLRootCert string // DB_SSL_ROOT_CERT: path to CA certificate file
	SSLCert     string // DB_SSL_CERT: path to client certificate file
	SSLKey      string // DB_SSL_KEY: path to client private key file
}

type RedisConfig struct {
	Addr     string
	Password string
	DB       int
}

type DockerConfig struct {
	Host            string
	NetworkName     string
	DefaultImage    string
	ContainerPrefix string
	IdleTimeoutMins int
	// ImageAllowlist is an optional set of permitted images.
	// An empty slice means all images are allowed.
	ImageAllowlist []string
	// WarmPoolSize is the number of containers to pre-start for WarmPoolImage.
	// 0 = disabled (default).
	WarmPoolSize int
	// WarmPoolImage is the image to pre-warm (e.g. "python:3.12-slim").
	// When empty, warm pool is disabled regardless of WarmPoolSize.
	WarmPoolImage string
	// GPUDevices enables NVIDIA GPU access in sessions that request it.
	// "all" = all GPUs; "0,1" = specific GPU indices; "" = disabled.
	GPUDevices string
	// Runtime is the OCI runtime sandboxes run under (DOCKER_RUNTIME): "runsc"
	// for gVisor, "runc" to accept the shared host kernel explicitly, empty
	// for the daemon default.
	Runtime string
	// AllowPrivateNetworks lets sandboxes with network_enabled and no
	// allowed_hosts reach private, loopback and link-local addresses (the
	// host's own network, cloud metadata). Off by default.
	AllowPrivateNetworks bool // SANDBOX_ALLOW_PRIVATE_NETWORKS
}

type WorkspaceConfig struct {
	BaseDir           string
	DockerHostBaseDir string // DOCKER_HOST_WORKSPACE_BASE_DIR: path on Docker host for bind mounts (defaults to BaseDir)
	MaxFileMB         int64
	MaxOutputMB       int64
	MaxWorkspaceMB    int64 // MAX_WORKSPACE_MB: total workspace size cap per session (0 = unlimited)
	// Quota enforces MaxWorkspaceMB in the filesystem: "xfs" gives every
	// session directory an XFS project quota (hard limit). Empty: a watcher
	// pauses sandboxes over the cap (bounded overshoot).
	Quota                string // WORKSPACE_QUOTA
	MaxArtifactStorageMB int64  // MAX_ARTIFACT_STORAGE_MB: total artifact storage cap per actor (0 = unlimited)
	// S3 artifact storage — when ArtifactS3Bucket is set, artifacts are stored
	// in S3 instead of the local filesystem. Supports AWS S3 and S3-compatible
	// stores (MinIO, etc.) via the endpoint override.
	ArtifactS3Bucket          string // ARTIFACT_S3_BUCKET
	ArtifactS3Region          string // ARTIFACT_S3_REGION (default: us-east-1)
	ArtifactS3Prefix          string // ARTIFACT_S3_PREFIX (optional key prefix, e.g. "artifacts/")
	ArtifactS3Endpoint        string // ARTIFACT_S3_ENDPOINT (custom endpoint for MinIO / S3-compatible)
	ArtifactS3AccessKeyID     string // ARTIFACT_S3_ACCESS_KEY_ID
	ArtifactS3SecretAccessKey string // ARTIFACT_S3_SECRET_ACCESS_KEY
	ArtifactS3ForcePathStyle  bool   // ARTIFACT_S3_FORCE_PATH_STYLE (required for MinIO)
}

type AuthConfig struct {
	MasterKey     string
	OPAPolicyFile string // optional path to a Rego policy file; empty = AllowAll
	// ActingUserSecret verifies X-VaultRun-Acting-User. Empty rejects a claim
	// that is present. A name in the request body is never the acting user.
	ActingUserSecret string // ACTING_USER_SECRET

	// Step policy: an HTTP endpoint asked whether a declared business step may
	// happen (POST /sessions/:id/steps). Empty URL = every step is allowed.
	StepPolicyURL       string // STEP_POLICY_URL
	StepPolicySecret    string // STEP_POLICY_SECRET (HMAC-signs requests; optional)
	StepPolicyToken     string // STEP_POLICY_TOKEN (sent as Authorization: Bearer; optional)
	StepPolicyTimeoutMs int    // STEP_POLICY_TIMEOUT_MS (default 2000)
	// STEP_POLICY_VERIFY_RESPONSE: deny unless the answer is signed for this request.
	StepPolicyVerifyResponse bool
	// STEP_ENFORCE: runs, file writes and fetches need an unused allowed step_id.
	StepEnforce bool
	// STEP_ENFORCE_OFFLINE=false: with STEP_ENFORCE, runs and file writes in a
	// sandbox without a network need no step. Such a session is recorded as
	// not enforced, so its evidence stays advisory.
	StepOfflineFree bool
	// STEP_APPROVALS=policy: only the step policy's own answer lets a step
	// through that waits for a person. Empty or "queue": an approval in
	// VaultRun does too.
	StepApprovals string
	// STEP_TTL_SECONDS: unused allowed steps older than this cannot be consumed. 0 = no expiry.
	StepTTLSeconds int
	// APPROVAL_WEBHOOK_URL receives a POST when a step starts waiting for a person.
	ApprovalWebhookURL string
	// APPROVAL_PUBLIC_URL is the Proofline (or other) origin of the approval page.
	ApprovalPublicURL string
	// APPROVAL_API_URL is the VaultRun origin written into the approval link.
	ApprovalAPIURL string
	// APPROVAL_LINK_TTL is how long a short-lived approval link stays valid.
	ApprovalLinkTTL time.Duration
	// APPROVAL_WEBHOOK_SECRET is sent as X-Approval-Secret to the webhook.
	ApprovalWebhookSecret string
}

// BrokerConfig is where the API sends credentialed S3 calls.
// Callers cannot choose the endpoint.
type BrokerConfig struct {
	S3Region         string // BROKER_S3_REGION (default us-east-1)
	S3Endpoint       string // BROKER_S3_ENDPOINT, for MinIO or another S3-compatible host
	S3ForcePathStyle bool   // BROKER_S3_FORCE_PATH_STYLE
}

// SSOConfig holds configuration for OIDC and SAML SSO providers.
// Both are optional; when neither is configured the /auth routes return 404.
type SSOConfig struct {
	// OIDC / OpenID Connect
	OIDCEnabled      bool
	OIDCIssuerURL    string // OIDC_ISSUER_URL — e.g. https://accounts.google.com
	OIDCClientID     string // OIDC_CLIENT_ID
	OIDCClientSecret string // OIDC_CLIENT_SECRET
	OIDCRedirectURL  string // OIDC_REDIRECT_URL — must match the IdP's allowed redirect list
	OIDCScopes       []string

	// SAML 2.0 Service Provider
	SAMLEnabled         bool
	SAMLRootURL         string // SAML_ROOT_URL — public base URL of this server
	SAMLEntityID        string // SAML_ENTITY_ID (default: SAML_ROOT_URL/auth/saml/metadata)
	SAMLIDPMetadataURL  string // SAML_IDP_METADATA_URL — URL of the IdP metadata XML
	SAMLIDPMetadataFile string // SAML_IDP_METADATA_FILE — local file path (preferred; avoids live-URL MITM)
	SAMLCertFile        string // SAML_CERT_FILE — PEM certificate for this SP
	SAMLKeyFile         string // SAML_KEY_FILE  — PEM private key for this SP

	// Session cookie
	SessionSecret string // SSO_SESSION_SECRET — ≥32 bytes; used to sign session JWTs
	SessionMaxAge int    // SSO_SESSION_MAX_AGE_HOURS (default: 24)
	SessionSecure bool   // SSO_SESSION_SECURE (default: true when TLS is active)

	// After sign-in
	PostLoginURL string // SSO_POST_LOGIN_URL — where the browser lands after sign-in (default: /dashboard)

	// Who may sign in, and with what access
	AllowedDomains       []string // SSO_ALLOWED_DOMAINS — e-mail domains that may sign in (empty: any)
	AllowedGroups        []string // SSO_ALLOWED_GROUPS — IdP groups that may sign in (empty: any)
	GroupsClaim          string   // SSO_GROUPS_CLAIM — OIDC claim holding the groups (default: groups)
	RoleMapping          string   // SSO_ROLE_MAPPING — "group=org-slug:role,…", synced on every sign-in
	AllowedSecrets       []string // SSO_ALLOWED_SECRETS — secrets SSO users may inject ("*" = all; empty: none)
	AllowUnverifiedEmail bool     // SSO_ALLOW_UNVERIFIED_EMAIL — accept email_verified=false (default: refuse)

	// How long a previously fetched OIDC signing-key set may be used when the
	// IdP cannot be reached. Zero refuses sign-in until a fresh set is fetched.
	JWKSMaxStale time.Duration // SSO_JWKS_MAX_STALE_HOURS (default: 24)

	// SSO_REQUIRE_LICENSE refuses to start SSO without a current Enterprise
	// license. The default is false so evaluation still works.
	RequireLicense bool          // SSO_REQUIRE_LICENSE (default: false)
	LicenseGrace   time.Duration // SSO_LICENSE_GRACE_HOURS (default: 0) — how long SSO may run after that license expires

	// SSO_ALLOW_PRIVATE_IDP lets the API fetch an identity provider on HTTP
	// or a private address (an internal Keycloak). Default false. It is not
	// implied by VAULTRUN_INSECURE_DEV. Link-local and metadata addresses
	// stay refused.
	AllowPrivateIDP bool // SSO_ALLOW_PRIVATE_IDP (default: false)
}

// MultiRegionConfig holds settings for multi-region deployments.
type MultiRegionConfig struct {
	Region          string // REGION — e.g. "us-east-1" or "eu-west-1"; included in health responses
	DatabaseReadURL string // DATABASE_READ_URL — optional read-replica DSN for list/get queries
}

// ObservabilityConfig groups logging and metrics knobs.
type ObservabilityConfig struct {
	LogLevel                 string   // LOG_LEVEL: debug|info|warn|error (default: info)
	StopContainersOnShutdown bool     // STOP_CONTAINERS_ON_SHUTDOWN: gracefully stop all running containers on SIGTERM
	WebhookSecret            string   // WEBHOOK_SECRET: HMAC-SHA256 key for signing async-run callback payloads
	AuditLogRetentionDays    int      // AUDIT_LOG_RETENTION_DAYS: delete audit logs older than N days (0 = keep forever)
	AuditHMACKey             string   // AUDIT_HMAC_KEY: HMAC-SHA256 key for audit log integrity signatures; empty = disabled
	AuditHMACPreviousKeys    []string // AUDIT_HMAC_PREVIOUS_KEYS: comma-separated keys that still verify old signatures; not used to sign
	EvidenceSigningKey       string   // EVIDENCE_SIGNING_KEY: Ed25519 key for session evidence packs (64 hex seed or PEM file path); empty = export disabled
	EvidenceMLDSAKey         string   // EVIDENCE_MLDSA_KEY: ML-DSA-44 seed or PEM; required when evidence signing is on
	EvidenceTSAURL           string   // EVIDENCE_TSA_URL: RFC 3161 time stamping authority every pack is stamped by; empty = no timestamps
	EvidenceTSACAFile        string   // EVIDENCE_TSA_CA_FILE: PEM roots the TSA must chain to; empty = system roots
}

// Limits caps applied to session creation requests.
type SessionLimits struct {
	MaxCPU                       float64
	MaxMemoryMB                  int
	MaxTimeoutSec                int
	MaxSessionsPerActor          int // 0 = unlimited
	MaxStepsOnlySessionsPerActor int // sessions without a sandbox; 0 = unlimited
}

func Load() (*Config, error) {
	port, err := strconv.Atoi(getEnv("PORT", "8080"))
	if err != nil {
		return nil, fmt.Errorf("invalid PORT: %w", err)
	}

	dbMaxOpen, _ := strconv.Atoi(getEnv("DB_MAX_OPEN_CONNS", "25"))
	dbMaxIdle, _ := strconv.Atoi(getEnv("DB_MAX_IDLE_CONNS", "5"))
	redisDB, _ := strconv.Atoi(getEnv("REDIS_DB", "0"))
	idleTimeout, _ := strconv.Atoi(getEnv("DOCKER_IDLE_TIMEOUT_MINS", "30"))
	maxFileMB, _ := strconv.ParseInt(getEnv("MAX_FILE_MB", "100"), 10, 64)
	// Clamp to a sane range. Without this, a huge value overflows the int64
	// byte computation (MB*1024*1024) to a negative number, which makes
	// io.LimitReader return EOF immediately and silently writes 0-byte files.
	maxFileMB = clampInt64(maxFileMB, 1, 1<<20) // 1 MB .. 1 TB
	maxOutputMB, _ := strconv.ParseInt(getEnv("MAX_OUTPUT_MB", "10"), 10, 64)
	maxOutputMB = clampInt64(maxOutputMB, 1, 1<<20)
	rateLimit, _ := strconv.Atoi(getEnv("RATE_LIMIT_PER_MIN", "120"))
	actorRateLimit, _ := strconv.Atoi(getEnv("ACTOR_RATE_LIMIT_PER_MIN", "0")) // 0 = inherit RateLimit
	stopOnShutdown, _ := strconv.ParseBool(getEnv("STOP_CONTAINERS_ON_SHUTDOWN", "false"))

	// CORS origins: comma-separated list; empty string means deny all cross-origin requests
	corsOrigins := splitAndTrim(getEnv("CORS_ALLOWED_ORIGINS", ""))

	// Optional image allowlist: comma-separated; empty = allow all
	imageAllowlist := splitAndTrim(getEnv("DOCKER_IMAGE_ALLOWLIST", ""))

	cfg := &Config{
		Server: ServerConfig{
			Host:            getEnv("HOST", "0.0.0.0"),
			Port:            port,
			ReadTimeout:     30 * time.Second,
			WriteTimeout:    120 * time.Second,
			ShutdownTimeout: 15 * time.Second,
			CORSOrigins:     corsOrigins,
			RateLimit:       rateLimit,
			ActorRateLimit:  actorRateLimit,
			TLSCertFile:     getEnv("TLS_CERT_FILE", ""),
			TLSKeyFile:      getEnv("TLS_KEY_FILE", ""),
			ACMEDomain:      getEnv("ACME_DOMAIN", ""),
			ACMECacheDir:    getEnv("ACME_CACHE_DIR", "/data/acme-cache"),
			ACMEEmail:       getEnv("ACME_EMAIL", ""),
		},
		Database: DatabaseConfig{
			DSN:             getEnv("DATABASE_URL", "postgres://vaultrun:vaultrun@localhost:5432/vaultrun?sslmode=disable"),
			MaxOpenConns:    dbMaxOpen,
			MaxIdleConns:    dbMaxIdle,
			ConnMaxLifetime: 5 * time.Minute,
			// SSL/TLS: these env vars override whatever is in the DSN when set.
			// Empty DB_SSL_MODE leaves the DSN sslmode unchanged (typically
			// disable in local .env / compose). lib/pq does not implement
			// libpq's "prefer"/"allow" modes — setting them prevents startup.
			SSLMode:     getEnv("DB_SSL_MODE", ""),
			SSLRootCert: getEnv("DB_SSL_ROOT_CERT", ""),
			SSLCert:     getEnv("DB_SSL_CERT", ""),
			SSLKey:      getEnv("DB_SSL_KEY", ""),
		},
		Redis: RedisConfig{
			Addr:     getEnv("REDIS_ADDR", ""),
			Password: getEnv("REDIS_PASSWORD", ""),
			DB:       redisDB,
		},
		Docker: DockerConfig{
			Host:                 getEnv("DOCKER_HOST", "unix:///var/run/docker.sock"),
			NetworkName:          getEnv("DOCKER_NETWORK", "none"),
			DefaultImage:         getEnv("DOCKER_DEFAULT_IMAGE", "python:3.12-slim"),
			ContainerPrefix:      getEnv("DOCKER_CONTAINER_PREFIX", "vaultrun"),
			IdleTimeoutMins:      idleTimeout,
			ImageAllowlist:       imageAllowlist,
			WarmPoolSize:         func() int { n, _ := strconv.Atoi(getEnv("WARM_POOL_SIZE", "0")); return n }(),
			WarmPoolImage:        getEnv("WARM_POOL_IMAGE", ""),
			GPUDevices:           getEnv("DOCKER_GPU_DEVICES", ""),
			AllowPrivateNetworks: envBool("SANDBOX_ALLOW_PRIVATE_NETWORKS"),
			Runtime:              strings.TrimSpace(getEnv("DOCKER_RUNTIME", "")),
		},
		Workspace: WorkspaceConfig{
			BaseDir:                   getEnv("WORKSPACE_BASE_DIR", "/data/workspaces"),
			DockerHostBaseDir:         getEnv("DOCKER_HOST_WORKSPACE_BASE_DIR", ""),
			MaxFileMB:                 maxFileMB,
			MaxOutputMB:               maxOutputMB,
			MaxWorkspaceMB:            func() int64 { n, _ := strconv.ParseInt(getEnv("MAX_WORKSPACE_MB", "0"), 10, 64); return n }(),
			Quota:                     getEnv("WORKSPACE_QUOTA", ""),
			MaxArtifactStorageMB:      func() int64 { n, _ := strconv.ParseInt(getEnv("MAX_ARTIFACT_STORAGE_MB", "0"), 10, 64); return n }(),
			ArtifactS3Bucket:          getEnv("ARTIFACT_S3_BUCKET", ""),
			ArtifactS3Region:          getEnv("ARTIFACT_S3_REGION", "us-east-1"),
			ArtifactS3Prefix:          getEnv("ARTIFACT_S3_PREFIX", ""),
			ArtifactS3Endpoint:        getEnv("ARTIFACT_S3_ENDPOINT", ""),
			ArtifactS3AccessKeyID:     getEnv("ARTIFACT_S3_ACCESS_KEY_ID", ""),
			ArtifactS3SecretAccessKey: getEnv("ARTIFACT_S3_SECRET_ACCESS_KEY", ""),
			ArtifactS3ForcePathStyle:  func() bool { v, _ := strconv.ParseBool(getEnv("ARTIFACT_S3_FORCE_PATH_STYLE", "false")); return v }(),
		},
		Auth: AuthConfig{
			MasterKey:        getEnv("MASTER_API_KEY", ""),
			OPAPolicyFile:    getEnv("OPA_POLICY_FILE", ""),
			ActingUserSecret: getEnv("ACTING_USER_SECRET", ""),

			StepPolicyURL:    getEnv("STEP_POLICY_URL", ""),
			StepPolicySecret: getEnv("STEP_POLICY_SECRET", ""),
			StepPolicyToken:  getEnv("STEP_POLICY_TOKEN", ""),
			StepPolicyTimeoutMs: func() int {
				v, err := strconv.Atoi(getEnv("STEP_POLICY_TIMEOUT_MS", "2000"))
				if err != nil || v <= 0 {
					return 2000
				}
				return v
			}(),
			StepPolicyVerifyResponse: func() bool { v, _ := strconv.ParseBool(getEnv("STEP_POLICY_VERIFY_RESPONSE", "false")); return v }(),
			StepEnforce:              func() bool { v, _ := strconv.ParseBool(getEnv("STEP_ENFORCE", "false")); return v }(),
			StepOfflineFree:          func() bool { v, err := strconv.ParseBool(getEnv("STEP_ENFORCE_OFFLINE", "true")); return err == nil && !v }(),
			StepApprovals:            strings.ToLower(strings.TrimSpace(getEnv("STEP_APPROVALS", ""))),
			StepTTLSeconds:           envNonNegInt("STEP_TTL_SECONDS", 0),
			ApprovalWebhookURL:       getEnv("APPROVAL_WEBHOOK_URL", ""),
			ApprovalPublicURL:        getEnv("APPROVAL_PUBLIC_URL", ""),
			ApprovalAPIURL:           getEnv("APPROVAL_API_URL", ""),
			ApprovalLinkTTL:          time.Duration(envNonNegInt("APPROVAL_LINK_TTL_SECONDS", 1800)) * time.Second,
			ApprovalWebhookSecret:    getEnv("APPROVAL_WEBHOOK_SECRET", ""),
		},
		Broker: BrokerConfig{
			S3Region:         getEnv("BROKER_S3_REGION", "us-east-1"),
			S3Endpoint:       getEnv("BROKER_S3_ENDPOINT", ""),
			S3ForcePathStyle: envBool("BROKER_S3_FORCE_PATH_STYLE"),
		},
		SSO: func() SSOConfig {
			oidcIssuer := getEnv("OIDC_ISSUER_URL", "")
			samlMeta := getEnv("SAML_IDP_METADATA_URL", "")
			samlMetaFile := getEnv("SAML_IDP_METADATA_FILE", "")
			samlCert := getEnv("SAML_CERT_FILE", "")
			samlKey := getEnv("SAML_KEY_FILE", "")
			tlsCert := getEnv("TLS_CERT_FILE", "")
			acmeDomain := getEnv("ACME_DOMAIN", "")
			tlsActive := tlsCert != "" || acmeDomain != ""
			sessionSecure, _ := strconv.ParseBool(getEnv("SSO_SESSION_SECURE", fmt.Sprintf("%v", tlsActive)))
			maxAge, _ := strconv.Atoi(getEnv("SSO_SESSION_MAX_AGE_HOURS", "24"))
			jwksStaleHours := envNonNegInt("SSO_JWKS_MAX_STALE_HOURS", 24)
			graceHours := envNonNegInt("SSO_LICENSE_GRACE_HOURS", 0)
			scopes := splitAndTrim(getEnv("OIDC_SCOPES", "openid,email,profile"))
			samlMetaConfigured := (samlMeta != "" || samlMetaFile != "") && samlCert != "" && samlKey != ""
			return SSOConfig{
				OIDCEnabled:          oidcIssuer != "",
				OIDCIssuerURL:        oidcIssuer,
				OIDCClientID:         getEnv("OIDC_CLIENT_ID", ""),
				OIDCClientSecret:     getEnv("OIDC_CLIENT_SECRET", ""),
				OIDCRedirectURL:      getEnv("OIDC_REDIRECT_URL", ""),
				OIDCScopes:           scopes,
				SAMLEnabled:          samlMetaConfigured,
				SAMLRootURL:          getEnv("SAML_ROOT_URL", ""),
				SAMLEntityID:         getEnv("SAML_ENTITY_ID", ""),
				SAMLIDPMetadataURL:   samlMeta,
				SAMLIDPMetadataFile:  samlMetaFile,
				SAMLCertFile:         samlCert,
				SAMLKeyFile:          samlKey,
				SessionSecret:        getEnv("SSO_SESSION_SECRET", ""),
				SessionMaxAge:        maxAge,
				SessionSecure:        sessionSecure,
				PostLoginURL:         getEnv("SSO_POST_LOGIN_URL", "/dashboard"),
				AllowedDomains:       splitAndTrim(getEnv("SSO_ALLOWED_DOMAINS", "")),
				AllowedGroups:        splitAndTrim(getEnv("SSO_ALLOWED_GROUPS", "")),
				GroupsClaim:          getEnv("SSO_GROUPS_CLAIM", "groups"),
				RoleMapping:          getEnv("SSO_ROLE_MAPPING", ""),
				AllowedSecrets:       splitAndTrim(getEnv("SSO_ALLOWED_SECRETS", "")),
				AllowUnverifiedEmail: envBool("SSO_ALLOW_UNVERIFIED_EMAIL"),
				JWKSMaxStale:         time.Duration(jwksStaleHours) * time.Hour,
				RequireLicense:       envBool("SSO_REQUIRE_LICENSE"),
				LicenseGrace:         time.Duration(graceHours) * time.Hour,
				AllowPrivateIDP:      envBool("SSO_ALLOW_PRIVATE_IDP"),
			}
		}(),
		Production: ProductionConfig{
			InsecureDev:  envBool("VAULTRUN_INSECURE_DEV"),
			OPAAllowAll:  envBool("OPA_ALLOW_ALL"),
			TLSDisabled:  envBool("TLS_DISABLED"),
			MetricsToken: getEnv("METRICS_TOKEN", ""),
		},
		MultiRegion: MultiRegionConfig{
			Region:          getEnv("REGION", ""),
			DatabaseReadURL: getEnv("DATABASE_READ_URL", ""),
		},
		Observability: ObservabilityConfig{
			LogLevel:                 getEnv("LOG_LEVEL", "info"),
			StopContainersOnShutdown: stopOnShutdown,
			WebhookSecret:            getEnv("WEBHOOK_SECRET", ""),
			AuditLogRetentionDays:    func() int { n, _ := strconv.Atoi(getEnv("AUDIT_LOG_RETENTION_DAYS", "90")); return n }(),
			AuditHMACKey:             getEnv("AUDIT_HMAC_KEY", ""),
			AuditHMACPreviousKeys:    splitAndTrim(getEnv("AUDIT_HMAC_PREVIOUS_KEYS", "")),
			EvidenceSigningKey:       getEnv("EVIDENCE_SIGNING_KEY", ""),
			EvidenceMLDSAKey:         getEnv("EVIDENCE_MLDSA_KEY", ""),
			EvidenceTSAURL:           getEnv("EVIDENCE_TSA_URL", ""),
			EvidenceTSACAFile:        getEnv("EVIDENCE_TSA_CA_FILE", ""),
		},
	}

	switch cfg.Auth.StepApprovals {
	case "", "queue", "policy":
	default:
		return nil, fmt.Errorf("STEP_APPROVALS must be queue or policy, not %q", cfg.Auth.StepApprovals)
	}
	if err := ValidateDBSSLMode(cfg.Database.SSLMode); err != nil {
		return nil, err
	}

	return cfg, nil
}

// ValidateDBSSLMode checks DB_SSL_MODE against the modes implemented by lib/pq.
// Empty mode is allowed and means "leave DATABASE_URL's sslmode unchanged".
// libpq's "prefer" and "allow" are not implemented by lib/pq and would make
// sqlx.Open / Ping fail with "unsupported sslmode".
func ValidateDBSSLMode(mode string) error {
	switch mode {
	case "", "disable", "require", "verify-ca", "verify-full":
		return nil
	case "allow", "prefer":
		return fmt.Errorf("DB_SSL_MODE=%q is not supported by the Go postgres driver (lib/pq); use disable, require, verify-ca, or verify-full", mode)
	default:
		return fmt.Errorf("DB_SSL_MODE=%q is invalid; supported: disable, require, verify-ca, verify-full", mode)
	}
}

func envBool(key string) bool {
	v, _ := strconv.ParseBool(getEnv(key, "false"))
	return v
}

// envNonNegInt reads key as a non-negative integer. A missing or invalid
// value returns def.
func envNonNegInt(key string, def int) int {
	raw := getEnv(key, "")
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return def
	}
	return n
}

// ProductionProblems lists settings that are acceptable for a local quickstart
// but unsafe for a deployment reachable by untrusted clients. Each entry names
// the variable to set and the explicit opt-out, if there is one.
func (c *Config) ProductionProblems() []string {
	var p []string
	if c.Auth.OPAPolicyFile == "" && !c.Production.OPAAllowAll {
		p = append(p, "no OPA policy: set OPA_POLICY_FILE, or OPA_ALLOW_ALL=true to accept AllowAll explicitly")
	}
	if !c.TLSEnabled() && !c.ACMEEnabled() && !c.Production.TLSDisabled {
		p = append(p, "TLS is off: set TLS_CERT_FILE+TLS_KEY_FILE or ACME_DOMAIN, or TLS_DISABLED=true if a reverse proxy terminates TLS")
	}
	if c.Production.MetricsToken == "" {
		p = append(p, "no dedicated /metrics token: set METRICS_TOKEN (without it /metrics takes the master key)")
	}
	// An empty key is allowed: docs/security.md recommends clearing it after
	// bootstrapping. A short one is brute-forceable and grants full admin.
	if c.Auth.MasterKey != "" && len(c.Auth.MasterKey) < 32 {
		p = append(p, "MASTER_API_KEY is shorter than 32 characters")
	}
	if c.Observability.AuditHMACKey == "" {
		p = append(p, "audit log entries are unsigned: set AUDIT_HMAC_KEY")
	}
	if c.Redis.Addr != "" && c.Redis.Password == "" {
		p = append(p, "Redis has no password: set REDIS_PASSWORD")
	}
	// Sandboxes run code nobody reviewed; with the default runtime a kernel
	// exploit in it reaches the host. gVisor puts a user-space kernel between.
	if c.Docker.Runtime == "" {
		p = append(p, "sandboxes share the host kernel: install gVisor (make gvisor) and set DOCKER_RUNTIME=runsc, or DOCKER_RUNTIME=runc to accept the shared kernel explicitly")
	}
	return p
}

// TLSEnabled returns true when static TLS cert+key files are configured.
func (c *Config) TLSEnabled() bool {
	return c.Server.TLSCertFile != "" && c.Server.TLSKeyFile != ""
}

// ACMEEnabled returns true when ACME/Let's Encrypt automatic cert management is configured.
// ACME takes precedence over static TLS files when both are set.
func (c *Config) ACMEEnabled() bool {
	return c.Server.ACMEDomain != ""
}

// ActorRateLimitPerMin returns the effective per-actor rate limit.
// When ActorRateLimit is 0 it inherits RateLimit; -1 disables it.
func (c *Config) ActorRateLimitPerMin() int {
	if c.Server.ActorRateLimit == 0 {
		return c.Server.RateLimit
	}
	return c.Server.ActorRateLimit
}

// SessionLimits returns the hard caps for session resource requests.
func (c *Config) SessionLimits() SessionLimits {
	maxCPU, _ := strconv.ParseFloat(getEnv("MAX_SESSION_CPU", "8"), 64)
	maxMem, _ := strconv.Atoi(getEnv("MAX_SESSION_MEMORY_MB", "8192"))
	maxTO, _ := strconv.Atoi(getEnv("MAX_SESSION_TIMEOUT_SEC", "86400"))
	if maxCPU <= 0 {
		maxCPU = 8
	}
	if maxMem <= 0 {
		maxMem = 8192
	}
	if maxTO <= 0 {
		maxTO = 86400
	}
	maxSessions, _ := strconv.Atoi(getEnv("MAX_SESSIONS_PER_ACTOR", "20"))
	if maxSessions < 0 {
		maxSessions = 0
	}
	maxStepsOnly, _ := strconv.Atoi(getEnv("MAX_STEPS_ONLY_SESSIONS_PER_ACTOR", "10000"))
	if maxStepsOnly < 0 {
		maxStepsOnly = 0
	}
	return SessionLimits{MaxCPU: maxCPU, MaxMemoryMB: maxMem, MaxTimeoutSec: maxTO, MaxSessionsPerActor: maxSessions,
		MaxStepsOnlySessionsPerActor: maxStepsOnly}
}

// ImageAllowed returns true if the given image is permitted.
// When the allowlist is empty, any image is allowed.
func (c *Config) ImageAllowed(image string) bool {
	if len(c.Docker.ImageAllowlist) == 0 {
		return true
	}
	// Case-insensitive comparison: Docker normalises image names to lowercase
	// internally, so "Python:3.12-slim" and "python:3.12-slim" refer to the
	// same image. A case-sensitive allowlist would be trivially bypassed.
	for _, allowed := range c.Docker.ImageAllowlist {
		if strings.EqualFold(allowed, image) {
			return true
		}
	}
	return false
}

func (c *Config) ServerAddr() string {
	return fmt.Sprintf("%s:%d", c.Server.Host, c.Server.Port)
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// clampInt64 bounds v to [min, max]. Used to keep operator-supplied size limits
// within a range that cannot overflow when later multiplied into a byte count.
func clampInt64(v, min, max int64) int64 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func splitAndTrim(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}
