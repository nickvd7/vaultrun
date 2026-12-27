# Local Inference Action Gateway

OpenAI-compatible **action plane** for local AI (Ollama, LM Studio, vLLM, llama.cpp, SGLang), OpenAI-compatible cloud APIs (OpenAI, OpenRouter, Kimi/Moonshot, Qwen/DashScope, xAI/Grok, DeepSeek, Mistral, Groq, Together, …), and native **Anthropic** / **Google Gemini** APIs. Clients always speak OpenAI chat completions; the gateway translates when needed and executes VaultRun sandbox tools on `tool_calls`.

> **Ollama denkt. VaultRun doet.**

This is an additive sidecar (`cmd/local`). It does **not** host models, replace Postgres, or change the core API.

## Architecture

```
┌──────────────────┐     ┌─────────────────────────┐     ┌─────────────────┐
│ Open WebUI /     │────▶│ vaultrun-local gateway  │────▶│ Ollama / OpenAI │
│ Continue / curl  │     │ /v1/chat/completions    │     │ Anthropic /     │
└──────────────────┘     └───────────┬─────────────┘     │ Gemini          │
                                     │ tool_calls        └─────────────────┘
                                     ▼
                            ┌─────────────────┐
                            │ VaultRun API    │
                            │ Docker sandbox  │
                            └─────────────────┘
```

## Prerequisites

1. VaultRun API running (`make up && make bootstrap-key`)
2. An upstream: local OpenAI-compat server, cloud OpenAI-compat API, Anthropic, or Gemini
3. Go 1.27+ to build the gateway

## Quickstart

```bash
go build -o bin/vaultrun-local ./cmd/local

export LOCAL_GATEWAY_AUTH_TOKEN="$(openssl rand -hex 16)"
export VAULTRUN_BASE_URL=http://localhost:8080
export VAULTRUN_API_KEY=vr_your_key
export LOCAL_GATEWAY_UPSTREAM_URL=http://127.0.0.1:11434
export LOCAL_GATEWAY_DEFAULT_MODEL=llama3.2

./bin/vaultrun-local
```

### Upstream examples

Never put credentials in the URL — use `LOCAL_GATEWAY_UPSTREAM_API_KEY`. Provider defaults to `auto` (detects Anthropic / Gemini hosts; everything else uses the OpenAI-compatible client).

| Upstream | `LOCAL_GATEWAY_UPSTREAM_URL` | Key header | Notes |
|----------|------------------------------|------------|-------|
| Ollama / LM Studio / vLLM / llama.cpp / SGLang | `http://127.0.0.1:11434` | *(none)* | Local, unauthenticated |
| OpenAI | `https://api.openai.com/v1` | Bearer | `provider=openai` |
| OpenRouter | `https://openrouter.ai/api/v1` | Bearer | |
| Kimi / Moonshot | `https://api.moonshot.ai/v1` | Bearer | |
| Qwen / DashScope | `https://dashscope-intl.aliyuncs.com/compatible-mode` | Bearer | Path prefix kept |
| xAI / Grok | `https://api.x.ai/v1` | Bearer | |
| Anthropic (Claude) | `https://api.anthropic.com` | `x-api-key` | Native Messages API (`auto` or `anthropic`) |
| Google Gemini | `https://generativelanguage.googleapis.com` | `x-goog-api-key` | Native generateContent (`auto` or `gemini`) |

```bash
# OpenAI-compatible cloud
export LOCAL_GATEWAY_UPSTREAM_URL=https://api.moonshot.ai/v1
export LOCAL_GATEWAY_UPSTREAM_API_KEY=sk-...

# Anthropic Claude (native)
export LOCAL_GATEWAY_UPSTREAM_URL=https://api.anthropic.com
export LOCAL_GATEWAY_UPSTREAM_API_KEY=sk-ant-...
export LOCAL_GATEWAY_UPSTREAM_PROVIDER=anthropic   # optional; auto detects api.anthropic.com
export LOCAL_GATEWAY_DEFAULT_MODEL=claude-sonnet-4-20250514

# Google Gemini (native)
export LOCAL_GATEWAY_UPSTREAM_URL=https://generativelanguage.googleapis.com
export LOCAL_GATEWAY_UPSTREAM_API_KEY=AIza...
export LOCAL_GATEWAY_UPSTREAM_PROVIDER=gemini      # optional; auto detects generativelanguage.googleapis.com
export LOCAL_GATEWAY_DEFAULT_MODEL=gemini-2.0-flash
```

