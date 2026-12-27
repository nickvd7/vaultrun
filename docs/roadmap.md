# VaultRun Roadmap

Status as of **v1.0.0** (2026-12-27).

## Shipped

### MVP (v0.1)
- [x] Session management API
- [x] Docker sandbox runner (one container per session)
- [x] File vault (upload / download / list)
- [x] Command execution via Docker exec (no shell injection)
- [x] Audit logging
- [x] API key authentication
- [x] React dashboard
- [x] Go CLI
- [x] Go + Python SDKs
- [x] Docker Compose deployment
- [x] Unit + integration tests

### v0.2 — Hardening
- [x] Seccomp profiles for containers
- [x] Image allowlist in policy hook
- [x] Per-session network policies (allowlist specific hosts)
- [x] TLS termination (HTTPS via TLS_CERT_FILE/TLS_KEY_FILE)
- [x] ACME / Let's Encrypt helpers (`ACME_DOMAIN`, `ACME_EMAIL`, `ACME_CACHE_DIR`; HTTP-01 + autocert)
- [x] Rate limiting (IP + per-actor; Redis-backed fixed 1-minute buckets when `REDIS_ADDR` is set)
- [x] Session idle timeout cleanup (background goroutine)
- [x] Streaming run output via SSE
- [x] Run artifacts: automatic detection of new files post-run

### v0.3 — Multi-tenancy
- [x] Organizations / teams (`POST/GET/DELETE /api/v1/orgs`, slug auto-generation)
- [x] Per-org API key namespacing (`org_id` FK on `api_keys`; keys scoped to org on creation)
- [x] RBAC (viewer / executor / admin roles on `org_members`; enforced per-endpoint)
- [x] Session sharing within org (`org_id` on sessions; org members see shared sessions in `GET /sessions`; `GET /orgs/:id/sessions`)

### v0.3.0 — Killer features (6/6)
Originally proposed under `docs/features/`; all shipped in **v0.3.0**, hardened in **v0.3.1**.

- [x] **Session Replay & Time-Travel Debugging** — checkpoints, restore/fork; `internal/replay`, `/api/v1/sessions/:id/checkpoints*` ([spec](features/session-replay.md))
- [x] **Browser Automation Layer** — Playwright image + 8 MCP tools (`browser_*`); `internal/browser`, `sdk/mcp/browser.go` ([spec](features/browser-automation.md) · [ops](browser-automation.md))
- [x] **Live Multi-Agent Collaboration** — WebSocket + Redis presence/messaging; `internal/collab` ([spec](features/multi-agent-collaboration.md))
- [x] **Natural Language Policy Engine** — LLM → OPA / iptables / limits; `internal/nlpolicy`, `/api/v1/policies/*` ([spec](features/natural-language-policy.md) · [ops](natural-language-policy.md))
- [x] **Cost Intelligence Dashboard** — metrics, budgets, alerts; `internal/cost`, `/api/v1/costs*` ([spec](features/cost-intelligence.md))
- [x] **Session Templates Marketplace** — templates CRUD + one-click use; `internal/templates`, `/api/v1/templates*` ([spec](features/session-templates.md))

Security follow-up: [security-testing-report.md](security-testing-report.md). Overview: [features/README.md](features/README.md).

### v0.4 — Advanced runners (partial)
- [x] Warm container pool for low-latency startup (`WARM_POOL_SIZE` / `WARM_POOL_IMAGE`)
- [x] GPU runner support (`DOCKER_GPU_DEVICES`; `gpu_enabled` session flag)

### v0.5 — Policy engine
- [x] Open Policy Agent (OPA) integration
- [x] Per-session command allowlist/denylist
- [x] File access policies
- [x] Network egress policies (per-session iptables allowlist)
- [x] Policy compare (`/policies/compare`), stable `reason_code`s, approval impact previews ([spec](features/policy-compare.md))
- [x] `vaultrun doctor` read-only preflight

### v0.6 — Secrets & state
- [x] Secrets broker (Vault KV v2 + AWS Secrets Manager + env fallback)
- [x] Persistent workspace snapshots
- [x] Session resume from snapshot
- [x] Cross-session artifact sharing

