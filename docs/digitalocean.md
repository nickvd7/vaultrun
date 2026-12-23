# DigitalOcean

VaultRun on a Droplet, secrets from DigitalOcean Secrets Manager, and `vaultrun-mcp` as a custom tool provider for DigitalOcean Action Gateway.

Praitos (or any other step policy) stays an HTTP endpoint. Point `STEP_POLICY_URL` at it. This guide does not install Praitos.

## Droplet and Compose

Use a Droplet with Docker, the same Compose stack as a normal host.

1. Create the Droplet (Ubuntu, Docker). Open 443 only if you terminate TLS on the host; keep the API on localhost or a private VPC otherwise.
2. Clone this repository and copy `.env.example` to `.env`.
3. Set `MASTER_API_KEY`, `POSTGRES_PASSWORD`, `AUDIT_HMAC_KEY`, and `VAULTRUN_INSECURE_DEV` according to [production-hardening.md](production-hardening.md).
4. For Secrets Manager:

```
SECRETS_PROVIDER=digitalocean
SECRETS_DO_TOKEN=          # token with secret:read only
SECRETS_DO_REGION=nyc3     # region of the secrets
SECRETS_DO_PREFIX=vaultrun/
```

5. Optional step enforcement, once a policy URL is set:

```
STEP_POLICY_URL=https://praitos.example/step
STEP_POLICY_SECRET=
STEP_ENFORCE=true
```

6. Start with the DigitalOcean overlay:

```bash
docker compose -f deployments/docker-compose.yml -f deployments/docker-compose.digitalocean.yml up -d --build
```

The overlay only sets `SECRETS_PROVIDER=digitalocean` on the API. The token and region still come from `.env`. Do not put the token in the image or in git.

Helm is not shipped. Compose is the supported package on a Droplet.

## Secrets Manager

Create each secret in the same region as `SECRETS_DO_REGION`. Name `DB_PASSWORD` with prefix `vaultrun/` is stored as `vaultrun/DB_PASSWORD`. The API reads `values.value`, then `values.DB_PASSWORD`, then the single value if the object has one field.

The API process needs outbound HTTPS to `api.digitalocean.com`. Sandboxes do not receive this token.

When `STEP_ENFORCE=true`, inject credentials with `POST /api/v1/sessions/:id/fetch` (or MCP `http_fetch`), not as run `secrets`. The session must list the destination in `allowed_hosts`.

## Action Gateway

Action Gateway custom MCP providers speak HTTPS (or a VPC URL in `ric1`) and send `Authorization: Bearer`. They do not send VaultRun's `X-API-Key`. Run `vaultrun-mcp` with HTTP transport:

```bash
MCP_TRANSPORT=http \
MCP_AUTH_TOKEN=... \
MCP_TLS_CERT=/etc/vaultrun/mcp.crt \
MCP_TLS_KEY=/etc/vaultrun/mcp.key \
VAULTRUN_BASE_URL=http://127.0.0.1:8080 \
VAULTRUN_API_KEY=vr_... \
MCP_REQUIRE_STEP=true \
./vaultrun-mcp
```

Register `https://mcp.example.com/mcp` as the custom tool provider and give Action Gateway the same bearer token. Keep `VAULTRUN_API_KEY` on the MCP host. The gateway never sees DigitalOcean secret values: `http_fetch` asks the API to attach them.

`MCP_REQUIRE_STEP=true` makes mutating MCP tools that bypass the API spend a step. Pass `session_id` and `step_id` on those calls, or set `MCP_STEP_SESSION_ID` when one MCP process serves one session.