Gemini’s OpenAI-compat path (`…/openai`) stays on the OpenAI client when `provider=auto`.

Point any OpenAI-compatible client at `http://localhost:8091/v1` with bearer token `LOCAL_GATEWAY_AUTH_TOKEN`.

```bash
curl -s http://localhost:8091/v1/chat/completions \
  -H "Authorization: Bearer $LOCAL_GATEWAY_AUTH_TOKEN" \
  -H "Content-Type: application/json" \
  -H "X-VaultRun-Conversation-Id: demo-1" \
  -d '{
    "model": "llama3.2",
    "stream": false,
    "messages": [{"role":"user","content":"Create hi.txt with hello and then cat it"}]
  }'
```

The response includes `X-VaultRun-Session-Id` so you can reuse the same sandbox.

## Injected tools

Every request gets these VaultRun tools (client tools with the same names are ignored):

| Tool | Purpose |
|------|---------|
| `vaultrun_run_command` | Docker exec (command + argv, no shell) |
| `vaultrun_write_file` | Write UTF-8 file in workspace |
| `vaultrun_read_file` | Read UTF-8 file |
| `vaultrun_list_files` | List workspace files |
| `vaultrun_session_info` | Current session id/status |

Auto-created sessions use `LOCAL_GATEWAY_DEFAULT_IMAGE` (default `python:3.12-slim`) with **network disabled** unless `LOCAL_GATEWAY_NETWORK_ENABLED=true`.

## Configuration

| Variable | Default | Description |
|----------|---------|-------------|
| `LOCAL_GATEWAY_AUTH_TOKEN` | *(required)* | Bearer token (≥16 chars) |
| `VAULTRUN_BASE_URL` | *(required)* | VaultRun API base URL |
| `VAULTRUN_API_KEY` | *(required)* | VaultRun API key (`vr_…`) |
| `LOCAL_GATEWAY_UPSTREAM_URL` | `http://127.0.0.1:11434` | Upstream base URL (operator-only; never from request body). OpenAI path joining keeps prefixes and avoids `/v1/v1`; Anthropic uses `/v1/messages`; Gemini uses `/v1beta/models/<model>:generateContent` |
| `LOCAL_GATEWAY_UPSTREAM_API_KEY` | — | Optional API key for cloud upstreams (OpenAI Bearer, Anthropic `x-api-key`, Gemini `x-goog-api-key`). Omit for local unauthenticated servers. Never logged or printed |
| `LOCAL_GATEWAY_UPSTREAM_PROVIDER` | `auto` | `auto`, `openai`, `anthropic`, or `gemini`. `auto` maps `*.anthropic.com` → anthropic, `generativelanguage.googleapis.com` (non-`/openai` path) → gemini, else openai |
| `LOCAL_GATEWAY_PORT` | `127.0.0.1:8091` | Listen address (loopback by default; set `:8091` only if LAN bind is intentional) |
| `LOCAL_GATEWAY_DEFAULT_MODEL` | — | Used when client omits `model` and no profile is set |
| `LOCAL_GATEWAY_PROFILE` | — | `budget`, `balanced` or `quality` when the client omits `model` |
| `LOCAL_GATEWAY_MODEL_BUDGET` | — | Model for the `budget` profile |
| `LOCAL_GATEWAY_MODEL_BALANCED` | — | Model for the `balanced` profile |
| `LOCAL_GATEWAY_MODEL_QUALITY` | — | Model for the `quality` profile |
| `LOCAL_GATEWAY_ACTING_USER_CLAIM` | — | Signed claim sent as `X-VaultRun-Acting-User` |
| `LOCAL_GATEWAY_DEFAULT_IMAGE` | `python:3.12-slim` | Sandbox image for auto sessions |
| `LOCAL_GATEWAY_NETWORK_ENABLED` | `false` | Enable sandbox network |
| `LOCAL_GATEWAY_MAX_TOOL_LOOPS` | `8` | Cap model↔tool iterations (1–32) |
| `LOCAL_GATEWAY_RATE_LIMIT` | `60` | Per-IP requests / minute |
| `LOCAL_GATEWAY_MAX_BODY_BYTES` | `1048576` | Max request body |
| `LOCAL_GATEWAY_UPSTREAM_TIMEOUT_SEC` | `120` | Upstream chat timeout |
| `LOCAL_GATEWAY_RUN_TIMEOUT_SEC` | `60` | Default sandbox run timeout |
| `LOCAL_GATEWAY_MAX_RUN_TIMEOUT_SEC` | `300` | Hard cap for run timeouts |
| `LOCAL_GATEWAY_CAPTURE_MISSIONS` | `true` | Persist successful VaultRun tool sequences as missions |
| `LOCAL_GATEWAY_DISABLE_TOOLS` | `false` | When `true`, omit VaultRun/client tool definitions from upstream requests so chat-only models (e.g. Gemma 2, SmolLM2 on Ollama) work without failing. When `false` (default), a single automatic retry without `tools`/`tool_choice` runs if the upstream returns HTTP 400 `"does not support tools"`; the response then includes `X-VaultRun-Tools-Disabled: true` |

