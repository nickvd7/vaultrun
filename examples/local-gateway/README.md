# Local Inference Gateway — client recipes

Point any OpenAI-compatible client at the VaultRun local gateway.

The gateway upstream may be a local OpenAI-compatible runtime (Ollama, LM Studio,
vLLM, llama.cpp, SGLang), a cloud OpenAI-compatible API (OpenAI, OpenRouter,
Kimi/Moonshot, Qwen/DashScope, xAI/Grok, …), or native Anthropic / Gemini.
For cloud APIs set `LOCAL_GATEWAY_UPSTREAM_API_KEY` (never embed credentials in
the URL). Optional `LOCAL_GATEWAY_UPSTREAM_PROVIDER=auto|openai|anthropic|gemini`.

```bash
make build-local
export LOCAL_GATEWAY_AUTH_TOKEN="$(openssl rand -hex 16)"
export VAULTRUN_BASE_URL=http://127.0.0.1:8080
export VAULTRUN_API_KEY=vr_...
export LOCAL_GATEWAY_UPSTREAM_URL=http://127.0.0.1:11434
# Cloud examples:
#   OpenAI-compat: https://api.moonshot.ai/v1 + LOCAL_GATEWAY_UPSTREAM_API_KEY
#   Anthropic:     https://api.anthropic.com + key (+ provider=anthropic|auto)
#   Gemini:        https://generativelanguage.googleapis.com + key (+ provider=gemini|auto)
# export LOCAL_GATEWAY_UPSTREAM_API_KEY=sk-...
export LOCAL_GATEWAY_DEFAULT_MODEL=llama3.2
# Chat-only models (Gemma 2, SmolLM2, …): LOCAL_GATEWAY_DISABLE_TOOLS=true
# Or leave tools on — a single automatic no-tools retry runs on Ollama's
# "does not support tools" 400.
./bin/vaultrun-local
```

Base URL for clients: `http://127.0.0.1:8091/v1`  
Auth: `Authorization: Bearer $LOCAL_GATEWAY_AUTH_TOKEN`

| File | Client |
|------|--------|
| [open-webui.env](open-webui.env) | Open WebUI connection env |
| [continue-config.yaml](continue-config.yaml) | Continue.dev `config.yaml` snippet |
| [litellm-config.yaml](litellm-config.yaml) | LiteLLM proxy model entry |

Automated smoke (no Ollama required):

```bash
make test-local-gateway
# or
./scripts/local-gateway-smoke.sh
```
