# VaultRun Security Model

## Threat Model

VaultRun is designed to safely execute untrusted AI agent code. The primary threats are:

1. **Code escaping its container** — malicious code breaking out of the sandbox
2. **Path traversal** — accessing files outside the session workspace
3. **Shell injection** — command arguments being misinterpreted as shell syntax
4. **Resource exhaustion** — a single agent consuming all host resources
5. **Unauthorized API access** — agents accessing other sessions' data
6. **Data exfiltration** — unauthorized network egress from sandboxed code
7. **Malicious images** — container images that bypass sandbox controls
8. **SSO identity spoofing** — forged OIDC tokens or SAML assertions to impersonate users
9. **Session hijacking** — theft of session cookies to bypass API key authentication

## Mitigations

### Container Isolation

| Control | Implementation |
|---|---|
| No privileged containers | `Privileged: false` (Docker default + enforced) |
| Drop all capabilities | `CapDrop: ["ALL"]`, `CapAdd: []` |
| No new privileges | `SecurityOpt: ["no-new-privileges"]` |
| Non-root user | `User: "nobody"` in container config |
| Network disabled by default | `NetworkMode: "none"` unless explicitly enabled |
| No host network | Never uses `NetworkMode: "host"` |
| CPU + memory limits | NanoCPUs + hard memory limit (swap disabled) |
| PID limit | `PidsLimit: 512` — blocks fork-bomb attacks |
| Read-only root filesystem | `ReadonlyRootfs: true` — container image layers are immutable; prevents processes from modifying shared image state |
| Writable `/tmp` (tmpfs) | A 64 MB `tmpfs` is mounted at `/tmp`; the only writable location outside `/workspace`. Size-limited to prevent host memory exhaustion |
| Home directory isolation | `HOME=/tmp` — tools that write to `$HOME` (pip cache, Python bytecode, etc.) land in the ephemeral `/tmp` tmpfs, not the rootfs |
| No docker.sock exposure | Sandboxes never get the Docker socket, and under Compose neither does the API (see the docker guard below) |
| Seccomp syscall filter | Embedded vaultrun profile applied at compile time via `//go:embed`; no external file dependency |
| User-space kernel (optional) | `DOCKER_RUNTIME=runsc` runs every sandbox under gVisor, so a kernel exploit in sandboxed code hits gVisor's Sentry instead of the host kernel. The API refuses to start if the runtime is not registered, and `session.created` audit entries record it. See [configuration.md](configuration.md#sandbox-runtime-gvisor) |

### Network Egress Filtering

When a session is created with `allowed_hosts` set and `network_enabled: true`:

