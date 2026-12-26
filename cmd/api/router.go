package main

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/jmoiron/sqlx"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/nickvd7/vaultrun/cmd/api/handlers"
	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/artifacts"
	"github.com/nickvd7/vaultrun/internal/audit"
	"github.com/nickvd7/vaultrun/internal/collab"
	"github.com/nickvd7/vaultrun/internal/config"
	"github.com/nickvd7/vaultrun/internal/cost"
	dockerpkg "github.com/nickvd7/vaultrun/internal/docker"
	"github.com/nickvd7/vaultrun/internal/evidence"
	"github.com/nickvd7/vaultrun/internal/jobqueue"
	"github.com/nickvd7/vaultrun/internal/metrics"
	"github.com/nickvd7/vaultrun/internal/missions"
	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/quota"
	"github.com/nickvd7/vaultrun/internal/replay"
	"github.com/nickvd7/vaultrun/internal/runner"
	"github.com/nickvd7/vaultrun/internal/secrets"
	"github.com/nickvd7/vaultrun/internal/steps"
	"github.com/nickvd7/vaultrun/internal/templates"
	"github.com/nickvd7/vaultrun/internal/verify"
	"github.com/nickvd7/vaultrun/internal/warmpool"
	"github.com/nickvd7/vaultrun/internal/workspace"
)

