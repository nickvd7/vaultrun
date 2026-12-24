# Helm and DOKS

Compose on a Droplet is still the supported package for a single host. The chart in `deployments/helm/vaultrun` installs the API, Postgres, Redis and the HTTP MCP server.

## Docker

VaultRun sandboxes are Docker containers. The API talks to a Docker daemon.

- On a node that runs Docker, leave `docker.host` empty. The API pod mounts `docker.socketPath` directly. That is wider than Compose, where only the docker guard holds the socket.
- Stock DOKS nodes run containerd. They do not provide `/var/run/docker.sock`. Set `docker.host` to a Docker daemon the cluster can reach, for example `tcp://10.0.0.8:2375` on a Droplet in the same VPC. Keep that daemon off the public internet.

The chart sets `VAULTRUN_INSECURE_DEV=true` so a first install can start. Turn the production checks on before the API is reachable by others. See [production-hardening.md](production-hardening.md).

## Install

Build and push the API and MCP images, then:

```bash
helm upgrade --install vaultrun deployments/helm/vaultrun \
  --set api.masterKey="$(openssl rand -hex 32)" \
  --set api.auditHmacKey="$(openssl rand -hex 32)" \
  --set postgres.password="$(openssl rand -hex 16)" \
  --set redis.password="$(openssl rand -hex 16)" \
  --set mcp.authToken="$(openssl rand -hex 32)" \
  --set mcp.apiKey="vr_..." \
  --set image.api=registry.example/vaultrun-api:tag \
  --set image.mcp=registry.example/vaultrun-mcp:tag
```

On DOKS, add `-f deployments/helm/vaultrun/values-doks.yaml` and `--set docker.host=tcp://<droplet>:2375`.

`STEP_ENFORCE` is on in the chart. MCP runs with `MCP_BROKER=true`, so S3, Postgres, MongoDB and GitHub credentials stay in the API.
