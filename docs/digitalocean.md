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

Compose is the supported package on a Droplet. A Helm chart is in `deployments/helm/vaultrun`. DOKS needs a separate Docker daemon, because DOKS nodes run containerd. See [doks.md](doks.md).

The DigitalOcean overlay sets `STEP_ENFORCE=true`.

## Secrets Manager

Create each secret in the same region as `SECRETS_DO_REGION`. Name `DB_PASSWORD` with prefix `vaultrun/` is stored as `vaultrun/DB_PASSWORD`. The API reads `values.value`, then `values.DB_PASSWORD`, then the single value if the object has one field.

The API process needs outbound HTTPS to `api.digitalocean.com`. Sandboxes do not receive this token.

When `STEP_ENFORCE=true`, inject credentials with `POST /api/v1/sessions/:id/fetch` (or MCP `http_fetch`), not as run `secrets`. The session must list the destination in `allowed_hosts`.

S3, Postgres, MongoDB and GitHub can use the same broker. Store the credential as a VaultRun secret and start MCP with `MCP_BROKER=true`. The MCP process then does not load `AWS_ACCESS_KEY_ID`, `MCP_PG_DSN`, `MCP_MONGO_URI` or `GITHUB_TOKEN`. The session `allowed_hosts` must include the destination host: the S3 endpoint, the database host, or `api.github.com`. `run_github_repo` clones without putting the token in the sandbox, so a private clone needs a public repository or a separate step.

| Call | Endpoint |
|---|---|
| S3 | `POST /api/v1/sessions/:id/s3` |
| Postgres | `POST /api/v1/sessions/:id/query` |
| MongoDB | `POST /api/v1/sessions/:id/mongo` |
| GitHub | `POST /api/v1/sessions/:id/github` |

## Action Gateway

Action Gateway custom MCP providers speak Streamable HTTP and send `Authorization: Bearer`. They do not send VaultRun's `X-API-Key`. This repository does not register a provider in a DigitalOcean team. Registration needs that team's token or Control Panel.

Start the HTTP server with the Compose overlay:

```bash
docker compose -f deployments/docker-compose.yml -f deployments/docker-compose.mcp.yml up -d --build
```

Or run the binary:

```bash
MCP_TRANSPORT=http \
MCP_AUTH_TOKEN=... \
MCP_TLS_CERT=/etc/vaultrun/mcp.crt \
MCP_TLS_KEY=/etc/vaultrun/mcp.key \
MCP_PUBLIC_BASE_URL=https://mcp.example.com \
VAULTRUN_BASE_URL=http://127.0.0.1:8080 \
VAULTRUN_API_KEY=vr_... \
MCP_REQUIRE_STEP=true \
MCP_BROKER=true \
./vaultrun-mcp
```

### Shared team key

Register `https://mcp.example.com/mcp` as the custom tool provider and give Action Gateway the same bearer token. Keep `VAULTRUN_API_KEY` on the MCP host. The gateway never sees secret values: `http_fetch` and the broker ask the API to attach them.

### OAuth per user

Set `MCP_OAUTH_CLIENT_ID`, `MCP_OAUTH_CLIENT_SECRET` and `MCP_PUBLIC_BASE_URL`. The MCP server then serves:

- `GET /.well-known/oauth-authorization-server`
- `GET /.well-known/oauth-protected-resource`
- `/oauth/authorize` and `/oauth/token`

In Action Gateway choose manual OAuth. The callback URL is `https://cloud.digitalocean.com/api/v1/security/connectlinks/callback`. Each user authorizes with their own VaultRun API key. Tool calls then use that key. Tokens live in the MCP process memory and disappear when it restarts. Automatic Dynamic Client Registration is not offered.

The authorize and token URLs must be public HTTPS, including when the MCP endpoint itself is private.

### Private MCP in ric1

A private provider must be reachable through a VPC in `ric1`. VPC networking has to be enabled for the DigitalOcean team.

1. Run the MCP server on a host in that VPC.
2. Bind it to the VPC address, for example `MCP_PORT=10.0.0.8:8443`, and terminate TLS.
3. Register the provider with that VPC. Each actor needs a connection that allows the host and port.
4. Keep `/oauth/authorize` and `/oauth/token` on a public HTTPS URL. Action Gateway requires those URLs to be public even when `/mcp` is private.

`MCP_REQUIRE_STEP=true` makes mutating MCP tools that bypass the API spend a step. Pass `session_id` and `step_id` on those calls, or set `MCP_STEP_SESSION_ID` when one MCP process serves one session.