func newRouter(
	cfg *config.Config,
	db *sqlx.DB,
	docker *dockerpkg.Client,
	ws *workspace.Manager,
	rnr *runner.Runner,
	al *audit.Logger,
	pol policy.Hook,
	queue jobqueue.Queue,
	sec secrets.Provider,
	pool *warmpool.Pool,
	artStore artifacts.Store,
	costTracker *cost.Tracker,
	templatesManager *templates.Manager,
	missionsManager *missions.Manager,
	collabManager *collab.Manager,
	collabHub *collab.Hub,
	replayMgr *replay.Manager,
	ent enterpriseHooks, // zero value when enterprise features are absent
) *gin.Engine {
	r := gin.New()
	// Trusted proxies and optional enterprise global middleware (IP allowlist)
	// run before Recovery so a blocked client never hits later handlers. When
	// the enterprise overlay is absent, ignore X-Forwarded-For entirely.
	if ent.configureEngine != nil {
		ent.configureEngine(r)
	} else {
		_ = r.SetTrustedProxies(nil)
	}
	r.Use(gin.Recovery())
	r.Use(gin.Logger())
	r.Use(middleware.ServerErrorLog())
	r.Use(metrics.HTTPMiddleware())
	r.Use(middleware.BodyLimit(cfg.Workspace.MaxFileMB<<20 + 1<<20))

	r.MaxMultipartMemory = cfg.Workspace.MaxFileMB * 1024 * 1024

	// CORS: only allow explicitly configured origins.
	// PATCH is needed for label updates.
	// Empty CORS_ALLOWED_ORIGINS blocks all cross-origin browser calls (OPTIONS
	// preflight returns 403 with no Access-Control-Allow-Origin). That breaks
	// external approve.html pages that POST /api/v1/approval-links/... — browsers
	// then look like "VaultRun is unreachable". Prefer serving the approval page
	// same-origin via Caddy, or list that page's origin in CORS_ALLOWED_ORIGINS.
	//
	// SAML ACS is exempt: a real browser SAML HTTP-POST binding sends
	// Origin: <IdP-origin> on POST /auth/saml/acs. That IdP origin must not be
	// listed in CORS_ALLOWED_ORIGINS (doing so would also grant the IdP CORS
	// read access to /api/v1/*). Skip CORS origin rejection for ACS only; the
	// SAML stack validates the assertion itself.
	corsConfig := cors.Config{
		AllowMethods:     []string{"GET", "POST", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization", "X-API-Key"},
		ExposeHeaders:    []string{"Content-Disposition"},
		MaxAge:           12 * time.Hour,
		AllowCredentials: false,
	}
	if len(cfg.Server.CORSOrigins) > 0 {
		corsConfig.AllowOrigins = cfg.Server.CORSOrigins
	} else {
		corsConfig.AllowOriginFunc = func(origin string) bool { return false }
	}
	corsMW := cors.New(corsConfig)
	r.Use(func(c *gin.Context) {
		if c.Request.URL.Path == "/auth/saml/acs" {
			c.Next()
			return
		}
		corsMW(c)
	})

	// Security response headers
	r.Use(func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("Content-Security-Policy", "default-src 'none'")
		if cfg.TLSEnabled() {
			// Tell browsers to use HTTPS for the next year (max-age=31536000).
			c.Header("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		c.Next()
	})

	hub := handlers.NewHub(db, docker, ws, rnr, al, cfg, pol, queue, sec, pool, artStore)
	if x := newXFSQuota(cfg, db, docker); x != nil {
		hub.SetXFSQuota(x)
	}
	if cfg.Workspace.MaxWorkspaceMB > 0 {
		// Stateless: the watcher started in main pauses, this one admits runs.
		hub.SetQuota(&quota.Enforcer{DB: db, Docker: docker, WS: ws, Audit: al, MaxBytes: cfg.Workspace.MaxWorkspaceMB << 20})
	}
	if key := cfg.Observability.EvidenceSigningKey; key != "" {
		// main.go already refused to start on an unusable key.
		if signer, err := evidence.ParseSigningKey(key); err == nil {
			if pq, err := evidence.ParseMLDSAKey(cfg.Observability.EvidenceMLDSAKey); err == nil {
				signer.SetMLDSA(pq)
			}
			hub.SetEvidenceSigner(signer)
		}
		if url := cfg.Observability.EvidenceTSAURL; url != "" {
			if roots, err := evidence.LoadCertPool(cfg.Observability.EvidenceTSACAFile); err == nil {
				hub.SetEvidenceTSA(url, roots)
			}
		}
	}

	health := handlers.NewHealthHandler(hub)
	// Health endpoint is unauthenticated (needed by load-balancer probes) but
	// rate-limited to prevent use as a trivial DoS amplifier.
	r.GET("/health", middleware.RateLimit(120), health.Health)
	// Prometheus metrics endpoint. Callers send "Authorization: Bearer <token>"
	// with METRICS_TOKEN or, when that is not set, with the master API key (also
	// accepted as X-API-Key). It is never served without credentials.
	metricsHandler := gin.WrapH(promhttp.Handler())
	metricsSecret := os.Getenv("METRICS_TOKEN")
	if metricsSecret == "" {
		metricsSecret = cfg.Auth.MasterKey
		slog.Info("METRICS_TOKEN is not set: /metrics requires the master API key (Authorization: Bearer <key>)")
	}
	r.GET("/metrics", func(c *gin.Context) {
		got := c.GetHeader("Authorization")
		if got == "" {
			got = "Bearer " + c.GetHeader("X-API-Key")
		}
		// Constant-time compare to avoid leaking the token via timing,
		// consistent with the master-key comparison in internal/auth.
		if metricsSecret == "" || subtle.ConstantTimeCompare([]byte(got), []byte("Bearer "+metricsSecret)) != 1 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		metricsHandler(c)
	})

	// API documentation — OpenAPI spec + Redoc UI.
	//
	// A relaxed Content-Security-Policy is applied to all /docs/* requests so
	// that the Redoc standalone bundle can be loaded from cdn.jsdelivr.net.
	//
	// We cannot combine r.Static("/docs", …) with r.GET("/docs/", …):
	// r.Static registers GET /docs/*filepath, and registering any explicit
	// /docs/ path on top of that wildcard causes Gin to panic at startup.
	// Instead, a single wildcard handler owns both the CSP override and the
	// trailing-slash redirect.
	docsCSP := "default-src 'none'; " +
		"script-src 'self' 'unsafe-inline' cdn.jsdelivr.net; " +
		"style-src 'self' 'unsafe-inline' fonts.googleapis.com; " +
		"font-src fonts.gstatic.com; img-src 'self' data:"
	docsFS := http.FileServer(http.Dir("docs"))
	docsHandler := func(c *gin.Context) {
		c.Header("Content-Security-Policy", docsCSP)
		fp := c.Param("filepath")
		if fp == "/" || fp == "" {
			c.Redirect(http.StatusMovedPermanently, "/docs/index.html")
			return
		}
		// Strip the /docs prefix so the file server resolves paths within
		// the docs directory (e.g. /openapi.yaml → docs/openapi.yaml).
		c.Request.URL.Path = fp
		docsFS.ServeHTTP(c.Writer, c.Request)
	}
	r.GET("/docs/*filepath", docsHandler)
	r.HEAD("/docs/*filepath", docsHandler)

	// ── SSO / auth routes (enterprise, no API key required) ─────────────────
	if ent.registerAuthRoutes != nil {
		ent.registerAuthRoutes(r)
	} else {
		// Community has no SSO. The dashboard asks anyway; 404 shows up as a
		// failed request in the browser console. "Neither" is the quiet answer.
		r.GET("/auth/providers", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"oidc": false, "saml": false})
		})
	}

	api := r.Group("/api/v1")
	authMW := middleware.APIKeyAuth(db, cfg.Auth.MasterKey, ent.sessions)

	// Per-actor rate limit (after auth, so we know the actor identity).
	actorLimit := cfg.ActorRateLimitPerMin()

	// Build a middleware slice that optionally prepends the rate limiter.
	// When Redis is configured, use the distributed Redis-backed limiters so that
	// multi-instance deployments behind a load balancer share a single counter
	// (preventing the per-instance N×limit bypass).
	buildMW := func(extra ...gin.HandlerFunc) []gin.HandlerFunc {
		var mw []gin.HandlerFunc
		if cfg.Server.RateLimit > 0 {
			if cfg.Redis.Addr != "" {
				mw = append(mw, middleware.NewRedisRateLimit(cfg.Redis.Addr, cfg.Redis.Password, cfg.Redis.DB, cfg.Server.RateLimit))
			} else {
				mw = append(mw, middleware.RateLimit(cfg.Server.RateLimit))
			}
		}
		mw = append(mw, authMW)
		mw = append(mw, middleware.ActingUserClaim(cfg.Auth.ActingUserSecret))
		if actorLimit > 0 {
			if cfg.Redis.Addr != "" {
				mw = append(mw, middleware.NewRedisActorRateLimit(cfg.Redis.Addr, cfg.Redis.Password, cfg.Redis.DB, actorLimit))
			} else {
				mw = append(mw, middleware.ActorRateLimit(actorLimit))
			}
		}
		return append(mw, extra...)
	}

	// Key management — rate-limited + master key required (L-8).
	// Only the master key may create, enumerate, or revoke API keys.
	// Any authenticated non-master key must NOT be able to mint new keys
	// or revoke keys it doesn't own.
	masterMWKeys := middleware.RequireMasterKey()
	keysH := handlers.NewKeyHandler(hub)
	api.POST("/keys", buildMW(masterMWKeys, keysH.Create)...)
	api.GET("/keys", buildMW(masterMWKeys, keysH.List)...)
	api.GET("/whoami", buildMW(keysH.Whoami)...)
	api.DELETE("/keys/:id", buildMW(masterMWKeys, keysH.Revoke)...)
	api.PUT("/keys/:id/secrets", buildMW(masterMWKeys, keysH.SetSecrets)...)

	// Org management — create/list/delete requires master key.
	// GET a specific org, list members, and list org sessions are accessible to
	// org members (enforced inside the handler via requireOrgAccess).
	orgH := handlers.NewOrgHandler(hub)
	// master-only endpoints
	api.POST("/orgs", buildMW(masterMWKeys, orgH.Create)...)
	api.GET("/orgs", buildMW(masterMWKeys, orgH.List)...)
	api.DELETE("/orgs/:id", buildMW(masterMWKeys, orgH.Delete)...)
	// org-member-accessible endpoints (auth required; handler enforces RBAC)
	api.GET("/orgs/:id", buildMW(orgH.Get)...)
	api.GET("/orgs/:id/sessions", buildMW(orgH.ListSessions)...)
	api.GET("/orgs/:id/members", buildMW(orgH.ListMembers)...)
	// member management: master key or org admin (handler enforces)
	api.POST("/orgs/:id/members", buildMW(orgH.AddMember)...)
	api.DELETE("/orgs/:id/members/:principal", buildMW(orgH.RemoveMember)...)

	// All remaining routes — rate-limited + any valid API key
	authGroup := api.Group("/", buildMW()...)

	// Orgs visible to the current actor (switcher / session create).
	authGroup.GET("/me/orgs", orgH.ListMine)

	sessH := handlers.NewSessionHandler(hub)
	authGroup.POST("/sessions", sessH.Create)
	authGroup.GET("/sessions", sessH.List)
	authGroup.GET("/sessions/:id", sessH.Get)
	authGroup.DELETE("/sessions/:id", sessH.Delete)
	authGroup.PATCH("/sessions/:id/labels", sessH.UpdateLabels)

	evH := handlers.NewEvidenceHandler(hub)
	authGroup.GET("/sessions/:id/evidence", evH.Export)
	regH := handlers.NewRegressionHandler(hub)
	authGroup.POST("/sessions/:id/export-case", regH.ExportCase)
	authGroup.GET("/evidence/public-key", evH.PublicKey)
	authGroup.GET("/info", health.Info)

	filesH := handlers.NewFileHandler(hub)
	authGroup.POST("/sessions/:id/files", filesH.Upload)
	authGroup.GET("/sessions/:id/files", filesH.List)
	authGroup.GET("/sessions/:id/workspace.zip", filesH.WorkspaceZip)
	authGroup.GET("/sessions/:id/files/*path", filesH.Download)
	authGroup.DELETE("/sessions/:id/files/*path", filesH.Delete)

	runsH := handlers.NewRunHandler(hub)
	authGroup.POST("/sessions/:id/run", runsH.Execute)
	authGroup.POST("/sessions/:id/run/stream", runsH.Stream)
	authGroup.POST("/sessions/:id/run/async", runsH.Async)
	authGroup.GET("/sessions/:id/runs", runsH.ListBySession)
	authGroup.GET("/runs/:id", runsH.Get)

	snapH := handlers.NewSnapshotHandler(hub)
	authGroup.POST("/sessions/:id/snapshots", snapH.Create)
	authGroup.GET("/sessions/:id/snapshots", snapH.List)
	authGroup.GET("/snapshots/:id/download", snapH.Download)
	authGroup.DELETE("/snapshots/:id", snapH.Delete)

	artH := handlers.NewArtifactHandler(hub)
	authGroup.POST("/sessions/:id/artifacts", artH.Promote)
	authGroup.GET("/artifacts", artH.List)
	authGroup.GET("/artifacts/:id/download", artH.Download)
	authGroup.DELETE("/artifacts/:id", artH.Delete)

	auditH := handlers.NewAuditHandler(hub)
	authGroup.GET("/audit", auditH.List)
	authGroup.GET("/audit/integrity", auditH.Integrity)

	// Cost endpoints — session/org cost tracking and budget management
	costH := handlers.NewCostHandler(hub, costTracker)
	authGroup.GET("/sessions/:id/costs", costH.GetSessionCosts)
	authGroup.GET("/costs/breakdown", costH.GetCostBreakdown)
	authGroup.GET("/costs/alerts", costH.GetAlerts)
	authGroup.POST("/costs/alerts/:id/resolve", costH.ResolveAlert)
	authGroup.GET("/orgs/:id/costs", costH.GetOrgCosts)
	authGroup.POST("/orgs/:id/budget", costH.SetBudget)
	authGroup.GET("/costs/rates", costH.GetRates)

	// Verify checkpoints — post-run / post-step assertions + evidence export
	verifyStore := verify.NewStore(db)
	verifyH := handlers.NewVerifyHandler(hub, verifyStore)
	authGroup.POST("/verify", verifyH.Evaluate)
	authGroup.GET("/verify/controls", verifyH.Controls)
	authGroup.POST("/verify/controls", verifyH.Controls)
	authGroup.POST("/verify/evidence", verifyH.Evidence)
	authGroup.GET("/verifications/:id/evidence", verifyH.GetEvidence)
	authGroup.GET("/sessions/:id/verifications", verifyH.ListBySession)

	// Business steps — declare a process step; the step policy allows or denies it
	stepSvc := steps.NewService(steps.NewPGRepo(db), ent.stepHook)
	hub.SetSteps(stepSvc)
	stepsH := handlers.NewStepsHandler(hub, stepSvc)
	authGroup.POST("/sessions/:id/steps", stepsH.Declare)
	authGroup.GET("/sessions/:id/steps", stepsH.List)
	authGroup.POST("/sessions/:id/steps/use", stepsH.Use)

	approvalsH := handlers.NewApprovalsHandler(hub)
	authGroup.GET("/approvals", approvalsH.List)
	authGroup.POST("/approvals/:id/approve", approvalsH.Approve)
	authGroup.POST("/approvals/:id/deny", approvalsH.Deny)
	authGroup.POST("/sessions/:id/abort", approvalsH.Abort)
	// Short-lived links: the token is the credential, so these routes take no API key.
	// They are rate-limited by IP. The token is accepted only in the body.
	linkLimit := middleware.RateLimit(30)
	api.POST("/approval-links/:id/approve", linkLimit, approvalsH.LinkApprove)
	api.POST("/approval-links/:id/deny", linkLimit, approvalsH.LinkDeny)
	api.POST("/approval-links/:id/abort", linkLimit, approvalsH.LinkAbort)

	fetchH := handlers.NewFetchHandler(hub)
	authGroup.POST("/sessions/:id/fetch", fetchH.Fetch)
	brokerH := handlers.NewBrokerHandler(hub)
	authGroup.POST("/sessions/:id/s3", brokerH.S3)
	authGroup.POST("/sessions/:id/query", brokerH.Query)
	authGroup.POST("/sessions/:id/mongo", brokerH.Mongo)
	authGroup.POST("/sessions/:id/github", brokerH.GitHub)

	// Natural Language Policy endpoints — LLM-powered policy generation
	nlPolicyH := handlers.NewNLPolicyHandler(hub)
	authGroup.POST("/policies/parse", nlPolicyH.ParsePolicy)
	authGroup.POST("/policies/validate", nlPolicyH.ValidatePolicy)
	authGroup.POST("/policies/compile", nlPolicyH.CompilePolicy)
	authGroup.GET("/policies/templates", nlPolicyH.ListTemplates)
	authGroup.GET("/policies/templates/:name", nlPolicyH.GetTemplate)
	authGroup.POST("/policies/from-template/:name", nlPolicyH.FromTemplate)

	// Session Templates endpoints — marketplace and template-based session creation
	templatesH := handlers.NewTemplateHandler(templatesManager, hub)
	authGroup.GET("/templates", templatesH.ListTemplates)
	authGroup.GET("/templates/:id", templatesH.GetTemplate)
	authGroup.GET("/templates/slug/:slug", templatesH.GetTemplateBySlug)
	authGroup.POST("/templates", templatesH.CreateTemplate)
	authGroup.PUT("/templates/:id", templatesH.UpdateTemplate)
	authGroup.DELETE("/templates/:id", templatesH.DeleteTemplate)
	authGroup.POST("/templates/:id/use", templatesH.CreateSessionFromTemplate)

	// Missions — reusable verified tool sequences (workflow-as-asset)
	if missionsManager != nil {
		missionsH := handlers.NewMissionHandler(missionsManager, hub)
		authGroup.GET("/missions", missionsH.List)
		authGroup.POST("/missions", missionsH.Create)
		authGroup.GET("/missions/slug/:slug", missionsH.GetBySlug)
		authGroup.GET("/missions/:id", missionsH.Get)
		authGroup.PUT("/missions/:id", missionsH.Update)
		authGroup.DELETE("/missions/:id", missionsH.Delete)
		authGroup.POST("/missions/:id/runs", missionsH.RecordRun)
		authGroup.GET("/missions/:id/runs", missionsH.ListRuns)
		authGroup.GET("/missions/:id/runs/:run_id", missionsH.GetRun)
		authGroup.PATCH("/missions/:id/runs/:run_id", missionsH.UpdateRun)
		authGroup.POST("/missions/:id/runs/:run_id/attribute-costs", missionsH.AttributeRunCosts)
		authGroup.GET("/missions/:id/runs/:run_id/costs", missionsH.GetRunCosts)
		authGroup.GET("/missions/:id/costs", missionsH.GetMissionCosts)
	}

	// Replay endpoints — checkpoint creation, restore, fork (time-travel debugging)
	if replayMgr != nil {
		replayH := handlers.NewReplayHandler(hub, replayMgr)
		authGroup.POST("/sessions/:id/checkpoints", replayH.CreateCheckpoint)
		authGroup.GET("/sessions/:id/checkpoints", replayH.ListCheckpoints)
		authGroup.GET("/sessions/:id/checkpoints/:checkpoint_id", replayH.GetCheckpoint)
		authGroup.POST("/sessions/:id/checkpoints/:checkpoint_id/restore", replayH.RestoreCheckpoint)
		authGroup.POST("/checkpoints/:checkpoint_id/fork", replayH.ForkCheckpoint)
		authGroup.DELETE("/sessions/:id/checkpoints/:checkpoint_id", replayH.DeleteCheckpoint)
	}

	// Multi-agent collaboration endpoints — WebSocket + messaging
	if collabManager != nil && collabHub != nil {
		collabH := handlers.NewCollabHandler(collabManager, collabHub, hub)
		authGroup.GET("/sessions/:id/ws", collabH.WebSocket)
		authGroup.GET("/sessions/:id/agents", collabH.GetActiveAgents)
		authGroup.GET("/sessions/:id/messages", collabH.GetMessages)
		authGroup.POST("/sessions/:id/messages", collabH.SendMessage)
		authGroup.POST("/sessions/:id/enable-collaboration", collabH.EnableCollaboration)
		authGroup.GET("/sessions/:id/graph", collabH.GetAgentGraph)
		authGroup.POST("/sessions/:id/graph/edges", collabH.AddGraphEdge)
		authGroup.DELETE("/sessions/:id/graph/edges/:edge_id", collabH.RemoveGraphEdge)
	}

	// Policy endpoints expose Rego source and dry-run eval — restrict to the
	// master key so regular API keys cannot enumerate allowed commands (L-8).
	masterMW := middleware.RequireMasterKey()
	polH := handlers.NewPolicyHandler(hub)
	authGroup.GET("/policy", masterMW, polH.Get)
	authGroup.POST("/policy/eval", masterMW, polH.Eval)
	authGroup.GET("/regression-cases", masterMW, regH.ListCases)
	authGroup.POST("/policies/simulate", masterMW, regH.Simulate)
	authGroup.POST("/policies/compare", masterMW, polH.Compare)

	// Docker management endpoints — image operations are master-key only;
	// per-session stats/logs use the normal session-access check.
	dockerH := handlers.NewDockerHandler(hub)
	api.GET("/docker/images", buildMW(masterMWKeys, dockerH.ListImages)...)
	api.POST("/docker/images/pull", buildMW(masterMWKeys, dockerH.PullImage)...)
	authGroup.GET("/sessions/:id/stats", dockerH.SessionStats)
	authGroup.GET("/sessions/:id/logs", dockerH.SessionLogs)

	r.NoRoute(func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	})

	return r
}

// newXFSQuota returns the hard workspace quota when WORKSPACE_QUOTA=xfs (main
// has verified the filesystem at startup), or nil.
func newXFSQuota(cfg *config.Config, db *sqlx.DB, docker *dockerpkg.Client) *quota.XFS {
	if cfg.Workspace.Quota != "xfs" || cfg.Workspace.MaxWorkspaceMB <= 0 {
		return nil
	}
	host := cfg.Workspace.DockerHostBaseDir
	if host == "" {
		host = cfg.Workspace.BaseDir
	}
	return &quota.XFS{Docker: docker, NextID: quota.DBProjectIDs(db), HostBaseDir: host, MaxBytes: cfg.Workspace.MaxWorkspaceMB << 20, Image: cfg.Docker.DefaultImage}
}
