+++
title = "Introduction"
aliases = ["/en/docs/products/", "/en/docs/products/xai-control/", "/en/docs/products/xai-router/", "/en/docs/products/xapi/", "/en/docs/concepts/byok/"]
description = "Compare the XSI Router pay-as-you-go API, a managed XSI Control gateway and self-hosted XSI."
date = 2025-03-01T08:00:00+00:00
updated = 2026-12-16T00:00:00+08:00
draft = false
weight = 1
sort_by = "weight"

[extra]
toc = true
top = false
+++

**XSI Router** is the official pay-as-you-go API built on XSI. We supply the provider keys. Follow the [quick start](/en/docs/getting-started/quick-start/) to sign up and add credit. You can also [self-host XSI](/en/docs/deployment/docker-compose/) for free, including for commercial use.

## What is XSI?

**XSI** is an open-source, multi-tenant AI API gateway. It connects to OpenAI, Anthropic, Google, xAI and DeepSeek through a single endpoint.

Configure your [SDK](/en/docs/getting-started/sdk-integration/), [Codex](/en/docs/tools/codex/) or [Claude Code](/en/docs/tools/claude-code/) with the gateway URL and an XSI API key. The gateway selects a provider key for each request. Applications do not need that key.

## Design principles

- **Provider APIs.** Send requests in the format expected by the upstream service, such as OpenAI Responses, Anthropic Messages or Gemini `generateContent`. See [supported providers](/en/docs/getting-started/supported-providers/) for endpoint details.
- **Routing.** XSI checks the account's permissions, applies model mappings and selects a key from the configured pool. The provider determines which features and parameters are available.
- **Streaming and usage.** XSI forwards streaming responses as they arrive and tracks usage for billing. See [billing and pricing](/en/docs/concepts/billing/) for how XSI handles missing usage data.

## Core capabilities

| Capability | Description |
|---|---|
| Multi-protocol access | OpenAI-compatible (Chat, Responses, Embeddings, Images, Audio, Videos, Files, Realtime, Live), Anthropic Messages, native Gemini, and DeepSeek APIs |
| Multiple providers | OpenAI, Azure, Anthropic, Gemini, Vertex AI, xAI, DeepSeek, Alibaba Cloud, Volcano Engine Ark, Zhipu, Moonshot, and more, plus other OpenAI-compatible services |
| Routing and fault tolerance | Key pools grouped by Level, model mapping, sticky sessions, automatic server-side retries, key sleep and auto-disable, Level failover, and model failover |
| Multi-tenancy and account tree | Tenant isolation, nested sub-accounts, credit transfers, inheritance and narrowing, and DNA lineage queries |
| Access control | IP, endpoint, and model allowlists; daily and monthly credit limits; six-dimension rate limits including account-level and model-level RPM/TPM |
| Metering and billing | Itemized billing for tokens, cache reads and writes, reasoning, images, video seconds, audio duration, search, and tool calls; fast tiers and long-context tiers; tenant price overrides |
| Two consoles | Admin Console (upstreams, routing, pricing, notifications) and Manage Console (usage, billing, sub-accounts, credit), in Chinese and English |
| Security | Per-tenant encrypted storage of upstream keys, credential isolation, authentication protection, and signup abuse prevention |

## Use cases

- **Internal enterprise AI gateway**: Procure upstream resources centrally, allocate credit by department and project, control models and costs, and audit in one place.
- **AI API service**: Offer model APIs under your own brand and set pricing, credit, and permissions per customer.
- **Multi-tenant BYOK platform**: Each tenant brings its own upstream keys and manages its own accounts, configuration, and pricing independently.
- **Developer tool access**: Provide a single endpoint and usage governance for tools such as Codex and Claude Code.

## Products and services

| | Positioning | URL |
|---|---|---|
| **XSI** | Build from [source](https://github.com/xabcstack/xsi) or self-host the official images. Commercial use is free. | [Deployment docs](/en/docs/deployment/docker-compose/) |
| **XSI Router** | Use the official pay-as-you-go API. The platform supplies provider keys. | [xsirouter.com](https://xsirouter.com/en/) |
| **XSI Control** | Bring your own provider keys to a managed XSI gateway. Hosting and model usage are billed separately. | [xsicontrol.com](https://xsicontrol.com/en/) |
| **XAI Router / YAI Router** | Commercial AI API services that extend XSI with subscription-to-API capabilities | [xairouter.com](https://xairouter.com/en/) · [yairouter.com](https://yairouter.com/en/) |

## Architecture overview

<div class="xd xd-arch">
<div class="xd-col"><span class="xd-node">Apps / SDKs</span><span class="xd-node">Codex</span><span class="xd-node">Claude Code</span></div>
<span class="xd-arrow">→</span>
<div class="xd-core"><strong>XSI</strong><small>Data + control plane</small><div class="xd-plane">Auth → Admission → Mapping → Routing → Key pool</div><div class="xd-plane">Retry and failover · Metering and billing</div></div>
<span class="xd-arrow">→</span>
<div class="xd-col"><span class="xd-node">OpenAI / Azure</span><span class="xd-node">Anthropic</span><span class="xd-node">Gemini / Vertex</span><span class="xd-node">DeepSeek / xAI</span><span class="xd-node xd-more">More providers</span></div>
<span class="xd-vlink">↕</span>
<div class="xd-store"><span class="xd-node"><strong>PostgreSQL</strong></span><span class="xd-node"><strong>Redis</strong></span></div>
</div>

See [Architecture](/en/docs/concepts/architecture/) for details.

## Open Source and the Annual License

Apache License 2.0 lets you use XSI commercially, modify it and redistribute it for free. Self-hosting requires no registration with XABC Labs or online license checks. The optional [XSI Annual License](/en/license/) includes monthly technical sessions and the right to display the Official License Badge. You can use and update XSI for free even if you never apply or renew.

## Next steps

- [Quick Start](/en/docs/getting-started/quick-start/)
- [Docker Compose Deployment](/en/docs/deployment/docker-compose/)
- [Router API](/en/docs/api-reference/proxy/)
- [Source code](https://github.com/xabcstack/xsi) · [Contributing](https://github.com/xabcstack/xsi/blob/main/CONTRIBUTING.en.md)
