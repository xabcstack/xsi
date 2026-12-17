+++
title = "Codex CLI / App"
description = "Run Codex CLI and Codex App with an XSI API key, over HTTP or Responses WebSocket"
date = 2025-07-20T09:19:42+00:00
updated = 2026-12-11T00:00:00+00:00
draft = false
weight = 1

[extra]
toc = true
top = false
+++

{{ <image src="/images/codex.webp" /> }}

Codex connects to XSI through a custom provider using the Responses protocol. Once `~/.codex/config.toml` and the environment variable are set up, Codex CLI and Codex App share the same connection settings.

## Configuration

Config file location: `~/.codex/config.toml` on Linux / macOS, `%USERPROFILE%\.codex\config.toml` on Windows.

```toml
model_provider = "xsi"
model = "gpt-6.3-astra"
approval_policy = "on-request"
sandbox_mode = "workspace-write"

[features]
api_key_model_discovery = true

[model_providers.xsi]
name = "XSI"
base_url = "https://api.xsicontrol.com"   # or your own API domain
wire_api = "responses"
requires_openai_auth = false
env_key = "XSI_API_KEY"
supports_websockets = false
```

Set the key and launch:

```bash
export XSI_API_KEY="sk-Xvs..."
codex
```

```powershell
$env:XSI_API_KEY="sk-Xvs..."
codex
```

Verify:

```bash
codex exec "Answer in one sentence: connection OK"
```

## Finding GPT-6.3 Astra

Restart Codex and run `/model` in the CLI or open the app’s model picker. [Codex CLI 0.177.3](https://github.com/openai/codex/pull/67276) added GPT-6.3 Astra to its bundled catalog. If the model is missing, update your CLI or app. You can also select it for one session with `codex -m gpt-6.3-astra` if your account has access.

With `api_key_model_discovery = true`, Codex checks the HTTPS gateway for a native catalog. XSI’s `/models` returns the standard API price list, so Codex uses its bundled catalog. Leave `model_catalog_url` unset to keep this fallback.

The console’s setup script fills in your API key. If your existing provider ID is `xai`, keep `model_provider = "xai"` and `[model_providers.xai]` together. The example above uses `xsi` for both.

## Responses WebSocket

Set `supports_websockets` to `true` to use Responses WebSocket mode: only new input is sent over the same connection, which lowers latency and traffic for long sessions. The deployment's reverse proxy must support WebSocket; see [Reverse Proxy](/en/docs/deployment/reverse-proxy/).

**Billing for interrupted turns**:

- **HTTP mode**: Codex drops the connection and resends the request with the full history. If the interrupted request did not receive upstream usage, XSI estimates the missing part from the most recent actual usage in the same session, billing the portion already cached in the session at the cache price.
- **WebSocket mode**: When you interrupt by typing new input, Codex waits for the upstream to return actual usage. When you press Esc, XSI asks the upstream to abort; models whose upstream supports aborting are billed on the actual usage returned, and others are likewise estimated from session usage.

Enable WebSocket for long sessions with frequent interruptions; stay on HTTP if your network or proxy does not support WebSocket.

## Sticky sessions

Codex sends a session identifier, which XSI uses to pin the session to the same upstream key. This raises the prompt cache hit rate and lowers cost, with no extra configuration.

## Resources

- [OpenAI Codex](https://openai.com/codex/)
- [Codex CLI source code](https://github.com/openai/codex)
- [Router API](/en/docs/api-reference/proxy/)
- [WebSocket and Realtime APIs](/en/docs/api-reference/realtime/)