1. A **dedicated per-session Docker bridge network** is created
2. Host-side **iptables rules** are applied to the bridge interface (`br-<networkID[:12]>`) via a custom chain (`vr-<containerID[:12]>`) in the host network namespace (under Compose through the `netpolicy` helper container, see [configuration.md](configuration.md#network-egress-filtering))
3. The chain allows: DNS (UDP/TCP 53), ESTABLISHED/RELATED replies, and IPs resolved from `allowed_hosts` — everything else is **dropped**
4. On session stop, rules and the Docker network are removed

Sessions without `allowed_hosts` (but with `network_enabled: true`) get the same dedicated network, with rules that allow the internet but **drop private, loopback, link-local and CGNAT ranges**: the network the host sits in, other machines in the VPC and the cloud metadata service (`169.254.169.254`, which hands out the host's cloud credentials). `SANDBOX_ALLOW_PRIVATE_NETWORKS=true` lifts that for deployments that want sandboxes on the internal network; without iptables (no helper, no root) such sessions fall back to the default bridge without filtering and the API logs a warning.

In both modes, traffic from the sandbox to the **host itself** (the bridge gateway or any host address, which passes iptables' INPUT chain rather than FORWARD) is dropped except DNS to the gateway, so services the host runs on `0.0.0.0` are out of reach.

Sessions with `network_enabled: false` have no network at all, and `allowed_hosts` together with `network_enabled: false` is rejected with `400` (before v0.4.5 the list was ignored without a word).

### Workspace files

The sandbox controls its workspace and can replace any file or directory with a symlink at any moment, including between a check and an open. Every file operation the API performs on a workspace (downloads, uploads, the workspace zip, snapshots and their restore, evidence hashing, artifact promotion, the file list) goes through an `os.Root` for that workspace: the kernel resolves each path component inside it and refuses to leave it, through `..`, an absolute symlink or a symlink to a directory outside. Before v0.4.13 a sandbox could win that race and have the API read its own `/proc/self/environ` (master key, database password, signing keys) or write into another session's workspace on snapshot restore.

### Workspace size

`MAX_WORKSPACE_MB` caps each session's workspace. Uploads over the cap are refused; what the sandbox writes itself is measured every 5 seconds, and a sandbox over its cap is **paused** (all its processes frozen, background ones included) with a `session.quota_exceeded` audit entry. Runs are refused with `507` until files are deleted through the API; the next run then resumes the sandbox. The overshoot is bounded by what a sandbox can write in those seconds. With `WORKSPACE_QUOTA=xfs` (workspaces on XFS mounted with `prjquota`) each session directory gets an XFS project quota instead: a hard limit enforced by the kernel, with no overshoot. See [production-hardening.md](production-hardening.md).

### Run timeouts

Docker cannot kill a process started with `docker exec`, so before v0.4.13 a timed-out run only stopped being waited for and kept running. Every sandbox now has a supervisor mounted read-only at `/.vaultrun/vr-exec` (the API's static binary); each command runs under it in a process group of its own, and at the deadline the supervisor kills that group. The run is recorded as `timeout` with exit status 124 and keeps the output it produced.

### Docker socket (the docker guard)

Access to the Docker socket is root on the host: a client can start a privileged container with `/` mounted. Under Compose the API does not have it. The `docker-guard` service (`internal/dockerguard`) is the only container with the socket; it serves the Docker API to the API on a socket of its own and forwards a request only when it is one the API makes, with the settings the API uses:

- **Containers:** created only with the `vaultrun.managed` label, `no-new-privileges`, VaultRun's seccomp profile and the configured runtime; no privileges, added capabilities, host namespaces, devices (except NVIDIA GPUs), published ports, sysctls or cgroup changes. The only bind mount allowed is a session directory directly in the workspace base, checked at create and again at start; the only volume is `vaultrun-tools`. The request is re-encoded from what was checked, so fields the guard does not know never reach the daemon.
- **Other operations** (inspect, exec, logs, archive, stop, remove, ...) only on VaultRun's own containers; exec IDs only when the guard created them. `iptables` runs only in the netpolicy helper, only on VaultRun's `vr-*` chains and the jumps to them for one sandbox bridge.
- **Workspaces:** the base directory belongs to root (readable by the API's group), so the API cannot create, rename or remove session directories and cannot swap one for a symlink to a host path before Docker mounts it. The guard creates and removes them. It also runs the XFS quota tool, from its own image and binary, not from the volume the API writes.
- Everything else (listing containers, builds, image import, volumes with driver options, other networks) gets `403`, and the guard logs it.

The guard has no network, a read-only filesystem and only the `CHOWN`, `DAC_OVERRIDE` and `FOWNER` capabilities. A compromised API can still do what the API may do: run sandboxes, read and write workspaces, and pull images. It can no longer take the host. Outside Compose (the API binary on a host), run `vaultrun-api docker-guard` the same way, or the API logs at startup that it talks to the daemon directly.

### Image Signature Verification (cosign)

When `COSIGN_PUBLIC_KEY` is set, every `CreateSandbox` call:

1. Looks up the `cosign` binary on PATH (fails closed if absent)
2. Runs `cosign verify --key <file> <image>`
3. Rejects the sandbox creation if the signature is absent or invalid

This prevents unsigned or tampered images from being run even if they are cached locally.

### Command Execution

Shell injection is prevented by design:

```go
// The command and args are passed as SEPARATE fields to Docker exec API.
// They are NEVER concatenated into a shell command string.
ContainerExecCreate(ctx, containerID, types.ExecConfig{
    Cmd: append([]string{command}, args...),  // NO shell
    ...
})
```

The API also validates that the command string does not contain shell metacharacters
(`;`, `|`, `&`, `$`, `` ` ``, `\`, `<`, `>`, `{`, `}`, `(`, `)`).

Environment variable keys and values injected via the `env` field are validated to
reject null bytes, newlines, and `=` characters that could corrupt the Docker exec
environment string.

### Path Traversal Prevention

All user-provided file paths are sanitized before use:

```go
func (m *Manager) SafePath(sessionID uuid.UUID, userPath string) (string, error) {
    root := m.sessionPath(sessionID)
    cleaned := filepath.Clean("/" + userPath)   // Normalize
    resolved := filepath.Join(root, cleaned)     // Join with root

    // Verify the result is still inside root
    if !strings.HasPrefix(resolved, root+string(os.PathSeparator)) {
        return "", fmt.Errorf("path traversal detected")
    }
    return resolved, nil
}
```

This prevents `../../../etc/passwd`, URL-encoded variants, and other traversal patterns.

### API Authentication

- All API endpoints (except `/health`) require an API key; `/metrics` requires `METRICS_TOKEN`, or the master key when that is unset via `Authorization: Bearer <key>`
- Keys are stored as SHA-256 hashes — plaintext is never persisted
- Keys are generated with 32 bytes of cryptographic randomness
- A `master` key is available for bootstrapping but can be left empty after initial setup
- Key prefix (`vr_xxxx`) is stored for identification without exposing the secret
- Per-actor rate limiting prevents brute-force attacks on the key space

### Database TLS

The connection to PostgreSQL supports full TLS configuration:

| `DB_SSL_MODE` | Effect |
|---|---|
| `verify-full` | Full certificate verification (recommended for production) |
| `verify-ca` | CA chain verification (no hostname check) |
| `require` | Encrypted but server identity not verified |
| `disable` | No TLS (triggers startup warning; dev only) |

See [configuration.md](configuration.md) for the full list of `DB_SSL_*` variables.

### Output Size Limits

- Maximum output (stdout + stderr combined) per run: 10 MB (configurable via `MAX_OUTPUT_MB`)
- Maximum file upload size: 100 MB (configurable via `MAX_FILE_MB`)
- Excess output is truncated — the run still completes and `output_truncated: true` is set on the response

### Timeouts

- Each run has a configurable `timeout_seconds` (default: 30, max: 3600)
- Timeout is enforced via Go `context.WithTimeout` + Docker exec kill
- The API server itself has `ReadTimeout` (30s) and `WriteTimeout` (120s)

### Workspace Isolation

- Each session gets a unique UUID-named directory: `/data/workspaces/{session_id}/`
- No cross-session file access is possible at the filesystem level
- File metadata is stored per-session in Postgres
- Workspace directories are created with `0700` permissions (owner-only)

### Async Callback Security

Webhook callbacks (fired when async runs complete) include an `X-VaultRun-Signature`
header when `WEBHOOK_SECRET` is set:

```
X-VaultRun-Signature: sha256=<hmac-hex>
```

The HMAC-SHA256 signature is computed over the raw JSON request body using the
configured secret. Receivers should verify this before processing the payload.
Failed deliveries are retried with exponential backoff (up to 3 attempts).

### SSO Authentication

When OIDC or SAML is configured, the following security controls apply:

| Control | Implementation |
|---|---|
| PKCE (OIDC) | `code_challenge_method=S256` — prevents authorization code interception |
| State parameter | Random 128-bit nonce stored in a short-lived `HttpOnly` cookie; validated on callback to prevent CSRF |
| Code verifier | Stored in a separate short-lived cookie; cleared after one use |
| Session cookie | `HttpOnly`, `Secure` (when TLS active), `SameSite` defaults; signed HS256 JWT |
| JWT signing | HS256 with `SSO_SESSION_SECRET` (≥32 bytes required) via `lestrrat-go/jwx/v3` |
| Session expiry | Configurable via `SSO_SESSION_MAX_AGE_HOURS`; default 24 hours |
| User → API key | Each SSO identity maps to a dedicated VaultRun API key; the key is looked up by primary key UUID from the session JWT on every request |
| SAML signature | `crewjam/saml` validates `goxmldsig` XMLDSig on every assertion |
| SAML metadata source | `SAML_IDP_METADATA_FILE` loads IdP metadata from a local file (eliminates live-URL MITM risk); `SAML_IDP_METADATA_URL` is the fallback for convenience |
| OIDC token verification | ID token signature verified against IdP JWKS; `iss`, `aud`, `exp`, and `nonce` validated; JWKS cached 15 min with stale-set fallback |
| Session jti + revocation | Every session JWT carries a unique `jti`; logout adds it to Redis (TTL = remaining session lifetime) — stolen tokens are rejected immediately after logout when `REDIS_ADDR` is configured |
| Key re-issue | If the API key linked to an SSO user is revoked, a new key is created automatically on next login |
| Audit logging | Every `sso_login` event is written to the audit trail with provider and actor |
| Server validation required | `SSO_SESSION_SECRET` must be ≥32 bytes; server refuses to start if it is empty or too short and SSO is enabled |

**SSO does not grant master key privileges.** SSO users are regular API key actors
subject to the same RBAC and rate limits as any other key.

### Audit Trail

Every security-relevant event generates an immutable audit log:

```
session.created    — who created what session with what parameters
session.deleted    — who deleted what session
session.expired    — idle timeout triggered by the cleanup service
file.uploaded      — who uploaded what file to which session
file.downloaded    — who downloaded what file from which session
command.started    — what command started in which session
command.finished   — result (exit code, duration)
command.failed     — failure reason
```

Audit logs have no update or delete endpoints.

With `AUDIT_HMAC_KEY` set, entries are also signed and **chained**: each carries its sequence number and the previous entry's signature under its own HMAC, and a signed head row records the newest entry. Someone who can write to the database can therefore no longer edit an entry, clear its signature, move its timestamp or delete entries without it showing: `GET /api/v1/audit/integrity` (and the dashboard's Audit page, on every page) reports the whole log, and the API checks it every five minutes and logs `audit: LOG INTEGRITY COMPROMISED`. Whoever holds the key can still rewrite the chain, so keep the key out of the database host's reach and ship the log to an external store (`AUDIT_EXPORT_URL`) for stronger guarantees. Details: [configuration.md](configuration.md).

For someone outside your installation, HMAC proves nothing: only the key holder can check it. **Evidence packs** (`EVIDENCE_SIGNING_KEY` and `EVIDENCE_MLDSA_KEY`) sign a session's full record (configuration and sandbox runtime, every command and its output hash, the input and workspace hashes of each run, audit entries with their verification result) with Ed25519 and ML-DSA-44, and the auditor verifies them offline with both public keys: `vaultrun evidence verify pack.json --key vaultrun-evidence.pub --pq-key vaultrun-evidence-mldsa.pub`. See [features/evidence-packs.md](features/evidence-packs.md).

---

## Remaining Limitations

| Limitation | Notes |
|---|---|
| No secret injection at the container level | Env vars in runs are stored as plaintext JSONB in Postgres. Use a secrets broker sidecar for sensitive values. |
| Single host | One server runs the API and every sandbox. There is no failover: when it goes down, running sandboxes and in-flight runs are lost; sessions, files and the audit log come back from a backup. See [operations.md](operations.md) |
| Docker socket on host | The docker guard holds it, not the API (above); the guard itself is root-equivalent, so keep the host dedicated to VaultRun |
| Shared host kernel by default | With the default `runc` runtime, container escape attacks are mitigated by seccomp + CapDrop but not eliminated. Set `DOCKER_RUNTIME=runsc` (gVisor) for untrusted code; there is no microVM (Firecracker) runner yet |
| OPA policy file only | The policy hook supports OPA/Rego; no UI for rule management |

## Recommendations for Production

Before production, have VaultRun tested by an independent party; [security-assessment.md](security-assessment.md) is the brief to give them (scope, setup, accounts, focus areas, earlier findings).

The API refuses to start with open defaults unless `VAULTRUN_INSECURE_DEV=true` is set (the quickstart `.env.example` sets it); remove it in production. See [production-hardening.md](production-hardening.md).

**API server:**
1. Run the API server as a non-root user. If you run it on the host and use `allowed_hosts`, it needs `CAP_NET_ADMIN` for iptables; under Compose the `netpolicy` helper holds that capability instead
2. Enable TLS — either via `TLS_CERT_FILE`/`TLS_KEY_FILE` or a reverse proxy (nginx/caddy)
3. Set `DB_SSL_MODE=verify-full` with a CA certificate
4. Set `MASTER_API_KEY` to a cryptographically random value and clear it after bootstrapping
5. Set `DOCKER_IMAGE_ALLOWLIST` to restrict container images to your approved set
6. Set `COSIGN_PUBLIC_KEY` and sign all approved images — fail closed on unsigned images
7. Set `DOCKER_RUNTIME=runsc` (gVisor) when sandboxes run code you do not trust, so it does not run directly on the host kernel
7. Set `WEBHOOK_SECRET` for all async callback endpoints
8. Place the API behind a firewall; only expose port 8080/443 to trusted callers
9. Monitor audit logs for anomalous patterns (unusual commands, high file download rates)
10. Set up log rotation for workspace directories
11. Use the Redis Streams backend (`REDIS_ADDR`) for async runs in production

**SSO (when using OIDC or SAML):**
12. Set `SSO_SESSION_SECRET` to a 32+ byte random value (`openssl rand -hex 32`)
13. Set `SSO_SESSION_SECURE=true` (default when TLS is active) — session cookies must not travel over plaintext HTTP
14. Configure `CORS_ALLOWED_ORIGINS` to include only your frontend's origin — prevents cross-origin cookie theft
15. Use short `SSO_SESSION_MAX_AGE_HOURS` (8–24 h) and ensure users re-authenticate on sensitive actions
16. For SAML: use a 2048-bit RSA SP key minimum; rotate annually
17. For SAML: set `SAML_IDP_METADATA_FILE` to a locally trusted copy of the IdP metadata XML — avoids the MITM risk of fetching from a live URL on every restart
18. Set `REDIS_ADDR` when using SSO — enables server-side session revocation so that logout immediately invalidates the JWT regardless of its expiry time
17. Verify your IdP enforces MFA before trusting SSO assertions for admin-level API keys

**MCP server (HTTP transport):**
18. Always set `MCP_AUTH_TOKEN` when using `MCP_TRANSPORT=http`; the server refuses to start without it
19. Set `MCP_TLS_CERT`/`MCP_TLS_KEY` or deploy behind a TLS-terminating proxy
20. Set `MCP_ALLOWED_ORIGINS` to the specific origin(s) of your agent — never `*` in production
21. Keep `MCP_RATE_LIMIT` at or below 60/min; lower for public-facing deployments
