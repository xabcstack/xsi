+++
title = "Quick Start"
description = "Create an XSI Control tenant or self-host XSI and send your first API request."
date = 2025-03-01T08:00:00+00:00
updated = 2026-12-16T00:00:00+08:00
draft = false
weight = 2
sort_by = "weight"

[extra]
toc = true
top = false
+++

## Choose an option

| Option | Best for | What you need |
|---|---|---|
| **XSI Control** [xsicontrol.com](https://xsicontrol.com/en/) | Using your own keys with a hosted gateway | An email address and provider keys |
| **XSI Router** [xsirouter.com](https://xsirouter.com/en/) | Pay-as-you-go model access with provider keys included | An email address and credit in your XSI Router account |
| **Self-host XSI** | Run and maintain your own gateway | A Linux host, DNS records and provider keys |

The steps below cover XSI Control and self-hosting. For the XSI Router online API, follow the [XSI Router quick start](https://xsirouter.com/en/docs/getting-started/quick-start/). Set `XSI_BASE_URL` to the gateway origin without a trailing slash or `/v1`. Use an XSI account key for `XSI_API_KEY`. Keep provider keys on the gateway.

## Option 1: Open an XSI Control tenant

Each tenant has its own key pool, routing rules, prices and account hierarchy.

1. Sign up with your email at [a.xsicontrol.com](https://a.xsicontrol.com/en/) and open the link in the activation email. The page shows your tenant owner API key.
2. Sign in to the Admin Console ([a.xsicontrol.com](https://a.xsicontrol.com/en/)) with that key and add your own upstream keys (BYOK) under Model Providers, for example OpenAI in Level 1 and Anthropic in Level 2. XSI generates the matching `LEVEL_MAPPER` entries.
3. In the Manage Console ([m.xsicontrol.com](https://m.xsicontrol.com/en/)), create sub-accounts for your team or customers and give them credit. Applications call with a sub-account's key.
4. Set the environment variables using the **sub-account key** from step 3. Keep the tenant owner's key for administration.

```bash
export XSI_BASE_URL="https://api.xsicontrol.com"
export XSI_API_KEY="sk-Xvs..."
```

Upstream keys are encrypted with your tenant key, which is wrapped by your API key; see [Architecture](/en/docs/concepts/architecture/).

## Option 2: Self-host

1. Follow [Docker Compose deployment](/en/docs/deployment/docker-compose/) to configure the API, consoles, mail and [HTTPS reverse proxy](/en/docs/deployment/reverse-proxy/). The template enables public signup by default. Set `SIGN_ENABLE: "false"` until mail delivery is ready.
2. Sign in to the Admin Console with the root key from `INIT_USERS`. Add a provider key under Model Providers and check its model routes.
3. In the Manage Console, create a sub-account and give it credit. Set the following variables using the API hostname and **sub-account key**.

```bash
export XSI_BASE_URL="https://api.example.com"
export XSI_API_KEY="<sub-account key>"
```

## Send your first request

Check the account status and list model IDs.

```bash
curl -sS "$XSI_BASE_URL/dashboard/status" -H "Authorization: Bearer $XSI_API_KEY"
curl -sS "$XSI_BASE_URL/v1/models" -H "Authorization: Bearer $XSI_API_KEY"
```

Check `balance` and `suspended` in the status response. The list comes from the tenant’s price table. It does not check the account’s allowlist or provider availability. Use [`GET /x-pricing`](/en/docs/api-reference/pricing-api/) with your XSI key to check prices. Pick **one** example below that matches a configured provider and replace the model ID as needed.

### OpenAI Responses

```bash
curl "$XSI_BASE_URL/v1/responses" \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model": "gpt-6.2-sol", "input": "Introduce yourself in one sentence"}'
```

### OpenAI Chat Completions

```bash
curl "$XSI_BASE_URL/v1/chat/completions" \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model": "gpt-6.2-sol", "messages": [{"role": "user", "content": "Introduce yourself in one sentence"}]}'
```

### Anthropic Messages

```bash
curl "$XSI_BASE_URL/v1/messages" \
  -H "x-api-key: $XSI_API_KEY" \
  -H "anthropic-version: 2023-06-01" \
  -H "Content-Type: application/json" \
  -d '{"model": "claude-sonnet-5-5", "max_tokens": 1024, "messages": [{"role": "user", "content": "Introduce yourself in one sentence"}]}'
```

### Gemini

Use the exact Gemini model ID configured by the operator, without the `models/` prefix. The default price table does not include Gemini models.

```bash
export GEMINI_MODEL="<configured Gemini model ID>"
curl "$XSI_BASE_URL/v1beta/models/${GEMINI_MODEL}:generateContent" \
  -H "x-goog-api-key: $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"contents": [{"parts": [{"text": "Introduce yourself in one sentence"}]}]}'
```

### DeepSeek

```bash
curl "$XSI_BASE_URL/v1/chat/completions" \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model": "deepseek-flash", "messages": [{"role": "user", "content": "Introduce yourself in one sentence"}]}'
```

## Check usage

```bash
curl "$XSI_BASE_URL/dashboard/live" -H "Authorization: Bearer $XSI_API_KEY"
```

You can also view live usage, billing, and per-model details in the Manage Console.

## Next steps

- [SDK Integration](/en/docs/getting-started/sdk-integration/): Python, Node.js, and other clients
- [Router API](/en/docs/api-reference/proxy/): all model endpoints
- [Account Hierarchy](/en/docs/concepts/user-hierarchy/): create sub-accounts for your team or customers
- [Routing and Failover](/en/docs/concepts/routing/): configure multiple upstreams and disaster recovery
