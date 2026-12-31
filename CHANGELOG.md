# Changelog

All notable changes to VaultRun are documented here.
Format follows [Keep a Changelog](https://keepachangelog.com/en/1.0.0/).

---

## [Unreleased]

### Fixed
- **MCP workspace paths.** File tools (`upload_file`, `read_file`, `delete_file`, `create_artifact`) and verify `file_exists` accept a leading `/workspace/` prefix and strip it before calling the API, so agents that pass absolute container paths land at `/workspace/<file>` instead of `/workspace/workspace/<file>`. Relative paths are unchanged; traversal checks still apply. REST API semantics are unchanged — only the MCP layer normalizes. See [docs/mcp.md](docs/mcp.md).

---

## [1.0.0] — 2026-12-27

### Upgrade Notes (from v0.6.0 to v1.0.0)

- **Back up Postgres before upgrading.** Migrations through `031` (schema version 31: steps-only sessions, step spend, approvals, run context hashes, regression cases) run automatically at API start.
- **`STEP_ENFORCE=true` is the production default** in `make prod-env`, the DigitalOcean Compose overlay, and the Helm chart. The process default stays `false` for quickstart. With enforcement on, `vaultrun-local` automatically declares steps when the caller does not supply a `step_id`.
- **SAML SP certificate env vars** are `SAML_CERT_FILE` / `SAML_KEY_FILE` (not `SAML_SP_*`).
- **Hybrid post-quantum evidence signing** (`ed25519+ml-dsa-44`) needs Go 1.27 and `EVIDENCE_MLDSA_KEY`. `evidence verify --pq-key` refuses packs that claim only Ed25519 (downgrade protection). Verify pre-hybrid packs without `--pq-key`.
- **Multi-provider `vaultrun-local`:** set `LOCAL_GATEWAY_UPSTREAM_API_KEY` for cloud upstreams, `LOCAL_GATEWAY_UPSTREAM_PROVIDER` (`auto`/`openai`/`anthropic`/`gemini`) for the wire protocol, and `LOCAL_GATEWAY_DISABLE_TOOLS=true` for chat-only models.
- **Update mounted Rego policies with the API binary.** Deployments that mount `policy/production.rego` or `policy/restrictive.rego` should refresh those files alongside the upgrade so the hardened command blocklists take effect.
- Rebuild and restart the API (and dashboard). Python package `vaultrun-sdk` 1.0.0 matches this release. Rebuild Enterprise overlays against this core; tag the private overlay `v1.0.0` if you keep release tags in sync.

### Fixed
- **File-access policy sees `/workspace/...` paths.** Uploads, downloads and deletes evaluate `EvalFileAccess` with the canonical container path, so `policy/production.rego` and `policy/restrictive.rego` allow normal workspace file operations instead of denying host-path evaluations.
- **SSO browser error UX.** After a failed OIDC callback or SAML ACS (VaultRun Enterprise), browsers are redirected to `SSO_POST_LOGIN_URL` with a safe `?error=authentication_failed` query instead of raw JSON. The dashboard sign-in screen shows an error banner and strips the query. `Accept: application/json` still receives clean JSON `400`/`502`. Untrusted `RelayState` cannot open-redirect.
- **SAML ACS no longer blocked by CORS.** `POST /auth/saml/acs` is exempt from global CORS origin rejection so a browser SAML HTTP-POST from the IdP works without listing the IdP in `CORS_ALLOWED_ORIGINS` (which would also open `/api/v1/*` to that origin). Other routes still enforce `CORS_ALLOWED_ORIGINS`.
- **Dashboard SSO snippet env names.** Landing-page SAML example now documents `SAML_CERT_FILE` / `SAML_KEY_FILE` (matching `internal/config`), not the incorrect `SAML_SP_*` names.

### Added
- **Local gateway chat-only / small-model UX.** `LOCAL_GATEWAY_DISABLE_TOOLS` omits tool definitions for models that cannot use tools. When tools stay enabled, an upstream HTTP 400 `"does not support tools"` triggers one automatic retry without `tools`/`tool_choice` and sets `X-VaultRun-Tools-Disabled: true`. `vaultrun_run_command` descriptions and whitespace errors give an actionable `command`/`args` split hint so small models can self-correct. See [docs/local-gateway.md](docs/local-gateway.md).
- **Local gateway auto-declares steps** when the caller omits `step_id`, so tool loops keep working under `STEP_ENFORCE=true`.
- **Local gateway multi-provider upstreams.** Optional `LOCAL_GATEWAY_UPSTREAM_API_KEY` authenticates cloud upstreams. `LOCAL_GATEWAY_UPSTREAM_PROVIDER` (`auto`/`openai`/`anthropic`/`gemini`) selects the wire protocol; `auto` detects Anthropic and Gemini hosts. OpenAI-compatible path joining keeps prefixes and avoids `/v1/v1`. Native Anthropic Messages and Gemini `generateContent` adapters translate tools and chat both ways. Keys are never logged, put in query strings, or JSON-serialized. See [docs/local-gateway.md](docs/local-gateway.md).
- **Policy comparison.** `POST /api/v1/policies/compare` and `vaultrun policy compare` evaluate the same scenarios under a baseline and a candidate policy (`use_current`, `mode`, or `rego`). Response includes per-scenario diffs and overall / per-group deltas (`newly_blocked`, `newly_allowed`, …). See [docs/features/policy-compare.md](docs/features/policy-compare.md).
- **Stable `reason_code` values.** Policy eval, simulate diffs, compare outcomes, step decisions, and approval responses carry additive machine-readable codes (`policy.explicit_allow`, `policy.default_deny`, `approval.rejected`, …) next to human `reason` strings.
- **Pre-approval impact preview.** Pending approvals include a computed `impact_preview` (`risk_level`, `summary`, redacted `affected_targets`, `reversible`). The dashboard Approvals queue shows it next to the args digest and snapshot.
- **`vaultrun doctor`.** Read-only self-test for CLI config, `GET /health`, live API key validation via `/api/v1/whoami`, `/auth/providers`, TLS certificate expiry (short-lived self-signed/internal certs warn instead of fail while still valid), local Docker/runtimes, optional `DATABASE_URL` / Redis with real `SELECT 1` / `PING` (not TCP-only), dashboard/proxy URL mispoint detection, edition/license hints, and optional Flowd/`flowctl` when the MCP bridge is enabled. Supports `--json` and `--insecure`. Never prints API keys or DSN passwords. Exit `1` only when a check `FAIL`s.
- **Tool search stays closed.** `MCP_META_TOOLS=true` lists only `search_tools` and `call_tool`. The other tools stay callable through `call_tool`. Off by default, the full catalog is listed as before.
- **Routing profiles.** The local gateway maps `budget`, `balanced` and `quality` to `LOCAL_GATEWAY_MODEL_BUDGET`, `LOCAL_GATEWAY_MODEL_BALANCED` and `LOCAL_GATEWAY_MODEL_QUALITY`.
- **Acting user.** A verified `X-VaultRun-Acting-User` claim is stored in the signed audit metadata. A name in the request body is ignored. `vaultrun acting-user sign` issues a claim. Broker calls record `credential_brokered`.
- **Regression cases.** `POST /api/v1/sessions/:id/export-case` and `vaultrun replay export` save a session's commands and steps. `POST /api/v1/policies/simulate` replays the current command policy over saved cases and reports what would change. The dashboard can save a session as a regression test and show that difference.
- **Context hashes and hybrid evidence signatures.** Each run records the SHA-256 of its input and of the workspace listing at the start and the end. New evidence packs set `signature_algorithm` to `ed25519+ml-dsa-44` and carry both signatures. TLS listeners require TLS 1.3 and prefer `X25519MLKEM768`. Needs Go 1.27 and `EVIDENCE_MLDSA_KEY`.
- **Approval queue.** A step the policy marks `approval_required` is stored as `pending_approval`. `GET /api/v1/approvals`, `POST /api/v1/approvals/:id/approve` and `/deny` record the person, the time and the reason. While a session waits, VaultRun snapshots the workspace and pauses the container. `POST /api/v1/sessions/:id/abort` stops running commands and the session. Evidence packs record `session.step_enforce` and the approvals.

### Security
- **Hardened file and command policy enforcement.** Paths are URL-decoded once before policy evaluation and disk access (closes percent-encoded bypasses). `production.rego` and `restrictive.rego` block commands by basename after unwrapping wrappers (`env`, `nohup`, `nice`, `stdbuf`, `setsid`, `command`); `restrictive.rego` also blocks container-escape commands. Policy denials write hash-chained audit events (`command.denied`, `file.denied`, `file.rejected`). `workspace.zip` exports and internal workspace symlinks enforce per-file read policy.
- **Hybrid evidence cannot be downgraded.** `evidence verify` with `--pq-key` refuses a pack that names only Ed25519. Before, someone able to forge Ed25519 could leave the ML-DSA-44 signature off by saying so in the pack. Check packs from before hybrid signing without `--pq-key`.
- Workspace hashes of a run are also in its signed audit entry, and are left out instead of incomplete above 10,000 files.
- `POST /api/v1/sessions` accepts `step_enforce: true`, to require steps in one session on a server that does not.
- **Approvals can follow the policy.** With `STEP_APPROVALS=policy`, an approval in VaultRun no longer lets a step through that the policy still wants a person for, and an approval link can only stop the session. Without it, a name typed on an approval link is recorded as typed, not as an identity.
- **A session keeps the enforcement it is recorded with.** Turning `STEP_ENFORCE` off later no longer leaves sessions whose evidence says `step_enforce: true` unenforced.
- **Production step enforcement.** `make prod-env`, the DigitalOcean Compose overlay and the Helm chart set `STEP_ENFORCE=true`. The process default stays `false` so the quickstart keeps working.
- **Credential broker for S3, Postgres, MongoDB and GitHub.** `POST /sessions/:id/s3`, `/query`, `/mongo` and `/github` keep the secret in the API. With `MCP_BROKER=true`, the matching MCP tools call those endpoints and the MCP process does not load the credentials.
- **Steps are spent on the effect.** With `STEP_ENFORCE=true`, a run, file write or fetch needs an unused allowed `step_id` whose case and args match. The step is marked used once. MCP tools that bypass the API spend the step through `POST /sessions/:id/steps/use`. Off by default. See [docs/features/step-policy.md](docs/features/step-policy.md).
- **Fetch keeps the credential in the API.** `POST /sessions/:id/fetch` calls an HTTPS URL whose host is in the session `allowed_hosts`, attaches a named secret, and redacts it from the response. With `STEP_ENFORCE`, runs may not inject secrets into the sandbox.

### Added
- **Steps-only sessions.** `POST /api/v1/sessions` with `steps_only: true` creates a session without a container, for business steps taken outside a sandbox (migration 027). Idle cleanup does not stop it, and it has its own limit, `MAX_STEPS_ONLY_SESSIONS_PER_ACTOR`. See [docs/features/step-policy.md](docs/features/step-policy.md).
- `SECRETS_PROVIDER=digitalocean` reads DigitalOcean Secrets Manager (`secret:read`). See [docs/secrets.md](docs/secrets.md) and [docs/digitalocean.md](docs/digitalocean.md).
- MCP tool `http_fetch` (75 tools; 81 with Flowd).
- Evidence packs include declared steps: the decision, and when the effect ran, `used_at`, `used_effect` and `used_by`. A fetch step also records the host. Credentials stay out of the pack.
- Droplet/Compose notes and DigitalOcean Action Gateway setup for `vaultrun-mcp` over HTTPS with a Bearer token.
- Helm chart in `deployments/helm/vaultrun`, with notes for DOKS in [docs/doks.md](docs/doks.md).
- MCP HTTP server can issue per-user OAuth tokens. Each user authorizes with a VaultRun API key. Action Gateway registration itself is still a step in the DigitalOcean team.
- Optional Compose overlay `deployments/docker-compose.mcp.yml` for the HTTP MCP server.

---

## [0.6.0] — 2026-12-23

**Upgrade notes:**

- Rebuild and restart the API (`make up` or your production image). Migrations 025 and 026 add the step-policy tables.
- Optional step policy: set `STEP_POLICY_URL` and `STEP_POLICY_SECRET`. Turn on `STEP_POLICY_VERIFY_RESPONSE=true` only when the policy signs answers with `X-VaultRun-Response-Signature`.
- Optional audit rotation: set `AUDIT_HMAC_PREVIOUS_KEYS` to previous HMAC keys before changing `AUDIT_HMAC_KEY`.
- Production profile: `make prod-env` then `make prod-up` starts a second stack (ports 18080, 13000, 18443). With OIDC or SAML set, `make prod-up` stops unless you pass `PROD_UP_COMMUNITY=1`.
- On a non-Linux API host, set `VR_EXEC_BINARY` to a static Linux `cmd/vr-exec` so run timeouts still stop commands.
- Python package `vaultrun-sdk` 0.6.0 matches this release.
- Enterprise overlay code is unchanged. Rebuild the API against this core so step-policy hooks and the production profile land. Tag the private overlay `v0.6.0` if you keep release tags in sync.

### Security
- **Step policy: replay protection and signed answers.** Signed step-policy requests carry a random `nonce`, so no two requests share a signature and a receiver can refuse one it has already seen. With `STEP_POLICY_VERIFY_RESPONSE=true` VaultRun also requires `X-VaultRun-Response-Signature` (HMAC over the request signature and the answer body) and denies the step without it, so a recorded or altered answer cannot pass for the decision on another step. Off by default; needs `STEP_POLICY_SECRET`. See [docs/features/step-policy.md](docs/features/step-policy.md).

### Fixed
- **Commands run when the API is not a Linux binary.** The API installed its own binary into every sandbox as the run supervisor. Built for macOS (the API run natively, without Docker for itself), that binary could not run in the Linux sandbox, and every command failed with `exec format error`. The API now uses itself only when it is a Linux build. Otherwise it warns that run timeouts will not stop commands, unless `VR_EXEC_BINARY` names a static Linux build of `cmd/vr-exec`.
- **`make prod-up` warns that it builds the community API.** With OIDC or SAML configured it stops, so an enterprise image already in the project is not replaced. `make prod-up PROD_UP_COMMUNITY=1` builds anyway. `make help` says the same.
- **Reloading Caddy does not replace the API.** `make prod-caddy` restarts only Caddy (`--no-build --no-deps`). `docker compose up caddy` also recreates the API and the frontend, and the core image then exits when `OIDC_*` or `SAML_*` is set. `make prod-env` no longer leaves `api.key` mode `644` when it cannot grant uid 65532 access; it stops and says to install `acl` or use Docker. `make help` no longer says `down-all` removes every sandbox.
- **The production profile starts.** `deployments/prod` is mode `755`, so the API user can read the certificate. `api.key` is not world-readable: uid 65532 gets read access through an ACL or by owning the file. Caddy's site is `127.0.0.1` and `localhost` with `default_sni`, so a client that sends no SNI still gets a certificate. HTTP on port 13443 redirects to `https://127.0.0.1:18443`. The API healthcheck uses HTTPS when TLS is configured. `make bootstrap-key` follows `ENV_FILE` and `PORT`. `make down-all` removes only the sandboxes of the workspace in that env file.

### Added
- **Step policy: the approval decision in the audit chain.** When the policy reports `details.approval` (id, status, who decided, when, note, expiry), the `step.*` audit entry carries it as `approval` in its metadata. It is signed with the entry, so the evidence pack shows who approved or rejected a step. Only those fields are kept, cut to a fixed length. See [docs/features/step-policy.md](docs/features/step-policy.md).
- **Step policy: approval by a person.** A policy can answer `"allowed": false, "approval_required": true` for a step that may happen only after a person approved it. VaultRun stores it (migration 026), keeps it out of the case history and audits it as `step.approval_required`; the agent gets `403` with `approval_required: true` (MCP: `AWAITING APPROVAL`) and declares the step again once it is approved. See [docs/features/step-policy.md](docs/features/step-policy.md).
- **Step policy**: agents declare business steps (`POST /api/v1/sessions/:id/steps`, MCP `declare_step` / `list_steps`). An external HTTP policy (`STEP_POLICY_URL`, HMAC-signed with `STEP_POLICY_SECRET`) sees the case history and allows or denies each step; it is fail-closed. Decisions are stored per case (migration 025) and written to the audit chain as `step.allowed` / `step.denied`. Enterprise overlays can supply their own `policy.StepHook`. See [docs/features/step-policy.md](docs/features/step-policy.md).
- **Production profile.** `make prod-env` writes `.env.production` and an API certificate. `make prod-up` starts a second stack (ports 18080, 13000, 18443, 15432, 16379, its own workspace) so a quickstart on 3000 and 8080 keeps running. The API starts with the production checks on: `policy/production.rego`, TLS, a metrics token, a Redis password, an image allowlist and `MAX_WORKSPACE_MB`. `DOCKER_RUNTIME` is `runsc` when gVisor is installed, otherwise `runc`. Caddy serves the dashboard over HTTPS for SSO cookies. Postgres in this profile stays on the compose network without TLS. `deployments/vaultrun-backup.timer` is a nightly `make backup`. gVisor and an XFS workspace disk are still host steps (`make gvisor`, `make xfs-workspace`).
- **Audit key rotation.** `AUDIT_HMAC_PREVIOUS_KEYS` (comma-separated) still verifies audit entries, checkpoints, cost metrics and the chain head signed with a previous key. New entries are signed with `AUDIT_HMAC_KEY`. On startup the chain head is re-signed with the current key when it matches a previous one.
- **README demo.** An animated GIF after the tagline shows that AGENTS.md is a hint, not enforcement, with a link to the full MP4.

---

## [0.5.5] — 2026-11-24

**Upgrade notes:**

- Rebuild the dashboard image. The healthcheck binds Next.js correctly, and an expired SSO session shows "Sign in with SSO" without a reload.
- Python package `vaultrun-sdk` 0.5.5 includes `whoami`.
- Enterprise overlay is unchanged. Rebuild the API from this core to pick up the secrets broker.

### Added
- **Vault AppRole.** When `VAULT_TOKEN` is empty and `VAULT_ROLE_ID` plus `VAULT_SECRET_ID` are set, the API logs in, caches the client token, and refreshes it before the lease ends. A set token still skips the login. Optional `VAULT_NAMESPACE`, `VAULT_FIELD`, and `VAULT_VERSION` select the namespace, the KV field, and a KV v2 version.
- **AWS instance role.** With `AWS_ACCESS_KEY_ID` unset, Secrets Manager uses IMDSv2. Environment keys still win. The region falls back to instance metadata. Only the API process may call the metadata address; sandbox egress does not.
- **Azure Key Vault** (`SECRETS_PROVIDER=azure`). A service principal (`AZURE_TENANT_ID`, `AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET`) or, without a client secret, the instance managed identity. The latest version of the named secret is fetched per run and not stored.
- **`GET /api/v1/whoami` lists the secret names this key may inject**, and whether the allowlist is unrestricted. It does not return values. The MCP tool `whoami` prints the same thing, and `get_session` now includes `allowed_hosts`.
- **Sandbox escape check in the quickstart.** With the network on, a session must not reach the metadata address or the host API, must not see the Docker socket or the host workspace directory, and must not be able to write the image root. The injected secret in that run's output is redacted.

### Fixed
- **An expired SSO session shows the SSO button immediately.** The provider list was thrown away when the saved sign-in was rejected, so the connect screen had only the API-key field until a reload.
- **The dashboard healthcheck can succeed.** Next.js standalone binds `HOSTNAME`, and Docker sets that to the container name, which is the container IP. The check of `127.0.0.1:3000` therefore stayed unhealthy while the published port still worked. The process now binds `0.0.0.0` before Next reads the variable.
- **A missing secret and a broken secrets backend are different answers.** `400 secret not found` stays the reply when the name has no value. A failed login, a refused address, or a backend that cannot be reached is `502 secret backend unavailable`. The backend's body stays in the API log.
- **`make restore` no longer restores into Postgres while it is still initialising.** On an empty data directory the image starts a temporary server and then shuts it down. The first successful readiness check could fall in that window, and the restore failed with "the database system is shutting down".
- **`.env.example` no longer points Vault at `127.0.0.1`.** The secrets client refuses loopback and private addresses, so that URL never connected.

---

## [0.5.4] — 2026-11-19

**Upgrade notes:**

- Enterprise: rebuild the overlay. A failed OIDC discovery or SAML setup no longer stops the API.

### Fixed
- **A failed OIDC discovery no longer restart-loops the API (Enterprise).** Discovery used to exit, and Compose started the process again forever. The error is still logged, OIDC stays off, and the rest of the API keeps running. The same applies when SAML metadata or its certificate cannot be loaded. A missing `SSO_SESSION_SECRET`, a bad `SSO_ROLE_MAPPING`, or `SSO_REQUIRE_LICENSE` without a license still refuses to start. Restart after fixing the issuer to turn SSO back on.
- **`make gvisor` no longer prints `Overwriting runtime runsc not found: adding`.** That line is `runsc` saying the runtime was already registered. Other output, and a failed install, still show.
- The README says a plain `docker compose up -d` returns before the dashboard is listening. `make up` waits; `--wait` does the same for Compose.

---

## [0.5.3] — 2026-11-19

**Upgrade notes:**

- Rebuild and restart the stack (`make up`). The DNS fix is in the API and in docker-guard; `make gvisor` does not need to be run again if `runsc` already has `--network=host`.

### Fixed
- **DNS under gVisor still failed after 0.5.2.** The allow for Docker's upstream resolvers was in the API, but it never reached iptables. `hostResolvers` reads `resolv.conf` with `cat` in the netpolicy helper, and docker-guard only permitted `iptables` and `ip6tables`, so the read failed and was ignored. `10.0.0.2` was therefore missing from the rules. The guard now allows `cat` of exactly `/etc/resolv.conf` and `/run/systemd/resolve/resolv.conf`, and a failed read is logged.
- **Open internet still allowed DNS to any public resolver.** The chain ended in an accept for every other address, so a sandbox could query `8.8.8.8` or `1.1.1.1` on port 53. Port 53 is now dropped except to the allowed resolvers, before that accept. `allowed_hosts` already ended in a drop.
- **A saved API key looked signed in.** The dashboard rendered before the key was checked, and the rejection only appeared on the next page. A saved key is checked before the dashboard is shown. Sign out always removes the key from this browser, even when the server cannot be reached.
- **`make up` returned while the dashboard still refused connections.** It now waits until the dashboard port accepts a connection, and the frontend container has a health check.
- The MCP curl examples omitted `Accept: application/json, text/event-stream`, which the streamable HTTP handler answers with `400`.

---

## [0.5.2] — 2026-11-18

**Upgrade notes:**

- Enterprise: set `SSO_ALLOW_PRIVATE_IDP=true` only if the identity provider is HTTP or on a private address (an internal Keycloak). The default still refuses those. `VAULTRUN_INSECURE_DEV` does not turn this on. Rebuild the overlay.
- DNS in a gVisor sandbox needs both halves. 0.5.1's `make gvisor` (`--network=host`) was only the first. This release allows the query Docker forwards to the host resolver. Re-run `make gvisor` if `runsc` was registered without `--network=host`; the API warns at startup when that flag is missing.

### Fixed
- **DNS in a gVisor sandbox with open internet.** `make gvisor` makes Docker's resolver at `127.0.0.11` visible, and Docker forwards that query to the host's nameserver. That nameserver is almost always a private address (`10.0.0.2` in the report), and the egress rules dropped `10.0.0.0/8`, so the sandbox got `SERVFAIL`. Port 53 (UDP and TCP) is now allowed to `127.0.0.11`, to the bridge gateway and to those upstream resolvers. `allowed_hosts` was already fine, because those names go in `/etc/hosts`. Two gaps remained, fixed in 0.5.3: docker-guard refused the `cat` that reads the upstream address, so the allow was never installed, and the open-internet accept still let a sandbox query any public resolver on port 53.
- **Internal identity provider (Enterprise).** The SSRF guard refused `http://` and every private address, including with `VAULTRUN_INSECURE_DEV=true`, and OIDC discovery then exited so the API restart-looped. `SSO_ALLOW_PRIVATE_IDP=true` is an explicit opt-in for the URLs the API fetches (discovery, token, JWKS, SAML metadata). Link-local and cloud-metadata addresses stay refused, redirects stay off, and the body and time limits stay. The startup log warns when the opt-in is on.
- **`authorization_endpoint` is not fetched (Enterprise).** Discovery required that URL to be a public address. The API never connects to it; the browser does. It now has to be HTTPS, and the public-address check is skipped. The token and JWKS URLs stay fully checked unless the opt-in above is set.

### Changed
- The API logs a warning when `runsc` is registered without `--network=host`, and still starts. `make gvisor` on a runtime that is already registered prints `Overwriting runtime runsc not found: adding`; that line is from `runsc` and the install succeeds.

---

## [0.5.1] — 2026-11-18

**Upgrade notes:**

- Enterprise: rebuild the overlay. v0.5.0 cannot finish an SSO login in a real browser.
- Re-run `make gvisor` if a sandbox with open internet cannot resolve hostnames.

### Fixed
- **OIDC sign-in from a real browser (Enterprise).** The pre-auth cookies `oidc_state`, `oidc_verifier` and `oidc_nonce` were `SameSite=Strict`. A browser does not send those on the top-level return from an external identity provider, so the callback failed with `invalid state`. They are `SameSite=Lax`, the same as the session cookie. Confirmed in a browser: v0.5.0 stays on the sign-in screen, this build lands on the dashboard.
- **SAML sign-in does not depend on the cookie (Enterprise).** `saml_request_id` was `SameSite=Strict`, and the assertion comes back as a cross-site POST, which neither Strict nor Lax attaches a cookie to. The AuthnRequest ID is remembered on the server (Redis when it is configured, this process otherwise) and checked against `InResponseTo`. On HTTPS the cookie is also `SameSite=None; Secure`, which a browser does send on that POST. Plain HTTP cannot set `None` without `Secure`; the server-side check covers it.
- **Hostnames under gVisor.** `make gvisor` registers `runsc` with `--network=host`, so a sandbox with open internet uses Docker's DNS (`127.0.0.11`). gVisor's own netstack never sees that resolver, so only IP addresses worked. `allowed_hosts` already did, because those names are written into `/etc/hosts`. Re-run `make gvisor` on an existing install. This was only half of the fix: Docker forwards the query to the host resolver, and 0.5.1 still dropped that private address. See 0.5.2.
- **File list after a restore.** Restoring a snapshot or checkpoint wrote the files and left `GET /files` empty. The list is rebuilt from the workspace afterwards, and the dashboard reloads it after a run, a stream, an async run and a checkpoint restore.
- **Checkpoint restore over a symlink.** A symlink planted where the archive has a file or directory made the restore report success and skip the entry. The symlink is removed without being followed, and the entry is written inside the workspace.
- **Python SDK `download_workspace`.** `timeout=0` makes urllib3 raise. The download now has no timeout (`timeout=None`).
- Community `GET /auth/providers` answers `200` with both providers off, so the dashboard no longer logs a 404 on every page. A session URL that is not a UUID shows "not found" without calling the API. The runs table scrolls sideways instead of clipping the status columns. The empty checkpoints tab says to tick "Enable session replay checkpoints" on New Session.
- The README no longer says `make up` detects the Docker GID.

### Security
- **SSO requests to the identity provider (Enterprise).** OIDC discovery, the token exchange, JWKS fetches and SAML metadata URLs are HTTPS only, do not follow redirects, stop at 1 MiB and 15 seconds, and refuse private, link-local and metadata addresses at connect time.
- **Stale OIDC signing keys (Enterprise).** A JWKS that cannot be refreshed is used for at most 24 hours (`SSO_JWKS_MAX_STALE_HOURS`, `0` refuses it) and then sign-in fails.
- **SSO can require a license (Enterprise).** `SSO_REQUIRE_LICENSE=true` refuses to start SSO without a current Enterprise license. The default stays off so evaluation still works. `SSO_LICENSE_GRACE_HOURS` is how long SSO may continue after that license expires.

---

## [0.5.0] — 2026-11-18

**Upgrade notes:**

- Rotate `MASTER_API_KEY`, `AUDIT_HMAC_KEY`, `EVIDENCE_SIGNING_KEY`, `SSO_SESSION_SECRET` and the database password if untrusted users had API keys.
- Run `make gvisor`, or set `DOCKER_RUNTIME=runc` to keep sandboxes on the host kernel.
- Remove `DOCKER_GID` from `.env`.

### Security
- **The API no longer has the Docker socket.** Access to it is root on the host, so a bug in the API was a bug that could hand over the host. Under Compose a new `docker-guard` service (`vaultrun-api docker-guard`, `internal/dockerguard`) is the only container with the socket. It serves the Docker API to the API and forwards only what running sandboxes needs: containers with VaultRun's label, `no-new-privileges`, seccomp profile and runtime; no privileges, capabilities, host namespaces, devices or ports; bind mounts of a session directory only; exec, logs and file copies only in VaultRun's containers; iptables only on VaultRun's chains in the netpolicy helper. Everything else gets `403` and a log line. The workspace base directory now belongs to root (`0750`, group 65532): the guard creates and removes session directories and runs the XFS quota tool, so the API cannot swap a session directory for a symlink to a host path. The guard has no network, a read-only filesystem and three capabilities. `DOCKER_GID` and `scripts/detect-docker-gid.sh` are gone; the API logs a warning when it talks to Docker directly.
- **gVisor by default.** Production starts (without `VAULTRUN_INSECURE_DEV`) refuse to run sandboxes on the shared host kernel unless `DOCKER_RUNTIME=runc` is set explicitly. `make gvisor` installs a pinned, checksum-verified gVisor release and registers it with Docker; `make up` sets `DOCKER_RUNTIME=runsc` when Docker has it.
- **Run timeouts stop the command.** Docker cannot kill an exec'd process, so a run past its `timeout_seconds` used to be reported as `timeout` while it kept running in the sandbox. The API now mounts its own static binary read-only into every sandbox (`/.vaultrun/vr-exec`, from the `vaultrun-tools` volume) and runs each command under it in a process group of its own; at the deadline the group is killed. The run keeps its output, exits 124 and says so on stderr. Works under runc and gVisor; sandboxes created before keep the old behaviour until recreated.
- **Hard workspace quota.** `WORKSPACE_QUOTA=xfs` gives every new session directory an XFS project quota of `MAX_WORKSPACE_MB`: writes past it fail with "No space left on device", with no overshoot. The workspace directory must be on XFS mounted with `prjquota`; the API sets the quota from a one-shot privileged container and refuses to start when the filesystem has no project quotas. CI tests it on a loop-mounted XFS under runc and gVisor.
- **Critical: a sandbox could read the API's secrets.** File reads checked a workspace path for symlinks and opened it afterwards; the sandbox controls its workspace and could swap a directory for a symlink in between, making the API serve its own `/proc/self/environ` (master key, database password, audit, evidence and SSO signing keys) through a file download or the workspace zip. Any API key holder, or code an agent runs in a sandbox, could do it within seconds. Restoring a snapshot could likewise write through a symlink into another session's workspace. Every workspace file operation now goes through an `os.Root` (kernel-enforced, race-free confinement). Rotate `MASTER_API_KEY`, `AUDIT_HMAC_KEY`, `EVIDENCE_SIGNING_KEY`, `SSO_SESSION_SECRET` and the database password if untrusted users had API keys.
- **Sandboxes with network could reach the host's network.** With `network_enabled` and no `allowed_hosts` a sandbox reached private ranges, the cloud metadata service (`169.254.169.254`) and services on the host; with `allowed_hosts`, the host itself was still reachable (traffic to it bypassed the rules). Such sessions now get filtered egress: internet yes, private/link-local/metadata ranges and the host no. `SANDBOX_ALLOW_PRIVATE_NETWORKS=true` restores access to private ranges.
- **A sandbox could fill the host's disk.** `MAX_WORKSPACE_MB` only applied to uploads. Sandboxes over the cap are now paused (and runs refused with `507`) until files are deleted. `.env.example` sets 2048 MB; the API warns at startup when it is 0.
- Request bodies are capped (10 MB; uploads at `MAX_FILE_MB` + 1 MB) instead of being read whole into memory or spooled to disk.
- Dashboard: Next.js 15.5.28 (fixes a critical image-optimizer RCE and cache-poisoning advisories), `sharp` 0.35.5, the image optimizer is off, and every page sends a Content-Security-Policy, `X-Frame-Options: DENY`, `nosniff`, `Referrer-Policy`, `Permissions-Policy` and HSTS; `X-Powered-By` is gone.

### Added
- `make backup` writes the database (`pg_dump`), snapshots, artifacts and `.env` to `backups/<time>/` with checksums; `make restore BACKUP=...` puts them back on the same or a new host. [docs/operations.md](docs/operations.md) covers what a host failure loses, backups, restore, monitoring, upgrades and suggested wording for customer agreements. CI backs up, purges and restores the quickstart installation.
- `make xfs-workspace` puts the workspaces on XFS with project quotas (a dedicated disk with `XFS_DEVICE`, or a preallocated image file), adds the mount to `/etc/fstab` and sets `WORKSPACE_QUOTA=xfs`; `make harden` runs it together with `make gvisor`. `make up` warns when `WORKSPACE_QUOTA=xfs` is set but the directory has no project quotas, and in production mode when `DOCKER_RUNTIME` is empty.
- `vaultrun evidence export --all [--since --until] -d dir` exports every session's evidence pack for a period (failures are reported per session and fail the command at the end).
- **External timestamps for evidence packs.** With `EVIDENCE_TSA_URL` every pack carries an RFC 3161 timestamp over its signature from an outside Time Stamping Authority, so its time no longer rests on the server's word (export fails with `502` when the TSA fails: fail closed). `vaultrun evidence verify` checks it (`--tsa-ca` for TSAs outside the system roots); `vaultrun evidence timestamp` stamps packs from servers that cannot reach a TSA. CI checks interoperability with a public TSA.
- **Session evidence packs.** `GET /api/v1/sessions/:id/evidence` (CLI: `vaultrun evidence export`) returns a signed record of a session: its configuration and sandbox runtime, every command with exit code, output and the SHA-256 of the full output, the workspace files with SHA-256, and its audit entries with the server's verification result for each. It is signed with Ed25519 (`EVIDENCE_SIGNING_KEY`, generated by `make up`), so an auditor verifies it offline with only the public key (`GET /api/v1/evidence/public-key`, `vaultrun evidence public-key`): `vaultrun evidence verify pack.json --key vaultrun-evidence.pub`. A changed byte or another key gives `NOT VALID`. Regular keys get their own audit entries, the master key all of them; exports are audited as `evidence.exported`. See [docs/features/evidence-packs.md](docs/features/evidence-packs.md).
- `DOCKER_RUNTIME` runs every sandbox under another OCI runtime; `runsc` gives each sandbox gVisor's user-space kernel, so code in a sandbox no longer talks to the host kernel directly. Warm pool containers use it too. The API refuses to start when the Docker daemon has not registered the runtime (no silent fallback to `runc`), and `session.created` audit entries record it. CI runs the end-to-end tests under gVisor as well. See [configuration.md](docs/configuration.md#sandbox-runtime-gvisor).
- Under gVisor without `--nvproxy`, `gpu_enabled` sessions get `501` with the `runsc install` command that fixes it (and a startup warning), instead of `500 container creation failed`.
- CI tests `allowed_hosts` enforcement (allowed IP reachable, other IPs blocked, iptables chain removed on delete) and the Playwright image, under `runc` and under gVisor.
- **Single sign-on in the dashboard (VaultRun Enterprise).** The API accepts the SSO session cookie on `/api/v1` (before, SSO users signed in but got `401` everywhere). The dashboard forwards `/auth/*` to the API, shows **Sign in with SSO** / **Sign in with SAML** when the server offers them, and lets a signed-in user create a personal API key for the CLI, SDKs and MCP. Cookie-authenticated write requests must carry the `X-VaultRun-Client` header (CSRF protection). After sign-in the browser lands on `SSO_POST_LOGIN_URL` (default `/dashboard`). See [docs/sso-setup.md](docs/sso-setup.md).
- `GET /api/v1/info`: version, edition, the sandbox runtime and whether evidence packs and timestamps are configured. `/health` reports the edition. The dashboard shows the edition in the sidebar, the isolation (gVisor or the Docker default) on the session page, and an **Export evidence** button there.
- `make purge`: `make down-all`, and also delete the database, Redis and certificate volumes. `make down-all` now says those volumes are kept.

### Fixed
- The audit integrity check cached its verdict for up to 10 seconds, so the banner kept saying "passed" right after an entry was edited in the database. The cache is now dropped whenever any audit row or the chain head changes (a fingerprint computed in the database), and the response is marked `no-store`.
- Dashboard: a new snapshot or artifact showed its creator as a raw key ID until the page was reloaded; the API now returns the name. Filtering sessions said "1 of 5 session". On API Keys, a regular key no longer sees the disabled **New Key** and **Refresh** buttons. Costs explains why ended sessions stay listed (their cost was incurred) and can hide them.
- The Playwright browser image (`docker/browser-playwright-python.Dockerfile`) installed Chromium under `/root/.cache`, which the non-root sandbox user (with `HOME=/tmp`) never found, so browser sessions could not launch Chromium. Browsers now live in `/ms-playwright`, and the base is pinned to Debian bookworm, which Playwright 1.40 supports. Rebuild the image.
- `TestApplyEgressPolicyValidIPPassesValidation` left an iptables chain behind when run as root.

---

## [0.4.12] — 2026-10-19

The `v0.4.11` tag points at this same work, but it was created before these version strings were bumped. Repository rules do not allow moving or deleting that tag, so the versioned release is 0.4.12.

### Changed
- A regular key's session Audit tab lists only that key's entries, the same scope as the audit page, so it no longer shows a row the integrity banner calls "not visible to you". The tab has a chain-number column, and audit details shorten UUIDs (the full value is on hover).
- The file list marks symlinks (dashboard badge, `symlink: true`, content type `inode/symlink`) instead of presenting them as regular files. Downloads stay on real files.
- Dashboard: filtering sessions by status with an empty search says "No stopped sessions" (and the same for other statuses). New Session focuses the name field. Opening a session that does not exist no longer requests its runs, files and checkpoints. Costs shows four decimals for every amount under $1, including $0 Storage and Network.

---

## [0.4.10] — 2026-10-19

### Changed
- Audit: for a regular key, `chained_entries`/`legacy_entries` now count only that key's entries, and the warning says "marked Altered"/"marked Affected" (as in the table) instead of "Invalid".
- `session.created` and `session.deleted` audit entries carry the session name (when set) and image.
- `make up` says "docker compose reported an error" when compose fails and no longer claims a wait it did not do.
- Dashboard: the session Audit tab shows key names, a signature column and readable details; "Show in table" moves focus to the entry; confirmation dialogs have `role="dialog"` and checkpoint restore/delete use them; an empty Docker Image (or too small CPU/memory) gives a field error; the Costs total shows 4 decimals for amounts under $1; the Command field is wider.
- README: Linux users must log in again (or `newgrp docker`) after being added to the docker group.

### Fixed
- Audit retention now pauses (and logs why) when an entry in the middle of the log is dated before the cutoff but follows newer entries (backdated timestamp); nothing is deleted.

---

## [0.4.9] — 2026-10-19

**Security release:** the artifact endpoint followed symlinks (see Fixed). Upgrade if sandboxes run code you do not fully trust. No migrations or new settings.

### Changed
- The MCP HTTP server's `/metrics` is no longer open when only the server bearer token is set: it takes `MCP_METRICS_TOKEN`, else `METRICS_TOKEN`, else the server's own bearer token. It stays open only when none of them exist.
- `exec` runs as the user the container was started with, so sandboxes created before v0.4.7 (user `nobody`) keep working next to new ones (API uid).
- Dashboard: typing a command line in Command no longer duplicates the suggested arguments (the suggestion is dropped as soon as you type your own command).

### Fixed
- Security: promoting a workspace file to an artifact followed symlinks, so a sandbox could create `ln -s /etc/passwd leak` and read host/API-container files (or other sessions' workspaces) through the artifact download. It now goes through the same symlink-checked open as file download. Deleting a file through a symlinked directory could remove files outside the workspace; it now resolves the parent directory first.
- Downloading a directory returned `200` with an empty body; it is now `400`. `workspace.zip` no longer aborts on a symlink to a directory, and backslashes in file names are replaced so Windows extractors cannot be tricked into a path traversal.
- `allowed_hosts` is validated up front (hostname, IP or CIDR; no private, loopback, link-local or metadata targets; no unresolvable names; at most 64 entries) and answers `400` with the reason instead of `500 container creation failed`. CIDR blocks, documented before, now actually work. Too small `cpu_limit`/`memory_limit_mb` (below 0.01 / 6) are `400` as well.
- `working_dir` is cleaned and checked before the run is created: `..` segments and relative paths return `400` instead of a failed run.
- Uploads into sessions created before v0.4.7 no longer change the session directory to `0700` (which locked their `nobody` sandbox out of `/workspace`); upload errors no longer contain host paths.
- Label limits (32 labels, 63/256 characters), API key names (1-64 characters, no control characters) and `.`/`/` as upload path are validated.
- `scripts/ensure-secrets.sh` replaced the old password in `DATABASE_URL` as a regular expression; a password containing `.`, `*` or `&` could corrupt the URL.
- Docs: resource limit violations are HTTP 400, not 422.

---

## [0.4.8] — 2026-10-17

Release fix: v0.4.7 did not build the Windows `vaultrun-mcp` binary (the sandbox user helpers lived in a package that does not compile for Windows), so its GitHub release has no binaries. v0.4.8 moves them to `internal/sandboxuser` and CI now cross-builds the release targets. No other changes; use v0.4.8 instead of v0.4.7 (the Python SDK 0.4.7 on PyPI is identical apart from the version number).

---

## [0.4.7] — 2026-10-17

**Upgrade notes:** no migrations. `/metrics` now always requires a token: `METRICS_TOKEN`, or the master API key when it is unset; update Prometheus scrape configs (`authorization.credentials`). New sessions run as the API's uid:gid with `0700` directories (set `SANDBOX_USER=nobody` for the old behaviour); existing session directories keep their mode until the session is deleted. Session names are validated.

### Added
- `GET /api/v1/costs/breakdown?limit=N` (default 10, maximum 500) and `total_sessions`; the Costs page shows "Showing the N highest of M sessions".
- `actor_name` on audit entries and `created_by_name` on sessions, snapshots and artifacts; the dashboard shows key names instead of key IDs.
- `make up` generates `REDIS_PASSWORD` and replaces the example `POSTGRES_PASSWORD` in `.env` (`scripts/ensure-secrets.sh`); the Compose Redis service and its healthcheck use the password.
- Session names are limited to 64 letters, digits, spaces, `.`, `_` and `-`; anything else returns `400`.
- Docs: what the `allowed_hosts` allowlist does and does not cover (CDN addresses, one-time DNS resolution, open DNS).
- Dashboard: a whole command line in the Command field is split into command and arguments; run errors show next to the form; every audit row can be expanded; the sessions status filter lists all statuses; Policy and API Keys are hidden for non-master keys.

### Changed
- `/metrics` requires authentication (see upgrade notes).
- File upload, download and delete reject paths containing `..` with `400` instead of silently rewriting them.
- Sandboxes run as the API's uid:gid with `0700` session directories instead of `nobody` with `0777`.
- The audit warning uses the same words as the table (Altered, Affected).
- `make down-all` also removes the files in the workspace directory.
- The SSRF tests no longer depend on DNS.

---

## [0.4.6] — 2026-10-16

**Upgrade notes:** no migrations. With `AUDIT_HMAC_KEY` set, audit retention (`AUDIT_LOG_RETENTION_DAYS`) now deletes nothing and logs `audit: retention is paused` while an old entry or the chain head fails verification; check `GET /api/v1/audit/integrity`. API clients that read `/audit/integrity` get new fields (`scope`, `altered_entries`, `affected_entries`, `own_invalid_entries`, `other_invalid_entries`, `entries`) and `/audit` entries get `sig_kind`, `sig_detail` and `out_of_order`; existing fields are unchanged.

### Security
- **Audit retention can no longer be used to erase the log.** Retention picked its boundary as the highest chain number whose timestamp was old enough and deleted everything up to it, without checking that entry. Someone with database write access could set one recent entry's timestamp back (for example to 2026-01-01) and the next sweep, within five minutes, deleted every entry up to it and signed the new boundary, after which `/audit/integrity` reported `ok` with nothing missing. Retention now walks the chain from the oldest entry and only deletes a prefix of entries that are old, numbered without gaps, correctly signed, linked to their predecessor and not dated before it, so a back-dated entry further on never pulls newer entries into the deletion. When an old entry fails one of those checks, or the chain head fails verification, retention deletes nothing, logs `audit: retention is paused` and returns `ErrPruneBlocked` until the log verifies again (inspect it with `GET /audit/integrity`). Unnumbered entries written after chaining began (an entry whose number was removed) are no longer treated as legacy and are kept as evidence.

### Changed
- **The audit warning names the entries and splits the count.** The banner lists each failed entry by chain number (`#41 Altered: signature was removed`) with a "Show in table" button, and separates *altered* entries from *affected* ones (intact, but they follow a changed or deleted entry), instead of one "5 entries". The table has a `#` column, affected rows are amber and altered rows red, and opening a row explains the reason in full and gives the entry ID.
- **Out-of-order entries are marked.** An entry dated earlier than the one before it in the chain shows an "Out of order" marker, and "Chain order (#)" lists the log by chain number so a back-dated entry stays between its neighbours. API: `GET /audit?sort=seq`, `?seq=` and `?id=`; entries gain `sig_kind`, `sig_detail` and `out_of_order`.
- **For a key other than the master key the banner is scoped.** It says how many failed entries were recorded under your key (listed, and marked Invalid in the table) and how many belong to other keys (counted only), and that deleted entries cannot be attributed to a key. `GET /audit/integrity` gains `scope`, `altered_entries`, `affected_entries`, `own_invalid_entries`, `other_invalid_entries` and `entries`.
- The entry directly after a deleted entry now counts as *affected* in `GET /audit/integrity`, as the table already showed.

### Fixed
- **An expired or revoked saved API key sends you back to the sign-in form** (with a note saying why) instead of showing "Signed in" and an error. Any `401` from the API does this, not only the first check.
- **Audit banner for a regular key** no longer claims "Whole log verified" next to a partial log: it says the integrity check passed, that you only see your own entries, and omits the whole-log counts.
- **Policy page for a regular key** shows only the master-key notice; the test form is hidden instead of disabled.
- **Costs:** the total card shows "October 2026", the same as the month picker, instead of "2026-10".
- **Not-found page** reads "stopped when idle on Oct 16, 2026, 2:28 PM" instead of "on 7m ago".
- **Screen readers:** tab and filter names are capitalised text, not lowercase text made to look capitalised with CSS; tab icons are hidden from assistive tech.
- **Small grey text:** `text-xs` is 13px instead of 12px, the 10/11px labels are 13px, and disabled buttons are dimmed less (60% instead of 40-50%).

---

## [0.4.5] — 2026-10-16

**Upgrade notes:** migration 023 runs at API start (adds `seq`/`prev_sig` to `audit_logs` and the `audit_chain` table). Audit entries written before it stay as they are (unchained); new ones are chained as long as `AUDIT_HMAC_KEY` is set. `POST /sessions` with `allowed_hosts` and without `network_enabled: true` now answers `400`, and `command` containing whitespace (a whole command line) answers `400`: put the arguments in `args`. Python SDK `vaultrun-sdk` 0.4.5 is published to PyPI with this release (new `allowed_hosts` / `secrets` parameters).

### Security
- **The audit log is hash-chained.** Each entry gets a sequence number and carries the previous entry's signature, both under its own HMAC, and a signed head row (`audit_chain`) records the newest entry, how far retention has pruned and when chaining began. v0.4.4 flagged an edited entry but not one whose signature was cleared and whose timestamp was moved back, and deleted entries left no trace. Now all three tampering styles from the v0.4.4 test, deleted entries in the middle and removal of the newest entries are reported (`sig_status: invalid` with a `sig_reason`, plus holes in `missing_seqs`). Retention prunes the oldest entries as a prefix and records it, so a pruned log still verifies. Still evidence, not proof: whoever holds `AUDIT_HMAC_KEY` can rewrite the chain; ship the log off-box (`AUDIT_EXPORT_URL`) for more.
- **`GET /api/v1/audit/integrity` verifies the whole log**, and the API repeats that every five minutes and logs `audit: LOG INTEGRITY COMPROMISED` while it fails. The dashboard's Audit page shows the verdict above the table on every page; before, the warning only appeared on the page that held the bad entry.

### Fixed
- **`allowed_hosts` without `network_enabled: true` is rejected (`400`)** instead of being ignored silently. The Python and Go SDKs refuse it too (Python raises `ValueError`).
- **A command line passed as `command` is rejected (`400`)** with a hint to use `args` (or `sh -c`), instead of returning `200` with exit code 126 from inside the sandbox.
- **`scripts/check-env.sh` (run by `make up`) lists what makes the API refuse to start in production mode** (`VAULTRUN_INSECURE_DEV` set but not true); it used to print nothing there. `make dev-env` now also switches `VAULTRUN_INSECURE_DEV=false` to `true`.
- **Costs page:** sessions are listed by name with a short ID (two sessions with the same name looked like one listed twice), link to the session, are marked `ended` when deleted or stopped, amounts under a cent show four decimals instead of `$0.00`, and sessions that cost nothing are no longer listed.
- **A deleted (or idle-stopped) session's URL shows "Session not found"** instead of the full session page; its events remain in the audit log.
- **Deleting a session takes about two seconds instead of ten.** The sandbox's `sleep infinity` ignores SIGTERM, so every stop waited out the full ten-second grace period. The delete dialog shows a spinner and "Deleting…" instead of "Working…".
- Dashboard: small secondary text and status badges are lighter, and the sessions status filter capitalises its options.

### Added
- **Python and Go SDKs: `allowed_hosts` (create session) and `secrets` (run, run_async, stream); Python `create_key(allowed_secrets=...)`.** `Session` exposes `allowed_hosts`.

---

## [0.4.4] — 2026-10-16

**Upgrade notes:** no migrations. After upgrading, existing sessions are billed from their start on the first accrual pass, so Costs fills in retroactively. New audit signatures start with `v2:` (older entries still verify). The dashboard needs the matching API (`GET /api/v1/whoami`). Python SDK `vaultrun-sdk` 0.4.4 is published to PyPI with this release (no code changes).

### Fixed
- **Costs are recorded.** `RecordMetric` had no caller, so every session showed 0 whatever it ran. The API now bills sessions every minute for the CPU core-hours and memory GB-hours they had allocated (a running session in blocks of at least five minutes, a stopped one for its remainder, never across a month boundary). After upgrading, sessions that still exist are billed from their start. Storage, network and GPU are not metered yet. Costs are stored to four decimals, so a very short session reads `0.0000` while its core-hours are kept. Metrics are now rounded to the stored precision before they are signed, so they verify after a round trip, and the monthly breakdown assigns a metric to the month it started in (a block ending exactly at midnight on the 1st used to fall in no month).
- **A tampered audit entry no longer looks like an unsigned one.** Entries now carry `sig_status`: `valid`; `invalid` (changed, or its signature removed, after verifiable signing began); `unsigned` / `unverifiable` (written before that point, for example by v0.4.0 and earlier, which is expected). New signatures start with `v2:`, which marks that point; v0.4.1 to v0.4.3 entries still verify. `sig_valid` stays and is `true` only for `valid`. The dashboard shows the three states differently.
- **A 500 is always logged.** Failures such as `workspace init failed` (for example a workspaces directory the API cannot write to) were returned to the caller without a line in the API log. About 90 error paths now log their cause, and a middleware logs every 5xx response (method, route, message) as a backstop.
- **Dashboard: key expiry was off by the time zone offset.** The preset expiry ("7 days") was computed as a UTC wall-clock string and then read back as local time, so a key could expire hours early, and the list showed only a date. Presets are now an exact instant (now + N x 24h), a custom date is read as your local time, and expiry is shown with date, time and zone.
- **Dashboard: run history keeps the quotes.** Arguments are quoted like a shell would (`python -c 'print(2+2)'`), so the line can be pasted back.
- **Dashboard: one date notation.** Lists show "5m ago" (exact time on hover) and anything older than a week, and every other date uses the same "Oct 16, 2026, 8:44 AM" format. The audit date filter now means your local days instead of UTC days.
- **Dashboard: the unknown-URL page is shown inside the app** (sidebar and navigation) when you are signed in, still with a real 404 status.
- **Dashboard: no 403 in the console for ordinary keys.** The dashboard asks `GET /api/v1/whoami` what the key may do instead of probing the master-only key list. (An API older than this release has no `/whoami`; the dashboard falls back to the old probe there.)
- **Dashboard: the sidebar no longer shows the start of your API key**; it shows the key's name and whether it is the master key.
- **Dashboard: Recent Sessions shows names, links to the session** (whole row) and uses the same status badge as the sessions list.
- **Dashboard: secondary text is lighter** (was slate-400 on near-black, now slate-300).

### Added
- **Revoked API keys can be deleted:** `DELETE /api/v1/keys/:id?purge=true` removes a key that is already revoked (an active key answers 409), frees its name and is audited as `apikey.deleted`. `GET /api/v1/whoami` tells any key whether it is the master key, so the dashboard no longer probes `/keys` and logs a 403 for ordinary keys.
- **Version numbers.** `GET /health` returns `version`, the API logs it at start, and `vaultrun-api`, `vaultrun` (CLI), `vaultrun-local` and `vaultrun-mcp` accept `--version`. The MCP server reported a fixed `0.1.0` before. The number comes from `internal/version/VERSION`, which `scripts/check-versions.sh` keeps in step with the other release files.
- **Dashboard: revoked keys can be deleted** (trash icon after a confirmation); active keys show a revoke icon instead. Needs the API's `DELETE /keys/:id?purge=true`.
- **Dashboard: audit signature states.** Verified, Invalid (altered or signature removed, with a warning above the table), Unsigned and Legacy (older entries, expected). Exports carry `sig_status`.

---

## [0.4.3] — 2026-10-15

**Upgrade notes:** no migrations. `make up` adds `AUDIT_HMAC_KEY` to `.env` if it is empty. `make down` no longer removes sandboxes; use `make down-all` for the old behaviour. Python SDK `vaultrun-sdk` 0.4.3 is published to PyPI with this release (no code changes).

### Fixed
- **The quickstart now signs the audit log.** `make up` generates `AUDIT_HMAC_KEY` in `.env` when it is empty (an existing value is never changed), so audit entries carry a verifiable `sig_valid` out of the box.
- **`make down` no longer destroys sessions.** Since 0.4.1 it removed every sandbox, which made the next `make up` close all sessions and delete their files. `make down` is back to stopping the stack only (sandboxes and files stay and resume after `make up`, and it says how many are still running); the destructive variant is the explicit `make down-all`.
- **Costs page no longer crashes.** `/costs/breakdown` and `/costs/alerts` returned `null` instead of `[]` for an empty period, and the page read `.length` of it ("Application error"). The API now returns arrays and the dashboard tolerates `null` from any list endpoint.
- **Dashboard: arguments keep their quotes.** The Execute panel split arguments on spaces, so `-c "print(2+2)"` ran `print(2+2)` literally and printed nothing while reporting COMPLETED. Arguments now use shell-style quoting (an unterminated quote is reported instead of sent), and runs show their arguments quoted. The default command follows the image (`python`, `node`, otherwise `sh`) instead of always `python`.
- **Dashboard: unknown or inaccessible session URLs show "Session not found"** instead of loading forever, and load failures show a message with a retry button.
- **Dashboard: deleting a session works from the detail page and always confirms.** Deletes (sessions, keys, snapshots, artifacts) use an in-page confirmation dialog, failures are shown, and success returns to the list with a notice. Creating a session opens it directly.
- **Dashboard: the session Audit tab shows its errors, loading state and a "showing N of M" note** (it used to swallow failures into an empty table).
- **Dashboard: API Keys and Policy explain that they need the master key** (disabled actions, one clear notice) instead of showing "master key required" next to "No API keys yet".
- **Dashboard: artifact downloads work.** The link had no API key header and returned 401; it now downloads through an authenticated request.
- **Dashboard: version labels match the release.** The landing page said v0.2.1 and the sidebar v0.3.2; both now read the dashboard's `package.json` version, and CI (`scripts/check-versions.sh`) fails when it differs from the Python SDK and site versions.
- Dashboard stats count all sessions (not just the first 20), and the Not Found page for unknown URLs has navigation.

### Added
- **Audit log:** `GET /api/v1/audit` takes `action` (prefix, for example `apikey.`), `from` and `to` (RFC3339 or `YYYY-MM-DD`); filtering happens before pagination. The dashboard page now paginates, filters by type server-side (so the API key filter finds older events too) and by date, exports CSV/JSON, links session IDs and shows signature status.
- **Dashboard:** sessions list search (name, ID, image, labels), status filter, sortable columns, label chips and paging; create-form validation (CPU 0 or negative memory are explained before sending); snapshots overview with an explanation, download and delete; allowed secrets field and column on API Keys.
- **Accessibility:** labelled login field, names for icon-only buttons, form labels tied to inputs, `aria-sort`/`aria-expanded`/tab roles, higher text contrast, consistent page width and badge style; verified with axe (WCAG 2 A/AA) on the main pages.

---

## [0.4.2] — not released

The `v0.4.2` tag was created before the version bump and has no package or release notes; its changes are in 0.4.3. Use 0.4.3.

---

## [0.4.1] — 2026-10-15

**Upgrade notes:** migrations 021 and 022 run automatically at API start. `docker compose up` now also builds and starts a small `netpolicy` helper (host network namespace, `NET_ADMIN` only) that replaces `NET_ADMIN` on the API container; re-run `make up` (not just restart the API) so it exists. Add `AUDIT_HMAC_KEY` to `.env` (the startup check requires it unless `VAULTRUN_INSECURE_DEV=true`). Audit entries written before this release cannot be verified. Python SDK `vaultrun-sdk` 0.4.1 is published to PyPI with this release (no code changes).

### Fixed
- **Failed session creations no longer count against the quota.** A session whose container could not be created kept `stopped_at` empty and so counted as active forever; after 20 failed requests (for example a typo in the image name) a key got `429 active session limit reached` until its sessions were deleted by hand. Failed sessions are now closed, their workspace directory is removed, and migration 021 closes the ones already stuck.
- **`allowed_hosts` works under Docker Compose.** Sessions with `allowed_hosts` returned 500 because the API image has no `iptables`. Installing it would not have helped: iptables in the API container act on that container's network namespace, so the rules would have enforced nothing. Compose now runs a small `netpolicy` helper (host network namespace, `NET_ADMIN` only) that the API drives with `docker exec`, and the API container no longer has `NET_ADMIN`. Without any iptables backend, `POST /sessions` returns `501` with an explanation and no sandbox starts. Also fixed: allowlist hosts that resolve to IPv6 addresses made rule installation fail, and a failed installation left an orphan chain behind.
- **Dashboard loads data under Docker Compose.** The dashboard now proxies `/api/*` to the API over the compose network (`DASHBOARD_API_UPSTREAM`, default `http://api:8080`, baked in at image build time). Before, the proxy target was `localhost:8080` inside the frontend container, so every request returned 500. The API's default `CORS_ALLOWED_ORIGINS` under compose now includes the local dashboard origin, because browsers send `Origin` on POST/DELETE and the API answered those with an empty 403. Verified in a real browser: sign-in, session list, run, stream, files.
- **Audit log signatures now verify.** The entry was signed with a nanosecond timestamp but Postgres stores microseconds, so no stored entry ever matched its signature. Timestamps are now truncated to microseconds before signing and metadata is signed in its stored (JSONB) form. `GET /api/v1/audit` adds `sig_valid` to each entry when `AUDIT_HMAC_KEY` is set, so tampering is detectable. Entries written by v0.4.0 and earlier cannot be verified.
- `AUDIT_HMAC_KEY` is now in `.env.example`, and the startup check requires it (set `VAULTRUN_INSECURE_DEV=true` to run unsigned locally).
- **Idle cleanup removes the session's workspace directory.** Stopped sessions used to leave `workspaces/<id>` behind forever. The cleanup (and the new startup reconcile) now delete it.
- **`make down` removes sandbox containers and networks** (`vaultrun.managed=true`) and their iptables chains, instead of leaving them running after the stack is gone.
- **Startup reconcile:** active sessions whose container no longer exists (after a crash, `docker rm` or `make down`) are closed at API start, so they stop counting against the quota.
- `MCP_PORT` in `.env.example` is now `:8090` (it was `8081`, missing the colon), and the HTTP MCP server accepts a bare port number. Without the setting, MCP no longer collides with the API on 8080.
- `make up` waits for the API to become healthy and prints the API log's last lines when it does not (for example the secure-by-default message when upgrading from v0.3).

### Security
- **Per-key secret allowlist.** Any API key could request any secret. Keys now take `allowed_secrets` at creation (`POST /keys`) and via `PUT /keys/:id/secrets` (master only): a list restricts the key, `[]` denies all, `null`/omitted keeps the old unrestricted behaviour (existing keys are unchanged; migration 022). Denied requests return 403 before any lookup and are audited as `secret.denied`. Output redaction remains an accidental-leak safety net, not a barrier against a command that wants to exfiltrate a secret (`rev`, hex, splitting); `docs/secrets.md` now says so, and the allowlist is the control for who can obtain a secret at all.
- **Removed the dashboard's `/api/proxy` route.** It was unused, and it attached `MASTER_API_KEY` (`VAULTRUN_API_KEY` in the frontend container) to every request, so once reachable it would have given anyone who can open port 3000 master rights. The dashboard container no longer receives any API key; users sign in with their own key.

### Added
- `make up` prints a note when `.env` lacks `VAULTRUN_INSECURE_DEV` (older `.env` files after the 0.4.0 secure-by-default change), and `make dev-env` adds it for local use.

---

## [0.4.0] — 2026-10-14

**Upgrade note:** this release changes a default. If your `.env` does not contain `VAULTRUN_INSECURE_DEV=true`, the API now exits at startup unless the hardening checks pass. For local use add that line (it is in `.env.example`); for deployments follow `docs/production-hardening.md`. No other breaking changes; Python SDK 0.4.0 is published to PyPI with no code changes since 0.3.4.

### Changed
- **Breaking: the API is now secure by default (#70).** It refuses to start without an OPA policy (or `OPA_ALLOW_ALL=true`), TLS (or `TLS_DISABLED=true`), `METRICS_TOKEN`, a 32+ character `MASTER_API_KEY` (if set) and, when Redis is used, `REDIS_PASSWORD`, unless `VAULTRUN_INSECURE_DEV=true` is set. `.env.example` sets it, so the quickstart is unchanged; **existing deployments whose `.env` lacks it must configure these or add the line.** This replaces the opt-in `VAULTRUN_PRODUCTION` added in 0.3.4.

---

## [0.3.4] — 2026-10-14

Python SDK `vaultrun-sdk` 0.3.4 is published to PyPI with this release; `import sandbox_sdk` keeps working (deprecated alias).

### Fixed
- **OOM kills are explained (#67).** A command killed for exceeding the session memory limit now ends with `[vaultrun] command killed: container exceeded its memory limit (N MB)…` in stderr instead of a bare exit code 137. An unknown image already returns 400 (v0.3.2); an unreachable database already fails startup with a log line and `/health` returns 503.
- **Secrets no longer appear in command output (#66).** The exact values of secrets injected into a run (and their base64 forms) are replaced with `[REDACTED:<NAME>]` in stdout/stderr before the output is stored, returned or streamed, on the sync, async and `/run/stream` paths. Previously `echo $DB_PASSWORD` ended up in the `runs` table and the response. See `docs/secrets.md` for the limits.

### Changed
- **Production mode (#70).** `VAULTRUN_PRODUCTION=true` makes the API refuse to start without an OPA policy (or `OPA_ALLOW_ALL=true`), TLS (or `TLS_DISABLED=true`), `METRICS_TOKEN`, a 32+ character `MASTER_API_KEY` and, when Redis is used, `REDIS_PASSWORD`. Without it, the quickstart is unchanged and the API logs one warning listing the open items. New checklist: `docs/production-hardening.md`, including why session directories stay 0777 under a 0700 parent.
- **Python SDK import name (#68).** `pip install vaultrun-sdk` now provides `import vaultrun_sdk`. The old `sandbox_sdk` import still works as a deprecated alias (emits `DeprecationWarning`), so existing code keeps running. README, examples, site and `llms*.txt` use the new name.
- **`/docs/` no longer 404s (#69).** `vaultrun.dev/docs/` redirects to the documentation in the repository. The redesigned site has no links to it any more.
- Site and `llms*.txt` no longer mention OpenJEV / TypeSafe Jev claim gates. The integration was never part of a release, the hosted OpenJEV endpoint is an unaffiliated community service funded by a memecoin and relays data through OpenRouter, and sending agent output to a third party does not fit the "no data leaves your network" promise. The use case now describes deterministic verify checkpoints plus sealed evidence only.

### Added
- **Verify evidence** — sealed verification export (`content_digest` + optional `AUDIT_HMAC_KEY` HMAC); `POST /api/v1/verify/evidence`, `GET /api/v1/verifications/:id/evidence`, MCP `verify_evidence` (MCP tool count is now 71, 77 with Flowd); control-suite **v2** anti-shortcut cases; see `docs/features/verify-evidence.md`
- **Site** — homepage, use cases and `llms.txt` describe verify evidence and the anti-shortcut controls

---

## [0.3.3] — 2026-10-14

Housekeeping release. The application code is identical to v0.3.2 (`322a7ee`); this release fixes what v0.3.2 shipped with wrong metadata.

### Fixed
- **Python SDK on PyPI.** The `v0.3.2` tag still declared SDK version `0.2.1`, so the publish workflow skipped it and PyPI stayed on 0.2.1. The SDK is now `0.3.3` and is published by the tag workflow. No SDK code changed since 0.2.1.
- **v0.3.2 release notes** were generated from an outdated changelog section and omitted the quickstart, secrets and API validation fixes. The correct list is below under 0.3.2.
- Site `softwareVersion`, roadmap date, bug template examples and the README "latest release" note now match the release.

---

## [0.3.2] — 2026-10-14

Cross-feature security pass plus the Docker Compose quickstart, secrets broker and API validation fixes. The quickstart is verified end to end by the Quickstart E2E workflow.


### Fixed — Docker Compose quickstart (`make up` → session → command)
- `make up` now runs end to end on a clean Linux host; verified by running the quickstart (Docker 29, socket GID 103): healthy API, dashboard, session `201`, command output returned, Python SDK example and CLI working.
- **Workspace path.** The API hands the workspace path to the Docker daemon, which resolves it on the *host*. Compose now bind-mounts one host directory (`WORKSPACE_HOST_DIR`, default `/var/lib/vaultrun/workspaces`) at the same path in the API container and passes the same value as `WORKSPACE_BASE_DIR` / `DOCKER_HOST_WORKSPACE_BASE_DIR`. A one-shot `workspace-init` container creates it as `0700` owned by uid 65532, so no `sudo` is needed. The `workspace_data` named volume is removed.
- **Docker socket GID.** `make up` runs `scripts/detect-docker-gid.sh --write`, which writes the real socket GID into `.env` and fails clearly if it cannot detect it. `DOCKER_GID` is required by Compose (no silent `999` fallback).
- `DOCKER_HOST_WORKSPACE_BASE_DIR` support in the API (`SandboxConfig.HostWorkspacePath`) for setups where the in-container and host paths differ.
- API no longer hangs silently when Postgres is unreachable: `connect_timeout=10` is added to the DSN (lib/pq ignores the context while dialing) and startup logs `connecting to database` plus a clear error.
- `make bootstrap-key` sends its status line to stderr so its stdout is pure JSON, and refuses an empty `MASTER_API_KEY`.
- `.env.example`: `REDIS_ADDR=redis:6379`, `WORKSPACE_HOST_DIR`, clearer `DOCKER_GID` note. README quickstart lists `curl` and `jq` as prerequisites.
- Quickstart E2E workflow (`.github/workflows/quickstart-e2e.yml`) rewritten to use the real API (`POST /sessions/:id/run`), assert `201`, exit code and stdout, and dump logs on failure.
- Earlier unreleased changes in this block that did not work as described: mount propagation was briefly switched to `rshared` and is back to `rprivate`; the `DOCKER_HOST_WORKSPACE_BASE_DIR=/data/workspaces` default pointed at a path that does not exist on the host.

### Fixed — secrets broker and API validation
- **Secrets broker under Compose.** The API container only received the variables listed in `docker-compose.yml`, so `SECRETS_PROVIDER`, `VAULT_*`, `AWS_*` and every `VAULTRUN_SECRET_*` in `.env` were silently ignored and each `"secrets": [...]` request failed with `secret not found`. The `api` service now loads `../.env` via `env_file` (explicit `environment:` entries still take precedence). Verified by running a command with `VAULTRUN_SECRET_TESTSECRET` set in `.env`.
- `POST /sessions` returns `400` for negative `cpu_limit`, `memory_limit_mb` and `timeout_seconds` instead of silently replacing them with defaults (omitted or `0` still means "use the default").
- `POST /sessions` returns `400` (`image "..." not found or not accessible`) for unknown images, registry access denials and malformed image references, instead of `500 container creation failed`.

### Fixed — security and CLI
- Postgres, Redis, API and dashboard ports are published on `127.0.0.1` only.
- CLI: `--api-key` default is masked in `--help`; `session list` shows `-` instead of `<nil>`; `session create` rejects non-positive `--cpu`, `--mem`, `--timeout`; usage text is no longer printed on every error.

### Changed — site and docs
- MCP tool count is 70 everywhere (+6 with Flowd enabled). Google Fonts removed from the site (system monospace stack).

### Still open
- OOM-kill has no explanation, `REDIS_PASSWORD` empty by default, open defaults (OPA allow-all, unauthenticated `/metrics`, `0777` workspace dirs), secrets not filtered from stdout, PyPI behind the repo, `/docs/` 404, SDK import name — tracked in #66–#71.

### Added
- **Marketing site redesign** — clearer hero promise, problem/compare, honest threat model, progressive contact form, JetBrains Mono; `site/home.css` + `site/home.js`; shared nav refresh
- **Site** — homepage + use-cases surface local inference gateway and verify controls (`#local`, features grid, local-AI use case)
- **Verify controls** — frozen positive/negative suite certifying the verify evaluator (`GET|POST /api/v1/verify/controls`, MCP `verify_controls`, `pipeline_discriminates` + suite fingerprint); see `docs/features/verify-controls.md`
- **Local Inference Action Gateway** — OpenAI-compatible sidecar (`cmd/local`, `internal/localgateway`) that proxies chat to Ollama/LM Studio/vLLM and executes VaultRun sandbox tools on `tool_calls`. Auth, rate limits, loopback-default bind, final-answer SSE streaming, mission auto-capture, client recipes (`examples/local-gateway/`), automated smoke (`make test-local-gateway`); see `docs/local-gateway.md`
- **Mission cost attribution** — snapshot session `cost_metrics` onto mission runs (`mission_cost_attributions`); `PATCH …/runs/:run_id`, `…/attribute-costs`, `GET …/costs`
- **Missions foundation** — reusable tool-sequence storage + API (`/api/v1/missions`, `mission_runs`); see `docs/features/missions.md`
- **Agent swarm graph** — directed edges (`reports_to` / `reviews` / `handoff` / `peer`) on collaborative sessions; `GET/POST/DELETE …/graph`; see `docs/features/agent-swarm-graph.md`
- **Positioning** — local-first / workflow-as-asset on site (`#workflows`), use-cases, `llms.txt` / `llms-full.txt`, and README; see `docs/features/workflow-as-asset.md`
- **Verify checkpoints** — post-run assertions (`exit_code_zero`, `stdout_contains`, `file_exists`) via `POST /api/v1/verify`, session history, and MCP `verify_checkpoint`; see `docs/features/verify-checkpoints.md`
- **Agent memory MCP tools** — `memory_set` / `memory_get` / `memory_list` / `memory_delete` persist notes under `.vaultrun/memory/` in the session workspace; see `docs/features/agent-memory.md`

### Fixed
- Dashboard Next.js 15.5.18 → 15.5.23 (patched App Router / Server Actions advisories)
- MCP tool dispatch accepts typed JSON arguments (bools, numbers, nested objects/arrays) via shared `coerceToolArgs` — hosts no longer need all-string maps

### Fixed
- MCP task tools accept typed JSON args (`approve` bool, `progress` number, object `input_responses`) instead of requiring all-string maps

### Added
- **MCP Tasks tool wrappers** — `get_task`, `update_task`, `cancel_task` so tools-only hosts (Cursor, Claude) can poll/cancel async work without custom JSON-RPC methods

### Added

- **MCP Tasks Prometheus metrics** — `vaultrun_mcp_tasks_*` counters/gauges and
  structured lifecycle logs; HTTP `GET /metrics` on the MCP server
  (`MCP_METRICS_TOKEN` / `METRICS_TOKEN` optional).
- **MCP Tasks hardening** — `tasks/update` (progress/message), TTL cleanup via
  `MCP_TASK_TTL_SECONDS` (default 30m), cancel race safety, and `async` stripped
  from tool handler args. Dead custom HTTP header-validation path removed now
  that the official SDK owns Streamable HTTP.
- **MCP Tasks security caps** — max in-flight tasks (`MCP_TASK_MAX_INFLIGHT`),
  working-task max age (`MCP_TASK_MAX_AGE_SECONDS`), message/result size limits,
  owner binding from OAuth `UserID`, and no TTL refresh on terminal no-ops.
  Async mode requires an explicit `async` flag (extension advertise alone is not enough).
- **Redis-backed MCP Tasks** — when `MCP_REDIS_ADDR` or `REDIS_ADDR` is reachable,
  task metadata is durable and shared across MCP instances (atomic inflight cap,
  CAS updates, cancel pub/sub). Falls back to in-memory if Redis is down.
  Task IDs are strictly `task_<uuid>` to block key injection.
- **MCP Tasks `input_required`** — `tasks/get` returns `inputRequests`;
  `tasks/update` accepts `inputResponses` (SEP-2663). `run_command` supports
  `async=true&confirm=true` to pause for elicitation approval before execution.
- **Legacy MCP JSON-RPC loop isolated** — `serve`/`handleRequest` moved to
  `protocol_legacy.go` (unit tests only); production uses the official Go SDK.
- **MCP Apps docs** — document `ui://vaultrun/session-panel`, tool UI meta,
  `MCP_APPS_ENABLED`, and the EMA client/server split in `docs/mcp.md`.
- **MCP Apps run + artifacts panels** — add `ui://vaultrun/run-panel` and
  `ui://vaultrun/artifacts-panel`, attached to `run_command`/`get_run` and
  `list_artifacts`.

### Changed

- **MCP server now uses the official Go SDK** (`github.com/modelcontextprotocol/go-sdk` v1.7.0)
  for stdio + Streamable HTTP (`Stateless` + JSON responses). VaultRun tool handlers
  are bridged into the SDK; `session_id` remains an explicit tool argument.
- **Tasks extension** (`io.modelcontextprotocol/tasks`) — set `async=true` on
  long-running tools (e.g. `run_command`) to get a `taskId`; poll with `tasks/get`,
  update with `tasks/update`, cancel with `tasks/cancel`. go-sdk v1.7.0 has no
  first-class Tasks helpers yet — VaultRun registers custom methods; see
  `tasks_sdk_compat.go` for the migration seam.
- **MCP Apps** — ships `ui://vaultrun/session-panel` and attaches UI meta on
  session tools (`MCP_APPS_ENABLED=false` to disable).
- **OAuth / EMA server surface** — optional Protected Resource Metadata via
  `MCP_OAUTH_ISSUERS` (+ optional RFC 7662 introspection). Static `MCP_AUTH_TOKEN`
  remains supported.
- **MCP protocol unit tests** — core + edge-case coverage runs on the official SDK
  HTTP / in-memory transports (`sdk_protocol_test.go`); the pre-SDK
  `protocol_legacy.go` serve loop is removed.

### Changed (earlier)

- **MCP protocol dual-support for `2026-07-28`** (`sdk/mcp`) — Stateless
  Streamable HTTP: `server/discover`, per-request `_meta` protocol version,
  `MCP-Protocol-Version` / `Mcp-Method` / `Mcp-Name` header validation, cache
  hints (`ttlMs`, `cacheScope`) on `tools/list` and discover, and `resultType`
  on tool results. Legacy `2024-11-05` `initialize` / `initialized` clients
  keep working without the new headers.

### Cross-feature security pass (originally dated 2026-07-31)

**Cross-feature security release.** A second testing pass, focused on where features interact rather than each in isolation, found twelve more defects — eight security-relevant. Full analysis in [docs/security-testing-report.md](docs/security-testing-report.md#round-two--cross-feature-and-edge-case-testing).

The most significant finding: the SSRF and Python-escaping fixes shipped in 0.3.1 hardened `internal/browser`, but nothing in the API constructs that package — the MCP server's `browser_*` tools, which is how an agent actually drives the browser, had their own separate and still-vulnerable implementation. That gap is now closed by sharing one implementation between both.

### Fixed — Security

- **MCP browser tools had incomplete escaping and no SSRF check**
  (`sdk/mcp/browser.go`) — `escapeString` only applied JSON escaping, leaving
  single quotes unescaped inside the single-quoted Python literals the
  generated scripts use; a selector like `'); import os; os.system('id')`
  ran as Python inside the sandbox. There was also no URL validation at all
  on this path, and screenshot/PDF paths were not confined to `/workspace`.
  `internal/browser`'s hardening is now exported (`internal/browser/validate.go`)
  and shared by both the (unused) API package and the MCP tools.
- **Checkpoint fork bypassed the session quota** (`internal/replay`) — Forks
  were attributed to the source session's owner, not the caller, so an actor
  at their session limit could keep forking a colleague's session
  indefinitely without it counting against their own quota.
- **Checkpoint fork did not re-check the image allowlist** (`cmd/api/handlers/replay.go`) —
  A fork re-ran the source image without validating it against the current
  allowlist, letting a withdrawn (e.g. newly-vulnerable) image back into
  service via any old session that had used it.
- **`SendMessage` allowed agent impersonation** (`cmd/api/handlers/collab.go`) —
  The `from` field was trusted from the request body with no check that the
  caller was that agent, letting any session member post messages other
  agents would act on as if from a different sender.
- **`SendMessage` required only viewer access** (`cmd/api/handlers/collab.go`) —
  Sending a message is a write into the channel agents act on; raised to
  require `executor`.
- **Agent slot claim was a check-then-act race** (`internal/collab/manager.go`) —
  Counting active agents and then adding one let concurrent joins all pass
  the cap check, so `max_agents` did not hold under concurrent load. Replaced
  with an atomic Lua script.
- **Cost aggregates unscoped by tenant** (`cmd/api/handlers/costs.go`) — The
  breakdown and alert-listing endpoints queried every session in the
  deployment regardless of caller. Now scoped: only the master key sees
  deployment-wide data.
- **Template update/delete had no ownership check** (`internal/templates/manager.go`) —
  Any authenticated key could retarget any template, including built-ins, at
  an arbitrary image. Now requires admin of the authoring org; built-ins are
  master-key only.
- **NL policy refusals answered 500 instead of 422** (`cmd/api/handlers/nlpolicy.go`) —
  A policy the compiler refused for safety (e.g. a prompt-injected
  explanation) was indistinguishable from a server outage. Now 422, and
  `ParsePolicy` validates before returning.

### Fixed — Correctness

- **Template session creation skipped session-creation gates**
  (`cmd/api/handlers/templates.go`) — Creating a session from a template
  bypassed the image allowlist, resource ceilings and per-actor quota that
  `POST /sessions` enforces directly. Now runs the same checks.
- **`GetOrgSummary`, `CostBreakdown`, budget lookup all broken**
  (`internal/cost`) — `FROM orgs` (table is `organizations`), missing `db:`
  tags, and a double-pointer scan target respectively. All three failed on
  every call.
- **`nil` string array serialised as SQL `NULL`** (`internal/models`) —
  `StringArray.Value()` returned `NULL` for a `nil` slice, violating the
  `NOT NULL DEFAULT '{}'` constraint on `sessions.allowed_hosts` and
  `runs.args`. Broke session creation from a template and command runs with
  no arguments.

### Testing

- Added `cmd/api/handlers/features_edge_e2e_test.go`,
  `cmd/api/handlers/collab_e2e_test.go`, `cmd/api/handlers/nlpolicy_e2e_test.go`,
  `sdk/mcp/browser_test.go` — cost/template ownership and parity, replay fork
  attribution and allowlist re-checks, collaboration concurrency and
  impersonation, NL policy input bounds and injection resistance, and browser
  MCP tool SSRF/escaping/path-confinement, run against live PostgreSQL and
  Redis.
- Full suite (`go test ./...`, `-race`, and the integration suite against
  live Postgres + Redis) passes.

## [0.3.1] — 2026-07-31

**Security and correctness release.** Testing the v0.3.0 features against a real
PostgreSQL instance, and writing per-attack-class unit tests, surfaced eleven
defects. Full analysis in [docs/security-testing-report.md](docs/security-testing-report.md).

Upgrade is recommended for every v0.3.0 deployment: two of the six features did
not work at all, and six of the security defects were exploitable with an
ordinary API key.

### Fixed — Security

- **Rego injection via policy explanation** (`internal/nlpolicy`) — The
  LLM-produced explanation was written into a Rego comment unescaped. A newline
  ended the comment and the remainder was parsed as policy code, so an
  explanation containing `allow { true }` turned a restrictive policy into
  allow-all.
- **iptables injection via allowed hosts** (`internal/nlpolicy`) — Hosts were
  interpolated into `iptables -A OUTPUT -d %s -j ACCEPT`. A value such as
  `1.1.1.1 -j ACCEPT; iptables -P OUTPUT ACCEPT` reversed the default drop and
  granted the sandbox unrestricted egress.
- **Checkpoint HMAC widened** (`internal/replay`) — The signature covered only
  session ID, snapshot ID, checkpoint number and timestamp. The recorded
  command, arguments, exit code, duration, captured output, archive path, size
  and environment snapshot were unauthenticated and could be rewritten while
  the signature still verified. Now covers every immutable field, NUL-separated,
  and fails closed when no signing key is set.
- **Cost checksum widened** (`internal/cost`) — Covered only the derived totals.
  The raw usage counters, `network_cost` and `rate_id` were unprotected, so the
  evidence behind a charge could be rewritten. Float formatting changed from
  `%f` (which truncated at six decimals and collided for sub-microdollar
  amounts) to `strconv.FormatFloat('g', -1, 64)`. Added `Tracker.VerifyMetric`.
- **SSRF filter completed** (`internal/browser`) — `isPrivateIP` covered only
  `10/8`, `172.16/12` and `192.168/16`. Added loopback, link-local
  (`169.254/16`, which contains the cloud metadata endpoints), CGNAT
  (`100.64/10`), `0.0.0.0/8`, reserved ranges and the IPv6 private ranges.
  Added the AWS ECS metadata endpoint. Metadata hostnames are now blocked by
  name. The URL scheme is checked before DNS resolution, and every resolved
  address must pass rather than just the first.
- **Python literal escaping completed** (`internal/browser`) — `escapeString`
  escaped only single quotes, so a backslash or newline in a selector or form
  value could terminate the generated literal and append arbitrary Python.
- **`cost_metrics` deletion blocked** (migration 015) — The immutability trigger
  was `BEFORE UPDATE` only, so a billing row could be erased. Extended to
  `DELETE` while still permitting the cascade from `sessions`. The same
  protection added to `replay_checkpoints`.
- **WebSocket origin checked** (`cmd/api/handlers/collab.go`) — `CheckOrigin`
  returned `true` unconditionally, so any page a user visited could open a
  collaboration socket with their credentials. Now checks
  `CORS_ALLOWED_ORIGINS`; a missing `Origin` header is still allowed for
  non-browser clients.
- **`replay_enabled` enforced** (`internal/replay`) — The API handler did not
  check the flag, so a workspace and environment snapshot could be recorded for
  a session that never opted in. The check moved into the manager, covering both
  the handler and the runner hook.

### Fixed — Correctness

- **Checkpoint creation always failed** (`internal/replay`) — The number
  allocation ran `SELECT MAX(…) … FOR UPDATE`, which PostgreSQL rejects for
  aggregate queries, so every `POST /sessions/:id/checkpoints` returned 500.
  Replaced with a transaction-scoped advisory lock held across allocation,
  signing and insert. Numbering now starts at 1.
- **Cost summaries always failed** (`internal/cost`) — `SessionCostSummary` and
  `OrgCostSummary` had no `db:` tags, so sqlx failed with *missing destination
  name session_id*. `FirstMetric`/`LastMetric` are now pointers, since
  `MIN`/`MAX` return NULL for a session with no metrics.
- **Session listing broken** (`internal/models`) — `models.Session` was missing
  all seven columns added by migrations 011–014, so any query using
  `SELECT s.*` failed and `GET /api/v1/sessions` returned 500 for every
  non-master caller.
- **Migration 012 could not apply** — Referenced a non-existent table `orgs`
  instead of `organizations`, so `cost_budgets` and `cost_alerts` were never
  created on a fresh database.
- **Session Replay API was never wired up** — `cmd/api/handlers/replay.go` and
  its six routes existed in a branch but had not been merged, so the feature had
  no HTTP surface despite the dashboard UI shipping in v0.3.0.

### Added — Validation

- **Template validation** (`internal/templates/validate.go`) — Previously
  absent. Image references reject URL schemes, path traversal and shell
  metacharacters; resource limits reject zero, negative and absurd values;
  allowed hosts reject `*`, URLs and paths; env var names must be POSIX
  identifiers; slugs must be lowercase kebab-case; list sizes and the startup
  script are bounded. Invalid input now returns 400 rather than 500.
- **Collaboration validation** (`internal/collab/validate.go`) — Previously
  absent. Agent IDs reject `:` and glob characters, which would collide with
  sibling Redis keys in the `collab:session:<uuid>:` namespace. Message bodies
  bounded at 64 KB and required to be valid UTF-8. Message types and agent
  statuses restricted to known values. `max_agents` capped at 32.
- **Checkpoint metadata bounds** (`internal/replay`) — Name, description,
  command, argument count and environment variable count are bounded.
- **WebSocket rejection ordering** — Validation ran after `upgrader.Upgrade`,
  where an HTTP error can no longer be written. All checks now precede the
  upgrade, and a failed upgrade releases the agent slot.

### Added — Tests

- `internal/browser/security_test.go` — 28 SSRF payloads, 28 IP boundary
  values, Python literal escaping verified by scanning output rather than
  matching payloads.
- `internal/nlpolicy/security_test.go` — Rego and iptables injection, with
  positive cases confirming normal policies still compile.
- `internal/replay/security_test.go` — 16 checkpoint tamper cases.
- `internal/cost/security_test.go` — usage-counter tamper cases, float
  precision, timezone normalisation.
- `internal/templates/validate_test.go`, `internal/collab/validate_test.go` —
  ~110 validation cases.
- `cmd/api/handlers/features_e2e_test.go` — end-to-end lifecycle, cross-session
  and cross-tenant isolation, tamper detection at both the trigger and HMAC
  layers, malformed input, oversized bodies, audit coverage.

### Changed

- Audit action names for the new features now use constants in
  `internal/models` and follow the existing `<noun>.<past participle>`
  convention: `checkpoint.create` became `checkpoint.created`, and similarly for
  restore, fork and delete.
- Environment variable redaction in checkpoints replaced a list of specific
  names with generic substrings. `AWS_ACCESS_KEY_ID` was previously not
  redacted, along with SSH keys, session and cookie secrets, salts, passphrases,
  certificates and connection strings.

---

## [0.3.0] — 2026-07-30

**Major Feature Release** — 6 killer features for AI agent platforms.

### Added — Session Replay & Time-Travel Debugging

- **Checkpoint System** (`internal/replay`) — Capture full session state (files + metadata) at any moment
- **HMAC Signing** — Tamper detection for checkpoints via HMAC-SHA256
- **Workspace Snapshots** — Gzip-compressed tar archives stored in file vault
- **Sensitive Data Redaction** — Environment variables masked from checkpoints
- **Resource Limits** — Max 100 checkpoints/session, 500MB/checkpoint, 50GB/org
- **API Endpoints** — `POST /sessions/:id/checkpoints`, `GET /checkpoints/:id`, `POST /checkpoints/:id/restore`, `POST /checkpoints/:id/fork`
- **Migration 011** — `replay_checkpoints` table with JSONB state + archive paths
- **Dashboard UI** — Checkpoints tab in session detail page

### Added — Browser Automation Layer

- **Playwright Integration** (`internal/browser`) — Headless Chromium via Python + Playwright
- **SSRF Protection** — Blocks private IPs, localhost, cloud metadata endpoints (AWS/GCP/Azure)
- **8 MCP Tools** — `browser_navigate`, `browser_screenshot`, `browser_click`, `browser_fill`, `browser_extract`, `browser_evaluate`, `browser_wait`, `browser_pdf`
- **Artifact Capture** — Screenshots + PDFs saved as artifacts with checksums
- **Network Policy** — Respects session `allowed_hosts` for security
- **Docker Image** — `docker/browser-playwright-python.Dockerfile` with Chromium pre-installed

### Added — Cost Intelligence Dashboard

- **Cost Tracking** (`internal/cost`) — Real-time resource usage tracking per session
- **HMAC Signed Metrics** — Immutable cost records with tamper detection
- **Budget Alerts** — Org-level spending limits with configurable alerts
- **Cost Breakdown** — Compute, storage, network costs with AWS pricing defaults
- **PostgreSQL Trigger** — Prevents UPDATE/DELETE on `cost_metrics` for immutability
- **API Endpoints** — `GET /sessions/:id/costs`, `GET /costs/breakdown`, `GET /costs/alerts`, `POST /orgs/:id/budget`
- **Migration 012** — `cost_rates`, `cost_metrics`, `cost_budgets`, `cost_alerts` tables
- **Dashboard UI** — `/costs` page with total cost, breakdown, top spenders, alerts

### Added — Natural Language Policy Engine

- **LLM-Powered Parser** (`internal/nlpolicy`) — Converts natural language → structured security policies
- **OpenAI Integration** — Uses GPT models to generate policies from plain English
- **Policy Compiler** — Generates OPA Rego, Docker configs, iptables rules from structured policies
- **4 Built-in Templates** — `python-data-science`, `nodejs-web-app`, `security-audit`, `unrestricted-dev`
- **Mock Parser** — For testing without OpenAI API key
- **API Endpoints** — `POST /policies/parse`, `POST /policies/compile`, `GET /policies/templates`, `POST /policies/from-template/:name`
- **20+ Example Policies** — `examples/nlpolicy/example-policies.md`

### Added — Session Templates Marketplace

- **Template System** (`internal/templates`) — Pre-configured session templates with Docker image, resources, network, env vars
- **4 Built-in Templates** — Python Data Science, Node.js API, Web Scraping, Rust Development
- **CRUD Operations** — Create, list, get, update, delete custom templates
- **Usage Tracking** — Auto-increment `use_count` via PostgreSQL trigger
- **Template-Based Sessions** — `POST /templates/:id/use` creates session with template config
- **Full-Text Search** — GIN indexes on template name + description
- **API Endpoints** — `GET /templates`, `POST /templates`, `POST /templates/:id/use`
- **Migration 013** — `session_templates`, `template_usage` tables

### Added — Multi-Agent Collaboration

- **WebSocket Server** (`internal/collab`) — Real-time agent presence + messaging
- **Redis Pub/Sub** — Cross-instance event broadcasting for multi-server deployments
- **Agent Presence** — Track active agents, current file, last activity
- **Agent Messaging** — Direct messages + broadcast messages between agents
- **File Versioning** — Incremental version tracking for conflict detection
- **Hub Pattern** — Manages WebSocket connections + pub/sub subscriptions
- **Max Agents Limit** — Configurable per session (default 4)
- **API Endpoints** — `GET /sessions/:id/ws`, `GET /sessions/:id/agents`, `POST /sessions/:id/messages`
- **Migration 014** — `session_agents`, `agent_messages`, `file_versions` tables
- **WebSocket Protocol** — `agent_joined`, `agent_left`, `message`, `file_changed`, `presence_update`, `ping`/`pong`

### Added — Security & Testing

- **Security Testing Report** (`docs/security-testing-report.md`) — Comprehensive penetration testing + edge case analysis
- **6 Attack Scenarios** — All blocked (session hijacking, SSRF, cost manipulation, template injection, message flooding, checkpoint tampering)
- **OWASP Top 10** — All mitigated (SQL injection, XSS, SSRF, auth bypass, etc.)
- **Rate Limiting** — Global + per-actor limits, Redis-backed for distributed deployments
- **HMAC Signatures** — Applied to checkpoints, cost metrics, audit logs for tamper detection
- **Container Isolation** — Docker exec API, no shell injection, resource limits enforced

### Changed

- **MCP Tools Count** — 53 → 61 tools (+8 browser automation)
- **README** — Added "Killer Features" section highlighting 6 new features
- **Documentation** — All features have dedicated docs in `docs/features/`
- **Dependencies** — Added `github.com/gorilla/websocket`, upgraded `github.com/redis/go-redis/v9`

### Security

- ✅ All 6 features tested for security (see `docs/security-testing-report.md`)
- ✅ Input validation on all endpoints
- ✅ RBAC enforced for multi-tenant isolation
- ✅ Audit logging for all privileged operations
- ✅ Production-ready security posture

---

## [0.2.1] — 2026-07-15

Packaging, website, and Enterprise acquisition clarity — no API breaking changes.

### Added

- **Enterprise acquisition paths** on [vaultrun.dev/#enterprise](https://vaultrun.dev/#enterprise) — Evaluate / License / Talk to us, intake form → `mail@030.dev`
- **Enterprise one-pager** at [vaultrun.dev/enterprise.html](https://vaultrun.dev/enterprise.html) for procurement
- **Discoverability** — `llms.txt`, `robots.txt`, `sitemap.xml`, JSON-LD, `CITATION.cff`
- **PyPI** — `vaultrun-sdk` 0.2.1 with richer keywords and description

### Changed

- README / SSO guide / roadmap updated for open-core + Enterprise licensing paths
- Frontend landing and sidebar version badges set to v0.2.0+

### Fixed

- Duplicate Next.js `/dashboard` routes breaking CI frontend build
- GitHub Pages workflow `enablement` permission failure
- PyPI Trusted Publishing (OIDC) publisher / environment mismatch

---

## [0.2.0] — 2026-06-11

Open-core split. This repository is now the Apache 2.0 core; enterprise
features (SSO: OIDC + SAML 2.0) moved to the separate, privately licensed
VaultRun Enterprise repository and compile into the API server as an overlay.

### Changed

- **SSO extracted to VaultRun Enterprise** — `internal/sso` and the `/auth/*` HTTP handlers now live in the enterprise repository and are compiled in with `go build -tags enterprise`
- **Core builds fail fast on SSO config** — a core binary refuses to start when `OIDC_*`/`SAML_*` env vars are set, instead of silently dropping authentication routes
- `middleware.APIKeyAuth` now accepts a `SessionVerifier` interface instead of the concrete SSO session manager, decoupling core middleware from enterprise code
- README, landing page, and SSO setup guide updated for the edition split

### Fixed

- Stale `APIKeyAuth`/`newRouter` call signatures in the (build-tagged) integration and e2e test files, which no longer compiled

---

## [0.1.1] — 2026-06-11

Distribution release — functionally identical to 0.1.0, adds licensing, packaging,
and the project website.

### Added

- **LICENSE** — Apache 2.0 license text added (previously only referenced in the README)
- **Landing page** (`site/`) — [vaultrun.dev](https://vaultrun.dev), deployed via GitHub Pages (`.github/workflows/pages.yml`) with a contact form
- **PyPI publishing** (`.github/workflows/pypi.yml`) — `vaultrun-sdk` built, tested, and published via PyPI Trusted Publishing on release tags
- **Python SDK packaging** — `sdk/python/README.md`, classifiers, keywords, and project URLs for the PyPI listing
- `SECURITY.md` and `CONTRIBUTING.md`

### Fixed

- README: Go prerequisite corrected to 1.25+ (matches `go.mod`)

---

## [0.1.0] — 2026-06-11

First tagged release. Establishes the core platform, the full MCP server feature set,
and enterprise SSO.

### Added — SSO / Identity Federation

- **OIDC** (`internal/sso/oidc.go`) — Authorization Code + PKCE flow with IdP discovery; supports Okta, Azure AD, Google Workspace, Keycloak, Auth0
- **SAML 2.0** (`internal/sso/saml.go`) — Service Provider implementation via `crewjam/saml`; HTTP-POST ACS binding, email attribute mapping, `goxmldsig` XMLDSig validation
- **JWT session cookies** (`internal/sso/session.go`) — HS256 cookies via `lestrrat-go/jwx/v3`; `HttpOnly`, `Secure`, configurable lifetime
- **SSO routes** — `GET /auth/oidc/login`, `GET /auth/oidc/callback`, `GET /auth/saml/metadata`, `GET /auth/saml/login`, `POST /auth/saml/acs`, `GET /auth/me`, `POST /auth/logout`
- **Migration 010** — `sso_users` table mapping external identity (OIDC `sub` / SAML `NameID`) to VaultRun API key; key auto-provisioned on first login
- **Auth middleware** updated to accept session cookies alongside existing `X-API-Key` / `Bearer` header authentication
- **Fail-safe startup** — server exits on startup if `SSO_SESSION_SECRET` is empty when SSO is configured

### Added — Multi-Region

- `REGION` env var — included in `/health` response for operational visibility
- `DATABASE_READ_URL` — optional read-replica DSN; routes list/get queries to replica, writes go to primary
- `docs/multi-region.md` — deployment guide covering active-passive, active-active (CockroachDB/Citus), session affinity, Redis failover, and Prometheus multi-region scrape config

### Added — SDK additions

- **Go SDK** (`sdk/go`): `Image`, `SessionStats`, `PullStatus` types; `GetSessionStats()`, `GetSessionLogs()`, `ListImages()`, `PullImage()` methods
- **Python SDK** (`sdk/python`): same four methods + dataclasses; 4 new test cases (31 total)

### Added — Dashboard security

- **Server-side API proxy** (`apps/frontend/src/app/api/proxy/[...path]/route.ts`) — all dashboard API calls routed through a Next.js server-side proxy; `VAULTRUN_API_KEY` is never exposed in the browser bundle
- Docker Compose: `VAULTRUN_API_URL` and `VAULTRUN_API_KEY` added to frontend service

### Security fixes (SSO hardening — applied after initial implementation)

- **C-1** — SAML InResponseTo validation: `LoginURL` now returns the `AuthnRequest` ID; it is stored in a `SameSite=Strict` HttpOnly cookie and passed to `ParseResponse`, preventing SAML response replay attacks
- **C-2** — OIDC ID token signature verified against IdP JWKS (`lestrrat-go/jwx/v3`); `iss`, `aud`, `exp`, and `nonce` claims validated — forged tokens are rejected regardless of TLS state
- **H-2** — IdP `error` query parameter no longer reflected in OIDC callback response (attacker-controlled); logged server-side via `slog.Warn` including `error_description`
- **H-3** — Server-side session invalidation: every JWT carries a unique `jti`; `logout` adds it to Redis (TTL = remaining session lifetime) so stolen tokens are immediately rejected — requires `REDIS_ADDR`; graceful no-op fallback when Redis is absent
- **H-4** — `SSO_SESSION_SECRET` minimum length enforced at startup: server exits if secret is shorter than 32 bytes
- **H-5** — `SameSite=Lax` on session cookie; `SameSite=Strict` on all pre-auth cookies (`oidc_state`, `oidc_verifier`, `oidc_nonce`, `saml_request_id`); deletion uses matching flags to ensure browser compliance
- **H-6** — OIDC `nonce` generated, stored in cookie, sent in authorization URL, and verified in JWKS-validated ID token — prevents ID token replay at the token endpoint
- **M-1** — Removed dead `authpkg.Validate("","")` call in SSO middleware branch that issued a spurious DB query per SSO-authenticated request
- **M-2** — `upsertSSOUser` wrapped in `BEGIN … SELECT FOR UPDATE … COMMIT` transaction; eliminates TOCTOU race on concurrent first-logins
- **M-3** — `Secure` cookie flag derived from `sessionMgr.Secure()` (TLS state) rather than whether the session object is non-nil; deletion uses the same flag as creation
- **M-5** — `SAML_IDP_METADATA_FILE` loads IdP metadata from a local file, eliminating MITM risk on the live metadata URL; `SAML_IDP_METADATA_URL` remains the fallback
- **M-6** — `email` included in the existing-user `UPDATE` so IdP email changes are reflected in audit log actor entries
- **L-1** — `RateLimit(30)` applied to OIDC login/callback, SAML login, and SAML ACS endpoints
- **L-2** — `GenerateState` increased from 16 to 32 bytes (256 bits, per RFC 9126)
- **L-3** — IdP `error_description` parameter logged server-side for diagnostics (not returned to client)
- **L-4** — `GET /auth/me` uses API key UUID already set in Gin context by `APIKeyAuth` middleware instead of re-parsing the session JWT
- **L-6** — `POST /auth/saml/acs` validates `Content-Type: application/x-www-form-urlencoded` and returns `415` for other content types
- **I-2** — OIDC JWKS key set cached for 15 minutes with double-checked locking; stale cache returned on transient fetch errors to avoid blocking logins during IdP downtime

### Changed

- `docs/configuration.md` — SSO, multi-region, and MCP server sections added
- `docs/security.md` — SSO security model, updated controls table, and production checklist extended to 21 items
- `docs/roadmap.md` — v0.7 (MCP/CI/DB/AWS) and v0.8 (dashboard) marked complete
- `.env.example` — SSO, multi-region, MCP server, CI runner, frontend proxy, and SAML metadata file sections

### Added — Core platform

- **API server** (`cmd/api`) — Gin-based REST API with sessions, command execution, file vault, audit logs, and API key management
- **CLI** (`cmd/cli`) — `vaultrun` command-line tool for session and file management
- **Dashboard** (`apps/frontend`) — Next.js management UI with sessions, run output, file browser, and audit log viewer
- **Go SDK** (`sdk/go`) — typed Go client library
- **Python SDK** (`sdk/python`) — Python client library
- **Docker Compose stack** (`deployments/`) — API + Postgres + Redis + dashboard, ready with `make up`
- **Postgres migrations** (`migrations/`) — managed with golang-migrate
- **OPA policy hook** (`internal/policy/`) — pluggable policy evaluation for request authorization

### Added — MCP server (`sdk/mcp`, 53 tools)

- **Sandbox tools (13)** — create/list/get/delete sessions, run commands, upload/read/list/delete files, get runs, list runs, session stats and logs
- **Docker image tools (2)** — list images, pull image
- **Snapshot tools (2)** — create and list workspace snapshots
- **Artifact & audit tools (3)** — create artifacts, list artifacts, list HMAC-signed audit logs
- **GitHub tools (2)** — clone and run a repo, post PR/issue comments; uses `http.extraheader` so the token never appears in any URL
- **Filesystem tools (4)** — read, write, list, delete — requires explicit `MCP_FS_ALLOWED_PATHS` allowlist; symlink-safe
- **AWS — S3 tools (6)** — list buckets/objects, get/put/delete/head object; requires `MCP_AWS_ENABLED=true` opt-in
- **AWS — SSM Parameter Store tools (4)** — get (with optional decryption), put, delete, list; SecureString values redacted by default
- **AWS — Secrets Manager tools (2)** — get secret (audit-log result redacted), list secret metadata
- **AWS — Lambda tools (2)** — list functions, invoke (6 MB payload cap, heavy rate-limit tier)
- **SQLite tools (3)** — query (SELECT/PRAGMA), execute (INSERT/UPDATE/DELETE/DDL), schema (DDL); requires `MCP_SQLITE_PATH`
- **PostgreSQL tools (3)** — query, execute, schema via `information_schema`; requires `MCP_PG_DSN`
- **MongoDB tools (7)** — find (with filter + limit), insert one, update (one/many), delete (one/many), aggregate (pipeline), list collections, generate Mongoose schema by sampling documents

#### MCP server transports

- **stdio** (default) — JSON-RPC 2.0 over stdin/stdout; compatible with Claude Desktop and Claude Code
- **HTTP** (`MCP_TRANSPORT=http`) — Gin server with `POST /mcp`, `GET /sse`, `GET /`, `GET /healthz`; suitable for OpenAI, OpenRouter, and custom agents

#### MCP server security

- Bearer token authentication (`MCP_AUTH_TOKEN`) — required for HTTP transport; server refuses to start without it
- Per-IP rate limiting: read (60/min), write (30/min), heavy (10/min)
- Three-tier tool classification: normal reads, write mutations, heavy/resource-intensive operations
- Security headers on every HTTP response (`X-Content-Type-Options`, `X-Frame-Options`, etc.)
- CORS configuration via `MCP_ALLOWED_ORIGINS`
- Optional TLS via Let's Encrypt (`MCP_ACME_*`) or static cert (`MCP_TLS_CERT`/`MCP_TLS_KEY`)
- Audit logging for every `tools/call` — sensitive tool results (`sm_get_secret`, `ssm_get_parameter`) are redacted
- `MCP_AWS_ENABLED=true` explicit opt-in prevents ambient IAM credential activation in EC2/ECS environments
- Constant-time token comparison to prevent timing attacks
- `bufio.ReadSlice` loop replaces `bufio.Scanner` — oversized stdio messages return an error without terminating the session
- Input validation: path traversal prevention, positive-only resource limits, GitHub issue number bounds

### Added — GitHub CI Runner (`cmd/ci-runner`)

- Webhook-driven CI: GitHub `pull_request` events (opened/synchronize/reopened) trigger test runs inside VaultRun sandboxes
- HMAC-SHA256 webhook signature validation
- Configurable test commands via `CI_TEST_COMMANDS` (JSON array of command arrays)
- Token-safe git clone via `GIT_CONFIG_KEY_0 = http.https://github.com/.extraheader`
- Results posted as a Markdown PR comment with pass/fail table and collapsible output sections
- GitHub commit status (`vaultrun-ci`) updated to pending → success/failure
- **Slack notifications** — Block Kit payload: header, 4-field metadata section, per-step results, divider, footer
- **Microsoft Teams notifications** — Adaptive Card 1.4 in Workflows webhook envelope; FactSet metadata, step results, "View Pull Request" action button
- `NOTIFY_ON_SUCCESS=false` suppresses notifications on green runs
- Graceful shutdown with 5-minute drain for in-flight CI runs
- `/healthz` endpoint

### Security fixes (applied before 0.1.0 tag)

- **H1** — SSM `get_parameter`: SecureString values no longer returned without explicit `with_decryption=true`
- **H2** — Sensitive tool results (`sm_get_secret`, `ssm_get_parameter`) redacted from MCP audit logs
- **H3** — GitHub token injection switched from URL-embedding to `http.extraheader` in all clone operations
- **M1** — Filesystem tool allowed-paths: symlinks resolved at startup (`filepath.EvalSymlinks`) to prevent TOCTOU bypass
- **M2** — Resource limit parameters (`cpu_limit`, `memory_limit_mb`, `timeout_seconds`) validated to be positive before use
- **M3** — Lambda invoke payload capped at 6 MB to match AWS limit
- **M4** — Stdio session recovery: oversized messages drained and session continues instead of terminating
- **M5** — Per-tool rate-limit tiers applied on HTTP transport for write and heavy operations
- **L3** — `DownloadFile` in client capped at 10 MB to prevent memory exhaustion
- **L4** — GitHub issue number upper-bounded at 100,000,000
- **L5** — `MCP_ALLOWED_ORIGINS` comment clarifies that `*` is only suitable for local development

### Infrastructure

- `.gitignore` — anchored `/mcp` and `sdk/mcp/mcp` build artifact entries; `sdk/mcp/` source directory was previously being ignored
- `Makefile` targets: `build`, `test`, `test-integration`, `test-python`, `lint`, `fmt`, `vet`, `up`, `down`, `migrate-up`, `migrate-down`, `bootstrap-key`
- OpenAPI spec at `docs/openapi.yaml`
- Architecture, security, configuration, and secrets documentation in `docs/`

[1.0.0]: https://github.com/nickvd7/vaultrun/releases/tag/v1.0.0
[0.6.0]: https://github.com/nickvd7/vaultrun/releases/tag/v0.6.0
[0.5.5]: https://github.com/nickvd7/vaultrun/releases/tag/v0.5.5
[0.5.4]: https://github.com/nickvd7/vaultrun/releases/tag/v0.5.4
[0.5.3]: https://github.com/nickvd7/vaultrun/releases/tag/v0.5.3
[0.5.2]: https://github.com/nickvd7/vaultrun/releases/tag/v0.5.2
[0.5.1]: https://github.com/nickvd7/vaultrun/releases/tag/v0.5.1
[0.5.0]: https://github.com/nickvd7/vaultrun/releases/tag/v0.5.0
[0.2.1]: https://github.com/nickvd7/vaultrun/releases/tag/v0.2.1
[0.2.0]: https://github.com/nickvd7/vaultrun/releases/tag/v0.2.0
[0.1.1]: https://github.com/nickvd7/vaultrun/releases/tag/v0.1.1
[0.1.0]: https://github.com/nickvd7/vaultrun/releases/tag/v0.1.0