### v0.7 — MCP & AI integrations
- [x] MCP server — stdio + HTTP (sandbox/DB/AWS/ops + browser tools)
- [x] MCP security (Bearer auth, rate limits, TLS, audit redaction)
- [x] CI Runner (`cmd/ci-runner/`)
- [x] Database MCP tools (SQLite, PostgreSQL, MongoDB)
- [x] Go + Python SDK extensions
- [x] Agent SDK examples (LangChain + AutoGen)

### v0.8 — Dashboard
- [x] Next.js dashboard (`/dashboard`, sessions, audit, costs, proxy)

### Enterprise (VaultRun Enterprise edition)
- [x] SSO — OIDC (PKCE) + SAML 2.0 (ships in private Enterprise overlay; `go build -tags enterprise`)
- [x] Enterprise audit export (`AUDIT_EXPORT_URL` / `AUDIT_EXPORT_SECRET`)
- [x] Acquisition paths — [vaultrun.dev/#enterprise](https://vaultrun.dev/#enterprise) · [one-pager](https://vaultrun.dev/enterprise.html)

Get Enterprise: evaluate (free for dev/test), production license, or sales — requests to **mail@030.dev**.

### Release v0.5.0 (2026-11-18)

- [x] The API no longer has the Docker socket; `docker-guard` is the only container that does
- [x] gVisor by default in production (`make gvisor`, or `DOCKER_RUNTIME=runc` to keep the host kernel)
- [x] Run timeouts kill the command; XFS project quotas; a hard cap on workspace size
- [x] Race-free workspace file I/O, and filtered sandbox egress (no host, metadata or private ranges)
- [x] Signed evidence packs, RFC 3161 timestamps and bulk export
- [x] `make backup` / `make restore`, `make harden` and `make purge`
- [x] Dashboard sign-in with SSO for VaultRun Enterprise

## Future / deferred

These remain intentional non-goals until there is clear demand and infrastructure capacity:

| Item | Why deferred |
|---|---|
| Kubernetes runner backend | Needs cluster-oriented scheduling & ops story |
| Firecracker microVM runner | Requires host kernel / nested virt support |
| Shared runner pool with scheduling | Depends on Kubernetes (or equivalent) control plane |
| Hosted control plane (SaaS) | Conflict with self-hosted positioning; separate product decision |
| Multi-region active-active | Complex consistency & networking; see docs/multi-region.md notes |

## Near-term (backlog hints)

- [x] Let's Encrypt / ACME helpers for API TLS (`ACME_*` + compose cache volume)
- [x] Redis-backed rate limiting when `REDIS_ADDR` is set (fixed 1-minute buckets; true ZSET sliding window optional later)
- [x] Richer dashboard Session UX and org switcher (`GET /me/orgs`, sidebar switcher, session links, `replay_enabled` on create)
- [x] Missions foundation (reusable tool sequences API)
- [x] Verify checkpoints (`POST /api/v1/verify`, MCP `verify_checkpoint`)
- [x] Agent swarm graph foundation (`/sessions/:id/graph`)
- [x] Agent memory MCP tools (`.vaultrun/memory/`)
- [x] Local Inference Action Gateway — OpenAI-compat sidecar for Ollama/LM Studio/vLLM (`cmd/local`, `internal/localgateway`); see [local-gateway.md](local-gateway.md)
- [x] Verify controls suite — frozen pos/neg evaluator self-check (`GET|POST /api/v1/verify/controls`, MCP `verify_controls`); see [features/verify-controls.md](features/verify-controls.md)
- [x] Verify evidence export — sealed digests + optional HMAC (`POST /api/v1/verify/evidence`, MCP `verify_evidence`); control-suite v2 anti-shortcut; see [features/verify-evidence.md](features/verify-evidence.md)
- [x] Session evidence packs — Ed25519-signed record of a session (config, runtime, runs, file hashes, audit), verified offline with `vaultrun evidence verify`; see [features/evidence-packs.md](features/evidence-packs.md)
- [ ] Optional public “starting from” commercial packaging — **blocked on pricing**; scaffold lives in the private Enterprise overlay