## Streaming

`stream: true` is supported for the **final assistant answer** (OpenAI SSE). Tool rounds always call the upstream non-streaming, then the gateway emits `text/event-stream` chunks ending with `data: [DONE]`.

## Mission capture

When at least one VaultRun tool succeeds in a loop, the gateway creates a published mission (`local-…` slug) and records a mission run linked to the session. Disable with `LOCAL_GATEWAY_CAPTURE_MISSIONS=false`.

## Client recipes

See [`examples/local-gateway/`](../examples/local-gateway/) for Open WebUI, Continue.dev, and LiteLLM.

## Headers

| Header | Direction | Meaning |
|--------|-----------|---------|
| `Authorization: Bearer …` | request | Gateway auth (required) |
| `X-VaultRun-Conversation-Id` | request | Sticky session key (optional) |
| `X-VaultRun-Session-Id` | request | Pin to an existing session UUID (optional) |
| `X-VaultRun-Session-Id` | response | Session used for this completion |
| `X-VaultRun-Tools-Disabled` | response | `true` when tools were omitted (`LOCAL_GATEWAY_DISABLE_TOOLS` or automatic no-tools fallback) |

## Chat-only / small models

- Set `LOCAL_GATEWAY_DISABLE_TOOLS=true` for models that never support tools.
- Otherwise leave tools enabled: if Ollama (or another upstream) answers `400` with `"does not support tools"`, the gateway retries that request once without tools instead of returning `502`.
- `vaultrun_run_command` requires `command` to be a single executable (no spaces). Arguments belong in `args` — e.g. `{"command":"echo","args":["hello"]}`. Whitespace in `command` returns an actionable JSON tool error so small models can self-correct on the next turn.

## Security posture

- Default bind is **loopback only** (`127.0.0.1:8091`); startup warns on non-loopback binds
- Bearer auth required for all `/v1/*` (healthz is open)
- Rate limit runs **before** auth (brute-force resistant)
- `X-Forwarded-For` is **not** trusted by default
- Upstream URL is **config-only** (clients cannot redirect inference)
- Upstream API keys use `LOCAL_GATEWAY_UPSTREAM_API_KEY` only — URL userinfo is rejected; Gemini keys stay in headers (not query strings); the key is never logged
- Upstream redirects are never followed
- Streaming: tool rounds buffered; only the final answer is SSE-streamed
- Workspace paths sanitized against traversal; tool JSON rejects unknown fields
- Commands passed as argv to VaultRun (no shell)
- Tool loop + body/file/result size caps
- Security response headers (`nosniff`, `DENY` frame, CSP `default-src 'none'`, `no-store`)

## Non-goals (v1)

- Hosting or downloading models
- SQLite / zero-Postgres laptop mode
- Dashboard chat UI

## Related

- [Flowd integration](flowd-integration.md) — local file-workflow bridge via MCP
- [MCP server](mcp.md) — full tool surface for MCP-native agents
- [Security model](security.md)
