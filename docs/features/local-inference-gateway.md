# Local Inference Action Gateway

**Status:** shipped (sidecar)  
**Package:** `internal/localgateway` · **Binary:** `cmd/local` (`vaultrun-local`)  
**Ops guide:** [../local-gateway.md](../local-gateway.md)

## Summary

Additive OpenAI-compatible HTTP gateway that sits between an upstream model and the VaultRun API. Upstream may be OpenAI-compatible (Ollama / LM Studio / vLLM / OpenRouter / Moonshot / … via optional `LOCAL_GATEWAY_UPSTREAM_API_KEY`) or native Anthropic / Gemini (`LOCAL_GATEWAY_UPSTREAM_PROVIDER=auto|openai|anthropic|gemini`). The model thinks; VaultRun sandboxes do.

## Scope (v1)

- `POST /v1/chat/completions` with injected VaultRun tools (JSON or final-answer SSE)
- `GET /v1/models` (proxy or default-model fallback)
- `GET /healthz`
- Auto session create / sticky conversation / explicit session pin
- Optional mission auto-capture from successful tool loops
- Bearer auth, per-IP rate limit, body/tool/loop caps, path & command validation
- Optional `LOCAL_GATEWAY_DISABLE_TOOLS` and automatic single no-tools retry when upstream returns HTTP 400 `"does not support tools"` (`X-VaultRun-Tools-Disabled` response header)
- Client recipes: `examples/local-gateway/`

## Non-goals

- Model hosting, SQLite lite mode, dashboard chat UI
